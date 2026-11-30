package httpapi

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"appkitchen/engine"
	"appkitchen/store/sqlitestore"
)

const (
	sessionCookieName    = "appkitchen_session"
	sessionTTL           = 30 * 24 * time.Hour
	minPasswordRunes     = 8
	maxPasswordBytes     = 128
	maxNameRunes         = 40
	authHashConcurrency  = 4
	defaultAuthRateLimit = 30
	maxTrackedAuthIPs    = 4096
	// Valid 210k-iteration PBKDF2-SHA256 hash used to equalize timing when login email does not exist.
	dummyPasswordHash = "pbkdf2_sha256$210000$000102030405060708090a0b0c0d0e0f$000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
)

type sseAuth struct {
	ownerID   string
	viaCookie bool
	rawToken  string
}

type ipRateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

func newIPRateLimiter(limit int, window time.Duration) *ipRateLimiter {
	if limit <= 0 {
		limit = defaultAuthRateLimit
	}
	if window <= 0 {
		window = time.Minute
	}
	return &ipRateLimiter{
		limit:  limit,
		window: window,
		hits:   make(map[string][]time.Time),
	}
}

func (l *ipRateLimiter) allow(ip string, now time.Time) bool {
	if l == nil {
		return true
	}
	cutoff := now.Add(-l.window)
	l.mu.Lock()
	defer l.mu.Unlock()

	recent := l.hits[ip][:0]
	for _, ts := range l.hits[ip] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= l.limit {
		l.hits[ip] = recent
		return false
	}
	if len(l.hits) >= maxTrackedAuthIPs {
		for k, times := range l.hits {
			kept := times[:0]
			for _, ts := range times {
				if ts.After(cutoff) {
					kept = append(kept, ts)
				}
			}
			if len(kept) == 0 {
				delete(l.hits, k)
			} else {
				l.hits[k] = kept
			}
		}
	}
	l.hits[ip] = append(recent, now)
	return true
}

func (p *platform) allowAuthRate(w http.ResponseWriter, r *http.Request) bool {
	if p.authLimiter != nil && !p.authLimiter.allow(p.clientIP(r), time.Now()) {
		w.Header().Set("Retry-After", "60")
		send(w, http.StatusTooManyRequests, map[string]string{
			"error": "尝试次数过多，请稍后再试",
			"code":  "rate_limited",
		})
		return false
	}
	return true
}

func (p *platform) hashPasswordBounded(ctx context.Context, password string) (string, error) {
	if p.authHashSem != nil {
		select {
		case p.authHashSem <- struct{}{}:
			defer func() { <-p.authHashSem }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return sqlitestore.HashPassword(password)
}

func (p *platform) verifyPasswordBounded(ctx context.Context, password, encoded string) (bool, error) {
	if p.authHashSem != nil {
		select {
		case p.authHashSem <- struct{}{}:
			defer func() { <-p.authHashSem }()
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return sqlitestore.VerifyPassword(password, encoded), nil
}

func (p *platform) isSecureRequest(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(p.CookieSecure)) {
	case "true":
		return true
	case "false":
		return false
	}
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(p.PublicBaseURL), "https://")
}

func (p *platform) requestScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if proto := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
		return proto
	}
	if p.PublicBaseURL != "" {
		if pub, err := url.Parse(p.PublicBaseURL); err == nil && strings.EqualFold(pub.Scheme, "https") &&
			normalizeOriginHost("https", pub.Host) == normalizeOriginHost("http", r.Host) {
			return "https"
		}
	}
	return "http"
}

func (p *platform) setSessionCookie(w http.ResponseWriter, r *http.Request, rawToken string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    rawToken,
		Path:     "/",
		MaxAge:   int(sessionTTL / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   p.isSecureRequest(r),
	})
}

func (p *platform) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   p.isSecureRequest(r),
	})
}

func (p *platform) hasSessionCookie(r *http.Request) bool {
	c, err := r.Cookie(sessionCookieName)
	return err == nil && strings.TrimSpace(c.Value) != ""
}

func (p *platform) sessionUserWithToken(r *http.Request) (sqlitestore.User, string, bool) {
	c, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(c.Value) == "" {
		return sqlitestore.User{}, "", false
	}
	u, err := p.Store.SessionUser(c.Value)
	if err != nil {
		return sqlitestore.User{}, "", false
	}
	return u, c.Value, true
}

func (p *platform) sessionUser(r *http.Request) (sqlitestore.User, bool) {
	u, _, ok := p.sessionUserWithToken(r)
	return u, ok
}

// isReservedAccountID returns true for any identity in the usr_* account namespace.
// Account IDs may only originate from a verified appkitchen_session cookie.
func isReservedAccountID(id string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(id)), "usr_")
}

type requestActor struct {
	ownerID   string
	viaCookie bool
	user      *sqlitestore.User
}

type actorContextKey struct{}

func withRequestActor(ctx context.Context, act requestActor) context.Context {
	return context.WithValue(ctx, actorContextKey{}, act)
}

func actorFromContext(ctx context.Context) (requestActor, bool) {
	act, ok := ctx.Value(actorContextKey{}).(requestActor)
	return act, ok
}

// resolveActor resolves the authenticated user (and full User record) once from the session
// cookie first, falling back to X-Owner for guest mode, eval, and tests.
// Any X-Owner value in the reserved usr_* namespace is rejected.
func (p *platform) resolveActor(r *http.Request) requestActor {
	if u, ok := p.sessionUser(r); ok {
		return requestActor{ownerID: u.ID, viaCookie: true, user: &u}
	}
	owner := strings.TrimSpace(r.Header.Get("X-Owner"))
	if isReservedAccountID(owner) {
		return requestActor{}
	}
	return requestActor{ownerID: owner}
}

// actor resolves the authenticated user ID from the session cookie first,
// falling back to the X-Owner header for guest mode, eval, and tests.
// Any X-Owner value in the reserved usr_* namespace is rejected.
func (p *platform) actor(r *http.Request) (id string, viaCookie bool) {
	act := p.resolveActor(r)
	return act.ownerID, act.viaCookie
}

// sseActorAuth resolves SSE stream identity and keeps the verified cookie token
// so long-lived streams can re-check session validity and ownership.
func (p *platform) sseActorAuth(r *http.Request) sseAuth {
	if u, rawToken, ok := p.sessionUserWithToken(r); ok {
		return sseAuth{ownerID: u.ID, viaCookie: true, rawToken: rawToken}
	}
	if owner := strings.TrimSpace(r.Header.Get("X-Owner")); owner != "" {
		if isReservedAccountID(owner) {
			return sseAuth{}
		}
		return sseAuth{ownerID: owner}
	}
	owner := strings.TrimSpace(r.URL.Query().Get("owner"))
	if isReservedAccountID(owner) {
		return sseAuth{}
	}
	return sseAuth{ownerID: owner}
}

// sseActor adds ?owner= fallback ONLY for EventSource SSE streams where custom headers are unavailable.
func (p *platform) sseActor(r *http.Request) (id string, viaCookie bool) {
	auth := p.sseActorAuth(r)
	return auth.ownerID, auth.viaCookie
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete:
		return true
	default:
		return false
	}
}

func normalizeOriginHost(scheme, host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if strings.EqualFold(scheme, "https") {
		host = strings.TrimSuffix(host, ":443")
	} else if strings.EqualFold(scheme, "http") {
		host = strings.TrimSuffix(host, ":80")
	}
	return host
}

func originMatches(u *url.URL, wantScheme, wantHost string) bool {
	if u == nil || strings.TrimSpace(wantHost) == "" {
		return false
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	wantScheme = strings.ToLower(strings.TrimSpace(wantScheme))
	if (scheme != "http" && scheme != "https") || scheme != wantScheme {
		return false
	}
	return normalizeOriginHost(scheme, u.Host) == normalizeOriginHost(wantScheme, wantHost)
}

func (p *platform) originAllowed(r *http.Request, raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	if reqHost := strings.TrimSpace(r.Host); reqHost != "" {
		if originMatches(u, p.requestScheme(r), reqHost) {
			return true
		}
	}
	if p.PublicBaseURL != "" {
		if pub, err := url.Parse(p.PublicBaseURL); err == nil && pub.Host != "" {
			if originMatches(u, pub.Scheme, pub.Host) {
				return true
			}
		}
	}
	return false
}

func isJSONContentType(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	return err == nil && strings.EqualFold(mediaType, "application/json")
}

func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	if !isJSONContentType(r.Header.Get("Content-Type")) {
		send(w, http.StatusUnsupportedMediaType, map[string]string{
			"error": "请求头 Content-Type 必须为 application/json",
			"code":  "unsupported_media_type",
		})
		return false
	}
	return true
}

func (p *platform) checkCSRF(w http.ResponseWriter, r *http.Request, viaCookie bool) bool {
	if !viaCookie || !isMutatingMethod(r.Method) {
		return true
	}
	if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" && sfs != "same-origin" && sfs != "same-site" {
		send(w, http.StatusForbidden, map[string]string{"error": "跨站请求被拒绝", "code": "csrf_rejected"})
		return false
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if !p.originAllowed(r, origin) {
			send(w, http.StatusForbidden, map[string]string{"error": "跨站请求被拒绝", "code": "csrf_rejected"})
			return false
		}
	} else if referer := strings.TrimSpace(r.Header.Get("Referer")); referer != "" {
		if !p.originAllowed(r, referer) {
			send(w, http.StatusForbidden, map[string]string{"error": "跨站请求被拒绝", "code": "csrf_rejected"})
			return false
		}
	}
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" && !isJSONContentType(ct) {
		send(w, http.StatusUnsupportedMediaType, map[string]string{
			"error": "请求头 Content-Type 必须为 application/json",
			"code":  "unsupported_media_type",
		})
		return false
	}
	return true
}

func validGuestOwner(owner string) bool {
	return strings.HasPrefix(owner, "own_") && len(owner) > len("own_")
}

func validEmail(email string) bool {
	if len(email) < 3 || len(email) > 254 {
		return false
	}
	if strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" || len(local) > 64 || domain == "" || strings.Contains(domain, "@") {
		return false
	}
	dot := strings.IndexByte(domain, '.')
	if dot <= 0 || dot >= len(domain)-1 || strings.Contains(domain, "..") {
		return false
	}
	addr, err := mail.ParseAddress(email)
	return err == nil && strings.EqualFold(addr.Address, email)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func (p *platform) authMe(w http.ResponseWriter, r *http.Request) {
	var user *sqlitestore.User
	if u, ok := p.sessionUser(r); ok {
		user = &u
	}
	guestCount := 0
	if guestOwner := strings.TrimSpace(r.Header.Get("X-Owner")); validGuestOwner(guestOwner) {
		n, err := p.Store.CountOwnerProjects(guestOwner)
		if err != nil {
			platformResponse(w, 200, nil, err)
			return
		}
		guestCount = n
	}
	quota, err := p.quotaStatusForRequest(r, user)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{
		"user":                user,
		"guest_project_count": guestCount,
		"quota":               quota,
	})
}

func (p *platform) authRegister(w http.ResponseWriter, r *http.Request) {
	if !p.checkCSRF(w, r, true) {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	if !p.allowAuthRate(w, r) {
		return
	}
	if p.effectiveRegistrationMode() == "closed" {
		send(w, http.StatusForbidden, map[string]string{
			"code":  "registration_closed",
			"error": "当前站点已关闭自助注册，请联系管理员开通账号",
		})
		return
	}
	var in struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		Name       string `json:"name"`
		ClaimGuest bool   `json:"claim_guest"`
	}
	if !object(w, r, &in, false) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if !validEmail(email) {
		send(w, http.StatusBadRequest, map[string]string{"error": "请输入有效的邮箱地址", "code": "invalid_email"})
		return
	}
	if utf8.RuneCountInString(in.Password) < minPasswordRunes {
		send(w, http.StatusBadRequest, map[string]string{"error": "密码至少需要 8 位字符", "code": "weak_password"})
		return
	}
	if len(in.Password) > maxPasswordBytes {
		send(w, http.StatusBadRequest, map[string]string{"error": "密码长度不能超过 128 字节", "code": "weak_password"})
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		local, _, _ := strings.Cut(email, "@")
		name = truncateRunes(local, maxNameRunes)
	} else if utf8.RuneCountInString(name) > maxNameRunes {
		send(w, http.StatusBadRequest, map[string]string{"error": "昵称不能超过 40 个字符", "code": "invalid_name"})
		return
	}

	// Check for duplicate email BEFORE incurring PBKDF2 hashing work.
	if _, err := p.Store.UserByEmail(email); err == nil {
		send(w, http.StatusConflict, map[string]string{"error": sqlitestore.ErrEmailTaken.Error(), "code": "email_taken"})
		return
	} else if !errors.Is(err, engine.ErrNotFound) {
		platformResponse(w, 500, nil, err)
		return
	}

	hash, err := p.hashPasswordBounded(r.Context(), in.Password)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			failure(w, http.StatusServiceUnavailable, "请求已取消")
			return
		}
		platformResponse(w, 500, nil, err)
		return
	}

	guestOwner := strings.TrimSpace(r.Header.Get("X-Owner"))
	user, rawToken, claimed, err := p.Store.RegisterWithSession(email, name, hash, guestOwner, in.ClaimGuest, sessionTTL)
	if errors.Is(err, sqlitestore.ErrEmailTaken) {
		send(w, http.StatusConflict, map[string]string{"error": err.Error(), "code": "email_taken"})
		return
	}
	if err != nil {
		platformResponse(w, 500, nil, err)
		return
	}
	p.setSessionCookie(w, r, rawToken)
	send(w, http.StatusCreated, map[string]any{
		"user":             user,
		"claimed_projects": claimed,
	})
}

func (p *platform) authLogin(w http.ResponseWriter, r *http.Request) {
	if !p.checkCSRF(w, r, true) {
		return
	}
	if !requireJSONContentType(w, r) {
		return
	}
	if !p.allowAuthRate(w, r) {
		return
	}
	var in struct {
		Email      string `json:"email"`
		Password   string `json:"password"`
		ClaimGuest bool   `json:"claim_guest"`
	}
	if !object(w, r, &in, false) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" || in.Password == "" || len(in.Password) > maxPasswordBytes {
		send(w, http.StatusUnauthorized, map[string]string{"error": "邮箱或密码不正确", "code": "invalid_credentials"})
		return
	}
	u, err := p.Store.UserByEmail(email)
	if errors.Is(err, engine.ErrNotFound) {
		_, verifyErr := p.verifyPasswordBounded(r.Context(), in.Password, dummyPasswordHash)
		if verifyErr != nil {
			failure(w, http.StatusServiceUnavailable, "请求已取消")
			return
		}
		send(w, http.StatusUnauthorized, map[string]string{"error": "邮箱或密码不正确", "code": "invalid_credentials"})
		return
	}
	if err != nil {
		platformResponse(w, 500, nil, err)
		return
	}
	valid, verifyErr := p.verifyPasswordBounded(r.Context(), in.Password, u.PasswordHash)
	if verifyErr != nil {
		failure(w, http.StatusServiceUnavailable, "请求已取消")
		return
	}
	if !valid {
		send(w, http.StatusUnauthorized, map[string]string{"error": "邮箱或密码不正确", "code": "invalid_credentials"})
		return
	}
	if u.Status != "" && u.Status != "active" {
		send(w, http.StatusForbidden, map[string]string{"error": "该账号已被禁用", "code": "account_disabled"})
		return
	}
	rawToken, err := p.Store.CreateSessionForVerifiedLogin(u.ID, u.PasswordHash, sessionTTL)
	if errors.Is(err, sqlitestore.ErrAccountDisabled) {
		send(w, http.StatusForbidden, map[string]string{"error": "该账号已被禁用", "code": "account_disabled"})
		return
	}
	if errors.Is(err, sqlitestore.ErrCredentialsStale) {
		send(w, http.StatusUnauthorized, map[string]string{"error": "邮箱或密码不正确", "code": "invalid_credentials"})
		return
	}
	if err != nil {
		platformResponse(w, 500, nil, err)
		return
	}
	claimed := 0
	guestOwner := strings.TrimSpace(r.Header.Get("X-Owner"))
	if in.ClaimGuest && validGuestOwner(guestOwner) {
		n, claimErr := p.Store.ClaimGuestProjects(guestOwner, u.ID)
		if claimErr != nil {
			_ = p.Store.DeleteSession(rawToken)
			platformResponse(w, 500, nil, claimErr)
			return
		}
		claimed = n
	}
	p.setSessionCookie(w, r, rawToken)
	send(w, http.StatusOK, map[string]any{
		"user":             u.User,
		"claimed_projects": claimed,
	})
}

func (p *platform) authLogout(w http.ResponseWriter, r *http.Request) {
	if !p.checkCSRF(w, r, true) {
		return
	}
	c, err := r.Cookie(sessionCookieName)
	hasCookie := err == nil && strings.TrimSpace(c.Value) != ""
	if hasCookie {
		if err := p.Store.DeleteSession(c.Value); err != nil {
			platformResponse(w, 500, nil, err)
			return
		}
	}
	p.clearSessionCookie(w, r)
	send(w, http.StatusOK, okResponse)
}

func (p *platform) authClaim(w http.ResponseWriter, r *http.Request) {
	if !p.checkCSRF(w, r, true) {
		return
	}
	user, ok := p.sessionUser(r)
	if !ok {
		send(w, http.StatusUnauthorized, map[string]string{"error": "请先登录", "code": "unauthorized"})
		return
	}
	var in struct{}
	if !object(w, r, &in, true) {
		return
	}
	guestOwner := strings.TrimSpace(r.Header.Get("X-Owner"))
	if !validGuestOwner(guestOwner) {
		send(w, http.StatusBadRequest, map[string]string{"error": "缺少有效的游客标识", "code": "invalid_guest_owner"})
		return
	}
	claimed, err := p.Store.ClaimGuestProjects(guestOwner, user.ID)
	if errors.Is(err, sqlitestore.ErrInvalidGuestID) {
		send(w, http.StatusBadRequest, map[string]string{"error": "缺少有效的游客标识", "code": "invalid_guest_owner"})
		return
	}
	if err != nil {
		platformResponse(w, 500, nil, err)
		return
	}
	send(w, http.StatusOK, map[string]any{"claimed_projects": claimed})
}
