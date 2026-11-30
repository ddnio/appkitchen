package llm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidateEndpointURL(t *testing.T) {
	validCases := []struct {
		raw           string
		allowInsecure bool
		want          string
	}{
		{"https://api.openai.com/v1", false, "https://api.openai.com/v1"},
		{"https://api.openai.com/v1/", false, "https://api.openai.com/v1"},
		{"HTTPS://api.example.com:8443/proxy/v1///", false, "https://api.example.com:8443/proxy/v1"},
		{"http://127.0.0.1:8080/v1/", true, "http://127.0.0.1:8080/v1"},
		{"http://gateway.internal/openai/v1", true, "http://gateway.internal/openai/v1"},
	}
	for _, tc := range validCases {
		got, err := ValidateEndpointURL(tc.raw, tc.allowInsecure)
		if err != nil {
			t.Fatalf("ValidateEndpointURL(%q, %v) unexpected err: %v", tc.raw, tc.allowInsecure, err)
		}
		if got != tc.want {
			t.Fatalf("ValidateEndpointURL(%q, %v) = %q, want %q", tc.raw, tc.allowInsecure, got, tc.want)
		}
	}

	invalidCases := []struct {
		name          string
		raw           string
		allowInsecure bool
	}{
		{"empty", "", true},
		{"http disallowed", "http://api.openai.com/v1", false},
		{"ftp scheme", "ftp://api.openai.com/v1", true},
		{"file scheme", "file:///etc/passwd/v1", true},
		{"userinfo", "https://user:pass@api.openai.com/v1", false},
		{"query string", "https://api.openai.com/v1?key=123", false},
		{"empty query", "https://api.openai.com/v1?", false},
		{"fragment", "https://api.openai.com/v1#frag", false},
		{"empty fragment", "https://api.openai.com/v1#", false},
		{"empty host", "https:///v1", false},
		{"missing /v1", "https://api.openai.com", false},
		{"wrong path suffix", "https://api.openai.com/v2", false},
		{"suffix not segment", "https://api.openai.com/notv1", false},
		{"dot dot traversal", "https://api.openai.com/foo/../v1", false},
		{"spaces", "https://api.openai.com/v1 extra", false},
		{"ipv6 zone encoded", "https://[::%25lo0]/v1", false},
		{"ipv6 zone encoded with port", "http://[::%25lo0]:8080/v1", true},
		{"ipv6 link-local zone", "https://[fe80::1%25en0]/v1", false},
		{"malformed url with creds", "https://user:supersecret@bad[url", false},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateEndpointURL(tc.raw, tc.allowInsecure)
			if err == nil {
				t.Fatalf("expected error for %q, got %q", tc.raw, got)
			}
			if strings.Contains(err.Error(), "supersecret") {
				t.Fatalf("ValidateEndpointURL leaked secret in error: %v", err)
			}
		})
	}
}

type fakeResolver struct {
	ips map[string][]netip.Addr
}

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if addrs, ok := f.ips[host]; ok {
		return addrs, nil
	}
	return nil, errors.New("not found")
}

func TestSafeHTTPClientBlocksPrivateAndLoopbackIPs(t *testing.T) {
	// Real loopback httptest server MUST be blocked when allowPrivateIP=false,
	// and reachable when allowPrivateIP=true.
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()

	blockedClient := NewSafeHTTPClient(false)
	resp, err := blockedClient.Get(srv.URL + "/v1/models")
	if err == nil {
		resp.Body.Close()
		t.Fatalf("expected loopback dial to be blocked when allowPrivateIP=false")
	}
	if !errors.Is(err, ErrBlockedPrivateIP) {
		t.Fatalf("expected ErrBlockedPrivateIP, got: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("loopback server was contacted despite SSRF block! hits=%d", hits.Load())
	}

	// Verify explicit private/link-local/metadata/RFC1918/IPv4-mapped IPv6 targets are blocked BEFORE connect.
	for _, ip := range []string{
		"127.0.0.1",
		"::1",
		"10.0.0.1",
		"172.16.0.5",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"fc00::1",
		"fe80::1",
		"::ffff:127.0.0.1",
		"::ffff:169.254.169.254",
		"::ffff:10.0.0.1",
	} {
		addr := netip.MustParseAddr(ip)
		if err := ValidateIPAddr(addr, false); !errors.Is(err, ErrBlockedPrivateIP) {
			t.Fatalf("ValidateIPAddr(%s, false) = %v, want ErrBlockedPrivateIP", ip, err)
		}
		if err := ValidateIPAddr(addr, true); err != nil {
			t.Fatalf("ValidateIPAddr(%s, true) unexpected err: %v", ip, err)
		}
	}

	// Public IPs must pass ValidateIPAddr.
	for _, ip := range []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"} {
		addr := netip.MustParseAddr(ip)
		if err := ValidateIPAddr(addr, false); err != nil {
			t.Fatalf("ValidateIPAddr(%s, false) unexpectedly blocked public IP: %v", ip, err)
		}
	}

	// DNS returning a mix of public + private/metadata IP MUST be rejected before dialing ANY IP!
	mixedClient := newSafeHTTPClientWithResolver(false, fakeResolver{
		ips: map[string][]netip.Addr{
			"rebind.attacker.test": {
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("169.254.169.254"),
			},
			"rfc1918.attacker.test": {
				netip.MustParseAddr("10.0.0.1"),
			},
			"loopback.attacker.test": {
				netip.MustParseAddr("127.0.0.1"),
			},
		},
	})
	for _, host := range []string{"rebind.attacker.test", "rfc1918.attacker.test", "loopback.attacker.test"} {
		res, err := mixedClient.Get("http://" + host + "/v1/models")
		if err == nil {
			res.Body.Close()
			t.Fatalf("expected SSRF block for %s", host)
		}
		if !errors.Is(err, ErrBlockedPrivateIP) {
			t.Fatalf("host %s: expected ErrBlockedPrivateIP, got %v", host, err)
		}
	}

	// When allowPrivateIP=true, loopback httptest server works cleanly.
	allowedClient := NewSafeHTTPClient(true)
	res, err := allowedClient.Get(srv.URL + "/v1/models")
	if err != nil {
		t.Fatalf("expected loopback dial to succeed when allowPrivateIP=true, got: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK || hits.Load() != 1 {
		t.Fatalf("unexpected response status=%d hits=%d", res.StatusCode, hits.Load())
	}
}

func TestSafeHTTPClientBlocksRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	defer redirector.Close()

	client := NewSafeHTTPClient(true)
	res, err := client.Get(redirector.URL + "/v1/models")
	if err != nil {
		t.Fatalf("unexpected error on redirect response: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatalf("expected 302 returned directly without following, got %d", res.StatusCode)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted! hits=%d", targetHits.Load())
	}
}

func TestRedactSecret(t *testing.T) {
	secret := "my-super-secret-token-9876"
	raw := "upstream failed: Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig key=" + secret + " alt=sk-proj-abcdef1234567890"
	clean := RedactSecret(raw, secret)
	for _, leaked := range []string{secret, "eyJhbGciOiJIUzI1NiJ9", "sk-proj-abcdef1234567890"} {
		if strings.Contains(clean, leaked) {
			t.Fatalf("RedactSecret leaked %q in %q", leaked, clean)
		}
	}
	if !strings.Contains(clean, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in %q", clean)
	}
	// Short secret (<6) should not be blindly replaced.
	if got := RedactSecret("hello abc world", "abc"); got != "hello abc world" {
		t.Fatalf("short secret unexpectedly modified text: %q", got)
	}
}

func TestProviderAtomicSwapAndConcurrency(t *testing.T) {
	p := NewProvider(nil)
	if p.Configured() {
		t.Fatal("empty provider must not be configured")
	}
	if p.Pricing() == nil {
		t.Fatal("empty provider pricing must never be nil")
	}

	fake1 := NewFake(FakeReply{Text: "one"})
	fake2 := NewFake(FakeReply{Text: "two"})

	p.Swap(&ProviderSnapshot{
		Chat:    fake1,
		Models:  Models{Fast: "fast-1", Strong: "strong-1"},
		Pricing: BuildPricingTable(Models{Fast: "fast-1", Strong: "strong-1"}, "img-1", PricingConfig{FastInputPer1MUSD: 1, FastOutputPer1MUSD: 2, StrongInputPer1MUSD: 3, StrongOutputPer1MUSD: 4, ImagePerUnitUSD: 0.02}),
		Version: 1,
		BaseURL: "https://one.example.com/v1",
		Source:  "db",
	})
	if !p.Configured() || p.Models().Fast != "fast-1" || p.Current().Version != 1 {
		t.Fatalf("unexpected snapshot after swap 1: %+v", p.Current())
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				snap := p.Current()
				if snap == nil || snap.Pricing == nil {
					t.Errorf("nil snapshot or pricing")
					return
				}
				if j%10 == 0 {
					c := fake1
					if (id+j)%2 == 0 {
						c = fake2
					}
					p.Swap(&ProviderSnapshot{
						Chat:    c,
						Models:  Models{Fast: "fast-2", Strong: "strong-2"},
						Version: j + 2,
						Source:  "db",
					})
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestScopedIPv6ZonesRejectedBeforeDial(t *testing.T) {
	// 1. ValidateIPAddr must reject all zone-scoped IPv6 addresses when allowPrivateIP=false.
	for _, rawIP := range []string{
		"::%lo0",
		"::%eth0",
		"fe80::1%en0",
		"fc00::1%eth0",
		"2001:4860:4860::8888%eth0",
	} {
		addr := netip.MustParseAddr(rawIP)
		if err := ValidateIPAddr(addr, false); !errors.Is(err, ErrBlockedPrivateIP) {
			t.Fatalf("ValidateIPAddr(%s, false) = %v, want ErrBlockedPrivateIP", rawIP, err)
		}
	}

	// 2. DialContext must reject both literal [::%25lo0] and DNS-resolved zoned IPv6 addresses BEFORE any TCP dial.
	zonedClient := newSafeHTTPClientWithResolver(false, fakeResolver{
		ips: map[string][]netip.Addr{
			"zoned-unspec.test": {netip.MustParseAddr("::%eth0")},
			"zoned-ll.test":     {netip.MustParseAddr("fe80::1%en0")},
			"zoned-ula.test":    {netip.MustParseAddr("fc00::1%eth0")},
		},
	})
	for _, targetURL := range []string{
		"http://[::%25lo0]:8080/v1/models",
		"http://zoned-unspec.test/v1/models",
		"http://zoned-ll.test/v1/models",
		"http://zoned-ula.test/v1/models",
	} {
		resp, err := zonedClient.Get(targetURL)
		if err == nil {
			resp.Body.Close()
			t.Fatalf("expected ErrBlockedPrivateIP for %s", targetURL)
		}
		if !errors.Is(err, ErrBlockedPrivateIP) {
			t.Fatalf("%s: got %v, want ErrBlockedPrivateIP", targetURL, err)
		}
	}
}

func TestSafeTransportErrorPreventsSecretLeaks(t *testing.T) {
	// 1. Sentinel errors are preserved.
	if !errors.Is(SafeTransportError(context.Canceled), context.Canceled) {
		t.Fatal("expected context.Canceled to be preserved")
	}
	if !errors.Is(SafeTransportError(context.DeadlineExceeded), context.DeadlineExceeded) {
		t.Fatal("expected context.DeadlineExceeded to be preserved")
	}
	if !errors.Is(SafeTransportError(ErrBlockedPrivateIP), ErrBlockedPrivateIP) {
		t.Fatal("expected ErrBlockedPrivateIP to be preserved")
	}

	// 2. Malformed Location header on 3xx redirect must NOT leak secret in Location value.
	badLocSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://bad host/sk-secret-123456")
		w.WriteHeader(http.StatusFound)
	}))
	defer badLocSrv.Close()

	client := NewSafeHTTPClient(true)
	resp, err := client.Get(badLocSrv.URL + "/v1/models")
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected parse error for malformed Location header")
	}
	safeLocErr := SafeTransportError(err)
	if strings.Contains(safeLocErr.Error(), "sk-secret-123456") || strings.Contains(safeLocErr.Error(), "bad host") {
		t.Fatalf("SafeTransportError leaked malformed Location header: %v", safeLocErr)
	}

	// 3. Malformed raw HTTP response/status line echoing a secret must NOT leak it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 1024)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte("BROKEN_STATUS sk-secret-123456\r\n\r\n"))
	}()

	resp2, err := client.Get("http://" + ln.Addr().String() + "/v1/models")
	if err == nil {
		resp2.Body.Close()
		t.Fatal("expected malformed HTTP response error")
	}
	safeProtoErr := SafeTransportError(err)
	if strings.Contains(safeProtoErr.Error(), "sk-secret-123456") || strings.Contains(safeProtoErr.Error(), "BROKEN_STATUS") {
		t.Fatalf("SafeTransportError leaked malformed HTTP response: %v", safeProtoErr)
	}

	// 4. OpenAI chat client and image client also sanitize transport errors.
	chatClient, err := NewOpenAI(Config{
		BaseURL: badLocSrv.URL + "/v1",
		APIKey:  "sk-secret-123456",
		Models:  Models{Fast: "f", Strong: "s"},
		HTTP:    client,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, chatErr := chatClient.Complete(context.Background(), Req{Kind: Routing, Messages: []Message{{Role: "user", Content: "hi"}}})
	if chatErr == nil {
		t.Fatal("expected chat error on malformed redirect")
	}
	if strings.Contains(chatErr.Error(), "sk-secret-123456") || strings.Contains(chatErr.Error(), "bad host") {
		t.Fatalf("chat client leaked malformed Location secret: %v", chatErr)
	}

	imgClient, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: badLocSrv.URL + "/v1",
		APIKey:  "sk-secret-123456",
		Model:   "img",
		HTTP:    client,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, imgErr := imgClient.Generate(context.Background(), "prompt")
	if imgErr == nil {
		t.Fatal("expected image error on malformed redirect")
	}
	if strings.Contains(imgErr.Error(), "sk-secret-123456") || strings.Contains(imgErr.Error(), "bad host") {
		t.Fatalf("image client leaked malformed Location secret: %v", imgErr)
	}
}

func TestChunkedBodyTrailerSecretNotLeaked(t *testing.T) {
	serveChunked := func(t *testing.T, contentType, chunkBody string) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				conn, err := ln.Accept()
				if err != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					buf := make([]byte, 2048)
					_, _ = c.Read(buf)
					raw := fmt.Sprintf(
						"HTTP/1.1 200 OK\r\nContent-Type: %s\r\nTransfer-Encoding: chunked\r\n\r\n%x\r\n%s\r\n0\r\nMALFORMED_TRAILER sk-trailer-secret-999\r\n\r\n",
						contentType, len(chunkBody), chunkBody,
					)
					_, _ = c.Write([]byte(raw))
				}(conn)
			}
		}()
		return "http://" + ln.Addr().String() + "/v1"
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}

	// 1. SSE chat stream hitting malformed chunked trailer after partial frame.
	sseURL := serveChunked(t, "text/event-stream", "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
	chatClient, err := NewOpenAI(Config{
		BaseURL: sseURL, APIKey: "sk-trailer-secret-999", Models: Models{Fast: "f", Strong: "s"}, HTTP: httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := chatClient.Stream(context.Background(), Req{Kind: Coding, Messages: []Message{{Role: "user", Content: "hi"}}}, nil); err == nil {
		t.Fatal("expected SSE stream error on malformed chunked trailer")
	} else if strings.Contains(err.Error(), "sk-trailer-secret-999") || strings.Contains(err.Error(), "MALFORMED_TRAILER") {
		t.Fatalf("SSE stream leaked malformed trailer: %v", err)
	}

	// 2. Image generation hitting malformed chunked trailer on 200 OK body read.
	imgURL := serveChunked(t, "application/json", `{"data":[{"b64_json":"AAAA"}]}`)
	imgClient, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: imgURL, APIKey: "sk-trailer-secret-999", Model: "img", HTTP: httpClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := imgClient.Generate(context.Background(), "prompt"); err == nil {
		t.Fatal("expected image error on malformed chunked trailer")
	} else if strings.Contains(err.Error(), "sk-trailer-secret-999") || strings.Contains(err.Error(), "MALFORMED_TRAILER") {
		t.Fatalf("image client leaked malformed trailer: %v", err)
	}
}
