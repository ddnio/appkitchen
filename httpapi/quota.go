package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"appkitchen/store/sqlitestore"
)

// ParseTrustedProxies parses a comma-separated list of IP addresses and CIDR prefixes.
func ParseTrustedProxies(raw string) ([]netip.Prefix, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]netip.Prefix, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			prefix, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("无效的 TRUSTED_PROXIES CIDR %q: %w", item, err)
			}
			if prefix.Addr().Is4In6() {
				bits := prefix.Bits() - 96
				if bits < 0 {
					bits = 0
				}
				prefix = netip.PrefixFrom(prefix.Addr().Unmap(), bits)
			}
			out = append(out, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("无效的 TRUSTED_PROXIES IP %q: %w", item, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return out, nil
}

func (p *platform) isTrustedProxy(addr netip.Addr) bool {
	if !addr.IsValid() || len(p.TrustedProxies) == 0 {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range p.TrustedProxies {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

func extractRemoteHost(remoteAddr string) string {
	raw := strings.TrimSpace(remoteAddr)
	if raw == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(raw); err == nil && host != "" {
		return host
	}
	return strings.Trim(raw, "[]")
}

// clientIP extracts the client IP, honoring X-Forwarded-For / X-Real-IP ONLY when
// r.RemoteAddr belongs to TrustedProxies.
// When any X-Forwarded-For header is present from a trusted peer, all header lines are joined
// and scanned right-to-left skipping trusted proxies; malformed or all-trusted XFF falls back
// directly to the peer IP (never to X-Real-IP). X-Real-IP is only consulted when no
// X-Forwarded-For header is present at all.
func (p *platform) clientIP(r *http.Request) string {
	host := extractRemoteHost(r.RemoteAddr)
	if host == "" {
		return "unknown"
	}
	remoteAddr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	remoteAddr = remoteAddr.Unmap()
	if p.isTrustedProxy(remoteAddr) {
		if xffHeaders := r.Header.Values("X-Forwarded-For"); len(xffHeaders) > 0 {
			parts := strings.Split(strings.Join(xffHeaders, ","), ",")
			for i := len(parts) - 1; i >= 0; i-- {
				cand := strings.TrimSpace(parts[i])
				addr, err := netip.ParseAddr(cand)
				if err != nil {
					return remoteAddr.String()
				}
				addr = addr.Unmap()
				if !p.isTrustedProxy(addr) {
					return addr.String()
				}
			}
			return remoteAddr.String()
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if addr, err := netip.ParseAddr(xri); err == nil {
				return addr.Unmap().String()
			}
		}
	}
	return remoteAddr.String()
}

// guestSubject hashes clientIP with HMAC-SHA256 using the persistent guestSecret so raw IPs
// are never stored and guest daily quotas remain stable across server restarts.
func (p *platform) guestSubject(r *http.Request) string {
	mac := hmac.New(sha256.New, p.guestSecret[:])
	mac.Write([]byte(p.clientIP(r)))
	return "ip:" + hex.EncodeToString(mac.Sum(nil))[:16]
}

func decodeNonNegIntSetting(raw json.RawMessage) (int, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) == 0 || trimmed[0] < '0' || trimmed[0] > '9' {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// effectiveQuotaConfig resolves runtime quota precedence: env-locked > site_settings DB > Deps default.
func (p *platform) effectiveQuotaConfig() sqlitestore.QuotaConfig {
	cfg := p.Quota
	if cfg.Timezone == nil {
		cfg.Timezone = time.UTC
	}
	if p.Store == nil {
		return cfg
	}
	settings, err := p.Store.GetSiteSettings(
		"daily_credit_quota",
		"guest_daily_credit_quota",
		"global_daily_credit_cap",
		"guest_global_daily_credit_cap",
	)
	if err != nil || len(settings) == 0 {
		return cfg
	}
	if !p.EnvLocked["daily_credit_quota"] {
		if raw, ok := settings["daily_credit_quota"]; ok {
			if v, valid := decodeNonNegIntSetting(raw); valid {
				cfg.DefaultDailyCredits = v
			}
		}
	}
	if !p.EnvLocked["guest_daily_credit_quota"] {
		if raw, ok := settings["guest_daily_credit_quota"]; ok {
			if v, valid := decodeNonNegIntSetting(raw); valid {
				cfg.GuestDailyCredits = v
			}
		}
	}
	if !p.EnvLocked["global_daily_credit_cap"] {
		if raw, ok := settings["global_daily_credit_cap"]; ok {
			if v, valid := decodeNonNegIntSetting(raw); valid {
				cfg.GlobalDailyCap = v
			}
		}
	}
	if !p.EnvLocked["guest_global_daily_credit_cap"] {
		if raw, ok := settings["guest_global_daily_credit_cap"]; ok {
			if v, valid := decodeNonNegIntSetting(raw); valid {
				cfg.GuestGlobalDailyCap = v
			}
		}
	}
	return cfg
}

// effectiveRegistrationMode resolves runtime registration mode precedence: env-locked > site_settings DB > Deps default.
func (p *platform) effectiveRegistrationMode() string {
	mode := p.RegistrationMode
	if mode != "closed" {
		mode = "open"
	}
	if p.EnvLocked["registration_mode"] || p.Store == nil {
		return mode
	}
	raw, ok, err := p.Store.GetSiteSetting("registration_mode")
	if err != nil || !ok {
		return mode
	}
	var dbMode string
	if err := json.Unmarshal(raw, &dbMode); err == nil {
		switch strings.ToLower(strings.TrimSpace(dbMode)) {
		case "open":
			return "open"
		case "closed":
			return "closed"
		}
	}
	return mode
}

func (p *platform) quotaStatusForRequest(r *http.Request, user *sqlitestore.User) (sqlitestore.QuotaStatus, error) {
	cfg := p.effectiveQuotaConfig()
	if !p.QuotaEnabled {
		_, resetsAt := sqlitestore.QuotaDay(time.Now(), cfg.Timezone)
		return sqlitestore.QuotaStatus{
			Unlimited: true,
			Unit:      "credits",
			ResetsAt:  resetsAt.UTC().Format(time.RFC3339),
		}, nil
	}
	if user != nil {
		return p.Store.GetQuotaStatus(user.ID, false, user.Role == "admin", user.DailyQuota, cfg)
	}
	return p.Store.GetQuotaStatus(p.guestSubject(r), true, false, nil, cfg)
}

func (p *platform) siteInfo(w http.ResponseWriter, r *http.Request) {
	var homeExamples any
	if raw, ok, err := p.Store.GetSiteSetting("home_examples"); err == nil && ok && json.Valid(raw) {
		homeExamples = raw
	}
	cfg := p.effectiveQuotaConfig()
	regMode := p.effectiveRegistrationMode()
	guestGeneration := !p.QuotaEnabled || cfg.GuestDailyCredits != 0
	send(w, http.StatusOK, map[string]any{
		"registration_mode":        regMode,
		"guest_generation":         guestGeneration,
		"daily_credit_quota":       cfg.DefaultDailyCredits,
		"guest_daily_credit_quota": cfg.GuestDailyCredits,
		"home_examples":            homeExamples,
	})
}
