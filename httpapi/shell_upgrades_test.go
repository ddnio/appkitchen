package httpapi_test

import (
	"bytes"
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/store/sqlitestore"
)

func TestDefaultEngineAndProjectListSummary(t *testing.T) {
	api := newTestAPI(t, nil)

	// Without compiler, omitted engine defaults to vanilla.
	p1 := api.json("POST", "/api/projects", "alice", `{"name":"无编译器项目"}`, 201)["project"].(map[string]any)
	if p1["engine"] != engine.EngineVanilla {
		t.Fatalf("without compiler, expected vanilla, got %+v", p1)
	}
	id1 := p1["id"].(string)
	_, err := api.db.SaveVersion(id1, engine.Version{
		Code: "<html><body>v1</body></html>",
		Spec: engine.Spec{AppName: "清单", Summary: "轻巧的每日任务清单"},
	})
	noError(t, err)
	api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{}`, 200)

	// Both owner list and published showcase endpoints include Summary.
	for _, path := range []string{"/api/projects", "/api/projects?scope=published", "/api/projects?published=true"} {
		who := ""
		if path == "/api/projects" {
			who = "alice"
		}
		list := api.json("GET", path, who, "", 200)["projects"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["summary"] != "轻巧的每日任务清单" {
			t.Fatalf("%s returned %+v", path, list)
		}
	}

	// With compiler, omitted engine defaults to react, while explicit vanilla still works.
	compiler := publishCompiler(func(_ context.Context, _ bundle.BuildInput) (*bundle.BuildOutput, error) {
		return &bundle.BuildOutput{HTML: "<html><body>ok</body></html>"}, nil
	})
	api.h = httpapi.New(httpapi.Deps{Store: api.db, Compiler: compiler})
	pReact := api.json("POST", "/api/projects", "alice", `{"name":"默认 React"}`, 201)["project"].(map[string]any)
	if pReact["engine"] != engine.EngineReact {
		t.Fatalf("with compiler, omitted engine should default to react, got %+v", pReact)
	}
	pVanilla := api.json("POST", "/api/projects", "alice", `{"name":"显式 Vanilla","engine":"vanilla"}`, 201)["project"].(map[string]any)
	if pVanilla["engine"] != engine.EngineVanilla {
		t.Fatalf("explicit vanilla should still work, got %+v", pVanilla)
	}
}

func TestStartRunAutoPlanSkipAndThemeConceptValidation(t *testing.T) {
	got := make(chan orchestrator.RunInput, 2)
	api := newTestAPI(t, testBuilder(func(_ context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
		got <- in
		return orchestrator.RunResult{Status: "done"}, nil
	}))
	id, err := api.db.CreateOwnedProject("alice", "run-options")
	noError(t, err)
	path := "/api/projects/" + id + "/runs"

	// Theme concept overrides are rejected outside plan_approve.
	for _, body := range []string{
		`{"message":"x","theme_radius":"lg"}`,
		`{"message":"x","theme_font":"serif-display"}`,
		`{"message":"x","theme_density":"compact"}`,
		`{"source":"plan_approve","theme_radius":"xl"}`,
		`{"source":"plan_approve","theme_font":"mono"}`,
		`{"source":"plan_approve","theme_density":"dense"}`,
	} {
		api.json("POST", path, "alice", body, 400)
	}

	// Valid auto_plan + skip_plan_gate pass through to orchestrator.RunInput.
	api.json("POST", path, "alice", `{"message":"hello","auto_plan":true,"skip_plan_gate":true}`, 202)
	select {
	case in := <-got:
		if !in.AutoPlan || !in.SkipPlanGate {
			t.Fatalf("expected AutoPlan & SkipPlanGate true, got %+v", in)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first run")
	}
	waitIdle(t, api, "/api/projects/"+id)

	// Valid theme_radius, theme_font, theme_density pass through on plan_approve.
	api.json("POST", path, "alice", `{
		"source":"plan_approve",
		"theme_radius":"lg",
		"theme_font":"serif-display",
		"theme_density":"compact"
	}`, 202)
	select {
	case in := <-got:
		if in.ThemeRadius != "lg" || in.ThemeFont != "serif-display" || in.ThemeDensity != "compact" {
			t.Fatalf("unexpected theme overrides: %+v", in)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for second run")
	}
}

func TestCustomSlugPublicBaseURLAndOGMeta(t *testing.T) {
	api := newTestAPI(t, nil)
	api.h = httpapi.New(httpapi.Deps{
		Store:         api.db,
		PublicBaseURL: "https://atoms.example.com/",
	})

	health := api.json("GET", "/api/health", "", "", 200)
	if health["public_base_url"] != "https://atoms.example.com" {
		t.Fatalf("health public_base_url = %+v", health)
	}

	id1, err := api.db.CreateOwnedProject("alice", "咖啡店收银")
	noError(t, err)
	_, err = api.db.SaveVersion(id1, engine.Version{
		Code: "<!doctype html><html><head></head><body>v1</body></html>",
		Spec: engine.Spec{AppName: "咖啡收银", Summary: "精品咖啡馆点单与收银台"},
	})
	noError(t, err)
	_, err = api.db.SaveVersion(id1, engine.Version{
		Code: "<!doctype html><html><head></head><body>v2 draft</body></html>",
		Spec: engine.Spec{AppName: "咖啡收银", Summary: "未发布草稿摘要"},
	})
	noError(t, err)

	// Default publish produces readable slug and full PublicBaseURL.
	pub := api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1}`, 200)
	defaultSlug := pub["publish_slug"].(string)
	if !regexp.MustCompile(`^coffee-pos-[0-9a-f]{4}$`).MatchString(defaultSlug) {
		t.Fatalf("unexpected default slug: %q", defaultSlug)
	}
	if pub["url"] != "https://atoms.example.com/app/"+defaultSlug {
		t.Fatalf("publish url = %v", pub["url"])
	}

	// Add live record, then switch to a custom slug and confirm data migration.
	api.json("POST", "/api/db/live_"+defaultSlug+"/orders", "", `{"item":"美式"}`, 201)
	api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1,"slug":"Bad_Slug"}`, 400)
	api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1,"slug":"admin"}`, 400)

	customPub := api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1,"slug":"roast-house"}`, 200)
	if customPub["publish_slug"] != "roast-house" || customPub["url"] != "https://atoms.example.com/app/roast-house" {
		t.Fatalf("custom publish response = %+v", customPub)
	}
	items := api.json("GET", "/api/db/live_roast-house/orders", "", "", 200)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["item"] != "美式" {
		t.Fatalf("migrated live records = %+v", items)
	}

	// Another project requesting the same slug gets 409 slug_taken.
	id2, err := api.db.CreateOwnedProject("bob", "另一个咖啡馆")
	noError(t, err)
	_, err = api.db.SaveVersion(id2, engine.Version{Code: "<!doctype html><html><body>bob</body></html>"})
	noError(t, err)
	conflict := api.json("POST", "/api/projects/"+id2+"/publish", "bob", `{"slug":"roast-house"}`, 409)
	if conflict["code"] != "slug_taken" {
		t.Fatalf("expected slug_taken, got %+v", conflict)
	}

	// Published shell page includes OG meta from published v1 (not draft v2), canonical URL, and collapsible badge.
	html := api.call("GET", "/app/roast-house", "", "", 200).Body.String()
	for _, want := range []string{
		`<meta property="og:title" content="咖啡店收银">`,
		`<meta property="og:description" content="精品咖啡馆点单与收银台">`,
		`<meta property="og:type" content="website">`,
		`<meta property="og:url" content="https://atoms.example.com/app/roast-house">`,
		`<meta property="og:image" content="https://atoms.example.com/app/roast-house/screenshot">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`id="clone"`,
		`id="collapse"`,
		`id="expand"`,
		`id="status"`,
		`p:empty { display: none; }`,
		`.pill button {`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("published HTML missing %q", want)
		}
	}
	if strings.Contains(html, ".pill button, .dot") {
		t.Fatalf("published HTML must not reset .dot background via .pill button, .dot")
	}
	if strings.Contains(html, "未发布草稿摘要") || strings.Contains(html, "/api/projects/") && strings.Contains(html, "/versions/") {
		t.Fatalf("published HTML leaked draft summary or private screenshot URL")
	}
}

func TestPublicCatalogSummaryIsolationAndRetiredSlugConflict(t *testing.T) {
	api := newTestAPI(t, nil)

	id1, err := api.db.CreateOwnedProject("alice", "公开目录测试")
	noError(t, err)
	_, err = api.db.SaveVersion(id1, engine.Version{
		Code: "<!doctype html><html><body>v1</body></html>",
		Spec: engine.Spec{AppName: "目录测试", Summary: "公开版摘要"},
	})
	noError(t, err)
	api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1,"slug":"alpha-app"}`, 200)

	// Save v2 draft with a different summary.
	_, err = api.db.SaveVersion(id1, engine.Version{
		Code: "<!doctype html><html><body>v2</body></html>",
		Spec: engine.Spec{AppName: "目录测试", Summary: "未发布草稿摘要"},
	})
	noError(t, err)

	// Public catalog endpoints must serve published v1 summary, never draft v2 summary.
	for _, path := range []string{"/api/projects?scope=published", "/api/projects?published=true"} {
		list := api.json("GET", path, "", "", 200)["projects"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["summary"] != "公开版摘要" {
			t.Fatalf("%s returned %+v, want 公开版摘要", path, list)
		}
	}
	// Owner list keeps latest draft summary.
	ownerList := api.json("GET", "/api/projects", "alice", "", 200)["projects"].([]any)
	if len(ownerList) != 1 || ownerList[0].(map[string]any)["summary"] != "未发布草稿摘要" {
		t.Fatalf("owner list returned %+v, want 未发布草稿摘要", ownerList)
	}

	// Rename project A to beta-app; project B must get 409 slug_taken trying to claim alpha-app.
	api.json("POST", "/api/projects/"+id1+"/publish", "alice", `{"version_n":1,"slug":"beta-app"}`, 200)
	id2, err := api.db.CreateOwnedProject("bob", "抢注测试")
	noError(t, err)
	_, err = api.db.SaveVersion(id2, engine.Version{Code: "<!doctype html><html><body>bob</body></html>"})
	noError(t, err)
	conflict := api.json("POST", "/api/projects/"+id2+"/publish", "bob", `{"slug":"alpha-app"}`, 409)
	if conflict["code"] != "slug_taken" {
		t.Fatalf("expected slug_taken for retired slug, got %+v", conflict)
	}
}

func TestPublishedAppScreenshotRoute(t *testing.T) {
	api := newTestAPI(t, nil)

	pngV1 := []byte("\x89PNG\r\n\x1a\nv1-desktop-screenshot")
	pngV2 := []byte("\x89PNG\r\n\x1a\nv2-draft-screenshot")
	pngMobile := []byte("\x89PNG\r\n\x1a\nv1-mobile-screenshot")

	id, err := api.db.CreateOwnedProject("alice", "截图展示测试")
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><body>v1</body></html>",
		Spec: engine.Spec{AppName: "截图测试", Summary: "v1"},
		Report: engine.Report{
			Screenshots: map[string][]byte{
				sqlitestore.DesktopViewport: pngV1,
				"m375":                      pngMobile,
			},
		},
	})
	noError(t, err)
	pub := api.json("POST", "/api/projects/"+id+"/publish", "alice", `{"version_n":1,"slug":"shot-app"}`, 200)
	if pub["publish_slug"] != "shot-app" {
		t.Fatalf("unexpected publish response: %+v", pub)
	}

	// Save unpublished v2 with a different desktop screenshot.
	_, err = api.db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><body>v2</body></html>",
		Spec: engine.Spec{AppName: "截图测试", Summary: "v2 draft"},
		Report: engine.Report{
			Screenshots: map[string][]byte{
				sqlitestore.DesktopViewport: pngV2,
			},
		},
	})
	noError(t, err)

	// Anonymous GET /app/{slug}/screenshot serves published v1 desktop PNG, never draft v2.
	rec := api.call("GET", "/app/shot-app/screenshot", "", "", 200)
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, no-cache" {
		t.Fatalf("Cache-Control = %q, want public, no-cache", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), pngV1) {
		t.Fatalf("screenshot bytes mismatch: got %q, want %q", rec.Body.Bytes(), pngV1)
	}

	// Unpublishing revokes access immediately (404).
	api.json("DELETE", "/api/projects/"+id+"/publish", "alice", "", 200)
	api.call("GET", "/app/shot-app/screenshot", "", "", 404)

	// Published version without screenshot returns 404.
	idNoShot, err := api.db.CreateOwnedProject("alice", "无截图应用")
	noError(t, err)
	_, err = api.db.SaveVersion(idNoShot, engine.Version{Code: "<!doctype html><html><body>plain</body></html>"})
	noError(t, err)
	api.json("POST", "/api/projects/"+idNoShot+"/publish", "alice", `{"slug":"no-shot-app"}`, 200)
	api.call("GET", "/app/no-shot-app/screenshot", "", "", 404)
	api.call("GET", "/app/missing-slug/screenshot", "", "", 404)
}

func TestValidatePublicBaseURLAndSanitization(t *testing.T) {
	valid := []struct {
		raw, want string
	}{
		{"", ""},
		{"   ", ""},
		{"https://atoms.example.com", "https://atoms.example.com"},
		{"  https://atoms.example.com///  ", "https://atoms.example.com"},
		{"HTTP://127.0.0.1:8080/", "http://127.0.0.1:8080"},
		{"https://atoms.example.com/sub/path/", "https://atoms.example.com/sub/path"},
	}
	for _, tc := range valid {
		got, err := httpapi.ValidatePublicBaseURL(tc.raw)
		if err != nil || got != tc.want {
			t.Errorf("ValidatePublicBaseURL(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}

	invalid := []string{
		"ftp://atoms.example.com",
		"javascript:alert(1)",
		"atoms.example.com",
		"/relative",
		"https://",
		"https://:8080",
		"https://user:pass@atoms.example.com",
		"https://atoms.example.com?preview=1",
		"https://atoms.example.com?",
		"https://atoms.example.com#section",
		"https://atoms.example.com#",
	}
	for _, raw := range invalid {
		if got, err := httpapi.ValidatePublicBaseURL(raw); err == nil {
			t.Errorf("ValidatePublicBaseURL(%q) = (%q, nil), want error", raw, got)
		}
	}

	// httpapi.New drops invalid PublicBaseURL instead of emitting broken share links.
	api := newTestAPI(t, nil)
	api.h = httpapi.New(httpapi.Deps{
		Store:         api.db,
		PublicBaseURL: "https://atoms.example.com?preview=1",
	})
	health := api.json("GET", "/api/health", "", "", 200)
	if _, exists := health["public_base_url"]; exists {
		t.Fatalf("invalid PublicBaseURL should be dropped from /api/health, got %+v", health)
	}
	id, err := api.db.CreateOwnedProject("alice", "链接校验")
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: "<!doctype html><html><body>ok</body></html>"})
	noError(t, err)
	pub := api.json("POST", "/api/projects/"+id+"/publish", "alice", `{"slug":"clean-link"}`, 200)
	if pub["url"] != "/app/clean-link" {
		t.Fatalf("publish url with invalid PublicBaseURL = %v, want /app/clean-link", pub["url"])
	}
}
