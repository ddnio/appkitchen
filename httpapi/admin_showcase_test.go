package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/httpapi"
	"appkitchen/store/sqlitestore"
)

func TestAdminShowcaseAuthzCSRFAndFlow(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
	}, nil)

	adminUser, adminCookie := createAndLoginUser(t, api, "admin@example.com", "Admin", "admin-pass-123", true)
	regularUser, regularCookie := createAndLoginUser(t, api, "member@example.com", "Member", "member-pass-123", false)

	// Create and publish a project owned by regularUser with seed data.
	pid, err := api.db.CreateOwnedProject(regularUser.ID, "精选记账本")
	noError(t, err)
	_, err = api.db.SaveVersion(pid, engine.Version{
		Code: "<!doctype html><html><body>v1</body></html>",
		Spec: engine.Spec{AppName: "精选记账本", Summary: "轻巧的记账演示"},
		Seed: map[string][]engine.Record{
			"entries": {{"title": "午餐", "amount": 35}},
		},
	})
	noError(t, err)
	pubReq := newJSONReq("POST", "/api/projects/"+pid+"/publish", `{"version_n":1,"include_seed":true,"slug":"ledger-demo"}`)
	pubReq.AddCookie(regularCookie)
	api.doJSON(pubReq, http.StatusOK)

	// 1. Authz checks on all 8 endpoints.
	endpoints := []struct {
		method string
		path   string
		body   string
	}{
		{"GET", "/api/admin/showcase", ""},
		{"PUT", "/api/admin/showcase/mode", `{"showcase_mode":"curated"}`},
		{"PUT", "/api/admin/showcase/reorder", `{"items":[{"project_id":"` + pid + `","rank":1}]}`},
		{"PUT", "/api/admin/showcase/" + pid, `{"state":"featured","rank":1}`},
		{"DELETE", "/api/admin/showcase/" + pid, `{}`},
		{"POST", "/api/admin/showcase/" + pid + "/takedown", `{}`},
		{"POST", "/api/admin/showcase/" + pid + "/reset-data", `{}`},
		{"PUT", "/api/admin/showcase/examples", `{"home_examples":null}`},
	}
	for _, ep := range endpoints {
		makeReq := func() *http.Request {
			if ep.body != "" {
				return newJSONReq(ep.method, ep.path, ep.body)
			}
			return httptest.NewRequest(ep.method, ep.path, nil)
		}
		t.Run("unauth "+ep.method+" "+ep.path, func(t *testing.T) {
			api.doJSON(makeReq(), http.StatusUnauthorized)
		})
		t.Run("spoofed X-Owner "+ep.method+" "+ep.path, func(t *testing.T) {
			req := makeReq()
			req.Header.Set("X-Owner", adminUser.ID)
			api.doJSON(req, http.StatusUnauthorized)
		})
		t.Run("regular user "+ep.method+" "+ep.path, func(t *testing.T) {
			req := makeReq()
			req.AddCookie(regularCookie)
			api.doJSON(req, http.StatusForbidden)
		})
	}

	// 2. CSRF & Content-Type checks on all 6 mutating endpoints.
	for _, ep := range endpoints[1:] {
		t.Run("csrf blocked "+ep.method+" "+ep.path, func(t *testing.T) {
			req := newJSONReq(ep.method, ep.path, ep.body)
			req.Host = "atoms.example.com"
			req.Header.Set("Origin", "https://evil.example.com")
			req.AddCookie(adminCookie)
			_, body := api.doJSON(req, http.StatusForbidden)
			if body["code"] != "csrf_rejected" {
				t.Fatalf("expected csrf_rejected, got %+v", body)
			}
		})
		t.Run("non-json content-type "+ep.method+" "+ep.path, func(t *testing.T) {
			req := httptest.NewRequest(ep.method, ep.path, strings.NewReader(ep.body))
			req.Header.Set("Content-Type", "text/plain")
			req.AddCookie(adminCookie)
			api.doJSON(req, http.StatusUnsupportedMediaType)
		})
	}

	// 3. Happy path: GET showcase, flip to curated, feature project, reset-data, delete entry, takedown.
	getReq := httptest.NewRequest("GET", "/api/admin/showcase", nil)
	getReq.AddCookie(adminCookie)
	_, initial := api.doJSON(getReq, http.StatusOK)
	if initial["showcase_mode"] != "open" || initial["home_examples"] != nil {
		t.Fatalf("unexpected initial admin showcase: %+v", initial)
	}
	items := initial["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["project_id"] != pid {
		t.Fatalf("unexpected initial items: %+v", items)
	}

	// Flip to curated -> public gallery becomes empty until featured.
	modeReq := newJSONReq("PUT", "/api/admin/showcase/mode", `{"showcase_mode":"curated"}`)
	modeReq.AddCookie(adminCookie)
	api.doJSON(modeReq, http.StatusOK)
	if pub := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any); len(pub) != 0 {
		t.Fatalf("curated mode should hide unfeatured project, got %+v", pub)
	}

	// Feature project at rank 2 -> appears on public gallery!
	featReq := newJSONReq("PUT", "/api/admin/showcase/"+pid, `{"state":"featured","rank":2}`)
	featReq.AddCookie(adminCookie)
	api.doJSON(featReq, http.StatusOK)
	if pub := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any); len(pub) != 1 || pub[0].(map[string]any)["id"] != pid {
		t.Fatalf("curated mode should return featured project, got %+v", pub)
	}

	// Add user data to live_ledger-demo, then reset-data -> restores seed cleanly.
	api.json("POST", "/api/db/live_ledger-demo/entries", "", `{"title":"游客写入","amount":99}`, 201)
	if rows := api.json("GET", "/api/db/live_ledger-demo/entries", "", "", 200)["items"].([]any); len(rows) != 2 {
		t.Fatalf("expected 2 entries before reset, got %+v", rows)
	}
	resetReq := newJSONReq("POST", "/api/admin/showcase/"+pid+"/reset-data", `{}`)
	resetReq.AddCookie(adminCookie)
	api.doJSON(resetReq, http.StatusOK)
	if rows := api.json("GET", "/api/db/live_ledger-demo/entries", "", "", 200)["items"].([]any); len(rows) != 1 || rows[0].(map[string]any)["title"] != "午餐" {
		t.Fatalf("expected clean seed after reset-data, got %+v", rows)
	}

	// Delete showcase entry (bodyless DELETE without Content-Type, matching browser fetch) -> removed from curated gallery.
	delReq := httptest.NewRequest("DELETE", "/api/admin/showcase/"+pid, nil)
	delReq.AddCookie(adminCookie)
	api.doJSON(delReq, http.StatusOK)
	if pub := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any); len(pub) != 0 {
		t.Fatalf("expected 0 curated items after DELETE showcase entry, got %+v", pub)
	}

	// Takedown -> unpublishes, wipes live data, and hides even in open mode.
	modeOpenReq := newJSONReq("PUT", "/api/admin/showcase/mode", `{"showcase_mode":"open"}`)
	modeOpenReq.AddCookie(adminCookie)
	api.doJSON(modeOpenReq, http.StatusOK)

	tdReq := newJSONReq("POST", "/api/admin/showcase/"+pid+"/takedown", `{}`)
	tdReq.AddCookie(adminCookie)
	api.doJSON(tdReq, http.StatusOK)
	api.call("GET", "/app/ledger-demo", "", "", http.StatusNotFound)

	// Re-publishing taken-down project keeps it hidden on open homepage.
	repubReq := newJSONReq("POST", "/api/projects/"+pid+"/publish", `{"version_n":1,"slug":"ledger-demo"}`)
	repubReq.AddCookie(regularCookie)
	api.doJSON(repubReq, http.StatusOK)
	if pub := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any); len(pub) != 0 {
		t.Fatalf("taken-down project must stay hidden after republish in open mode, got %+v", pub)
	}
}

func TestAdminShowcaseExamplesValidation(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
	}, nil)
	_, adminCookie := createAndLoginUser(t, api, "admin@example.com", "Admin", "admin-pass-123", true)

	// Valid payload succeeds and reflects on GET /api/site and GET /api/admin/showcase.
	validBody := `{"home_examples":[{"id":"ledger","title":"个人记账本","subtitle":"分类汇总与统计","tag":"效率","icon":"wallet","prompt":"做一个个人记账本"}]}`
	req := newJSONReq("PUT", "/api/admin/showcase/examples", validBody)
	req.AddCookie(adminCookie)
	api.doJSON(req, http.StatusOK)

	site := api.json("GET", "/api/site", "", "", http.StatusOK)
	examples := site["home_examples"].([]any)
	if len(examples) != 1 || examples[0].(map[string]any)["id"] != "ledger" {
		t.Fatalf("unexpected /api/site home_examples: %+v", site)
	}

	// Build >8 items payload.
	var nine []string
	for i := 0; i < 9; i++ {
		nine = append(nine, fmt.Sprintf(`{"id":"ex%d","title":"示例%d","subtitle":"副标题","tag":"标签","icon":"wallet","prompt":"做一个应用"}`, i, i))
	}

	invalidCases := []struct {
		name string
		body string
	}{
		{"missing key", `{}`},
		{"unknown field", `{"home_examples":null,"extra":1}`},
		{"not array", `{"home_examples":"bad"}`},
		{"more than 8 items", `{"home_examples":[` + strings.Join(nine, ",") + `]}`},
		{"empty id", `{"home_examples":[{"id":"  ","title":"A","subtitle":"B","tag":"C","icon":"wallet","prompt":"P"}]}`},
		{"duplicate id", `{"home_examples":[{"id":"dup","title":"A","subtitle":"B","tag":"C","icon":"wallet","prompt":"P"},{"id":"dup","title":"A2","subtitle":"B","tag":"C","icon":"timer","prompt":"P2"}]}`},
		{"title > 20 runes", `{"home_examples":[{"id":"t1","title":"` + strings.Repeat("字", 21) + `","subtitle":"B","tag":"C","icon":"wallet","prompt":"P"}]}`},
		{"subtitle > 40 runes", `{"home_examples":[{"id":"s1","title":"A","subtitle":"` + strings.Repeat("副", 41) + `","tag":"C","icon":"wallet","prompt":"P"}]}`},
		{"tag > 16 runes", `{"home_examples":[{"id":"g1","title":"A","subtitle":"B","tag":"` + strings.Repeat("标", 17) + `","icon":"wallet","prompt":"P"}]}`},
		{"prompt > 1000 runes", `{"home_examples":[{"id":"p1","title":"A","subtitle":"B","tag":"C","icon":"wallet","prompt":"` + strings.Repeat("词", 1001) + `"}]}`},
		{"invalid icon", `{"home_examples":[{"id":"i1","title":"A","subtitle":"B","tag":"C","icon":"rocket","prompt":"P"}]}`},
		{"non-string field", `{"home_examples":[{"id":"n1","title":123,"subtitle":"B","tag":"C","icon":"wallet","prompt":"P"}]}`},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			r := newJSONReq("PUT", "/api/admin/showcase/examples", tc.body)
			r.AddCookie(adminCookie)
			api.doJSON(r, http.StatusBadRequest)
		})
	}

	// Clearing with null restores default (null on /api/site).
	clearReq := newJSONReq("PUT", "/api/admin/showcase/examples", `{"home_examples":null}`)
	clearReq.AddCookie(adminCookie)
	api.doJSON(clearReq, http.StatusOK)
	siteCleared := api.json("GET", "/api/site", "", "", http.StatusOK)
	if siteCleared["home_examples"] != nil {
		t.Fatalf("expected null home_examples after clear, got %+v", siteCleared["home_examples"])
	}
}

func TestLiveDataProtectionLimitsAndRateLimit(t *testing.T) {
	api := newTestAPI(t, nil)

	pid, err := api.db.CreateOwnedProject("alice", "公开演示")
	noError(t, err)
	_, err = api.db.SaveVersion(pid, engine.Version{Code: "<!doctype html><html><body>demo</body></html>"})
	noError(t, err)
	api.json("POST", "/api/projects/"+pid+"/publish", "alice", `{"version_n":1,"slug":"public-demo"}`, 200)

	liveColl := "/api/db/live_public-demo/items"
	liveBatch := "/api/db/live_public-demo/_batch"

	// 1. 8 KiB record cap -> 413 record_too_large on POST, PUT, PATCH, batch, and >256KB payload.
	oversized := `{"text":"` + strings.Repeat("x", sqlitestore.LiveMaxRecordBytes) + `"}`
	resp413 := api.json("POST", liveColl, "", oversized, http.StatusRequestEntityTooLarge)
	if resp413["code"] != "record_too_large" {
		t.Fatalf("expected record_too_large on POST, got %+v", resp413)
	}
	huge := `{"text":"` + strings.Repeat("x", engine.MaxRecordBytes+10) + `"}`
	respHuge := api.json("POST", liveColl, "", huge, http.StatusRequestEntityTooLarge)
	if respHuge["code"] != "record_too_large" {
		t.Fatalf("expected record_too_large on >256KB POST, got %+v", respHuge)
	}
	created := api.json("POST", liveColl, "", `{"text":"small"}`, http.StatusCreated)["item"].(map[string]any)
	rid := created["id"].(string)

	respPatch := api.json("PATCH", liveColl+"/"+rid, "", oversized, http.StatusRequestEntityTooLarge)
	if respPatch["code"] != "record_too_large" {
		t.Fatalf("expected record_too_large on PATCH, got %+v", respPatch)
	}
	respPut := api.json("PUT", liveColl+"/"+rid, "", oversized, http.StatusRequestEntityTooLarge)
	if respPut["code"] != "record_too_large" {
		t.Fatalf("expected record_too_large on PUT, got %+v", respPut)
	}
	respBatchSize := api.json("POST", liveBatch, "", `{"ops":[{"op":"add","collection":"items","data":`+oversized+`}]}`, http.StatusRequestEntityTooLarge)
	if respBatchSize["code"] != "record_too_large" {
		t.Fatalf("expected record_too_large on batch, got %+v", respBatchSize)
	}

	// 2. 2000 record count cap -> 409 demo_capacity_reached on POST and batch.
	// Fill up to 2000 directly via Store.Batch (in chunks of 200) so we don't burn HTTP rate limit.
	for remaining := sqlitestore.LiveMaxRecords - 1; remaining > 0; {
		chunk := 200
		if remaining < chunk {
			chunk = remaining
		}
		ops := make([]engine.BatchOp, chunk)
		for i := range ops {
			ops[i] = engine.BatchOp{Op: "add", Collection: "fill", Data: engine.Record{"n": i}}
		}
		if _, err := api.db.Batch(context.Background(), "live_public-demo", ops); err != nil {
			t.Fatal(err)
		}
		remaining -= chunk
	}
	capPost := api.json("POST", liveColl, "", `{"text":"one-too-many"}`, http.StatusConflict)
	if capPost["code"] != "demo_capacity_reached" {
		t.Fatalf("expected demo_capacity_reached on POST, got %+v", capPost)
	}
	capBatch := api.json("POST", liveBatch, "", `{"ops":[{"op":"add","collection":"items","data":{"text":"one-too-many"}}]}`, http.StatusConflict)
	if capBatch["code"] != "demo_capacity_reached" {
		t.Fatalf("expected demo_capacity_reached on batch, got %+v", capBatch)
	}

	// 3. 60 writes/min per client IP rate limit on live_* mutating requests (reads & _query unaffected).
	api2 := newTestAPI(t, nil)
	pid2, err := api2.db.CreateOwnedProject("alice", "限流演示")
	noError(t, err)
	_, err = api2.db.SaveVersion(pid2, engine.Version{Code: "<!doctype html><html><body>rl</body></html>"})
	noError(t, err)
	api2.json("POST", "/api/projects/"+pid2+"/publish", "alice", `{"version_n":1,"slug":"rl-demo"}`, 200)

	for i := 0; i < 60; i++ {
		req := newJSONReq("POST", "/api/db/live_rl-demo/items", fmt.Sprintf(`{"n":%d}`, i))
		req.RemoteAddr = "203.0.113.10:12345"
		api2.doJSON(req, http.StatusCreated)
	}
	// 61st write from same IP must return 429 rate_limited.
	blocked := newJSONReq("POST", "/api/db/live_rl-demo/items", `{"n":61}`)
	blocked.RemoteAddr = "203.0.113.10:54321"
	w, body429 := api2.doJSON(blocked, http.StatusTooManyRequests)
	if body429["code"] != "rate_limited" || body429["error"] != "操作过于频繁，请稍后再试" {
		t.Fatalf("unexpected 429 body: %+v", body429)
	}
	if w.Header().Get("Retry-After") != "60" {
		t.Fatalf("expected Retry-After=60, got %q", w.Header().Get("Retry-After"))
	}
	// GET and POST _query from same IP must STILL succeed!
	getReq := httptest.NewRequest("GET", "/api/db/live_rl-demo/items", nil)
	getReq.RemoteAddr = "203.0.113.10:54321"
	api2.doJSON(getReq, http.StatusOK)

	queryReq := newJSONReq("POST", "/api/db/live_rl-demo/items/_query", `{"limit":5}`)
	queryReq.RemoteAddr = "203.0.113.10:54321"
	api2.doJSON(queryReq, http.StatusOK)

	// Different IP is unaffected.
	otherIP := newJSONReq("POST", "/api/db/live_rl-demo/items", `{"n":999}`)
	otherIP.RemoteAddr = "203.0.113.20:11111"
	api2.doJSON(otherIP, http.StatusCreated)
}

func TestPublishedAppOGImageTags(t *testing.T) {
	// With PublicBaseURL set.
	apiWithBase := newTestAPI(t, nil)
	apiWithBase.h = httpapi.New(httpapi.Deps{
		Store:         apiWithBase.db,
		PublicBaseURL: "https://share.example.com/",
	})
	id1, err := apiWithBase.db.CreateOwnedProject("alice", "分享卡片测试")
	noError(t, err)
	_, err = apiWithBase.db.SaveVersion(id1, engine.Version{
		Code: "<!doctype html><html><body>share</body></html>",
		Spec: engine.Spec{AppName: "分享卡片", Summary: "带缩略图的公开应用"},
	})
	noError(t, err)
	apiWithBase.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1,"slug":"share-card"}`, 200)

	html1 := apiWithBase.call("GET", "/app/share-card", "", "", 200).Body.String()
	for _, want := range []string{
		`<meta property="og:image" content="https://share.example.com/app/share-card/screenshot">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`<meta name="twitter:image" content="https://share.example.com/app/share-card/screenshot">`,
	} {
		if !strings.Contains(html1, want) {
			t.Fatalf("with PublicBaseURL, HTML missing %q", want)
		}
	}

	// Without PublicBaseURL set -> relative /app/<slug>/screenshot.
	apiNoBase := newTestAPI(t, nil)
	id2, err := apiNoBase.db.CreateOwnedProject("alice", "本地分享测试")
	noError(t, err)
	_, err = apiNoBase.db.SaveVersion(id2, engine.Version{Code: "<!doctype html><html><body>local</body></html>"})
	noError(t, err)
	apiNoBase.json("POST", "/api/projects/"+id2+"/publish", "alice", `{"version_n":1,"slug":"local-card"}`, 200)

	html2 := apiNoBase.call("GET", "/app/local-card", "", "", 200).Body.String()
	for _, want := range []string{
		`<meta property="og:image" content="/app/local-card/screenshot">`,
		`<meta name="twitter:card" content="summary_large_image">`,
	} {
		if !strings.Contains(html2, want) {
			t.Fatalf("without PublicBaseURL, HTML missing %q", want)
		}
	}
}

func TestAdminShowcaseReorderAndExpectedVersionConflict(t *testing.T) {
	api, _ := newQuotaTestAPI(t, httpapi.Deps{
		QuotaEnabled: true,
		Quota:        sqlitestore.DefaultQuotaConfig(),
	}, nil)

	_, adminCookie := createAndLoginUser(t, api, "admin@example.com", "Admin", "admin-pass-123", true)
	owner, ownerCookie := createAndLoginUser(t, api, "owner@example.com", "Owner", "owner-pass-123", false)

	// Publish two projects p1 and p2 at v1.
	p1, err := api.db.CreateOwnedProject(owner.ID, "应用甲")
	noError(t, err)
	_, err = api.db.SaveVersion(p1, engine.Version{Code: "<!doctype html><html><body>p1 v1</body></html>"})
	noError(t, err)
	pub1 := newJSONReq("POST", "/api/projects/"+p1+"/publish", `{"version_n":1,"slug":"app-alpha"}`)
	pub1.AddCookie(ownerCookie)
	api.doJSON(pub1, http.StatusOK)

	p2, err := api.db.CreateOwnedProject(owner.ID, "应用乙")
	noError(t, err)
	_, err = api.db.SaveVersion(p2, engine.Version{Code: "<!doctype html><html><body>p2 v1</body></html>"})
	noError(t, err)
	pub2 := newJSONReq("POST", "/api/projects/"+p2+"/publish", `{"version_n":1,"slug":"app-beta"}`)
	pub2.AddCookie(ownerCookie)
	api.doJSON(pub2, http.StatusOK)

	// Feature both with expected_version=1.
	f1 := newJSONReq("PUT", "/api/admin/showcase/"+p1, `{"state":"featured","rank":10,"expected_version":1}`)
	f1.AddCookie(adminCookie)
	api.doJSON(f1, http.StatusOK)
	f2 := newJSONReq("PUT", "/api/admin/showcase/"+p2, `{"state":"featured","rank":20,"expected_version":1}`)
	f2.AddCookie(adminCookie)
	api.doJSON(f2, http.StatusOK)

	// Owner publishes v2 on p1 -> p1 becomes needs_review=true (pinned=1, published=2).
	_, err = api.db.SaveVersion(p1, engine.Version{Code: "<!doctype html><html><body>p1 v2</body></html>"})
	noError(t, err)
	pub1v2 := newJSONReq("POST", "/api/projects/"+p1+"/publish", `{"version_n":2,"slug":"app-alpha"}`)
	pub1v2.AddCookie(ownerCookie)
	api.doJSON(pub1v2, http.StatusOK)

	// (a) Reorder via PUT /api/admin/showcase/reorder updates rank while keeping pinned_version_n=1 and needs_review=true!
	reorderReq := newJSONReq("PUT", "/api/admin/showcase/reorder", fmt.Sprintf(`{"items":[{"project_id":%q,"rank":50},{"project_id":%q,"rank":5}]}`, p1, p2))
	reorderReq.AddCookie(adminCookie)
	api.doJSON(reorderReq, http.StatusOK)

	getReq := httptest.NewRequest("GET", "/api/admin/showcase", nil)
	getReq.AddCookie(adminCookie)
	_, listed := api.doJSON(getReq, http.StatusOK)
	var gotP1, gotP2 map[string]any
	for _, raw := range listed["items"].([]any) {
		m := raw.(map[string]any)
		switch m["project_id"] {
		case p1:
			gotP1 = m
		case p2:
			gotP2 = m
		}
	}
	if gotP1["rank"] != float64(50) || gotP1["pinned_version_n"] != float64(1) || gotP1["needs_review"] != true {
		t.Fatalf("reorder must update rank without clearing needs_review or bumping pinned_version_n: %+v", gotP1)
	}
	if gotP2["rank"] != float64(5) {
		t.Fatalf("expected p2 rank=5, got %+v", gotP2)
	}

	// (b) Featuring p1 with stale expected_version=1 MUST return 409 version_conflict!
	staleReq := newJSONReq("PUT", "/api/admin/showcase/"+p1, `{"state":"featured","rank":1,"expected_version":1}`)
	staleReq.AddCookie(adminCookie)
	_, conflictBody := api.doJSON(staleReq, http.StatusConflict)
	if conflictBody["code"] != "version_conflict" {
		t.Fatalf("expected 409 version_conflict, got %+v", conflictBody)
	}

	// Featuring p1 with matching expected_version=2 succeeds and clears needs_review.
	okReq := newJSONReq("PUT", "/api/admin/showcase/"+p1, `{"state":"featured","rank":1,"expected_version":2}`)
	okReq.AddCookie(adminCookie)
	api.doJSON(okReq, http.StatusOK)

	getReq2 := httptest.NewRequest("GET", "/api/admin/showcase", nil)
	getReq2.AddCookie(adminCookie)
	_, listed2 := api.doJSON(getReq2, http.StatusOK)
	for _, raw := range listed2["items"].([]any) {
		m := raw.(map[string]any)
		if m["project_id"] == p1 && (m["pinned_version_n"] != float64(2) || m["needs_review"] != false) {
			t.Fatalf("expected p1 pinned at v2 with needs_review=false, got %+v", m)
		}
	}
}
