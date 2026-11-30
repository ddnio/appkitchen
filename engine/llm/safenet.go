package llm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ErrBlockedPrivateIP is returned when a safe outbound dial resolves to a loopback,
// private, link-local, multicast, unspecified, or otherwise non-global IP address.
var ErrBlockedPrivateIP = errors.New("目标地址解析到内网或受限 IP，已拒绝连接")

var (
	nonGlobalPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),     // RFC 1122 "this network"
		netip.MustParsePrefix("100.64.0.0/10"), // RFC 6598 CGNAT / shared address space
		netip.MustParsePrefix("192.0.0.0/24"),  // RFC 6890 IETF protocol assignments
		// Note: 198.18.0.0/15 is intentionally NOT blocked because TUN Fake-IP DNS proxies
		// (Clash / Mihomo / Surge) map public HTTPS domains to 198.18.x.x on developer hosts.
		netip.MustParsePrefix("240.0.0.0/4"),   // RFC 1112 reserved / broadcast
		netip.MustParsePrefix("100::/64"),      // RFC 6666 discard-only
		netip.MustParsePrefix("64:ff9b::/96"),  // RFC 6052 NAT64 well-known
		netip.MustParsePrefix("64:ff9b:1::/48"),
	}

	bearerSecretRE = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._-]+`)
	skSecretRE     = regexp.MustCompile(`sk-[A-Za-z0-9._-]{8,}`)
)

type ipLookupResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// ValidateEndpointURL validates and normalizes an OpenAI-compatible LLM gateway base URL.
// Only https is accepted unless allowInsecureHTTP is true. Userinfo, query strings,
// fragments, empty hosts, and paths not ending in /v1 are rejected.
func ValidateEndpointURL(raw string, allowInsecureHTTP bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("网关地址不能为空")
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return "", errors.New("网关地址不能包含空白字符")
	}
	if strings.Contains(trimmed, "#") {
		return "", errors.New("网关地址不能包含 fragment (#)")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("网关地址格式无效")
	}
	if u.Opaque != "" {
		return "", errors.New("网关地址格式无效")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
	case "http":
		if !allowInsecureHTTP {
			return "", errors.New("网关地址必须使用 https 协议")
		}
	default:
		if allowInsecureHTTP {
			return "", errors.New("网关地址协议必须为 http 或 https")
		}
		return "", errors.New("网关地址协议必须为 https")
	}
	if u.User != nil {
		return "", errors.New("网关地址不能包含用户名或密码")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New("网关地址必须包含有效的主机名")
	}
	if strings.Contains(u.Host, "%") || strings.Contains(u.Hostname(), "%") {
		return "", errors.New("网关地址主机名不能包含 IPv6 区域标识")
	}
	if portStr := u.Port(); portStr != "" {
		port, err := strconv.Atoi(portStr)
		if err != nil || port < 1 || port > 65535 {
			return "", errors.New("网关地址端口无效")
		}
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("网关地址不能包含查询参数 (?)")
	}
	if u.Fragment != "" {
		return "", errors.New("网关地址不能包含 fragment (#)")
	}
	if strings.Contains(u.Path, "..") || strings.Contains(u.RawPath, "..") {
		return "", errors.New("网关地址路径不能包含 ..")
	}
	normPath := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(normPath, "/v1") {
		return "", errors.New("网关地址路径必须以 /v1 结尾")
	}
	u.Scheme = scheme
	u.Path = normPath
	u.RawPath = ""
	u.ForceQuery = false
	return strings.TrimRight(u.String(), "/"), nil
}

// isBlockedIP reports whether addr is loopback, private, link-local, multicast,
// unspecified, zone-scoped IPv6, or belongs to a non-globally-reachable special-purpose range.
func isBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap().WithZone("")
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, prefix := range nonGlobalPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateIPAddr validates a resolved IP against SSRF rules.
// Scoped IPv6 addresses carrying a zone identifier are always rejected when allowPrivateIP is false.
func ValidateIPAddr(addr netip.Addr, allowPrivateIP bool) error {
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid address", ErrBlockedPrivateIP)
	}
	if !allowPrivateIP {
		if addr.Zone() != "" {
			return ErrBlockedPrivateIP
		}
		normalized := addr.Unmap().WithZone("")
		if isBlockedIP(normalized) {
			return fmt.Errorf("%w: %s", ErrBlockedPrivateIP, normalized.String())
		}
	}
	return nil
}

func ipLookupNetwork(dialNetwork string) string {
	switch dialNetwork {
	case "tcp4", "udp4", "ip4":
		return "ip4"
	case "tcp6", "udp6", "ip6":
		return "ip6"
	default:
		return "ip"
	}
}

// NewSafeHTTPClient builds an http.Client with a dial-time SSRF guard and redirect
// blocking. Every DNS-resolved IP is validated BEFORE connecting, and the dialer connects
// directly to the validated IP:port literal so DNS rebinding cannot bypass validation.
func NewSafeHTTPClient(allowPrivateIP bool) *http.Client {
	return newSafeHTTPClientWithResolver(allowPrivateIP, net.DefaultResolver)
}

func newSafeHTTPClientWithResolver(allowPrivateIP bool, resolver ipLookupResolver) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy:                 nil,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("无效的连接地址: %w", err)
			}
			host = strings.TrimSpace(host)
			if host == "" || port == "" {
				return nil, errors.New("无效的连接主机或端口")
			}

			var ips []netip.Addr
			if literal, parseErr := netip.ParseAddr(host); parseErr == nil {
				ips = []netip.Addr{literal}
			} else {
				resolved, lookupErr := resolver.LookupNetIP(ctx, ipLookupNetwork(network), host)
				if lookupErr != nil {
					return nil, lookupErr
				}
				if len(resolved) == 0 {
					return nil, errors.New("无法解析目标主机")
				}
				ips = resolved
			}

			// Validate EVERY resolved IP (including rejecting any zone-scoped IPv6 when !allowPrivateIP)
			// BEFORE dialing ANY of them, then dial the zone-stripped normalized IP literal.
			validated := make([]netip.Addr, 0, len(ips))
			for _, ip := range ips {
				if err := ValidateIPAddr(ip, allowPrivateIP); err != nil {
					return nil, err
				}
				validated = append(validated, ip.Unmap().WithZone(""))
			}

			var lastErr error
			for _, ip := range validated {
				target := net.JoinHostPort(ip.String(), port)
				conn, dialErr := dialer.DialContext(ctx, network, target)
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
			}
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errors.New("无法建立网络连接")
		},
	}
	return &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// SafeTransportError maps raw HTTP transport errors into fixed safe categories while
// preserving sentinel errors (context.Canceled, context.DeadlineExceeded, ErrBlockedPrivateIP).
// Raw URLs, Location headers, and malformed HTTP response bytes are never echoed.
func SafeTransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, ErrBlockedPrivateIP) {
		return ErrBlockedPrivateIP
	}
	if errors.Is(err, http.ErrUseLastResponse) {
		return errors.New("上游网关返回重定向（已禁止跳转）")
	}

	inner := err
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		inner = urlErr.Err
	}

	var (
		unknownAuth  x509.UnknownAuthorityError
		hostErr      x509.HostnameError
		certInvalid  x509.CertificateInvalidError
		recordHeader tls.RecordHeaderError
		alertErr     tls.AlertError
	)
	if errors.As(inner, &unknownAuth) || errors.As(inner, &hostErr) || errors.As(inner, &certInvalid) ||
		errors.As(inner, &recordHeader) || errors.As(inner, &alertErr) {
		return errors.New("上游网关 TLS 证书或握手校验失败")
	}

	var dnsErr *net.DNSError
	if errors.As(inner, &dnsErr) {
		if dnsErr.Timeout() {
			return errors.New("上游网关域名解析超时")
		}
		return errors.New("上游网关域名解析失败")
	}

	var netErr net.Error
	if errors.As(inner, &netErr) && netErr.Timeout() {
		return errors.New("连接上游网关超时")
	}

	if errors.Is(inner, syscall.ECONNREFUSED) {
		return errors.New("无法连接上游网关（连接被拒绝）")
	}
	if errors.Is(inner, syscall.ECONNRESET) || errors.Is(inner, syscall.EPIPE) {
		return errors.New("与上游网关的连接被中断")
	}
	if errors.Is(inner, io.EOF) || errors.Is(inner, io.ErrUnexpectedEOF) {
		return errors.New("上游网关提前关闭了连接")
	}

	var opErr *net.OpError
	if errors.As(inner, &opErr) {
		return errors.New("连接上游网关失败")
	}

	msg := strings.ToLower(inner.Error())
	switch {
	case strings.Contains(msg, "location header") || strings.Contains(msg, "redirect"):
		return errors.New("上游网关返回重定向（已禁止跳转）")
	case strings.Contains(msg, "tls:") || strings.Contains(msg, "x509:"):
		return errors.New("上游网关 TLS 证书或握手校验失败")
	case strings.Contains(msg, "malformed http") || strings.Contains(msg, "http:"):
		return errors.New("上游网关返回了无效的 HTTP 响应")
	default:
		return errors.New("上游网关网络请求失败")
	}
}

// RedactSecret scrubs exact secret values (len >= 6), Bearer tokens, and sk-* API keys
// from text before logging or returning error strings.
func RedactSecret(text, secret string) string {
	if text == "" {
		return ""
	}
	out := text
	if len(secret) >= 6 {
		out = strings.ReplaceAll(out, secret, "[REDACTED]")
	}
	if trimmed := strings.TrimSpace(secret); len(trimmed) >= 6 && trimmed != secret {
		out = strings.ReplaceAll(out, trimmed, "[REDACTED]")
	}
	out = bearerSecretRE.ReplaceAllString(out, "Bearer [REDACTED]")
	out = skSecretRE.ReplaceAllString(out, "[REDACTED]")
	return out
}
