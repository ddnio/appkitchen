package llm

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func makeTestPNG(t testing.TB) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x33, G: 0x66, B: 0x99, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeTestJPEG(t testing.TB) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0xaa, G: 0x55, B: 0x22, A: 0xff})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOpenAIImageClientB64Success(t *testing.T) {
	testValidPNG := makeTestPNG(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer img-key" {
			t.Errorf("auth header = %q", r.Header.Get("Authorization"))
		}
		if r.Header.Get("User-Agent") != "appkitchen/1.0" {
			t.Errorf("user-agent = %q", r.Header.Get("User-Agent"))
		}
		var req imageGenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode body: %v", err)
		}
		if req.Model != DefaultImageModel || req.Size != "1536x1024" || req.Quality != "low" || req.N != 1 || req.Prompt != "modern workspace screen" {
			t.Errorf("unexpected payload: %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"b64_json": base64.StdEncoding.EncodeToString(testValidPNG)},
			},
		})
	}))
	defer server.Close()

	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "img-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Generate(context.Background(), "modern workspace screen")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, testValidPNG) {
		t.Fatalf("got %x, want %x", got, testValidPNG)
	}
}

func TestOpenAIImageClientFallbackToGPTImage2(t *testing.T) {
	testValidPNG := makeTestPNG(t)
	var models []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req imageGenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode body: %v", err)
		}
		models = append(models, req.Model)
		if req.Model == DefaultImageModel {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream error"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"b64_json": base64.StdEncoding.EncodeToString(testValidPNG)},
			},
		})
	}))
	defer server.Close()

	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "img-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Generate(context.Background(), "espresso pos screen")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, testValidPNG) {
		t.Fatalf("got %x, want %x", got, testValidPNG)
	}
	if len(models) != 2 || models[0] != DefaultImageModel || models[1] != FallbackImageModel {
		t.Fatalf("models called = %v, want [%s %s]", models, DefaultImageModel, FallbackImageModel)
	}
}

func TestOpenAIImageClientRejectsURLAndInvalidImages(t *testing.T) {
	var externalHit atomic.Int32
	external := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externalHit.Add(1)
		_, _ = w.Write(makeTestPNG(t))
	}))
	defer external.Close()

	// URL-only response must be rejected without ever contacting the URL (no SSRF).
	urlOnlyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"url": external.URL + "/internal.png"},
			},
		})
	}))
	defer urlOnlyServer.Close()

	urlClient, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: urlOnlyServer.URL + "/v1",
		APIKey:  "img-key",
		Model:   "custom-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := urlClient.Generate(context.Background(), "clean analytics screen"); err == nil {
		t.Fatal("expected error for url-only response without b64_json")
	}
	if externalHit.Load() != 0 {
		t.Fatalf("external URL was contacted %d times; want 0", externalHit.Load())
	}

	// Valid JPEG b64_json succeeds.
	validJPEG := makeTestJPEG(t)
	jpegServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"b64_json": base64.StdEncoding.EncodeToString(validJPEG)},
			},
		})
	}))
	defer jpegServer.Close()

	jpegClient, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: jpegServer.URL + "/v1",
		APIKey:  "img-key",
		Model:   "custom-model",
	})
	if err != nil {
		t.Fatal(err)
	}
	gotJPEG, err := jpegClient.Generate(context.Background(), "jpeg screen")
	if err != nil {
		t.Fatalf("valid JPEG failed: %v", err)
	}
	if !bytes.Equal(gotJPEG, validJPEG) {
		t.Fatalf("JPEG bytes mismatch")
	}

	// Reject non-image bytes, truncated PNG magic-only prefixes, truncated JPEG, unsupported WebP, and oversized PNG headers.
	ihdr := []byte{
		'I', 'H', 'D', 'R',
		0x00, 0x00, 0x27, 0x10, // width = 10000
		0x00, 0x00, 0x27, 0x10, // height = 10000
		0x08, 0x02, 0x00, 0x00, 0x00, // 8-bit RGB
	}
	var oversizedPNGHeader []byte
	oversizedPNGHeader = append(oversizedPNGHeader, 0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d)
	oversizedPNGHeader = append(oversizedPNGHeader, ihdr...)
	oversizedPNGHeader = binary.BigEndian.AppendUint32(oversizedPNGHeader, crc32.ChecksumIEEE(ihdr))
	cases := []struct {
		name string
		data []byte
	}{
		{"html", []byte("<html>not an image</html>")},
		{"truncated_png_magic", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d}},
		{"truncated_jpeg_magic", []byte{0xff, 0xd8, 0xff, 0xe0}},
		{"webp_magic", []byte("RIFF\x00\x00\x00\x00WEBP")},
		{"oversized_png_dimensions", oversizedPNGHeader},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			badServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]string{
						{"b64_json": base64.StdEncoding.EncodeToString(tc.data)},
					},
				})
			}))
			defer badServer.Close()

			badClient, err := NewOpenAIImageClient(ImageConfig{
				BaseURL: badServer.URL + "/v1",
				APIKey:  "img-key",
				Model:   "custom-model",
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := badClient.Generate(context.Background(), "bad"); err == nil {
				t.Fatalf("expected decode validation error for %s", tc.name)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestOpenAIImageClientTransportCanceledDoesNotReturnNilNil(t *testing.T) {
	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: "https://api.example.com/v1",
		APIKey:  "img-key",
		HTTP: &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return nil, context.Canceled
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.Generate(context.Background(), "prompt")
	if err == nil {
		t.Fatalf("expected non-nil error when transport returns context.Canceled, got (%v, nil)", got)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestImageClientFromEnv(t *testing.T) {
	t.Setenv("LLM_BASE_URL", "https://api.example.com/v1")
	t.Setenv("LLM_API_KEY", "sk-test")

	for _, disabled := range []string{"off", "OFF", "none", "None", "disabled", "DISABLED"} {
		t.Setenv("LLM_IMAGE_MODEL", disabled)
		if got := ImageClientFromEnv(); got != nil {
			t.Fatalf("LLM_IMAGE_MODEL=%q returned non-nil client", disabled)
		}
	}

	t.Setenv("LLM_IMAGE_MODEL", "")
	got := ImageClientFromEnv()
	if got == nil {
		t.Fatal("expected default ImageClient when LLM_BASE_URL and LLM_API_KEY are set")
	}
	oa, ok := got.(*OpenAIImageClient)
	if !ok || oa.cfg.Model != DefaultImageModel || oa.cfg.FallbackModel != FallbackImageModel {
		t.Fatalf("unexpected default client: %#v", got)
	}

	t.Setenv("LLM_API_KEY", "")
	if got := ImageClientFromEnv(); got != nil {
		t.Fatal("expected nil client without LLM_API_KEY")
	}
}

func TestOpenAIImageClientContextCancellationAbortsPromptly(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-started:
		default:
			close(started)
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "img-key",
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := client.Generate(ctx, "slow image")
		done <- err
	}()

	<-started
	startCancel := time.Now()
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if time.Since(startCancel) > 2*time.Second {
			t.Fatalf("cancellation took too long: %s", time.Since(startCancel))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Generate did not abort on context cancellation")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected canceled request not to retry fallback, calls=%d", calls.Load())
	}
}

func TestOpenAIImageClientTimeoutDoesNotRetryFallback(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "img-key",
		Timeout: 80 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.Generate(context.Background(), "slow primary model")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected timed-out primary not to stack another fallback timeout, calls=%d", calls.Load())
	}
}

func TestOpenAIImageClientAuthErrorDoesNotRetryFallback(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("invalid key"))
	}))
	defer server.Close()

	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "img-key",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Generate(context.Background(), "auth error"); err == nil {
		t.Fatal("expected error for 401 response")
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 401 not to retry fallback, calls=%d", calls.Load())
	}
}

func TestOpenAIImageClientTotalTimeoutCapsFallback(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			time.Sleep(60 * time.Millisecond)
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream 502"))
			return
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)

	client, err := NewOpenAIImageClient(ImageConfig{
		BaseURL:      server.URL + "/v1",
		APIKey:       "img-key",
		Timeout:      200 * time.Millisecond,
		TotalTimeout: 120 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = client.Generate(context.Background(), "capped fallback")
	elapsed := time.Since(start)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded capped by TotalTimeout, got %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected primary + fallback attempt, calls=%d", calls.Load())
	}
	if elapsed > 260*time.Millisecond {
		t.Fatalf("TotalTimeout did not cap fallback promptly: %s", elapsed)
	}
}
