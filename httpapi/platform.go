package httpapi

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/llm"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

// ValidatePublicBaseURL normalizes and validates an absolute http/https public base URL.
// Empty input returns ("", nil). Credentials, query strings, and fragments are rejected.
func ValidatePublicBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.Contains(trimmed, "#") {
		return "", errors.New("不能包含 fragment (#)")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("URL 解析失败: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("协议必须为 http 或 https")
	}
	if u.Host == "" || u.Hostname() == "" || u.Opaque != "" {
		return "", errors.New("必须包含有效的主机名")
	}
	if u.User != nil {
		return "", errors.New("不能包含用户名或密码")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("不能包含查询参数 (?)")
	}
	if u.Fragment != "" {
		return "", errors.New("不能包含 fragment (#)")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/"), nil
}

type platform struct {
	Deps
	web fs.FS
	// Hold the namespace stable from authorization through a DB request.
	namespaces       sync.RWMutex
	cache            *BuildCache
	docSecret        [32]byte
	guestSecret      [32]byte
	authHashSem      chan struct{}
	authLimiter      *ipRateLimiter
	modelMu          sync.Mutex
	modelTestLimiter *ipRateLimiter
	liveWriteLimiter *ipRateLimiter
}

func newPlatform(deps Deps) http.Handler {
	if deps.WebDir == "" {
		deps.WebDir = "./web/dist"
	}
	if clean, err := ValidatePublicBaseURL(deps.PublicBaseURL); err == nil {
		deps.PublicBaseURL = clean
	} else {
		deps.PublicBaseURL = ""
	}
	cache := deps.Cache
	if cache == nil {
		cache = NewBuildCache(deps.Store, deps.ToolchainID, DefaultCacheBytes)
	}
	rateLimit := deps.AuthRateLimit
	if rateLimit <= 0 {
		rateLimit = defaultAuthRateLimit
	}
	if strings.EqualFold(strings.TrimSpace(deps.RegistrationMode), "closed") {
		deps.RegistrationMode = "closed"
	} else {
		deps.RegistrationMode = "open"
	}
	if deps.Quota.Timezone == nil {
		deps.Quota.Timezone = time.UTC
	}
	if deps.Pricing == nil {
		deps.Pricing = llm.DefaultPricingTable()
	}
	locked := make(map[string]bool, len(deps.EnvLocked))
	for k, v := range deps.EnvLocked {
		if v {
			locked[k] = true
		}
	}
	deps.EnvLocked = locked
	if deps.ModelsReadonly.ModelFast == "" && deps.Models.Fast != "" {
		deps.ModelsReadonly.ModelFast = deps.Models.Fast
	}
	if deps.ModelsReadonly.ModelStrong == "" && deps.Models.Strong != "" {
		deps.ModelsReadonly.ModelStrong = deps.Models.Strong
	}
	if deps.ModelsReadonly.BaseURL != "" {
		deps.ModelsReadonly.BaseURL = sanitizeReadonlyBaseURL(deps.ModelsReadonly.BaseURL)
	}
	if len(deps.ModelsReadonly.KeyLast4) > 4 {
		deps.ModelsReadonly.KeyLast4 = deps.ModelsReadonly.KeyLast4[len(deps.ModelsReadonly.KeyLast4)-4:]
	}
	if len(deps.MasterKey) == 0 {
		mk := make([]byte, 32)
		if _, err := rand.Read(mk); err != nil {
			panic("httpapi: generate ephemeral master key: " + err.Error())
		}
		deps.MasterKey = mk
	}
	modelTestLimit := deps.ModelTestRateLimit
	if modelTestLimit <= 0 {
		modelTestLimit = defaultModelTestRateLimit
	}
	liveWriteLimit := deps.LiveWriteRateLimit
	if liveWriteLimit <= 0 {
		liveWriteLimit = defaultLiveWriteRateLimit
	}
	p := &platform{
		Deps:             deps,
		web:              os.DirFS(deps.WebDir),
		cache:            cache,
		authHashSem:      make(chan struct{}, authHashConcurrency),
		authLimiter:      newIPRateLimiter(rateLimit, time.Minute),
		modelTestLimiter: newIPRateLimiter(modelTestLimit, time.Minute),
		liveWriteLimiter: newIPRateLimiter(liveWriteLimit, time.Minute),
	}
	if _, err := rand.Read(p.docSecret[:]); err != nil {
		panic("httpapi: generate preview ticket secret: " + err.Error())
	}
	if secret, err := deps.Store.EnsureGuestHMACSecret(); err == nil && len(secret) == len(p.guestSecret) {
		copy(p.guestSecret[:], secret)
	} else {
		p.guestSecret = p.docSecret
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", p.health)
	mux.HandleFunc("GET /api/site", p.siteInfo)
	mux.HandleFunc("GET /api/auth/me", p.authMe)
	mux.HandleFunc("POST /api/auth/register", p.authRegister)
	mux.HandleFunc("POST /api/auth/login", p.authLogin)
	mux.HandleFunc("POST /api/auth/logout", p.authLogout)
	mux.HandleFunc("POST /api/auth/claim", p.authClaim)
	mux.HandleFunc("GET /api/admin/overview", p.requireAdmin(p.adminOverview))
	mux.HandleFunc("GET /api/admin/users", p.requireAdmin(p.adminListUsers))
	mux.HandleFunc("PATCH /api/admin/users/{id}", p.requireAdmin(p.adminUpdateUser))
	mux.HandleFunc("POST /api/admin/users/{id}/grant", p.requireAdmin(p.adminGrantCredits))
	mux.HandleFunc("POST /api/admin/users/{id}/reset-password", p.requireAdmin(p.adminResetPassword))
	mux.HandleFunc("GET /api/admin/runs", p.requireAdmin(p.adminListRuns))
	mux.HandleFunc("GET /api/admin/settings", p.requireAdmin(p.adminGetSettings))
	mux.HandleFunc("PATCH /api/admin/settings", p.requireAdmin(p.adminPatchSettings))
	mux.HandleFunc("GET /api/admin/models", p.requireAdmin(p.adminGetModels))
	mux.HandleFunc("PATCH /api/admin/models", p.requireAdmin(p.adminPatchModels))
	mux.HandleFunc("POST /api/admin/models/test", p.requireAdmin(p.adminTestModels))
	mux.HandleFunc("GET /api/admin/showcase", p.requireAdmin(p.adminGetShowcase))
	mux.HandleFunc("PUT /api/admin/showcase/mode", p.requireAdmin(p.adminSetShowcaseMode))
	mux.HandleFunc("PUT /api/admin/showcase/reorder", p.requireAdmin(p.adminReorderShowcase))
	mux.HandleFunc("PUT /api/admin/showcase/examples", p.requireAdmin(p.adminSetHomeExamples))
	mux.HandleFunc("PUT /api/admin/showcase/{projectId}", p.requireAdmin(p.adminUpsertShowcaseEntry))
	mux.HandleFunc("DELETE /api/admin/showcase/{projectId}", p.requireAdmin(p.adminDeleteShowcaseEntry))
	mux.HandleFunc("POST /api/admin/showcase/{projectId}/takedown", p.requireAdmin(p.adminTakedownProject))
	mux.HandleFunc("POST /api/admin/showcase/{projectId}/reset-data", p.requireAdmin(p.adminResetShowcaseData))
	mux.HandleFunc("GET /api/admin/audit", p.requireAdmin(p.adminListAudit))
	mux.HandleFunc("GET /api/published/{slug}", p.publishedDetail)
	mux.HandleFunc("GET /api/projects", p.listProjects)
	mux.HandleFunc("POST /api/projects", p.createProject)
	mux.HandleFunc("GET /api/projects/{id}", p.withProject(p.detail))
	mux.HandleFunc("PATCH /api/projects/{id}", p.withProject(p.rename))
	mux.HandleFunc("DELETE /api/projects/{id}", p.deleteProject)
	mux.HandleFunc("POST /api/projects/{id}/clone", p.clone)
	mux.HandleFunc("POST /api/projects/{id}/runs", p.withProject(p.startRun))
	mux.HandleFunc("POST /api/projects/{id}/stop", p.withProject(p.stopRun))
	mux.HandleFunc("GET /api/projects/{id}/events", p.withSSEProject(p.streamEvents))
	mux.HandleFunc("GET /api/projects/{id}/events/list", p.withProject(p.listEvents))
	mux.HandleFunc("GET /api/projects/{id}/plans/{runId}/concepts/{conceptId}/image", p.withProject(p.conceptImage))
	mux.HandleFunc("GET /api/projects/{id}/versions/{n}", p.withProject(p.version))
	mux.HandleFunc("GET /api/projects/{id}/versions/{n}/code", p.withProject(p.versionCode))
	mux.HandleFunc("GET /api/projects/{id}/versions/{n}/files", p.withProject(p.versionFiles))
	mux.HandleFunc("GET /api/projects/{id}/versions/{n}/render", p.withProject(p.render))
	mux.HandleFunc("POST /api/projects/{id}/versions/{n}/doc-ticket", p.docTicket)
	mux.HandleFunc("GET /api/projects/{id}/versions/{n}/doc", p.doc)
	mux.HandleFunc("GET /api/projects/{id}/versions/{n}/screenshot", p.screenshot)
	mux.HandleFunc("POST /api/projects/{id}/versions/{n}/restore", p.withProject(p.restore))
	mux.HandleFunc("GET /api/projects/{id}/data", p.data)
	mux.HandleFunc("DELETE /api/projects/{id}/data/seed", p.data)
	mux.HandleFunc("DELETE /api/projects/{id}/data/{coll}/{rid}", p.data)
	mux.HandleFunc("POST /api/projects/{id}/publish", p.publication)
	mux.HandleFunc("DELETE /api/projects/{id}/publish", p.publication)
	mux.HandleFunc("GET /app/{slug}", p.publishedApp)
	mux.HandleFunc("GET /app/{slug}/doc", p.publishedDoc)
	mux.HandleFunc("GET /app/{slug}/screenshot", p.publishedScreenshot)
	mux.HandleFunc("GET /atoms-host.js", serveHostJS)
	mux.HandleFunc("/api/db", p.appDB)
	mux.HandleFunc("/api/db/", p.appDB)
	mux.HandleFunc("/harness.html", serveHarness)
	// Use the mux's own 405 handling before falling back to the frontend.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		switch first {
		case "api":
			w.Header().Set("Cache-Control", "private, no-store")
			w.Header().Set("Vary", "Cookie, X-Owner")
			mux.ServeHTTP(w, r)
		case "app", "harness.html", "atoms-host.js":
			mux.ServeHTTP(w, r)
		default:
			p.frontend(w, r)
		}
	})
}

func (p *platform) health(w http.ResponseWriter, r *http.Request) {
	modelFast := p.Models.Fast
	modelStrong := p.Models.Strong
	llmConfigured := p.LLMConfigured
	if p.Provider != nil {
		snap := p.Provider.Current()
		modelFast = snap.Models.Fast
		modelStrong = snap.Models.Strong
		llmConfigured = snap.Chat != nil
	}
	resp := map[string]any{
		"ok":             true,
		"model_fast":     modelFast,
		"model_strong":   modelStrong,
		"llm_configured": llmConfigured,
		"react_ready":    p.Compiler != nil,
	}
	if p.PublicBaseURL != "" {
		resp["public_base_url"] = p.PublicBaseURL
	}
	send(w, 200, resp)
}

func (p *platform) ownedProject(id, who string) (sqlitestore.Project, error) {
	project, err := p.Store.Project(id)
	if err != nil {
		return sqlitestore.Project{}, err
	}
	if who == "" || who != project.Owner {
		return sqlitestore.Project{}, sqlitestore.ErrProjectPrivate
	}
	return project, nil
}

type projectHandler func(http.ResponseWriter, *http.Request, sqlitestore.Project)

func (p *platform) withProject(next projectHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		act := p.resolveActor(r)
		if act.ownerID == "" && p.hasSessionCookie(r) {
			send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
			return
		}
		if !p.checkCSRF(w, r, act.viaCookie) {
			return
		}
		project, err := p.ownedProject(r.PathValue("id"), act.ownerID)
		if err != nil {
			platformResponse(w, 200, nil, err)
			return
		}
		next(w, r.WithContext(withRequestActor(r.Context(), act)), project)
	}
}

type sseProjectHandler func(http.ResponseWriter, *http.Request, sqlitestore.Project, sseAuth)

func (p *platform) withSSEProject(next sseProjectHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		auth := p.sseActorAuth(r)
		if auth.ownerID == "" && p.hasSessionCookie(r) {
			send(w, http.StatusUnauthorized, map[string]string{"error": "登录状态已失效，请重新登录", "code": "unauthorized"})
			return
		}
		project, err := p.ownedProject(r.PathValue("id"), auth.ownerID)
		if err != nil {
			platformResponse(w, 200, nil, err)
			return
		}
		next(w, r, project, auth)
	}
}

func (p *platform) frontend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/")
	if path != "" && p.serveAsset(w, r, path) {
		return
	}
	if !p.serveAsset(w, r, "index.html") {
		http.NotFound(w, r)
	}
}

func (p *platform) serveAsset(w http.ResponseWriter, r *http.Request, path string) bool {
	f, err := p.web.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		return false
	}
	switch {
	case path == "index.html":
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
	case strings.HasPrefix(path, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, path, info.ModTime(), content)
	return true
}

func object(w http.ResponseWriter, r *http.Request, target any, optional bool) bool {
	const maxPlatformRequestBytes = 64 * 1024
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPlatformRequestBytes))
	if err != nil {
		failure(w, 400, "请求体不能超过 64KB")
		return false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 && optional {
		return true
	}
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, target) != nil {
		failure(w, 400, "请求体必须是一个有效的 JSON 对象")
		return false
	}
	return true
}

func platformResponse(w http.ResponseWriter, status int, result any, err error) {
	switch {
	case errors.Is(err, engine.ErrNotFound):
		failure(w, 404, "资源不存在")
	case errors.Is(err, sqlitestore.ErrProjectPrivate):
		failure(w, 403, err.Error())
	case errors.Is(err, engine.ErrPlanStale):
		send(w, 409, map[string]string{"error": err.Error(), "code": "plan_stale"})
	case errors.Is(err, runner.ErrRunActive):
		failure(w, 409, err.Error())
	case errors.Is(err, runner.ErrClosed):
		failure(w, 503, err.Error())
	case err != nil:
		failure(w, 500, "服务操作失败")
	default:
		send(w, status, result)
	}
}

var okResponse = map[string]bool{"ok": true}
