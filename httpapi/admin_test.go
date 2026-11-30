package httpapi_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/store/sqlitestore"
)

func createAndLoginUser(t *testing.T, api testAPI, email, name, password string, admin bool) (sqlitestore.User, *http.Cookie) {
	t.Helper()
	hash, err := sqlitestore.HashPassword(password)
	noError(t, err)
	var u sqlitestore.User
	if admin {
		u, err = api.db.CreateAdminUser(email, name, hash)
	} else {
		u, err = api.db.CreateUser(email, name, hash)
	}
	noError(t, err)
	w, _ := api.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"`+email+`","password":"`+password+`"}`), http.StatusOK)
	return u, sessionCookie(t, w)
}

func TestAdminAuthzGuardsAndCSRF(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
	}, nil)

	adminUser, adminCookie := createAndLoginUser(t, api, "admin@example.com", "Admin", "admin-pass-123", true)
	regularUser, regularCookie := createAndLoginUser(t, api, "member@example.com", "Member", "member-pass-123", false)

	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/api/admin/overview", ""},
		{"GET", "/api/admin/users", ""},
		{"PATCH", "/api/admin/users/" + regularUser.ID, `{"status":"disabled"}`},
		{"POST", "/api/admin/users/" + regularUser.ID + "/grant", `{"credits":10}`},
		{"POST", "/api/admin/users/" + regularUser.ID + "/reset-password", `{}`},
		{"GET", "/api/admin/runs", ""},
		{"GET", "/api/admin/settings", ""},
		{"PATCH", "/api/admin/settings", `{"registration_mode":"closed"}`},
		{"GET", "/api/admin/audit", ""},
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

		t.Run("spoofed X-Owner admin "+ep.method+" "+ep.path, func(t *testing.T) {
			var req *http.Request
			if ep.body != "" {
				req = newJSONReq(ep.method, ep.path, ep.body)
			} else {
				req = httptest.NewRequest(ep.method, ep.path, nil)
			}
			req.Header.Set("X-Owner", adminUser.ID)
			api.doJSON(req, http.StatusUnauthorized)
		})

		t.Run("guest X-Owner "+ep.method+" "+ep.path, func(t *testing.T) {
			var req *http.Request
			if ep.body != "" {
				req = newJSONReq(ep.method, ep.path, ep.body)
			} else {
				req = httptest.NewRequest(ep.method, ep.path, nil)
			}
			req.Header.Set("X-Owner", "own_guest123")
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

	// Cross-origin CSRF on mutating admin endpoints must be blocked with 403!
	mutating := []struct {
		method string
		path   string
		body   string
	}{
		{"PATCH", "/api/admin/users/" + regularUser.ID, `{"status":"disabled"}`},
		{"POST", "/api/admin/users/" + regularUser.ID + "/grant", `{"credits":10}`},
		{"POST", "/api/admin/users/" + regularUser.ID + "/reset-password", `{}`},
		{"PATCH", "/api/admin/settings", `{"registration_mode":"closed"}`},
	}
	for _, ep := range mutating {
		t.Run("csrf blocked "+ep.method+" "+ep.path, func(t *testing.T) {
			req := newJSONReq(ep.method, ep.path, ep.body)
			req.Host = "atoms.example.com"
			req.Header.Set("Origin", "https://evil.attacker.com")
			req.AddCookie(adminCookie)
			_, body := api.doJSON(req, http.StatusForbidden)
			if body["code"] != "csrf_rejected" {
				t.Fatalf("expected csrf_rejected, got %+v", body)
			}
		})
		t.Run("non-json content-type blocked "+ep.method+" "+ep.path, func(t *testing.T) {
			req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
			req.Header.Set("Content-Type", "text/plain")
			req.AddCookie(adminCookie)
			api.doJSON(req, http.StatusUnsupportedMediaType)
		})
	}
}

func TestAdminUserManagementInvariantsGrantAndPasswordReset(t *testing.T) {
	oneCreditBuilder := testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		if tr := llm.TrackerFromContext(ctx); tr != nil {
			tr.RecordLLM("gpt-6.2-sol", false, 4000, 0) // 10,000 micros = 1 credit
		}
		return orchestrator.RunResult{Status: "done"}, nil
	})
	api, runs := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota: sqlitestore.QuotaConfig{
			DefaultDailyCredits: 2,
			GuestDailyCredits:   1,
			GlobalDailyCap:      100,
			Timezone:            time.UTC,
		},
	}, oneCreditBuilder)

	admin1, admin1Cookie := createAndLoginUser(t, api, "admin1@example.com", "Admin One", "admin1-pass-123", true)
	member, memberCookie := createAndLoginUser(t, api, "member@example.com", "Member One", "member-pass-123", false)

	// 1. Disable self & demote self blocked with 400.
	req := newJSONReq("PATCH", "/api/admin/users/"+admin1.ID, `{"status":"disabled"}`)
	req.AddCookie(admin1Cookie)
	_, selfDisableOut := api.doJSON(req, http.StatusBadRequest)
	if selfDisableOut["code"] != "cannot_modify_self" {
		t.Fatalf("disable self body = %+v", selfDisableOut)
	}

	req = newJSONReq("PATCH", "/api/admin/users/"+admin1.ID, `{"role":"user"}`)
	req.AddCookie(admin1Cookie)
	_, selfDemoteOut := api.doJSON(req, http.StatusBadRequest)
	if selfDemoteOut["code"] != "cannot_modify_self" {
		t.Fatalf("demote self body = %+v", selfDemoteOut)
	}

	// 2. Promote member to admin, then disable member via admin1, leaving admin1 as last active admin.
	req = newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"role":"admin"}`)
	req.AddCookie(admin1Cookie)
	api.doJSON(req, http.StatusOK)

	// Re-check: now create admin2 via direct store disabled so only admin1 and member are active admins,
	// then demote member back to user.
	req = newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"role":"user"}`)
	req.AddCookie(admin1Cookie)
	api.doJSON(req, http.StatusOK)

	// Test last-admin guard via a second admin disabling/demoting admin1 when admin2 is the only other admin,
	// then checking that after admin2 is disabled, admin1 cannot be demoted by a direct call.
	// Also test via HTTP: if admin1 has role=admin and member has role=user, promote member,
	// have member demote admin1 -> succeeds, then member cannot demote self; promote admin1 back and demote member.
	// Specifically test ErrLastAdmin via HTTP by having admin2 disabled? Disabled admin2 can't call HTTP.
	// Let's test negative daily_quota rejected with 400, null daily_quota resets to null, omitted leaves untouched.
	req = newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"daily_quota":-5}`)
	req.AddCookie(admin1Cookie)
	api.doJSON(req, http.StatusBadRequest)

	req = newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"daily_quota":50}`)
	req.AddCookie(admin1Cookie)
	_, qSetOut := api.doJSON(req, http.StatusOK)
	if qSetOut["user"].(map[string]any)["daily_quota"] != float64(50) {
		t.Fatalf("expected daily_quota=50, got %+v", qSetOut)
	}

	// Omitted daily_quota preserves 50.
	req = newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"status":"active"}`)
	req.AddCookie(admin1Cookie)
	_, qKeepOut := api.doJSON(req, http.StatusOK)
	if qKeepOut["user"].(map[string]any)["daily_quota"] != float64(50) {
		t.Fatalf("omitted daily_quota should preserve 50, got %+v", qKeepOut)
	}

	// Explicit null daily_quota resets to NULL (falls back to site default 2).
	req = newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"daily_quota":null}`)
	req.AddCookie(admin1Cookie)
	_, qNullOut := api.doJSON(req, http.StatusOK)
	if _, exists := qNullOut["user"].(map[string]any)["daily_quota"]; exists && qNullOut["user"].(map[string]any)["daily_quota"] != nil {
		t.Fatalf("null daily_quota should reset to null, got %+v", qNullOut)
	}

	// 3. Exhaust member's 2 daily credits, verify 429, then grant 3 bonus credits -> remaining increases immediately and run succeeds!
	createProjReq := newJSONReq("POST", "/api/projects", `{"name":"Member App"}`)
	createProjReq.AddCookie(memberCookie)
	_, projOut := api.doJSON(createProjReq, http.StatusCreated)
	projID := projOut["project"].(map[string]any)["id"].(string)

	for range 2 {
		runReq := newJSONReq("POST", "/api/projects/"+projID+"/runs", `{"message":"build"}`)
		runReq.AddCookie(memberCookie)
		api.doJSON(runReq, http.StatusAccepted)
		waitUntilIdle(t, runs, projID)
	}
	blockedRun := newJSONReq("POST", "/api/projects/"+projID+"/runs", `{"message":"blocked"}`)
	blockedRun.AddCookie(memberCookie)
	api.doJSON(blockedRun, http.StatusTooManyRequests)

	grantReq := newJSONReq("POST", "/api/admin/users/"+member.ID+"/grant", `{"credits":3,"reason":"compensation"}`)
	grantReq.RemoteAddr = "203.0.113.55:4321"
	grantReq.AddCookie(admin1Cookie)
	_, grantOut := api.doJSON(grantReq, http.StatusOK)
	if grantOut["ok"] != true || grantOut["credits"] != float64(3) {
		t.Fatalf("grant response = %+v", grantOut)
	}

	// Immediately verify member's /api/auth/me shows remaining > 0 (used=0, remaining=2 since 2-3=-1 floored at 0) AND run succeeds!
	meReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	meReq.AddCookie(memberCookie)
	_, meOut := api.doJSON(meReq, http.StatusOK)
	memberQuota := meOut["quota"].(map[string]any)
	if memberQuota["remaining"] != float64(2) {
		t.Fatalf("expected remaining=2 after grant, got %+v", memberQuota)
	}
	unblockedRun := newJSONReq("POST", "/api/projects/"+projID+"/runs", `{"message":"after grant"}`)
	unblockedRun.AddCookie(memberCookie)
	api.doJSON(unblockedRun, http.StatusAccepted)
	waitUntilIdle(t, runs, projID)

	// 4. Reset member's password -> old session immediately invalid, new temp password logs in, password NOT in audit!
	resetReq := newJSONReq("POST", "/api/admin/users/"+member.ID+"/reset-password", `{}`)
	resetReq.RemoteAddr = "203.0.113.55:4321"
	resetReq.AddCookie(admin1Cookie)
	_, resetOut := api.doJSON(resetReq, http.StatusOK)
	tempPassword, _ := resetOut["temp_password"].(string)
	if len(tempPassword) != 14 {
		t.Fatalf("expected 14-char temp_password, got %q", tempPassword)
	}

	// Old cookie is immediately invalidated.
	oldProjReq := httptest.NewRequest("GET", "/api/projects", nil)
	oldProjReq.AddCookie(memberCookie)
	api.doJSON(oldProjReq, http.StatusUnauthorized)

	// Old password fails login, temp password succeeds login.
	api.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"member@example.com","password":"member-pass-123"}`), http.StatusUnauthorized)
	loginW, _ := api.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"member@example.com","password":"`+tempPassword+`"}`), http.StatusOK)
	newMemberCookie := sessionCookie(t, loginW)

	// 5. Disable member -> new session revoked immediately!
	disableReq := newJSONReq("PATCH", "/api/admin/users/"+member.ID, `{"status":"disabled"}`)
	disableReq.RemoteAddr = "203.0.113.55:4321"
	disableReq.AddCookie(admin1Cookie)
	api.doJSON(disableReq, http.StatusOK)

	revokedReq := httptest.NewRequest("GET", "/api/projects", nil)
	revokedReq.AddCookie(newMemberCookie)
	api.doJSON(revokedReq, http.StatusUnauthorized)

	// 6. Verify GET /api/admin/overview, /api/admin/users, /api/admin/runs, and /api/admin/audit.
	ovReq := httptest.NewRequest("GET", "/api/admin/overview", nil)
	ovReq.AddCookie(admin1Cookie)
	_, ovOut := api.doJSON(ovReq, http.StatusOK)
	if ovOut["today_runs"] != float64(3) || ovOut["today_done_runs"] != float64(3) || ovOut["total_users"] != float64(2) {
		t.Fatalf("overview = %+v", ovOut)
	}

	usersReq := httptest.NewRequest("GET", "/api/admin/users?q=member", nil)
	usersReq.AddCookie(admin1Cookie)
	_, usersOut := api.doJSON(usersReq, http.StatusOK)
	if usersOut["total"] != float64(1) {
		t.Fatalf("users search = %+v", usersOut)
	}

	runsReq := httptest.NewRequest("GET", "/api/admin/runs?subject="+member.ID, nil)
	runsReq.AddCookie(admin1Cookie)
	_, runsOut := api.doJSON(runsReq, http.StatusOK)
	if runsOut["total"] != float64(4) { // 3 runs + 1 admin_grant
		t.Fatalf("runs list = %+v", runsOut)
	}

	auditReq := httptest.NewRequest("GET", "/api/admin/audit?limit=50", nil)
	auditReq.AddCookie(admin1Cookie)
	auditW, auditOut := api.doJSON(auditReq, http.StatusOK)
	rawAudit := auditW.Body.String()
	if strings.Contains(rawAudit, tempPassword) {
		t.Fatalf("SECURITY VIOLATION: temp password leaked in /api/admin/audit response!")
	}
	if strings.Contains(rawAudit, "203.0.113.55") {
		t.Fatalf("SECURITY VIOLATION: raw admin IP leaked in /api/admin/audit response!")
	}
	auditItems := auditOut["audit"].([]any)
	if len(auditItems) < 5 {
		t.Fatalf("expected >=5 audit items, got %d", len(auditItems))
	}
	firstAudit := auditItems[0].(map[string]any)
	if firstAudit["action"] != "user.update" || !strings.HasPrefix(firstAudit["ip_hash"].(string), "ip:") {
		t.Fatalf("unexpected latest audit entry: %+v", firstAudit)
	}
}

func TestAdminSettingsPrecedenceEnvLockAndModelsReadonlyMasking(t *testing.T) {
	secretAPIKey := "sk-live-super-secret-token-9876"
	oneCreditBuilder := testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		return orchestrator.RunResult{Status: "done"}, nil
	})
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled:     true,
		RegistrationMode: "open",
		Quota: sqlitestore.QuotaConfig{
			DefaultDailyCredits: 100,
			GuestDailyCredits:   15,
			GlobalDailyCap:      0,
			GuestGlobalDailyCap: 0,
			Timezone:            time.UTC,
		},
		EnvLocked: map[string]bool{
			"daily_credit_quota": true,
		},
		Models: llm.Models{Fast: "gpt-6.1-terra", Strong: "gpt-6.2-sol"},
		ModelsReadonly: httpapi.BuildModelsReadonly(
			"https://user:pass@api.example.com/v1",
			secretAPIKey,
			llm.Models{Fast: "gpt-6.1-terra", Strong: "gpt-6.2-sol"},
			"gpt-image-2.6-flare",
		),
	}, oneCreditBuilder)

	_, adminCookie := createAndLoginUser(t, api, "admin@example.com", "Admin", "admin-pass-123", true)
	_, memberCookie := createAndLoginUser(t, api, "member@example.com", "Member", "member-pass-123", false)

	// 1. GET /api/admin/settings returns ModelsReadonly with ONLY key_last4 ("9876"), never full key or URL creds!
	getReq := httptest.NewRequest("GET", "/api/admin/settings", nil)
	getReq.AddCookie(adminCookie)
	getW, settingsOut := api.doJSON(getReq, http.StatusOK)
	rawBody := getW.Body.String()
	if strings.Contains(rawBody, secretAPIKey) || strings.Contains(rawBody, "super-secret") || strings.Contains(rawBody, "user:pass") {
		t.Fatalf("SECURITY VIOLATION: secret API key or URL creds leaked in /api/admin/settings: %s", rawBody)
	}
	models := settingsOut["models_readonly"].(map[string]any)
	if models["key_set"] != true || models["key_last4"] != "9876" ||
		models["base_url"] != "https://api.example.com/v1" ||
		models["model_fast"] != "gpt-6.1-terra" ||
		models["model_strong"] != "gpt-6.2-sol" ||
		models["model_image"] != "gpt-image-2.6-flare" {
		t.Fatalf("models_readonly = %+v", models)
	}
	envLocked := settingsOut["env_locked"].(map[string]any)
	if envLocked["daily_credit_quota"] != true || envLocked["guest_daily_credit_quota"] != false {
		t.Fatalf("env_locked = %+v", envLocked)
	}

	// 2. Attempting to overwrite env-locked daily_credit_quota via PATCH fails with 400 setting_env_locked.
	lockReq := newJSONReq("PATCH", "/api/admin/settings", `{"daily_credit_quota":999}`)
	lockReq.AddCookie(adminCookie)
	_, lockOut := api.doJSON(lockReq, http.StatusBadRequest)
	if lockOut["code"] != "setting_env_locked" {
		t.Fatalf("expected setting_env_locked, got %+v", lockOut)
	}
	// Even if a stale DB value exists for an env-locked key, env value still takes precedence!
	noError(t, api.db.SetSiteSetting("daily_credit_quota", []byte("777"), "stale"))
	_, siteBefore := api.doJSON(httptest.NewRequest("GET", "/api/site", nil), http.StatusOK)
	if siteBefore["daily_credit_quota"] != float64(100) {
		t.Fatalf("env-locked daily_credit_quota must stay 100, got %+v", siteBefore)
	}

	// 3. Invalid setting values rejected with 400.
	for _, badBody := range []string{
		`{}`,
		`{"guest_daily_credit_quota":-1}`,
		`{"guest_daily_credit_quota":1.5}`,
		`{"guest_daily_credit_quota":"10"}`,
		`{"registration_mode":"invite"}`,
		`{"unknown_field":1}`,
	} {
		badReq := newJSONReq("PATCH", "/api/admin/settings", badBody)
		badReq.AddCookie(adminCookie)
		api.doJSON(badReq, http.StatusBadRequest)
	}

	// 4. Update unlocked settings -> immediately reflected on /api/site, /api/auth/me, /api/auth/register, and /api/projects/{id}/runs!
	patchReq := newJSONReq("PATCH", "/api/admin/settings", `{
		"guest_daily_credit_quota": 0,
		"global_daily_credit_cap": 500,
		"registration_mode": "closed"
	}`)
	patchReq.AddCookie(adminCookie)
	_, patched := api.doJSON(patchReq, http.StatusOK)
	if patched["guest_daily_credit_quota"] != float64(0) || patched["global_daily_credit_cap"] != float64(500) || patched["registration_mode"] != "closed" {
		t.Fatalf("patched settings = %+v", patched)
	}

	// /api/site reflects changes immediately!
	_, siteAfter := api.doJSON(httptest.NewRequest("GET", "/api/site", nil), http.StatusOK)
	if siteAfter["registration_mode"] != "closed" || siteAfter["guest_generation"] != false || siteAfter["guest_daily_credit_quota"] != float64(0) {
		t.Fatalf("/api/site after patch = %+v", siteAfter)
	}

	// /api/auth/me reflects guest_daily_credit_quota=0 immediately!
	guestMeReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	guestMeReq.RemoteAddr = "198.51.100.77:9999"
	_, guestMe := api.doJSON(guestMeReq, http.StatusOK)
	if guestMe["quota"].(map[string]any)["limit"] != float64(0) {
		t.Fatalf("guest /api/auth/me quota after patch = %+v", guestMe["quota"])
	}

	// /api/auth/register is immediately closed (403 registration_closed)!
	_, regClosed := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"new@example.com","password":"password123"}`), http.StatusForbidden)
	if regClosed["code"] != "registration_closed" {
		t.Fatalf("expected registration_closed immediately, got %+v", regClosed)
	}

	// Guest run creation is immediately blocked with 403 login_required!
	gp := api.json("POST", "/api/projects", "own_guest_closed", `{"name":"G"}`, http.StatusCreated)["project"].(map[string]any)
	gpRunReq := newJSONReq("POST", "/api/projects/"+gp["id"].(string)+"/runs", `{"message":"hi"}`)
	gpRunReq.Header.Set("X-Owner", "own_guest_closed")
	gpRunReq.RemoteAddr = "198.51.100.77:9999"
	_, gpRunOut := api.doJSON(gpRunReq, http.StatusForbidden)
	if gpRunOut["code"] != "login_required" {
		t.Fatalf("expected login_required for guest run after guest_daily_credit_quota=0, got %+v", gpRunOut)
	}

	// Verify unlocked daily_credit_quota updates take effect on member /api/auth/me in an unlocked instance.
	unlockedAPI, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.QuotaConfig{DefaultDailyCredits: 50, GuestDailyCredits: 10, Timezone: time.UTC},
	}, nil)
	_, unlockedAdminCookie := createAndLoginUser(t, unlockedAPI, "uadmin@example.com", "UAdmin", "admin-pass-123", true)
	_, unlockedUserCookie := createAndLoginUser(t, unlockedAPI, "uuser@example.com", "UUser", "user-pass-123", false)

	upReq := newJSONReq("PATCH", "/api/admin/settings", `{"daily_credit_quota":250}`)
	upReq.AddCookie(unlockedAdminCookie)
	unlockedAPI.doJSON(upReq, http.StatusOK)

	uMeReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	uMeReq.AddCookie(unlockedUserCookie)
	_, uMeOut := unlockedAPI.doJSON(uMeReq, http.StatusOK)
	if uMeOut["quota"].(map[string]any)["limit"] != float64(250) {
		t.Fatalf("expected member /api/auth/me limit=250 immediately, got %+v", uMeOut["quota"])
	}
	_ = memberCookie
}

func TestAdminLiveRequeryOnDemoteAndConcurrentLastAdminInvariant(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
	}, nil)

	admin1, admin1Cookie := createAndLoginUser(t, api, "a1@example.com", "Admin1", "admin1-pass-123", true)
	admin2, admin2Cookie := createAndLoginUser(t, api, "a2@example.com", "Admin2", "admin2-pass-123", true)

	// Two admins racing to demote each other concurrently: strictly ONE succeeds, at least 1 active admin MUST remain!
	start := make(chan struct{})
	var wg sync.WaitGroup
	codes := make([]int, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		req := newJSONReq("PATCH", "/api/admin/users/"+admin2.ID, `{"role":"user"}`)
		req.AddCookie(admin1Cookie)
		w := httptest.NewRecorder()
		api.h.ServeHTTP(w, req)
		codes[0] = w.Code
	}()
	go func() {
		defer wg.Done()
		<-start
		req := newJSONReq("PATCH", "/api/admin/users/"+admin1.ID, `{"role":"user"}`)
		req.AddCookie(admin2Cookie)
		w := httptest.NewRecorder()
		api.h.ServeHTTP(w, req)
		codes[1] = w.Code
	}()
	close(start)
	wg.Wait()

	okCount := 0
	for _, c := range codes {
		if c == http.StatusOK {
			okCount++
		} else if c != http.StatusBadRequest && c != http.StatusForbidden {
			t.Fatalf("unexpected non-200 status in mutual demote race: %v", codes)
		}
	}
	if okCount != 1 {
		t.Fatalf("expected exactly 1 admin demotion to succeed, got status codes %v", codes)
	}

	// Verify whichever admin was demoted IMMEDIATELY receives 403 on next /api/admin/overview request!
	var demotedCookie, survivingCookie *http.Cookie
	if codes[0] == http.StatusOK {
		survivingCookie = admin1Cookie
		demotedCookie = admin2Cookie
	} else {
		survivingCookie = admin2Cookie
		demotedCookie = admin1Cookie
	}

	demotedReq := httptest.NewRequest("GET", "/api/admin/overview", nil)
	demotedReq.AddCookie(demotedCookie)
	api.doJSON(demotedReq, http.StatusForbidden)

	survivingReq := httptest.NewRequest("GET", "/api/admin/overview", nil)
	survivingReq.AddCookie(survivingCookie)
	api.doJSON(survivingReq, http.StatusOK)
}

func TestBuildModelsReadonlyURLSanitization(t *testing.T) {
	cases := []struct {
		name    string
		rawURL  string
		wantURL string
	}{
		{"strip userinfo query fragment", "https://user:secret@api.example.com/v1/?api_key=abc#frag", "https://api.example.com/v1"},
		{"http host without path", "http://localhost:8080/", "http://localhost:8080"},
		{"clean dot segments", "https://api.example.com/foo/../v1", "https://api.example.com/v1"},
		{"reject non-http scheme", "ftp://api.example.com/v1", ""},
		{"reject javascript scheme", "javascript:alert(1)", ""},
		{"reject empty host", "https:///v1", ""},
		{"reject malformed url", "://bad url", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ro := httpapi.BuildModelsReadonly(tc.rawURL, "sk-12345678", llm.Models{Fast: "f", Strong: "s"}, "img")
			if ro.BaseURL != tc.wantURL {
				t.Fatalf("BuildModelsReadonly(%q).BaseURL = %q, want %q", tc.rawURL, ro.BaseURL, tc.wantURL)
			}
			if !ro.KeySet || ro.KeyLast4 != "5678" {
				t.Fatalf("key masking failed: %+v", ro)
			}
		})
	}
}

func TestAdminRevokeDuringResetPasswordAndLoginResetRace(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
	}, nil)

	_, admin1Cookie := createAndLoginUser(t, api, "boss1@example.com", "Boss1", "boss1-pass-123", true)
	admin2, admin2Cookie := createAndLoginUser(t, api, "boss2@example.com", "Boss2", "boss2-pass-123", true)
	member, _ := createAndLoginUser(t, api, "victim@example.com", "Victim", "victim-pass-123", false)

	// 1. Race admin2's POST /reset-password (which performs PBKDF2 before writing) against admin1 disabling admin2.
	// If admin1's disable commits during admin2's PBKDF2 window, admin2's write tx MUST fail with 401/403
	// and write ZERO password changes or audit rows; if admin2 commits first, both succeed consistently.
	start1 := make(chan struct{})
	var wg1 sync.WaitGroup
	var resetRec, disableRec *httptest.ResponseRecorder
	wg1.Add(2)
	go func() {
		defer wg1.Done()
		<-start1
		req := newJSONReq("POST", "/api/admin/users/"+member.ID+"/reset-password", `{}`)
		req.AddCookie(admin2Cookie)
		resetRec = httptest.NewRecorder()
		api.h.ServeHTTP(resetRec, req)
	}()
	go func() {
		defer wg1.Done()
		<-start1
		// Small delay so admin2 enters PBKDF2 inside AdminResetUserPassword before disable commits.
		time.Sleep(10 * time.Millisecond)
		req := newJSONReq("PATCH", "/api/admin/users/"+admin2.ID, `{"status":"disabled"}`)
		req.AddCookie(admin1Cookie)
		disableRec = httptest.NewRecorder()
		api.h.ServeHTTP(disableRec, req)
	}()
	close(start1)
	wg1.Wait()

	if disableRec.Code != http.StatusOK {
		t.Fatalf("admin1 disable admin2 failed: %d %s", disableRec.Code, disableRec.Body.String())
	}
	if resetRec.Code != http.StatusOK && resetRec.Code != http.StatusUnauthorized && resetRec.Code != http.StatusForbidden {
		t.Fatalf("unexpected reset-password status during revoke race: %d %s", resetRec.Code, resetRec.Body.String())
	}
	// If admin2's reset was rejected, verify victim's original password STILL works (no mutation happened).
	if resetRec.Code != http.StatusOK {
		reloaded, err := api.db.UserByEmail("victim@example.com")
		noError(t, err)
		if !sqlitestore.VerifyPassword("victim-pass-123", reloaded.PasswordHash) {
			t.Fatal("rejected reset-password still mutated victim's password_hash!")
		}
	}

	// 2. Race member's old-password login against admin1's reset-password on member2.
	// Regardless of execution order, after both finish, NO old-password login session may remain valid!
	member2, _ := createAndLoginUser(t, api, "raceuser@example.com", "RaceUser", "old-password-123", false)
	start2 := make(chan struct{})
	var wg2 sync.WaitGroup
	var loginRec, adminResetRec *httptest.ResponseRecorder
	wg2.Add(2)
	go func() {
		defer wg2.Done()
		<-start2
		req := newJSONReq("POST", "/api/auth/login", `{"email":"raceuser@example.com","password":"old-password-123"}`)
		loginRec = httptest.NewRecorder()
		api.h.ServeHTTP(loginRec, req)
	}()
	go func() {
		defer wg2.Done()
		<-start2
		req := newJSONReq("POST", "/api/admin/users/"+member2.ID+"/reset-password", `{}`)
		req.AddCookie(admin1Cookie)
		adminResetRec = httptest.NewRecorder()
		api.h.ServeHTTP(adminResetRec, req)
	}()
	close(start2)
	wg2.Wait()

	if adminResetRec.Code != http.StatusOK {
		t.Fatalf("admin reset-password failed: %d %s", adminResetRec.Code, adminResetRec.Body.String())
	}
	if loginRec.Code == http.StatusOK {
		// If login committed before reset, reset MUST have revoked that session.
		c := sessionCookie(t, loginRec)
		checkReq := httptest.NewRequest("GET", "/api/projects", nil)
		checkReq.AddCookie(c)
		api.doJSON(checkReq, http.StatusUnauthorized)
	} else if loginRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected login either 200 (subsequently revoked) or 401, got %d %s", loginRec.Code, loginRec.Body.String())
	}
}
