package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/store/sqlitestore"
)

func (api testAPI) do(req *http.Request, wantStatus int) *httptest.ResponseRecorder {
	api.t.Helper()
	w := httptest.NewRecorder()
	api.h.ServeHTTP(w, req)
	if w.Code != wantStatus {
		api.t.Fatalf("%s %s: status %d, want %d, body %s", req.Method, req.URL.RequestURI(), w.Code, wantStatus, w.Body.String())
	}
	return w
}

func (api testAPI) doJSON(req *http.Request, wantStatus int) (*httptest.ResponseRecorder, map[string]any) {
	api.t.Helper()
	w := api.do(req, wantStatus)
	var out map[string]any
	noError(api.t, json.Unmarshal(w.Body.Bytes(), &out))
	return w, out
}

func newJSONReq(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func sessionCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "appkitchen_session" {
			return c
		}
	}
	t.Fatalf("missing appkitchen_session cookie in %v", w.Result().Cookies())
	return nil
}

func TestAuthRegisterLoginMeClaimLogout(t *testing.T) {
	api := newTestAPI(t, nil)

	// Guest creates 2 projects before signing up.
	guest := "own_guest12345678"
	api.json("POST", "/api/projects", guest, `{"name":"游客应用A"}`, 201)
	api.json("POST", "/api/projects", guest, `{"name":"游客应用B"}`, 201)
	api.json("POST", "/api/projects", "alice", `{"name":"非游客前缀项目"}`, 201)

	// GET /api/auth/me while logged out reports user: null and guest_project_count only for own_ prefix.
	req := httptest.NewRequest("GET", "/api/auth/me", nil)
	req.Header.Set("X-Owner", guest)
	_, me := api.doJSON(req, 200)
	if me["user"] != nil || me["guest_project_count"] != float64(2) {
		t.Fatalf("logged-out /api/auth/me = %+v", me)
	}
	req = httptest.NewRequest("GET", "/api/auth/me", nil)
	req.Header.Set("X-Owner", "alice")
	_, meNonGuest := api.doJSON(req, 200)
	if meNonGuest["user"] != nil || meNonGuest["guest_project_count"] != float64(0) {
		t.Fatalf("non-guest X-Owner /api/auth/me = %+v", meNonGuest)
	}

	// Register validation errors.
	_, badEmail := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"not-an-email","password":"password123"}`), 400)
	if badEmail["code"] != "invalid_email" {
		t.Fatalf("expected invalid_email, got %+v", badEmail)
	}
	_, weakPass := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"u@example.com","password":"short"}`), 400)
	if weakPass["code"] != "weak_password" {
		t.Fatalf("expected weak_password, got %+v", weakPass)
	}
	longName := strings.Repeat("字", 41)
	_, badName := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"u@example.com","password":"password123","name":"`+longName+`"}`), 400)
	if badName["code"] != "invalid_name" {
		t.Fatalf("expected invalid_name, got %+v", badName)
	}

	// Register without claim_guest and without name (defaults from email local part).
	regReq := newJSONReq("POST", "/api/auth/register", `{"email":"  Alice@Example.com ","password":"password123"}`)
	regReq.Header.Set("X-Owner", guest)
	regW, regBody := api.doJSON(regReq, 201)
	regCookie := sessionCookie(t, regW)
	if !regCookie.HttpOnly || regCookie.SameSite != http.SameSiteLaxMode || regCookie.Path != "/" || regCookie.MaxAge != 30*86400 || regCookie.Secure {
		t.Fatalf("unexpected cookie attributes: %+v", regCookie)
	}
	user := regBody["user"].(map[string]any)
	if !strings.HasPrefix(user["id"].(string), "usr_") || user["email"] != "alice@example.com" || user["name"] != "alice" || user["created_at"] == "" {
		t.Fatalf("unexpected registered user: %+v", user)
	}
	if regBody["claimed_projects"] != float64(0) {
		t.Fatalf("expected 0 claimed projects, got %+v", regBody)
	}

	// Duplicate email returns 409 email_taken.
	_, dup := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"alice@example.com","password":"password123"}`), 409)
	if dup["code"] != "email_taken" {
		t.Fatalf("expected email_taken, got %+v", dup)
	}

	// Logged-in /api/auth/me returns user + remaining guest_project_count.
	meReq := httptest.NewRequest("GET", "/api/auth/me", nil)
	meReq.AddCookie(regCookie)
	meReq.Header.Set("X-Owner", guest)
	_, meAuthed := api.doJSON(meReq, 200)
	if meAuthed["user"].(map[string]any)["id"] != user["id"] || meAuthed["guest_project_count"] != float64(2) {
		t.Fatalf("authed /api/auth/me = %+v", meAuthed)
	}

	// POST /api/auth/claim rejects unauthenticated and non-own_ headers.
	api.doJSON(httptest.NewRequest("POST", "/api/auth/claim", strings.NewReader(`{}`)), 401)
	badClaimReq := httptest.NewRequest("POST", "/api/auth/claim", strings.NewReader(`{}`))
	badClaimReq.AddCookie(regCookie)
	badClaimReq.Header.Set("X-Owner", "alice")
	api.doJSON(badClaimReq, 400)

	// POST /api/auth/claim migrates guest projects into logged-in account.
	claimReq := httptest.NewRequest("POST", "/api/auth/claim", strings.NewReader(`{}`))
	claimReq.AddCookie(regCookie)
	claimReq.Header.Set("X-Owner", guest)
	_, claimed := api.doJSON(claimReq, 200)
	if claimed["claimed_projects"] != float64(2) {
		t.Fatalf("claim response = %+v", claimed)
	}
	listReq := httptest.NewRequest("GET", "/api/projects", nil)
	listReq.AddCookie(regCookie)
	_, authedList := api.doJSON(listReq, 200)
	if len(authedList["projects"].([]any)) != 2 {
		t.Fatalf("expected 2 claimed projects in user list, got %+v", authedList)
	}

	// Logout clears session cookie and revokes server-side session.
	logoutReq := httptest.NewRequest("POST", "/api/auth/logout", strings.NewReader(`{}`))
	logoutReq.AddCookie(regCookie)
	logoutW, logoutBody := api.doJSON(logoutReq, 200)
	if logoutBody["ok"] != true {
		t.Fatalf("logout body = %+v", logoutBody)
	}
	cleared := sessionCookie(t, logoutW)
	if cleared.MaxAge != -1 || cleared.Value != "" {
		t.Fatalf("expected cleared cookie, got %+v", cleared)
	}
	// Old cookie is no longer valid.
	staleMe := httptest.NewRequest("GET", "/api/auth/me", nil)
	staleMe.AddCookie(regCookie)
	_, staleBody := api.doJSON(staleMe, 200)
	if staleBody["user"] != nil {
		t.Fatalf("revoked cookie still authenticated: %+v", staleBody)
	}

	// Uniform 401 for unknown email, wrong password, and oversized (>128B) password.
	_, unknownEmail := api.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"missing@example.com","password":"password123"}`), 401)
	_, wrongPass := api.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"alice@example.com","password":"wrongpassword"}`), 401)
	_, hugePass := api.doJSON(newJSONReq("POST", "/api/auth/login", `{"email":"alice@example.com","password":"`+strings.Repeat("a", 129)+`"}`), 401)
	if unknownEmail["code"] != "invalid_credentials" || wrongPass["code"] != "invalid_credentials" || hugePass["code"] != "invalid_credentials" ||
		unknownEmail["error"] != wrongPass["error"] || unknownEmail["error"] != hugePass["error"] || unknownEmail["error"] != "邮箱或密码不正确" {
		t.Fatalf("non-uniform 401: unknown=%+v wrong=%+v huge=%+v", unknownEmail, wrongPass, hugePass)
	}

	// Login with claim_guest: true migrates new guest projects on login.
	guest2 := "own_secondguest99"
	api.json("POST", "/api/projects", guest2, `{"name":"游客应用C"}`, 201)
	loginReq := newJSONReq("POST", "/api/auth/login", `{"email":"ALICE@example.com","password":"password123","claim_guest":true}`)
	loginReq.Header.Set("X-Owner", guest2)
	loginW, loginBody := api.doJSON(loginReq, 200)
	if loginBody["claimed_projects"] != float64(1) || loginBody["user"].(map[string]any)["id"] != user["id"] {
		t.Fatalf("login with claim_guest = %+v", loginBody)
	}
	loginCookie := sessionCookie(t, loginW)
	listReq2 := httptest.NewRequest("GET", "/api/projects", nil)
	listReq2.AddCookie(loginCookie)
	_, authedList2 := api.doJSON(listReq2, 200)
	if len(authedList2["projects"].([]any)) != 3 {
		t.Fatalf("expected 3 projects after login claim, got %+v", authedList2)
	}

	// Register with claim_guest: true migrates projects atomically on signup.
	guest3 := "own_thirdguest777"
	api.json("POST", "/api/projects", guest3, `{"name":"注册即认领"}`, 201)
	regClaimReq := newJSONReq("POST", "/api/auth/register", `{"email":"bob@example.com","password":"password123","name":"Bob","claim_guest":true}`)
	regClaimReq.Header.Set("X-Owner", guest3)
	regClaimReq.Header.Set("X-Forwarded-Proto", "https")
	regClaimW, regClaimBody := api.doJSON(regClaimReq, 201)
	if regClaimBody["claimed_projects"] != float64(1) || regClaimBody["user"].(map[string]any)["name"] != "Bob" {
		t.Fatalf("register with claim_guest = %+v", regClaimBody)
	}
	if !sessionCookie(t, regClaimW).Secure {
		t.Fatal("expected Secure cookie when X-Forwarded-Proto is https")
	}
}

func TestCookieAuthProjectLifecycleSSEAndCSRF(t *testing.T) {
	apiWithRunner := newTestAPI(t, testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))

	// Register user A and user B.
	regA, bodyA := apiWithRunner.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"a@example.com","password":"password123","name":"User A"}`), 201)
	cookieA := sessionCookie(t, regA)
	userAID := bodyA["user"].(map[string]any)["id"].(string)

	regB, _ := apiWithRunner.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"b@example.com","password":"password123","name":"User B"}`), 201)
	cookieB := sessionCookie(t, regB)

	// Create project via cookie (even if X-Owner header is present, cookie wins!).
	createReq := httptest.NewRequest("POST", "/api/projects", strings.NewReader(`{"name":"Cookie项目"}`))
	createReq.AddCookie(cookieA)
	createReq.Header.Set("X-Owner", "own_ignoredguest")
	_, created := apiWithRunner.doJSON(createReq, 201)
	id := created["project"].(map[string]any)["id"].(string)
	storedProj, err := apiWithRunner.db.Project(id)
	noError(t, err)
	if storedProj.Owner != userAID {
		t.Fatalf("expected project owner %q, got %q", userAID, storedProj.Owner)
	}

	// User B cannot access User A's project.
	bDetail := httptest.NewRequest("GET", "/api/projects/"+id, nil)
	bDetail.AddCookie(cookieB)
	apiWithRunner.doJSON(bDetail, 403)

	// Save a version with screenshot & summary.
	png := []byte("\x89PNG\r\n\x1a\ncookie-shot")
	_, err = apiWithRunner.db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><head></head><body>cookie app</body></html>",
		Spec: engine.Spec{AppName: "CookieApp", Summary: "登录后创建的应用"},
		Report: engine.Report{
			Screenshots: map[string][]byte{sqlitestore.DesktopViewport: png},
		},
	})
	noError(t, err)

	// Cookie works for screenshot, doc-ticket, doc export, dev DB, data viewer, publish, clone, SSE.
	shotReq := httptest.NewRequest("GET", "/api/projects/"+id+"/versions/1/screenshot", nil)
	shotReq.AddCookie(cookieA)
	shotRes := apiWithRunner.do(shotReq, 200)
	if shotRes.Body.String() != string(png) {
		t.Fatalf("unexpected screenshot body")
	}
	// ?owner= is still rejected on screenshot & doc even with cookie.
	shotBad := httptest.NewRequest("GET", "/api/projects/"+id+"/versions/1/screenshot?owner="+userAID, nil)
	shotBad.AddCookie(cookieA)
	apiWithRunner.do(shotBad, 403)
	docBad := httptest.NewRequest("GET", "/api/projects/"+id+"/versions/1/doc?owner="+userAID, nil)
	docBad.AddCookie(cookieA)
	apiWithRunner.do(docBad, 403)

	ticketReq := httptest.NewRequest("POST", "/api/projects/"+id+"/versions/1/doc-ticket", nil)
	ticketReq.AddCookie(cookieA)
	_, ticketRes := apiWithRunner.doJSON(ticketReq, 200)
	apiWithRunner.do(httptest.NewRequest("GET", ticketRes["doc_url"].(string), nil), 200)

	exportReq := httptest.NewRequest("GET", "/api/projects/"+id+"/versions/1/doc?target=export", nil)
	exportReq.AddCookie(cookieA)
	apiWithRunner.do(exportReq, 200)

	devAdd := httptest.NewRequest("POST", "/api/db/dev_"+id+"/notes", strings.NewReader(`{"text":"hello"}`))
	devAdd.AddCookie(cookieA)
	_, added := apiWithRunner.doJSON(devAdd, 201)
	noteID := added["item"].(map[string]any)["id"].(string)

	dataGet := httptest.NewRequest("GET", "/api/projects/"+id+"/data", nil)
	dataGet.AddCookie(cookieA)
	_, dataBody := apiWithRunner.doJSON(dataGet, 200)
	if len(dataBody["collections"].(map[string]any)["notes"].([]any)) != 1 {
		t.Fatalf("unexpected dataBody: %+v", dataBody)
	}

	// Publish via cookie, then clone via User B's cookie (with X-Owner fallback also present -> cookie wins!).
	pubReq := httptest.NewRequest("POST", "/api/projects/"+id+"/publish", strings.NewReader(`{"slug":"cookie-demo"}`))
	pubReq.AddCookie(cookieA)
	apiWithRunner.doJSON(pubReq, 200)

	cloneReq := httptest.NewRequest("POST", "/api/projects/"+id+"/clone", strings.NewReader(`{}`))
	cloneReq.AddCookie(cookieB)
	cloneReq.Header.Set("X-Owner", "own_guestshouldnotwin")
	_, cloned := apiWithRunner.doJSON(cloneReq, 201)
	clonedProj, err := apiWithRunner.db.Project(cloned["project"].(map[string]any)["id"].(string))
	noError(t, err)
	if !strings.HasPrefix(clonedProj.Owner, "usr_") || clonedProj.Owner == userAID {
		t.Fatalf("clone should belong to User B, got owner %q", clonedProj.Owner)
	}

	// SSE streamEvents accepts session cookie (without ?owner= or X-Owner).
	_, err = apiWithRunner.db.AppendEvent(events.Event{ProjectID: id, RunID: "r1", Type: events.Custom})
	noError(t, err)
	server := httptest.NewServer(apiWithRunner.h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/projects/"+id+"/events?after_seq=0", nil)
	noError(t, err)
	sseReq.AddCookie(cookieA)
	sseResp, err := server.Client().Do(sseReq)
	noError(t, err)
	defer sseResp.Body.Close()
	if sseResp.StatusCode != 200 {
		t.Fatalf("cookie SSE status = %d", sseResp.StatusCode)
	}
	reader := bufio.NewReader(sseResp.Body)
	line1, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		t.Fatal(err)
	}
	if !strings.HasPrefix(line1, "id: 1") {
		t.Fatalf("expected SSE id: 1, got %q", line1)
	}

	// CSRF protection: cross-site Sec-Fetch-Site or mismatched Origin rejected on ALL cookie-authed mutations.
	mutations := []struct {
		method, path, body string
	}{
		{"POST", "/api/projects", `{"name":"csrf"}`},
		{"PATCH", "/api/projects/" + id, `{"name":"csrf"}`},
		{"DELETE", "/api/projects/" + id, ``},
		{"POST", "/api/projects/" + id + "/clone", `{}`},
		{"POST", "/api/projects/" + id + "/runs", `{"message":"hi"}`},
		{"POST", "/api/projects/" + id + "/stop", ``},
		{"POST", "/api/projects/" + id + "/versions/1/doc-ticket", ``},
		{"POST", "/api/projects/" + id + "/versions/1/restore", ``},
		{"DELETE", "/api/projects/" + id + "/data/notes/" + noteID, ``},
		{"POST", "/api/projects/" + id + "/publish", `{}`},
		{"DELETE", "/api/projects/" + id + "/publish", ``},
		{"POST", "/api/db/dev_" + id + "/notes", `{"text":"csrf"}`},
		{"POST", "/api/auth/claim", `{}`},
		{"POST", "/api/auth/logout", `{}`},
	}
	for _, m := range mutations {
		r1 := httptest.NewRequest(m.method, "http://localhost:8080"+m.path, strings.NewReader(m.body))
		r1.AddCookie(cookieA)
		r1.Header.Set("Sec-Fetch-Site", "cross-site")
		_, out1 := apiWithRunner.doJSON(r1, 403)
		if out1["code"] != "csrf_rejected" {
			t.Fatalf("Sec-Fetch-Site cross-site %s %s: got %+v", m.method, m.path, out1)
		}

		r2 := httptest.NewRequest(m.method, "http://localhost:8080"+m.path, strings.NewReader(m.body))
		r2.AddCookie(cookieA)
		r2.Header.Set("Origin", "https://evil.example.com")
		_, out2 := apiWithRunner.doJSON(r2, 403)
		if out2["code"] != "csrf_rejected" {
			t.Fatalf("mismatched Origin %s %s: got %+v", m.method, m.path, out2)
		}

		r3 := httptest.NewRequest(m.method, "http://localhost:8080"+m.path, strings.NewReader(m.body))
		r3.AddCookie(cookieA)
		r3.Header.Set("Origin", "null")
		_, out3 := apiWithRunner.doJSON(r3, 403)
		if out3["code"] != "csrf_rejected" {
			t.Fatalf("null Origin %s %s: got %+v", m.method, m.path, out3)
		}
	}

	// Same-origin Origin header is allowed for cookie mutations.
	sameOrigin := httptest.NewRequest("PATCH", "http://localhost:8080/api/projects/"+id, strings.NewReader(`{"name":"同源改名"}`))
	sameOrigin.AddCookie(cookieA)
	sameOrigin.Header.Set("Origin", "http://localhost:8080")
	sameOrigin.Header.Set("Sec-Fetch-Site", "same-origin")
	_, renamed := apiWithRunner.doJSON(sameOrigin, 200)
	if renamed["project"].(map[string]any)["name"] != "同源改名" {
		t.Fatalf("same-origin rename failed: %+v", renamed)
	}

	// Origin matching PublicBaseURL scheme+host is allowed behind reverse proxy, while scheme downgrade is rejected.
	proxied := newTestAPI(t, nil)
	proxied.h = httpapi.New(httpapi.Deps{
		Store:         proxied.db,
		PublicBaseURL: "https://atoms.example.com",
	})
	regProxy, _ := proxied.doJSON(newJSONReq("POST", "http://127.0.0.1:8080/api/auth/register", `{"email":"p@example.com","password":"password123"}`), 201)
	proxyCookie := sessionCookie(t, regProxy)
	if !proxyCookie.Secure {
		t.Fatal("expected Secure cookie when PublicBaseURL is https://")
	}
	proxyCreate := newJSONReq("POST", "http://127.0.0.1:8080/api/projects", `{"name":"代理创建"}`)
	proxyCreate.AddCookie(proxyCookie)
	proxyCreate.Header.Set("Origin", "https://atoms.example.com")
	proxied.doJSON(proxyCreate, 201)

	proxyDowngrade := newJSONReq("POST", "http://127.0.0.1:8080/api/projects", `{"name":"降级攻击"}`)
	proxyDowngrade.AddCookie(proxyCookie)
	proxyDowngrade.Header.Set("Origin", "http://atoms.example.com")
	_, downOut := proxied.doJSON(proxyDowngrade, 403)
	if downOut["code"] != "csrf_rejected" {
		t.Fatalf("scheme downgrade should be rejected, got %+v", downOut)
	}

	// X-Owner (non-cookie) mutations are NOT blocked by cookie CSRF guard.
	guestReq := httptest.NewRequest("POST", "http://localhost:8080/api/projects", strings.NewReader(`{"name":"X-Owner OK"}`))
	guestReq.Header.Set("X-Owner", "own_nocookie123")
	guestReq.Header.Set("Sec-Fetch-Site", "cross-site")
	apiWithRunner.doJSON(guestReq, 201)

	// GET with cookie is NOT blocked by CSRF guard.
	getCross := httptest.NewRequest("GET", "http://localhost:8080/api/projects/"+id, nil)
	getCross.AddCookie(cookieA)
	getCross.Header.Set("Sec-Fetch-Site", "cross-site")
	apiWithRunner.doJSON(getCross, 200)
}

func TestPublishedDetailEndpointAndEmbedShell(t *testing.T) {
	api := newTestAPI(t, nil)
	regW, regBody := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"creator@example.com","password":"password123","name":"Creator"}`), 201)
	cookie := sessionCookie(t, regW)
	creatorID := regBody["user"].(map[string]any)["id"].(string)

	id, err := api.db.CreateOwnedProject(creatorID, "作品展示测试")
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><head></head><body>v1</body></html>",
		Spec: engine.Spec{AppName: "展示应用", Summary: "已发布版摘要"},
		Report: engine.Report{
			Screenshots: map[string][]byte{sqlitestore.DesktopViewport: []byte("\x89PNG\r\n\x1a\nv1")},
		},
	})
	noError(t, err)
	pubReq := newJSONReq("POST", "/api/projects/"+id+"/publish", `{"version_n":1,"slug":"explore-demo"}`)
	pubReq.AddCookie(cookie)
	api.doJSON(pubReq, 200)

	// Record published timestamp before private draft mutations.
	initialPub := api.json("GET", "/api/published/explore-demo", "", "", 200)["project"].(map[string]any)
	initialUpdatedAt := initialPub["updated_at"].(string)

	time.Sleep(2 * time.Millisecond)

	// Save v2 unpublished draft without screenshot and with different summary, AND privately rename project.
	_, err = api.db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><head></head><body>v2</body></html>",
		Spec: engine.Spec{AppName: "未发布标题", Summary: "未发布草稿摘要"},
	})
	noError(t, err)
	renameReq := newJSONReq("PATCH", "/api/projects/"+id, `{"name":"私密草稿标题"}`)
	renameReq.AddCookie(cookie)
	api.doJSON(renameReq, 200)

	// GET /api/published/{slug} is public, keeps pinned published name/summary/timestamp/screenshot, and hides owner.
	pub := api.json("GET", "/api/published/explore-demo", "", "", 200)["project"].(map[string]any)
	if pub["id"] != id || pub["name"] != "作品展示测试" || pub["summary"] != "已发布版摘要" ||
		pub["updated_at"] != initialUpdatedAt ||
		pub["publish_slug"] != "explore-demo" || pub["published_version_n"] != float64(1) || pub["has_screenshot"] != true {
		t.Fatalf("GET /api/published/explore-demo = %+v (want pinned updated_at %q)", pub, initialUpdatedAt)
	}
	if _, leaked := pub["owner"]; leaked {
		t.Fatalf("published detail leaked owner: %+v", pub)
	}
	api.call("GET", "/api/published/does-not-exist", "", "", 404)

	// Standalone /app/{slug} renders pinned published title (not private renamed title) and clean 3-action pill without redundant .mark on #home-link.
	standalone := api.call("GET", "/app/explore-demo", "", "", 200).Body.String()
	for _, want := range []string{
		`<title>作品展示测试</title>`,
		`<aside>`,
		`id="home-link"`,
		`href="/"`,
		`class="home-btn">← AppKitchen</a>`,
		`class="divider"`,
		`id="clone"`,
		`复制一份来改`,
		`credentials: "same-origin"`,
		`id="collapse"`,
		`id="expand"`,
		`<span class="mark" aria-hidden="true"></span></button>`,
		`id="status"`,
	} {
		if !strings.Contains(standalone, want) {
			t.Fatalf("standalone /app/explore-demo missing %q", want)
		}
	}
	if strings.Contains(standalone, "私密草稿标题") {
		t.Fatalf("standalone /app/explore-demo leaked private renamed title")
	}

	// Embedded /app/{slug}?embed=1 omits <aside> completely while keeping iframe & host bridge.
	embedded := api.call("GET", "/app/explore-demo?embed=1", "", "", 200).Body.String()
	for _, want := range []string{
		`<iframe id="app"`,
		`<script src="/atoms-host.js"></script>`,
		`AtomsHost.attach(frame`,
		`frame.src =`,
	} {
		if !strings.Contains(embedded, want) {
			t.Fatalf("embedded /app/explore-demo?embed=1 missing %q", want)
		}
	}
	for _, forbidden := range []string{
		`<aside>`,
		`id="home-link"`,
		`id="clone"`,
		`id="collapse"`,
		`id="expand"`,
	} {
		if strings.Contains(embedded, forbidden) {
			t.Fatalf("embedded /app/explore-demo?embed=1 should not contain %q", forbidden)
		}
	}

	// Unpublishing with valid cookie makes /api/published/{slug} return 404 immediately.
	unpubReq := httptest.NewRequest("DELETE", "/api/projects/"+id+"/publish", nil)
	unpubReq.AddCookie(cookie)
	api.doJSON(unpubReq, 200)
	api.call("GET", "/api/published/explore-demo", "", "", 404)
}

func TestAccountNamespaceRejectedWithoutVerifiedSession(t *testing.T) {
	api := newTestAPI(t, testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))

	regW, regBody := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"victim@example.com","password":"password123"}`), 201)
	cookie := sessionCookie(t, regW)
	victimID := regBody["user"].(map[string]any)["id"].(string)

	// Victim creates a private project with version, screenshot, and dev data.
	createReq := newJSONReq("POST", "/api/projects", `{"name":"账户私密应用"}`)
	createReq.AddCookie(cookie)
	_, created := api.doJSON(createReq, 201)
	projectID := created["project"].(map[string]any)["id"].(string)

	_, err := api.db.SaveVersion(projectID, engine.Version{
		Code: "<!doctype html><html><body>secret</body></html>",
		Spec: engine.Spec{AppName: "Secret", Summary: "Secret"},
		Report: engine.Report{
			Screenshots: map[string][]byte{sqlitestore.DesktopViewport: []byte("\x89PNG\r\n\x1a\nsecret")},
		},
	})
	noError(t, err)
	_, err = api.db.Add("dev_"+projectID, "notes", engine.Record{"text": "private"})
	noError(t, err)

	// Forging X-Owner: usr_<id> (both exact and uppercase USR_) without a verified session cookie MUST fail across ALL endpoints.
	for _, spoofed := range []string{victimID, strings.ToUpper(victimID)} {
		for _, ep := range []struct {
			method, path, body string
		}{
			{"GET", "/api/projects", ""},
			{"POST", "/api/projects", `{"name":"hijack"}`},
			{"GET", "/api/projects/" + projectID, ""},
			{"PATCH", "/api/projects/" + projectID, `{"name":"hijack"}`},
			{"GET", "/api/projects/" + projectID + "/versions/1/code", ""},
			{"GET", "/api/projects/" + projectID + "/versions/1/files", ""},
			{"GET", "/api/projects/" + projectID + "/versions/1/render", ""},
			{"GET", "/api/projects/" + projectID + "/versions/1/screenshot", ""},
			{"POST", "/api/projects/" + projectID + "/versions/1/doc-ticket", ""},
			{"GET", "/api/projects/" + projectID + "/versions/1/doc", ""},
			{"GET", "/api/projects/" + projectID + "/data", ""},
			{"GET", "/api/db/dev_" + projectID + "/notes", ""},
			{"POST", "/api/db/dev_" + projectID + "/notes", `{"text":"hijack"}`},
			{"POST", "/api/projects/" + projectID + "/publish", `{}`},
			{"DELETE", "/api/projects/" + projectID + "/publish", ""},
			{"DELETE", "/api/projects/" + projectID, ""},
			{"POST", "/api/projects/" + projectID + "/clone", `{}`},
			{"GET", "/api/projects/" + projectID + "/events/list", ""},
			{"GET", "/api/projects/" + projectID + "/events", ""},
		} {
			api.call(ep.method, ep.path, spoofed, ep.body, 403)
		}
		// ?owner=usr_<id> on SSE must ALSO be rejected with 403.
		api.call("GET", "/api/projects/"+projectID+"/events?owner="+spoofed, "", "", 403)
	}
}

func TestAuthUnconditionalCSRFRefererMediaTypeAndRateLimit(t *testing.T) {
	api := newTestAPI(t, nil)
	api.h = httpapi.New(httpapi.Deps{
		Store:         api.db,
		PublicBaseURL: "https://atoms.example.com",
		AuthRateLimit: 3,
	})

	// Unconditional CSRF checks on register, login, logout (even without cookie!), and claim (without cookie).
	for _, ep := range []struct {
		path, body string
	}{
		{"/api/auth/register", `{"email":"x@example.com","password":"password123"}`},
		{"/api/auth/login", `{"email":"x@example.com","password":"password123"}`},
		{"/api/auth/logout", `{}`},
		{"/api/auth/claim", `{}`},
	} {
		// Cross-site Sec-Fetch-Site rejected without cookie.
		r1 := newJSONReq("POST", "http://127.0.0.1:8080"+ep.path, ep.body)
		r1.Header.Set("Sec-Fetch-Site", "cross-site")
		w1, out1 := api.doJSON(r1, 403)
		if out1["code"] != "csrf_rejected" || len(w1.Result().Cookies()) != 0 {
			t.Fatalf("cross-site %s: out=%+v cookies=%v", ep.path, out1, w1.Result().Cookies())
		}

		// Cross-site Origin rejected without cookie.
		r2 := newJSONReq("POST", "http://127.0.0.1:8080"+ep.path, ep.body)
		r2.Header.Set("Origin", "https://evil.example.com")
		_, out2 := api.doJSON(r2, 403)
		if out2["code"] != "csrf_rejected" {
			t.Fatalf("evil origin %s: out=%+v", ep.path, out2)
		}

		// Scheme-downgraded Origin rejected without cookie.
		r3 := newJSONReq("POST", "http://127.0.0.1:8080"+ep.path, ep.body)
		r3.Header.Set("Origin", "http://atoms.example.com")
		_, out3 := api.doJSON(r3, 403)
		if out3["code"] != "csrf_rejected" {
			t.Fatalf("scheme downgrade origin %s: out=%+v", ep.path, out3)
		}

		// Missing Origin + mismatched Referer rejected without cookie.
		r4 := newJSONReq("POST", "http://127.0.0.1:8080"+ep.path, ep.body)
		r4.Header.Set("Referer", "https://evil.example.com/phish")
		_, out4 := api.doJSON(r4, 403)
		if out4["code"] != "csrf_rejected" {
			t.Fatalf("evil referer %s: out=%+v", ep.path, out4)
		}

		// Missing Origin + scheme-downgraded Referer rejected.
		r5 := newJSONReq("POST", "http://127.0.0.1:8080"+ep.path, ep.body)
		r5.Header.Set("Referer", "http://atoms.example.com/login")
		_, out5 := api.doJSON(r5, 403)
		if out5["code"] != "csrf_rejected" {
			t.Fatalf("scheme downgrade referer %s: out=%+v", ep.path, out5)
		}
	}

	// Non-JSON Content-Type (simple cross-site form posts & omitted Content-Type) rejected with 415 on register/login.
	for _, ep := range []string{"/api/auth/register", "/api/auth/login"} {
		for _, ct := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=abc"} {
			req := httptest.NewRequest("POST", "http://127.0.0.1:8080"+ep, strings.NewReader(`{"email":"x@example.com","password":"password123"}`))
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			_, out := api.doJSON(req, 415)
			if out["code"] != "unsupported_media_type" {
				t.Fatalf("%s with Content-Type %q: got %+v", ep, ct, out)
			}
		}
	}

	// Matching Referer (when Origin is absent) and application/json; charset=utf-8 are allowed.
	okReq := httptest.NewRequest("POST", "http://127.0.0.1:8080/api/auth/register", strings.NewReader(`{"email":"rate@example.com","password":"password123"}`))
	okReq.RemoteAddr = "203.0.113.10:5000"
	okReq.Header.Set("Content-Type", "application/json; charset=utf-8")
	okReq.Header.Set("Referer", "https://atoms.example.com/register")
	api.doJSON(okReq, 201)

	// Per-IP rate limiter (limit=3): 2 more attempts succeed/fail normally, 4th from same IP returns 429 rate_limited.
	for i := range 2 {
		r := newJSONReq("POST", "http://127.0.0.1:8080/api/auth/login", `{"email":"rate@example.com","password":"wrongpassword"}`)
		r.RemoteAddr = "203.0.113.10:5001"
		api.doJSON(r, 401)
		_ = i
	}
	limitedReq := newJSONReq("POST", "http://127.0.0.1:8080/api/auth/login", `{"email":"rate@example.com","password":"password123"}`)
	limitedReq.RemoteAddr = "203.0.113.10:5002"
	limitedW, limitedOut := api.doJSON(limitedReq, 429)
	if limitedOut["code"] != "rate_limited" || limitedW.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 rate_limited with Retry-After, got %+v headers=%v", limitedOut, limitedW.Header())
	}

	// A different client IP is NOT blocked by 203.0.113.10's rate limit.
	otherIP := newJSONReq("POST", "http://127.0.0.1:8080/api/auth/login", `{"email":"rate@example.com","password":"password123"}`)
	otherIP.RemoteAddr = "203.0.113.99:5000"
	api.doJSON(otherIP, 200)
}

func TestSSERevocationOnLogoutClosesStreamPromptly(t *testing.T) {
	defer httpapi.SetHeartbeatInterval(25 * time.Millisecond)()

	api := newTestAPI(t, testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))

	regW, _ := api.doJSON(newJSONReq("POST", "/api/auth/register", `{"email":"sse@example.com","password":"password123"}`), 201)
	cookie := sessionCookie(t, regW)

	createReq := newJSONReq("POST", "/api/projects", `{"name":"SSE撤销测试"}`)
	createReq.AddCookie(cookie)
	_, created := api.doJSON(createReq, 201)
	id := created["project"].(map[string]any)["id"].(string)

	_, err := api.db.AppendEvent(events.Event{ProjectID: id, RunID: "r1", Type: events.Custom})
	noError(t, err)

	server := httptest.NewServer(api.h)
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/projects/"+id+"/events?after_seq=0", nil)
	noError(t, err)
	sseReq.AddCookie(cookie)
	sseResp, err := server.Client().Do(sseReq)
	noError(t, err)
	defer sseResp.Body.Close()
	if sseResp.StatusCode != 200 {
		t.Fatalf("SSE status = %d", sseResp.StatusCode)
	}

	reader := bufio.NewReader(sseResp.Body)
	firstLine, err := reader.ReadString('\n')
	noError(t, err)
	if !strings.HasPrefix(firstLine, "id: 1") {
		t.Fatalf("expected id: 1, got %q", firstLine)
	}

	// Logout revokes the session; the open SSE stream must close promptly on re-check without hanging until ctx timeout.
	logoutReq, err := http.NewRequest("POST", server.URL+"/api/auth/logout", strings.NewReader(`{}`))
	noError(t, err)
	logoutReq.Header.Set("Content-Type", "application/json")
	logoutReq.AddCookie(cookie)
	logoutResp, err := server.Client().Do(logoutReq)
	noError(t, err)
	logoutResp.Body.Close()
	if logoutResp.StatusCode != 200 {
		t.Fatalf("logout status = %d", logoutResp.StatusCode)
	}

	done := make(chan error, 1)
	go func() {
		_, readErr := io.Copy(io.Discard, reader)
		done <- readErr
	}()
	select {
	case readErr := <-done:
		if readErr != nil {
			t.Fatalf("expected clean EOF after logout, got %v", readErr)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("open SSE stream did not close promptly after logout")
	}
}

func TestCookieSecureModes(t *testing.T) {
	cases := []struct {
		mode       string
		xfp        string
		wantSecure bool
	}{
		{"true", "", true},
		{"false", "https", false},
		{"auto", "https", true},
		{"auto", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode+"_"+tc.xfp, func(t *testing.T) {
			db, err := sqlitestore.Open(":memory:")
			noError(t, err)
			t.Cleanup(func() { db.Close() })
			h := httpapi.New(httpapi.Deps{Store: db, WebDir: t.TempDir(), CookieSecure: tc.mode})
			req := httptest.NewRequest("POST", "http://example.com/api/auth/register",
				strings.NewReader(`{"email":"c@example.com","password":"password123","name":"C"}`))
			req.Header.Set("Content-Type", "application/json")
			if tc.xfp != "" {
				req.Header.Set("X-Forwarded-Proto", tc.xfp)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 201 {
				t.Fatalf("register status = %d body = %s", w.Code, w.Body.String())
			}
			var got *http.Cookie
			for _, c := range w.Result().Cookies() {
				if c.Name == "appkitchen_session" {
					got = c
				}
			}
			if got == nil {
				t.Fatal("missing appkitchen_session cookie")
			}
			if got.Secure != tc.wantSecure {
				t.Fatalf("mode=%q xfp=%q: Secure=%v, want %v", tc.mode, tc.xfp, got.Secure, tc.wantSecure)
			}
		})
	}
}
