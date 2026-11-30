package httpapi_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/store/sqlitestore"
)

func TestAdminModelsAuthzCSRFAndContentType(t *testing.T) {
	prov := llm.NewProvider(nil)
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
		Provider:     prov,
	}, nil)

	adminUser, adminCookie := createAndLoginUser(t, api, "madmin@example.com", "Admin", "admin-pass-123", true)
	_, regularCookie := createAndLoginUser(t, api, "mmember@example.com", "Member", "member-pass-123", false)

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/api/admin/models", ""},
		{"PATCH", "/api/admin/models", `{"model_fast":"f"}`},
		{"POST", "/api/admin/models/test", `{}`},
	}
	for _, ep := range endpoints {
		t.Run("unauthenticated "+ep.method+" "+ep.path, func(t *testing.T) {
			var req *http.Request
			if ep.body != "" {
				req = newJSONReq(ep.method, ep.path, ep.body)
			} else {
				req = httptest.NewRequest(ep.method, ep.path, nil)
			}
			api.doJSON(req, http.StatusUnauthorized)
		})
		t.Run("spoofed X-Owner "+ep.method+" "+ep.path, func(t *testing.T) {
			var req *http.Request
			if ep.body != "" {
				req = newJSONReq(ep.method, ep.path, ep.body)
			} else {
				req = httptest.NewRequest(ep.method, ep.path, nil)
			}
			req.Header.Set("X-Owner", adminUser.ID)
			api.doJSON(req, http.StatusUnauthorized)
		})
		t.Run("regular user "+ep.method+" "+ep.path, func(t *testing.T) {
			var req *http.Request
			if ep.body != "" {
				req = newJSONReq(ep.method, ep.path, ep.body)
			} else {
				req = httptest.NewRequest(ep.method, ep.path, nil)
			}
			req.AddCookie(regularCookie)
			api.doJSON(req, http.StatusForbidden)
		})
	}

	for _, ep := range []struct {
		method string
		path   string
		body   string
	}{
		{"PATCH", "/api/admin/models", `{"model_fast":"f"}`},
		{"POST", "/api/admin/models/test", `{}`},
	} {
		t.Run("csrf blocked "+ep.method+" "+ep.path, func(t *testing.T) {
			req := newJSONReq(ep.method, ep.path, ep.body)
			req.Host = "atoms.example.com"
			req.Header.Set("Origin", "https://evil.attacker.com")
			req.AddCookie(adminCookie)
			_, out := api.doJSON(req, http.StatusForbidden)
			if out["code"] != "csrf_rejected" {
				t.Fatalf("expected csrf_rejected, got %+v", out)
			}
		})
		t.Run("non-json blocked "+ep.method+" "+ep.path, func(t *testing.T) {
			req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
			req.Header.Set("Content-Type", "text/plain")
			req.AddCookie(adminCookie)
			api.doJSON(req, http.StatusUnsupportedMediaType)
		})
	}
}

func TestAdminModelsEnvLockedBlocksConnEditAllowsModelAndPricingHotReload(t *testing.T) {
	envKey := "sk-env-secret-key-9876"
	envURL := "https://env-gateway.example.com/v1"
	prov := llm.NewProvider(&llm.ProviderSnapshot{
		Chat:       llm.NewFake(),
		Models:     llm.Models{Fast: "gpt-6.1-terra", Strong: "gpt-6.2-sol"},
		ImageModel: llm.DefaultImageModel,
		Pricing:    llm.DefaultPricingTable(),
		Version:    0,
		BaseURL:    envURL,
		KeyLast4:   "9876",
		Source:     "env",
	})

	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled:        true,
		Quota:               sqlitestore.DefaultQuotaConfig(),
		Provider:            prov,
		ConnectionEnvLocked: true,
		EnvBaseURL:          envURL,
		EnvAPIKey:           envKey,
	}, nil)

	_, adminCookie := createAndLoginUser(t, api, "envadmin@example.com", "EnvAdmin", "admin-pass-123", true)

	// 1. GET /api/admin/models returns sanitized env metadata, never leaking full key.
	getReq := httptest.NewRequest("GET", "/api/admin/models", nil)
	getReq.AddCookie(adminCookie)
	getW, out := api.doJSON(getReq, http.StatusOK)
	if strings.Contains(getW.Body.String(), envKey) {
		t.Fatalf("SECURITY VIOLATION: env API key leaked in GET /api/admin/models: %s", getW.Body.String())
	}
	if out["connection_env_locked"] != true || out["connection_source"] != "env" ||
		out["key_set"] != true || out["key_last4"] != "9876" || out["base_url"] != envURL {
		t.Fatalf("unexpected GET /api/admin/models: %+v", out)
	}

	// 2. Attempting to change base_url or api_key fails with 400.
	for _, body := range []string{
		`{"base_url":"https://other.example.com/v1"}`,
		`{"api_key":"sk-new-secret-1234"}`,
		`{"base_url":"https://other.example.com/v1","model_fast":"fast-x"}`,
		`{"api_key":"sk-new-secret-1234","model_fast":"fast-x"}`,
	} {
		req := newJSONReq("PATCH", "/api/admin/models", body)
		req.AddCookie(adminCookie)
		_, errOut := api.doJSON(req, http.StatusBadRequest)
		if errOut["error"] != "网关连接由环境变量锁定，仅支持热修改模型名与费率" {
			t.Fatalf("body=%s: unexpected error: %+v", body, errOut)
		}
	}

	// 3. Hot-modifying model names + pricing succeeds, swaps Provider, updates /api/health, and writes redacted audit.
	patchReq := newJSONReq("PATCH", "/api/admin/models", `{
		"model_fast": "gpt-6.1-turbo",
		"model_strong": "gpt-6.3-pro",
		"model_image": "off",
		"pricing": {
			"fast_input_per_1m_usd": 0.25,
			"fast_output_per_1m_usd": 1.0,
			"strong_input_per_1m_usd": 4.0,
			"strong_output_per_1m_usd": 16.0,
			"image_per_unit_usd": 0.02
		}
	}`)
	patchReq.AddCookie(adminCookie)
	patchW, patched := api.doJSON(patchReq, http.StatusOK)
	if strings.Contains(patchW.Body.String(), envKey) {
		t.Fatalf("SECURITY VIOLATION: env key leaked in PATCH response")
	}
	if patched["model_fast"] != "gpt-6.1-turbo" || patched["model_strong"] != "gpt-6.3-pro" ||
		patched["model_image"] != "off" || patched["version"] != float64(1) {
		t.Fatalf("unexpected PATCH response: %+v", patched)
	}
	pricingOut := patched["pricing"].(map[string]any)
	if pricingOut["fast_input_per_1m_usd"] != float64(0.25) || pricingOut["strong_output_per_1m_usd"] != float64(16) {
		t.Fatalf("unexpected pricing: %+v", pricingOut)
	}

	// Verify live Provider & PricingTable & /api/health updated immediately!
	snap := prov.Current()
	if snap.Models.Fast != "gpt-6.1-turbo" || snap.Models.Strong != "gpt-6.3-pro" || snap.Image != nil {
		t.Fatalf("Provider snapshot not hot-swapped: %+v", snap)
	}
	if rate := snap.Pricing.RateFor("gpt-6.3-pro", false); rate.InputPer1MUSD != 4.0 || rate.OutputPer1MUSD != 16.0 {
		t.Fatalf("Provider pricing not updated: %+v", rate)
	}
	_, health := api.doJSON(httptest.NewRequest("GET", "/api/health", nil), http.StatusOK)
	if health["llm_configured"] != true || health["model_fast"] != "gpt-6.1-turbo" || health["model_strong"] != "gpt-6.3-pro" {
		t.Fatalf("/api/health not updated live: %+v", health)
	}
}

func TestAdminModelsDBConfigUnconfigured503AndHotSwap(t *testing.T) {
	prov := llm.NewProvider(nil)
	masterKey, err := sqlitestore.LoadOrCreateMasterKey(":memory:")
	noError(t, err)

	api, runs := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota: sqlitestore.QuotaConfig{
			DefaultDailyCredits: 20,
			GuestDailyCredits:   10,
			GlobalDailyCap:      100,
			Timezone:            time.UTC,
		},
		Provider:  prov,
		MasterKey: masterKey,
	}, testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		return orchestrator.RunResult{Status: "done"}, nil
	}))

	_, adminCookie := createAndLoginUser(t, api, "dbadmin@example.com", "DBAdmin", "admin-pass-123", true)
	member, memberCookie := createAndLoginUser(t, api, "dbmember@example.com", "DBMember", "member-pass-123", false)

	// 1. Before configuration: /api/health reports llm_configured=false.
	_, healthBefore := api.doJSON(httptest.NewRequest("GET", "/api/health", nil), http.StatusOK)
	if healthBefore["llm_configured"] != false {
		t.Fatalf("expected llm_configured=false before config, got %+v", healthBefore)
	}

	// 2. POST /api/projects/{id}/runs returns 503 llm_unconfigured with 0 quota reserved!
	createReq := newJSONReq("POST", "/api/projects", `{"name":"TestApp"}`)
	createReq.AddCookie(memberCookie)
	_, created := api.doJSON(createReq, http.StatusCreated)
	projID := created["project"].(map[string]any)["id"].(string)

	runReq := newJSONReq("POST", "/api/projects/"+projID+"/runs", `{"message":"hello"}`)
	runReq.AddCookie(memberCookie)
	_, runOut := api.doJSON(runReq, http.StatusServiceUnavailable)
	if runOut["code"] != "llm_unconfigured" || runOut["error"] != "模型服务尚未配置，请联系管理员在后台完成配置" {
		t.Fatalf("expected 503 llm_unconfigured, got %+v", runOut)
	}
	// Confirm 0 quota reserved and 0 ledger rows!
	st, err := api.db.GetQuotaStatus(member.ID, false, false, nil, sqlitestore.QuotaConfig{DefaultDailyCredits: 20, Timezone: time.UTC})
	noError(t, err)
	if st.Used != 0 || st.Remaining != 20 {
		t.Fatalf("quota must not be reserved on 503 llm_unconfigured: %+v", st)
	}
	ledgerRows, ledgerTotal, err := api.db.AdminListRuns(sqlitestore.AdminRunFilter{Page: 1, Limit: 10})
	noError(t, err)
	if ledgerTotal != 0 || len(ledgerRows) != 0 {
		t.Fatalf("expected 0 ledger rows after 503 llm_unconfigured, got %d", ledgerTotal)
	}

	// 3. Invalid URLs / missing key on initial config rejected with 400.
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"missing key on new url", `{"base_url":"https://gw1.example.com/v1","model_fast":"f1","model_strong":"s1"}`, "修改网关地址时必须重新填写 API Key"},
		{"insecure http blocked", `{"base_url":"http://gw1.example.com/v1","api_key":"sk-12345678","model_fast":"f1","model_strong":"s1"}`, "https"},
		{"non-v1 path blocked", `{"base_url":"https://gw1.example.com/api","api_key":"sk-12345678","model_fast":"f1","model_strong":"s1"}`, "/v1"},
		{"negative pricing blocked", `{"base_url":"https://gw1.example.com/v1","api_key":"sk-12345678","model_fast":"f1","model_strong":"s1","pricing":{"fast_input_per_1m_usd":-1}}`, ""},
		{"huge pricing blocked", `{"base_url":"https://gw1.example.com/v1","api_key":"sk-12345678","model_fast":"f1","model_strong":"s1","pricing":{"strong_output_per_1m_usd":1001}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := newJSONReq("PATCH", "/api/admin/models", tc.body)
			req.AddCookie(adminCookie)
			_, errOut := api.doJSON(req, http.StatusBadRequest)
			if tc.want != "" && !strings.Contains(errOut["error"].(string), tc.want) {
				t.Fatalf("error = %q, want substring %q", errOut["error"], tc.want)
			}
		})
	}

	// 4. Configure gateway + models via DB -> live /api/health flips to true, run succeeds!
	secret1 := "sk-db-primary-secret-5678"
	saveReq := newJSONReq("PATCH", "/api/admin/models", `{
		"base_url": "https://gw1.example.com/v1/",
		"api_key": "`+secret1+`",
		"model_fast": "gpt-6.1-terra",
		"model_strong": "gpt-6.2-sol",
		"model_image": "gpt-image-2.6-flare"
	}`)
	saveReq.AddCookie(adminCookie)
	saveW, saved := api.doJSON(saveReq, http.StatusOK)
	if strings.Contains(saveW.Body.String(), secret1) {
		t.Fatalf("SECURITY VIOLATION: secret1 leaked in PATCH response")
	}
	if saved["base_url"] != "https://gw1.example.com/v1" || saved["connection_source"] != "db" ||
		saved["key_set"] != true || saved["key_last4"] != "5678" || saved["version"] != float64(1) {
		t.Fatalf("unexpected saved payload: %+v", saved)
	}

	// Live /api/health immediately reflects configured state!
	_, healthAfter := api.doJSON(httptest.NewRequest("GET", "/api/health", nil), http.StatusOK)
	if healthAfter["llm_configured"] != true || healthAfter["model_fast"] != "gpt-6.1-terra" || healthAfter["model_strong"] != "gpt-6.2-sol" {
		t.Fatalf("/api/health after hot-swap = %+v", healthAfter)
	}

	// Now POST /api/projects/{id}/runs succeeds (202)!
	runReq2 := newJSONReq("POST", "/api/projects/"+projID+"/runs", `{"message":"hello after config"}`)
	runReq2.AddCookie(memberCookie)
	api.doJSON(runReq2, http.StatusAccepted)
	deadline := time.Now().Add(5 * time.Second)
	for runs.Active(projID) != nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runs.Active(projID) != nil {
		t.Fatal("timed out waiting for run to complete")
	}

	// 5. Changing base_url WITHOUT api_key MUST fail with 400!
	changeURLNoKey := newJSONReq("PATCH", "/api/admin/models", `{"base_url":"https://gw2.example.com/v1"}`)
	changeURLNoKey.AddCookie(adminCookie)
	_, changeErr := api.doJSON(changeURLNoKey, http.StatusBadRequest)
	if changeErr["error"] != "修改网关地址时必须重新填写 API Key" {
		t.Fatalf("expected missing key error on URL change, got %+v", changeErr)
	}

	// 6. Updating model_fast WITHOUT changing base_url or resending api_key reuses encrypted DB key cleanly!
	updateModelOnly := newJSONReq("PATCH", "/api/admin/models", `{"model_fast":"gpt-6.1-mini"}`)
	updateModelOnly.AddCookie(adminCookie)
	_, updated := api.doJSON(updateModelOnly, http.StatusOK)
	if updated["model_fast"] != "gpt-6.1-mini" || updated["version"] != float64(2) || updated["key_last4"] != "5678" {
		t.Fatalf("unexpected model-only update: %+v", updated)
	}

	// Verify audit entries never leaked secret1!
	audits, _, err := api.db.AdminListAudit(1, 20)
	noError(t, err)
	for _, a := range audits {
		if strings.Contains(a.DetailJSON, secret1) || strings.Contains(a.DetailJSON, "5678") {
			t.Fatalf("SECURITY VIOLATION: audit leaked secret: %+v", a)
		}
	}
}

func TestAdminModelsTestConnectionAntiExfilSSRFAndRateLimit(t *testing.T) {
	storedSecret := "sk-stored-gateway-secret-4321"
	var primaryHits atomic.Int32
	var primaryAuth atomic.Value
	primaryGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		primaryAuth.Store(r.Header.Get("Authorization"))
		if r.URL.Path != "/v1/models" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"id": "gpt-6.1-terra"},
				{"id": "gpt-6.2-sol"},
			},
		})
	}))
	defer primaryGW.Close()

	var evilHits atomic.Int32
	evilGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer evilGW.Close()

	var redirectTargetHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()

	redirectGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, redirectTarget.URL+"/v1/models", http.StatusFound)
	}))
	defer redirectGW.Close()

	echoErrorGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token ` + r.Header.Get("Authorization") + ` RAW_BODY_MARKER"}`))
	}))
	defer echoErrorGW.Close()

	masterKey, err := sqlitestore.LoadOrCreateMasterKey(":memory:")
	noError(t, err)
	prov := llm.NewProvider(nil)

	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled:            true,
		Quota:                   sqlitestore.DefaultQuotaConfig(),
		Provider:                prov,
		MasterKey:               masterKey,
		AllowPrivateLLMBaseURL:  true,
		AllowInsecureLLMBaseURL: true,
		ModelTestRateLimit:      10,
	}, nil)

	_, admin1Cookie := createAndLoginUser(t, api, "tadmin1@example.com", "TAdmin1", "admin-pass-123", true)
	_, admin2Cookie := createAndLoginUser(t, api, "tadmin2@example.com", "TAdmin2", "admin-pass-123", true)

	// Save primaryGW + storedSecret in DB.
	saveReq := newJSONReq("PATCH", "/api/admin/models", `{
		"base_url": "`+primaryGW.URL+`/v1",
		"api_key": "`+storedSecret+`",
		"model_fast": "gpt-6.1-terra",
		"model_strong": "gpt-6.2-sol"
	}`)
	saveReq.AddCookie(admin1Cookie)
	api.doJSON(saveReq, http.StatusOK)

	// 1. ANTI-EXFILTRATION: Different base_url with empty api_key MUST return 400 and NEVER contact evilGW!
	exfilReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"`+evilGW.URL+`/v1"}`)
	exfilReq.AddCookie(admin1Cookie)
	_, exfilOut := api.doJSON(exfilReq, http.StatusBadRequest)
	if exfilOut["error"] != "测试新网关地址时必须提供 API Key" {
		t.Fatalf("expected anti-exfil error, got %+v", exfilOut)
	}
	if evilHits.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: evilGW was contacted during anti-exfil test! hits=%d", evilHits.Load())
	}

	// 2. Testing active gateway with omitted key reuses stored key and finds configured models!
	okReq := newJSONReq("POST", "/api/admin/models/test", `{}`)
	okReq.AddCookie(admin1Cookie)
	_, okOut := api.doJSON(okReq, http.StatusOK)
	if okOut["ok"] != true || okOut["http_status"] != float64(200) || okOut["model_found"] != true || okOut["error"] != "" {
		t.Fatalf("unexpected test OK response: %+v", okOut)
	}
	if primaryAuth.Load() != "Bearer "+storedSecret {
		t.Fatalf("expected stored key sent to active primaryGW")
	}

	// 3. Testing with redirect server does NOT follow redirects!
	redirReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"`+redirectGW.URL+`/v1","api_key":"sk-temp-12345678"}`)
	redirReq.AddCookie(admin1Cookie)
	_, redirOut := api.doJSON(redirReq, http.StatusOK)
	if redirOut["ok"] != false || redirOut["http_status"] != float64(302) {
		t.Fatalf("expected 302 non-redirect result, got %+v", redirOut)
	}
	if redirectTargetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted!")
	}

	// 4. Upstream error response NEVER leaks raw body or API key!
	tempSecret := "sk-ephemeral-secret-99999"
	errReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"`+echoErrorGW.URL+`/v1","api_key":"`+tempSecret+`"}`)
	errReq.AddCookie(admin1Cookie)
	errW, errOut := api.doJSON(errReq, http.StatusOK)
	if errOut["ok"] != false || errOut["http_status"] != float64(401) {
		t.Fatalf("unexpected upstream error response: %+v", errOut)
	}
	if strings.Contains(errW.Body.String(), tempSecret) || strings.Contains(errW.Body.String(), "RAW_BODY_MARKER") {
		t.Fatalf("SECURITY VIOLATION: raw upstream body or secret leaked: %s", errW.Body.String())
	}

	// 5. Rate limit: admin1 already made 4 calls (1 exfil + 1 ok + 1 redir + 1 err); make 6 more (total 10), 11th MUST return 429!
	for i := 0; i < 6; i++ {
		r := newJSONReq("POST", "/api/admin/models/test", `{}`)
		r.AddCookie(admin1Cookie)
		api.doJSON(r, http.StatusOK)
	}
	rlReq := newJSONReq("POST", "/api/admin/models/test", `{}`)
	rlReq.AddCookie(admin1Cookie)
	_, rlOut := api.doJSON(rlReq, http.StatusTooManyRequests)
	if rlOut["code"] != "rate_limited" {
		t.Fatalf("expected 429 rate_limited on 11th test call, got %+v", rlOut)
	}
	// Separate admin (admin2) has its own per-admin rate limit bucket!
	a2Req := newJSONReq("POST", "/api/admin/models/test", `{}`)
	a2Req.AddCookie(admin2Cookie)
	api.doJSON(a2Req, http.StatusOK)

	// 6. SSRF dial-time block when AllowPrivateLLMBaseURL=false (even if AllowInsecureLLMBaseURL=true)!
	var ssrfHits atomic.Int32
	ssrfTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ssrfHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer ssrfTarget.Close()

	strictAPI, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled:            true,
		Quota:                   sqlitestore.DefaultQuotaConfig(),
		Provider:                llm.NewProvider(nil),
		AllowPrivateLLMBaseURL:  false,
		AllowInsecureLLMBaseURL: true,
	}, nil)
	_, strictAdminCookie := createAndLoginUser(t, strictAPI, "sadmin@example.com", "SAdmin", "admin-pass-123", true)
	ssrfReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"`+ssrfTarget.URL+`/v1","api_key":"sk-test-ssrf-123456"}`)
	ssrfReq.AddCookie(strictAdminCookie)
	_, ssrfOut := strictAPI.doJSON(ssrfReq, http.StatusOK)
	if ssrfOut["ok"] != false || ssrfOut["http_status"] != float64(0) {
		t.Fatalf("expected SSRF block (ok=false, http_status=0), got %+v", ssrfOut)
	}
	if ssrfHits.Load() != 0 {
		t.Fatalf("SECURITY VIOLATION: loopback server contacted despite AllowPrivateLLMBaseURL=false! hits=%d", ssrfHits.Load())
	}
}

func TestAdminModelsSafeErrorMappingAndScopedIPv6Rejection(t *testing.T) {
	// Malformed Location header server echoing a secret.
	badLocGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://bad host/sk-secret-123456")
		w.WriteHeader(http.StatusFound)
	}))
	defer badLocGW.Close()

	// Raw TCP server returning malformed HTTP status line echoing a secret.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	noError(t, err)
	defer ln.Close()
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			buf := make([]byte, 1024)
			_, _ = conn.Read(buf)
			_, _ = conn.Write([]byte("MALFORMED_LINE sk-secret-123456\r\n\r\n"))
			_ = conn.Close()
		}
	}()

	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled:            true,
		Quota:                   sqlitestore.DefaultQuotaConfig(),
		Provider:                llm.NewProvider(nil),
		AllowPrivateLLMBaseURL:  true,
		AllowInsecureLLMBaseURL: true,
		ModelTestRateLimit:      20,
	}, nil)
	_, adminCookie := createAndLoginUser(t, api, "safeadmin@example.com", "SafeAdmin", "admin-pass-123", true)

	// 1. Invalid URL with credentials must NEVER echo secret in PATCH or test error response.
	badURLReq := newJSONReq("PATCH", "/api/admin/models", `{"base_url":"https://user:supersecret@bad[url","api_key":"sk-other-12345678","model_fast":"f","model_strong":"s"}`)
	badURLReq.AddCookie(adminCookie)
	badURLW, _ := api.doJSON(badURLReq, http.StatusBadRequest)
	if strings.Contains(badURLW.Body.String(), "supersecret") {
		t.Fatalf("SECURITY VIOLATION: invalid URL secret echoed in PATCH error: %s", badURLW.Body.String())
	}

	// 2. Scoped IPv6 zone in base_url rejected with 400 on both PATCH and test.
	zoneReq := newJSONReq("PATCH", "/api/admin/models", `{"base_url":"https://[::%25lo0]/v1","api_key":"sk-other-12345678","model_fast":"f","model_strong":"s"}`)
	zoneReq.AddCookie(adminCookie)
	api.doJSON(zoneReq, http.StatusBadRequest)

	zoneTestReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"https://[::%25lo0]/v1","api_key":"sk-other-12345678"}`)
	zoneTestReq.AddCookie(adminCookie)
	api.doJSON(zoneTestReq, http.StatusBadRequest)

	// 3. Malformed Location header redirect error must NOT leak sk-secret-123456 or "bad host".
	locTestReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"`+badLocGW.URL+`/v1","api_key":"sk-another-999999"}`)
	locTestReq.AddCookie(adminCookie)
	locW, locOut := api.doJSON(locTestReq, http.StatusOK)
	if locOut["ok"] != false || locOut["http_status"] != float64(0) {
		t.Fatalf("unexpected bad Location response: %+v", locOut)
	}
	if strings.Contains(locW.Body.String(), "sk-secret-123456") || strings.Contains(locW.Body.String(), "bad host") {
		t.Fatalf("SECURITY VIOLATION: malformed Location leaked in test response: %s", locW.Body.String())
	}

	// 4. Malformed HTTP response/status line must NOT leak sk-secret-123456 or raw status text.
	protoTestReq := newJSONReq("POST", "/api/admin/models/test", `{"base_url":"http://`+ln.Addr().String()+`/v1","api_key":"sk-another-999999"}`)
	protoTestReq.AddCookie(adminCookie)
	protoW, protoOut := api.doJSON(protoTestReq, http.StatusOK)
	if protoOut["ok"] != false || protoOut["http_status"] != float64(0) {
		t.Fatalf("unexpected malformed HTTP response: %+v", protoOut)
	}
	if strings.Contains(protoW.Body.String(), "sk-secret-123456") || strings.Contains(protoW.Body.String(), "MALFORMED_LINE") {
		t.Fatalf("SECURITY VIOLATION: malformed HTTP status line leaked in test response: %s", protoW.Body.String())
	}
}
