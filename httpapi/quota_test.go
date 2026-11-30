package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func newQuotaTestAPI(t *testing.T, deps httpapi.Deps, builder runner.Builder) (testAPI, *runner.Runner) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "quota-api.db")
	db, err := sqlitestore.Open(path)
	noError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	var runs *runner.Runner
	if builder != nil {
		runs, err = runner.New(db, builder)
		noError(t, err)
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			noError(t, runs.Close(ctx))
		})
	}
	deps.Store = db
	deps.Runner = runs
	deps.WebDir = t.TempDir()
	return testAPI{t: t, h: httpapi.New(deps), db: db, path: path}, runs
}

func waitUntilIdle(t *testing.T, r *runner.Runner, projectID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if r.Active(projectID) == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("project %s still active after timeout", projectID)
}

func TestHTTPQuotaExceededCapacityLoginRequiredAndConcurrency(t *testing.T) {
	gate := make(chan struct{})
	close(gate)

	// Builder that bills 1 credit (10,000 micros) per completed run.
	oneCreditBuilder := testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		if tr := llm.TrackerFromContext(ctx); tr != nil {
			tr.RecordLLM("gpt-6.2-sol", false, 4000, 0) // 4000 * 2.5 = 10,000 micros = 1 credit
		}
		return orchestrator.RunResult{Status: "done"}, nil
	})

	api, runs := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota: sqlitestore.QuotaConfig{
			DefaultDailyCredits: 2,
			GuestDailyCredits:   1,
			GlobalDailyCap:      33, // 4 runs * 1 credit + 30 incoming estimate: runs 1..4 fit (<=33), 5th (4+30=34>33) -> 503
			Timezone:            time.UTC,
		},
	}, oneCreditBuilder)

	// GET /api/site reflects config and home_examples=null by default.
	_, site := api.doJSON(httptest.NewRequest("GET", "/api/site", nil), 200)
	if site["registration_mode"] != "open" || site["guest_generation"] != true ||
		site["daily_credit_quota"] != float64(2) || site["guest_daily_credit_quota"] != float64(1) ||
		site["home_examples"] != nil {
		t.Fatalf("GET /api/site = %+v", site)
	}

	// Test guest /api/auth/me includes quota.
	guestMeReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	guestMeReq.RemoteAddr = "198.51.100.10:1234"
	_, guestMe := api.doJSON(guestMeReq, 200)
	guestQuota := guestMe["quota"].(map[string]any)
	if guestQuota["limit"] != float64(1) || guestQuota["used"] != float64(0) || guestQuota["remaining"] != float64(1) || guestQuota["unit"] != "credits" {
		t.Fatalf("guest /api/auth/me quota = %+v", guestQuota)
	}

	// Guest runs once -> succeeds (202), then second run -> 429 quota_exceeded with quota payload!
	gp := api.json("POST", "/api/projects", "own_gquota1", `{"name":"游客配额"}`, 201)["project"].(map[string]any)
	gpID := gp["id"].(string)
	run1Req := newJSONReq("POST", "/api/projects/"+gpID+"/runs", `{"message":"build"}`)
	run1Req.Header.Set("X-Owner", "own_gquota1")
	run1Req.RemoteAddr = "198.51.100.10:1234"
	api.doJSON(run1Req, 202)
	waitUntilIdle(t, runs, gpID)

	run2Req := newJSONReq("POST", "/api/projects/"+gpID+"/runs", `{"message":"build again"}`)
	run2Req.Header.Set("X-Owner", "own_gquota1")
	run2Req.RemoteAddr = "198.51.100.10:1234"
	_, exceeded := api.doJSON(run2Req, 429)
	if exceeded["code"] != "quota_exceeded" || exceeded["quota"].(map[string]any)["remaining"] != float64(0) {
		t.Fatalf("guest 429 body = %+v", exceeded)
	}

	// Continuation source plan_approve bypasses quota gate ONCE on a real pending plan even when guest remaining == 0!
	noError(t, api.db.SetPendingPlan(gpID, &engine.PendingPlan{RunID: "run_plan1"}))
	approveReq := newJSONReq("POST", "/api/projects/"+gpID+"/runs", `{"source":"plan_approve","plan_run_id":"run_plan1"}`)
	approveReq.Header.Set("X-Owner", "own_gquota1")
	approveReq.RemoteAddr = "198.51.100.10:1234"
	api.doJSON(approveReq, 202)
	waitUntilIdle(t, runs, gpID)

	// Replaying plan_approve on the same pending plan is blocked with 429 quota_exceeded!
	replayApproveReq := newJSONReq("POST", "/api/projects/"+gpID+"/runs", `{"source":"plan_approve","plan_run_id":"run_plan1"}`)
	replayApproveReq.Header.Set("X-Owner", "own_gquota1")
	replayApproveReq.RemoteAddr = "198.51.100.10:1234"
	_, replayOut := api.doJSON(replayApproveReq, 429)
	if replayOut["code"] != "quota_exceeded" {
		t.Fatalf("replayed plan_approve expected 429 quota_exceeded, got %+v", replayOut)
	}

	// Forged clarify_answer with no pending clarify returns 409 clarify_not_pending.
	forgedClarifyReq := newJSONReq("POST", "/api/projects/"+gpID+"/runs", `{"source":"clarify_answer","clarify_answers":{"q1":0}}`)
	forgedClarifyReq.Header.Set("X-Owner", "own_gquota1")
	forgedClarifyReq.RemoteAddr = "198.51.100.10:1234"
	_, forgedClarifyOut := api.doJSON(forgedClarifyReq, 409)
	if forgedClarifyOut["code"] != "clarify_not_pending" {
		t.Fatalf("forged clarify_answer expected 409 clarify_not_pending, got %+v", forgedClarifyOut)
	}

	// Logged-in user: register, check role + quota on /api/auth/me, consume remaining global capacity (4 total: 2 used so far).
	regW, regBody := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"u1@example.com","password":"password123"}`), 201)
	cookie := sessionCookie(t, regW)
	if regBody["user"].(map[string]any)["role"] != "user" {
		t.Fatalf("registered user role = %+v", regBody["user"])
	}
	meReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	meReq.AddCookie(cookie)
	_, meBody := api.doJSON(meReq, 200)
	if meBody["user"].(map[string]any)["role"] != "user" || meBody["quota"].(map[string]any)["limit"] != float64(2) {
		t.Fatalf("user /api/auth/me = %+v", meBody)
	}

	createReq := newJSONReq("POST", "/api/projects", `{"name":"用户项目"}`)
	createReq.AddCookie(cookie)
	_, created := api.doJSON(createReq, 201)
	upID := created["project"].(map[string]any)["id"].(string)

	for range 2 {
		r := newJSONReq("POST", "/api/projects/"+upID+"/runs", `{"message":"hi"}`)
		r.AddCookie(cookie)
		api.doJSON(r, 202)
		waitUntilIdle(t, runs, upID)
	}

	// Register a 2nd user: personal quota is 2, but GlobalDailyCap=4 is already full (2 guest + 2 user1) -> 503 capacity_exhausted!
	reg2W, _ := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"u2@example.com","password":"password123"}`), 201)
	cookie2 := sessionCookie(t, reg2W)
	c2Req := newJSONReq("POST", "/api/projects", `{"name":"用户2项目"}`)
	c2Req.AddCookie(cookie2)
	_, c2 := api.doJSON(c2Req, 201)
	u2pID := c2["project"].(map[string]any)["id"].(string)

	capReq := newJSONReq("POST", "/api/projects/"+u2pID+"/runs", `{"message":"hi"}`)
	capReq.AddCookie(cookie2)
	_, capOut := api.doJSON(capReq, 503)
	if capOut["code"] != "capacity_exhausted" {
		t.Fatalf("expected 503 capacity_exhausted, got %+v", capOut)
	}

	// Test GuestDailyCredits == 0 -> 403 login_required + /api/site guest_generation=false.
	apiNoGuest, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled:     true,
		RegistrationMode: "closed",
		Quota: sqlitestore.QuotaConfig{
			DefaultDailyCredits: 100,
			GuestDailyCredits:   0,
			Timezone:            time.UTC,
		},
	}, oneCreditBuilder)
	_, siteClosed := apiNoGuest.doJSON(httptest.NewRequest("GET", "/api/site", nil), 200)
	if siteClosed["registration_mode"] != "closed" || siteClosed["guest_generation"] != false {
		t.Fatalf("closed /api/site = %+v", siteClosed)
	}
	_, regClosed := apiNoGuest.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"new@example.com","password":"password123"}`), 403)
	if regClosed["code"] != "registration_closed" {
		t.Fatalf("expected 403 registration_closed, got %+v", regClosed)
	}
	gpClosed := apiNoGuest.json("POST", "/api/projects", "own_disabled_g", `{"name":"游客禁构建"}`, 201)["project"].(map[string]any)
	gRunReq := newJSONReq("POST", "/api/projects/"+gpClosed["id"].(string)+"/runs", `{"message":"hi"}`)
	gRunReq.Header.Set("X-Owner", "own_disabled_g")
	_, loginReqOut := apiNoGuest.doJSON(gRunReq, 403)
	if loginReqOut["code"] != "login_required" {
		t.Fatalf("expected 403 login_required, got %+v", loginReqOut)
	}

	// Test per-subject concurrency cap -> 429 too_many_concurrent_runs.
	blockCh := make(chan struct{})
	blockingBuilder := testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		select {
		case <-blockCh:
		case <-ctx.Done():
		}
		return orchestrator.RunResult{Status: "done"}, nil
	})
	apiConc, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota: sqlitestore.QuotaConfig{
			DefaultDailyCredits: 100,
			GuestDailyCredits:   15,
			Timezone:            time.UTC,
		},
	}, blockingBuilder)
	defer close(blockCh)

	cp1 := apiConc.json("POST", "/api/projects", "own_conc", `{"name":"p1"}`, 201)["project"].(map[string]any)["id"].(string)
	cp2 := apiConc.json("POST", "/api/projects", "own_conc", `{"name":"p2"}`, 201)["project"].(map[string]any)["id"].(string)
	r1 := newJSONReq("POST", "/api/projects/"+cp1+"/runs", `{"message":"run1"}`)
	r1.Header.Set("X-Owner", "own_conc")
	r1.RemoteAddr = "198.51.100.55:1111"
	apiConc.doJSON(r1, 202)

	r2 := newJSONReq("POST", "/api/projects/"+cp2+"/runs", `{"message":"run2"}`)
	r2.Header.Set("X-Owner", "own_conc")
	r2.RemoteAddr = "198.51.100.55:2222"
	_, concOut := apiConc.doJSON(r2, 429)
	if concOut["code"] != "too_many_concurrent_runs" {
		t.Fatalf("expected 429 too_many_concurrent_runs, got %+v", concOut)
	}
}

func TestTrustedProxiesAndDisabledUserImmediate401(t *testing.T) {
	oneCreditBuilder := testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		if tr := llm.TrackerFromContext(ctx); tr != nil {
			tr.RecordLLM("gpt-6.2-sol", false, 4000, 0) // 1 credit
		}
		return orchestrator.RunResult{Status: "done"}, nil
	})

	// 1. Without TrustedProxies, spoofed X-Forwarded-For is IGNORED.
	apiUntrusted, runsUntrusted := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 1, Timezone: time.UTC},
	}, oneCreditBuilder)

	pUntrusted := apiUntrusted.json("POST", "/api/projects", "own_spoof", `{"name":"spoof"}`, 201)["project"].(map[string]any)["id"].(string)
	reqA := newJSONReq("POST", "/api/projects/"+pUntrusted+"/runs", `{"message":"a"}`)
	reqA.Header.Set("X-Owner", "own_spoof")
	reqA.RemoteAddr = "203.0.113.5:1000"
	reqA.Header.Set("X-Forwarded-For", "198.51.100.1")
	apiUntrusted.doJSON(reqA, 202)
	waitUntilIdle(t, runsUntrusted, pUntrusted)

	// Spoofing a different XFF from the same untrusted RemoteAddr must STILL hit 429!
	reqB := newJSONReq("POST", "/api/projects/"+pUntrusted+"/runs", `{"message":"b"}`)
	reqB.Header.Set("X-Owner", "own_spoof")
	reqB.RemoteAddr = "203.0.113.5:2000"
	reqB.Header.Set("X-Forwarded-For", "198.51.100.2")
	_, spoofOut := apiUntrusted.doJSON(reqB, 429)
	if spoofOut["code"] != "quota_exceeded" {
		t.Fatalf("untrusted XFF spoof should still hit 429, got %+v", spoofOut)
	}

	// 2. With TrustedProxies=10.0.0.0/8,127.0.0.1, X-Forwarded-For is honored (right-to-left skipping trusted proxies).
	proxies, err := httpapi.ParseTrustedProxies("10.0.0.0/8, 127.0.0.1")
	noError(t, err)
	apiTrusted, runsTrusted := newQuotaTestAPI(t, httpapi.Deps{
		TrustedProxies: proxies,
		QuotaEnabled:   true,
		Quota:          sqlitestore.QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 1, Timezone: time.UTC},
	}, oneCreditBuilder)

	pTrusted := apiTrusted.json("POST", "/api/projects", "own_prox", `{"name":"prox"}`, 201)["project"].(map[string]any)["id"].(string)
	pReq1 := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"a"}`)
	pReq1.Header.Set("X-Owner", "own_prox")
	pReq1.RemoteAddr = "127.0.0.1:8080"
	pReq1.Header.Set("X-Forwarded-For", "198.51.100.1, 10.0.0.5")
	apiTrusted.doJSON(pReq1, 202)
	waitUntilIdle(t, runsTrusted, pTrusted)

	// Different real client IP behind trusted proxy gets its own 1-credit bucket -> 202!
	pReq2 := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"b"}`)
	pReq2.Header.Set("X-Owner", "own_prox")
	pReq2.RemoteAddr = "10.0.1.2:8080"
	pReq2.Header.Set("X-Forwarded-For", "198.51.100.2")
	apiTrusted.doJSON(pReq2, 202)
	waitUntilIdle(t, runsTrusted, pTrusted)

	// Same client IP trying to prepend a fake leading XFF entry is caught by right-to-left walk -> 429!
	pReq3 := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"c"}`)
	pReq3.Header.Set("X-Owner", "own_prox")
	pReq3.RemoteAddr = "127.0.0.1:8080"
	pReq3.Header.Set("X-Forwarded-For", "1.2.3.4, 198.51.100.1, 10.0.0.9")
	_, r2lOut := apiTrusted.doJSON(pReq3, 429)
	if r2lOut["code"] != "quota_exceeded" {
		t.Fatalf("leading XFF spoof behind trusted proxy should hit 429, got %+v", r2lOut)
	}

	// 2. Multi-line X-Forwarded-For, malformed XFF fallback (no X-Real-IP fallback), and X-Real-IP when no XFF.
	pReqMulti := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"multi-xff"}`)
	pReqMulti.Header.Set("X-Owner", "own_prox")
	pReqMulti.RemoteAddr = "127.0.0.1:8080"
	pReqMulti.Header.Add("X-Forwarded-For", "1.2.3.4")
	pReqMulti.Header.Add("X-Forwarded-For", "198.51.100.1") // same exhausted client across 2 header lines!
	pReqMulti.Header.Add("X-Forwarded-For", "10.0.0.8")
	_, multiOut := apiTrusted.doJSON(pReqMulti, 429)
	if multiOut["code"] != "quota_exceeded" {
		t.Fatalf("multi-line XFF for exhausted client should hit 429, got %+v", multiOut)
	}

	// Consume peer 127.0.0.1's own bucket via all-trusted XFF (falls back to peer 127.0.0.1, NOT X-Real-IP!).
	pReqAllTrusted := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"all-trusted"}`)
	pReqAllTrusted.Header.Set("X-Owner", "own_prox")
	pReqAllTrusted.RemoteAddr = "127.0.0.1:8080"
	pReqAllTrusted.Header.Add("X-Forwarded-For", "10.0.0.1")
	pReqAllTrusted.Header.Add("X-Forwarded-For", "10.0.0.2")
	pReqAllTrusted.Header.Set("X-Real-IP", "198.51.100.77") // must be IGNORED when XFF is present!
	apiTrusted.doJSON(pReqAllTrusted, 202)
	waitUntilIdle(t, runsTrusted, pTrusted)

	// Malformed XFF from trusted peer 127.0.0.1 must fall back to peer 127.0.0.1 (now exhausted -> 429),
	// NOT fall back to X-Real-IP (198.51.100.77 is still unused!).
	pReqMalformed := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"malformed"}`)
	pReqMalformed.Header.Set("X-Owner", "own_prox")
	pReqMalformed.RemoteAddr = "127.0.0.1:8080"
	pReqMalformed.Header.Set("X-Forwarded-For", "not-an-ip")
	pReqMalformed.Header.Set("X-Real-IP", "198.51.100.77")
	_, malOut := apiTrusted.doJSON(pReqMalformed, 429)
	if malOut["code"] != "quota_exceeded" {
		t.Fatalf("malformed XFF must fall back to peer IP (not X-Real-IP), got %+v", malOut)
	}

	// With NO X-Forwarded-For header at all, X-Real-IP IS honored for trusted peer -> 198.51.100.77 succeeds (202)!
	pReqXRI := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"xri-only"}`)
	pReqXRI.Header.Set("X-Owner", "own_prox")
	pReqXRI.RemoteAddr = "127.0.0.1:8080"
	pReqXRI.Header.Set("X-Real-IP", "198.51.100.77")
	apiTrusted.doJSON(pReqXRI, 202)
	waitUntilIdle(t, runsTrusted, pTrusted)

	// 2b. Persistent guest_hmac_secret across server restarts: recreating httpapi.New on the SAME DB
	// preserves guest IP hashing so 198.51.100.77 is STILL exhausted (429) after restart!
	restartedHandler := httpapi.New(httpapi.Deps{
		Store:          apiTrusted.db,
		Runner:         runsTrusted,
		WebDir:         t.TempDir(),
		TrustedProxies: proxies,
		QuotaEnabled:   true,
		Quota:          sqlitestore.QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 1, Timezone: time.UTC},
	})
	restartedAPI := testAPI{t: t, h: restartedHandler, db: apiTrusted.db, path: apiTrusted.path}
	pReqAfterRestart := newJSONReq("POST", "/api/projects/"+pTrusted+"/runs", `{"message":"after-restart"}`)
	pReqAfterRestart.Header.Set("X-Owner", "own_prox")
	pReqAfterRestart.RemoteAddr = "127.0.0.1:8080"
	pReqAfterRestart.Header.Set("X-Real-IP", "198.51.100.77")
	_, restartOut := restartedAPI.doJSON(pReqAfterRestart, 429)
	if restartOut["code"] != "quota_exceeded" {
		t.Fatalf("guest quota should persist across handler restart, got %+v", restartOut)
	}

	// 3. Disabled user immediately gets 401 on protected endpoints and user:null on /api/auth/me.
	regW, regBody := apiTrusted.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"banme@example.com","password":"password123"}`), 201)
	cookie := sessionCookie(t, regW)
	userID := regBody["user"].(map[string]any)["id"].(string)

	cReq := newJSONReq("POST", "/api/projects", `{"name":"即将封禁"}`)
	cReq.AddCookie(cookie)
	_, cOut := apiTrusted.doJSON(cReq, 201)
	projID := cOut["project"].(map[string]any)["id"].(string)

	noError(t, apiTrusted.db.DisableUser(userID))

	// /api/auth/me -> user: nil
	meAfter := httptest.NewRequest("GET", "/api/auth/me", nil)
	meAfter.AddCookie(cookie)
	_, meAfterBody := apiTrusted.doJSON(meAfter, 200)
	if meAfterBody["user"] != nil {
		t.Fatalf("disabled user /api/auth/me should return user:null, got %+v", meAfterBody)
	}

	// Protected endpoints with disabled user's cookie -> immediate 401!
	for _, ep := range []struct {
		method, path, body string
	}{
		{"GET", "/api/projects", ""},
		{"POST", "/api/projects", `{"name":"x"}`},
		{"GET", "/api/projects/" + projID, ""},
		{"POST", "/api/projects/" + projID + "/runs", `{"message":"hi"}`},
		{"POST", "/api/auth/claim", `{}`},
	} {
		req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
		if ep.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.AddCookie(cookie)
		_, out := apiTrusted.doJSON(req, 401)
		if out["code"] != "unauthorized" {
			t.Fatalf("disabled user %s %s: expected 401 unauthorized, got %+v", ep.method, ep.path, out)
		}
	}

	// Re-login as disabled user -> 403 account_disabled.
	_, loginOut := apiTrusted.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"banme@example.com","password":"password123"}`), 403)
	if loginOut["code"] != "account_disabled" {
		t.Fatalf("disabled user login expected 403 account_disabled, got %+v", loginOut)
	}
}

func TestSiteHomeExamplesFromSettings(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{QuotaEnabled: true, Quota: sqlitestore.DefaultQuotaConfig()}, nil)
	w := api.do(httptest.NewRequest("GET", "/api/site", nil), 200)
	var body map[string]any
	noError(t, json.Unmarshal(w.Body.Bytes(), &body))
	if val, ok := body["home_examples"]; !ok || val != nil {
		t.Fatalf("default home_examples should be null, got %+v", body)
	}

	noError(t, api.db.SetSiteSetting("home_examples", json.RawMessage(`[{"title":"极简记账","prompt":"做一个极简记账应用"}]`), "usr_admin"))
	w2 := api.do(httptest.NewRequest("GET", "/api/site", nil), 200)
	var body2 map[string]any
	noError(t, json.Unmarshal(w2.Body.Bytes(), &body2))
	examples, ok := body2["home_examples"].([]any)
	if !ok || len(examples) != 1 || examples[0].(map[string]any)["title"] != "极简记账" {
		t.Fatalf("configured home_examples = %+v", body2["home_examples"])
	}
}
