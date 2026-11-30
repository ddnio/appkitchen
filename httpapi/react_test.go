package httpapi_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/harness"
	"appkitchen/httpapi"
)

type publishCompiler func(context.Context, bundle.BuildInput) (*bundle.BuildOutput, error)

func (f publishCompiler) Build(ctx context.Context, input bundle.BuildInput) (*bundle.BuildOutput, error) {
	return f(ctx, input)
}

func TestReactCreateVersionCodeAndPublishCache(t *testing.T) {
	api := newTestAPI(t, nil)
	if health := api.json("GET", "/api/health", "", "", 200); health["react_ready"] != false {
		t.Fatalf("health without compiler: %+v", health)
	}
	if out := api.json("POST", "/api/projects", "owner", `{"name":"React test","engine":"react"}`, 503); out["code"] != "compiler_unavailable" {
		t.Fatal(out)
	}
	const production = "<!doctype html><html><head></head><body>production</body></html>"
	calls := 0
	compiler := publishCompiler(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
		calls++
		if in.Mode != bundle.ModePublish || in.Files["src/App.tsx"] != "app" {
			t.Fatalf("incorrect publish input: %+v", in)
		}
		if calls == 1 {
			return nil, errors.New("compile failure")
		}
		return &bundle.BuildOutput{HTML: production}, nil
	})
	withoutCompiler := api.h
	api.h = httpapi.New(httpapi.Deps{Store: api.db, Compiler: compiler})
	if health := api.json("GET", "/api/health", "", "", 200); health["react_ready"] != true {
		t.Fatalf("health with compiler: %+v", health)
	}
	project := api.json("POST", "/api/projects", "owner", `{"name":"React test","engine":"react"}`, 201)["project"].(map[string]any)
	if project["engine"] != engine.EngineReact {
		t.Fatal(project)
	}
	id := project["id"].(string)
	base := "/api/projects/" + id
	files := map[string]string{"src/main.tsx": "main", "src/App.tsx": "app"}
	_, err := api.db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><head></head><body>development</body></html>", Files: files,
		CompileMS: &engine.CompileMS{ESBuild: 12, Tailwind: 3, Total: 15},
	})
	noError(t, err)
	detail := api.json("GET", base, "owner", "", 200)
	current := detail["state"].(map[string]any)["current"].(map[string]any)
	if _, ok := current["code"]; ok {
		t.Fatalf("detail ships version code: %+v", current)
	}
	if _, ok := current["files"]; ok || current["n"] != float64(1) || current["compile_ms"] == nil {
		t.Fatalf("detail current metadata: %+v", current)
	}
	if detail["project"].(map[string]any)["engine"] != engine.EngineReact ||
		detail["state"].(map[string]any)["engine"] != engine.EngineReact ||
		detail["versions"].([]any)[0].(map[string]any)["file_count"] != float64(2) {
		t.Fatal(detail)
	}
	code := api.json("GET", base+"/versions/1/code", "owner", "", 200)
	if len(code) != 4 || code["engine"] != engine.EngineReact || code["files"].(map[string]any)["src/App.tsx"] != "app" ||
		code["compile_ms"].(map[string]any)["tailwind_ms"] != float64(3) || code["code"] != "" {
		t.Fatal(code)
	}
	api.call("GET", base+"/versions/1/code", "someone-else", "", 403)
	sources := api.json("GET", base+"/versions/1/files", "owner", "", 200)
	if sources["engine"] != engine.EngineReact || sources["n"] != float64(1) || len(sources) != 3 ||
		sources["files"].(map[string]any)["src/main.tsx"] != "main" || len(sources["files"].(map[string]any)) != 2 {
		t.Fatal(sources)
	}
	api.call("GET", base+"/versions/1/files", "someone-else", "", 403)
	api.call("GET", base+"/versions/9/files", "owner", "", 404)
	for _, invalid := range []string{`"other"`, `""`, `null`, `1`} {
		api.call("POST", "/api/projects", "owner", `{"engine":`+invalid+`}`, 400)
	}
	defaulted := api.json("POST", "/api/projects", "owner", `{"name":"Default React"}`, 201)["project"].(map[string]any)
	if defaulted["engine"] != engine.EngineReact {
		t.Fatalf("omitted engine with compiler should default to react: %+v", defaulted)
	}
	vanilla := api.json("POST", "/api/projects", "owner", `{"name":"Vanilla","engine":"vanilla"}`, 201)["project"].(map[string]any)
	vanillaID := vanilla["id"].(string)
	_, err = api.db.SaveVersion(vanillaID, engine.Version{Code: "<html><body>vanilla HTML</body></html>"})
	noError(t, err)
	vanillaCode := api.json("GET", "/api/projects/"+vanillaID+"/versions/1/code", "owner", "", 200)
	if len(vanillaCode) != 2 || vanillaCode["engine"] != engine.EngineVanilla || vanillaCode["code"] != "<html><body>vanilla HTML</body></html>" {
		t.Fatal(vanillaCode)
	}
	if files := api.json("GET", "/api/projects/"+vanillaID+"/versions/1/files", "owner", "", 200); len(files["files"].(map[string]any)) != 0 {
		t.Fatal(files)
	}

	// Without a compiler a React version is never published as its dev bundle.
	api.h = withoutCompiler
	if out := api.json("POST", base+"/publish", "owner", "", 503); out["code"] != "compiler_unavailable" {
		t.Fatal(out)
	}
	api.call("POST", "/api/projects/"+vanillaID+"/publish", "owner", "", 200)
	api.h = httpapi.New(httpapi.Deps{Store: api.db, Compiler: compiler})
	if p, err := api.db.Project(id); err != nil || p.PublishedVersionN != 0 || calls != 0 {
		t.Fatalf("publish without compiler: %+v, %v, %d calls", p, err, calls)
	}
	if failed := api.call("POST", base+"/publish", "owner", "", 500); !strings.Contains(failed.Body.String(), "发布编译失败") {
		t.Fatal(failed.Body)
	}
	p, err := api.db.Project(id)
	noError(t, err)
	if p.PublishedVersionN != 0 {
		t.Fatal("failed build published a version")
	}
	published := api.json("POST", base+"/publish", "owner", "", 200)
	url := published["url"].(string)
	api.call("GET", url, "", "", 200)
	page := api.call("GET", url+"/doc", "", "", 200)
	if !strings.Contains(page.Body.String(), "production") || strings.Contains(page.Body.String(), "development") {
		t.Fatal("published page did not serve production HTML")
	}
	api.call("POST", base+"/publish", "owner", `{"version_n":1}`, 200)
	api.call("GET", url, "", "", 200)
	if calls != 2 {
		t.Fatalf("compiled cached version again: %d calls", calls)
	}
}

func TestLegacyReactPreviewAndPublication(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateProjectWithEngine("owner", "旧版 React", engine.EngineReact)
	noError(t, err)
	const dev = "<!doctype html><html><head></head><body>legacy development</body></html>"
	const prod = "<!doctype html><html><head></head><body>legacy production</body></html>"
	const themeRule = ".hidden{display:none!important}"
	n, err := api.db.SaveVersion(id, engine.Version{Code: dev, Files: map[string]string{"src/App.tsx": "published source"}})
	noError(t, err)
	slug, _, err := api.db.Publish(id, n)
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: dev, Files: map[string]string{"src/App.tsx": "newer source"}})
	noError(t, err)
	// Rows written before Phase 2 kept the development bundle next to the files.
	legacyRows(t, api, "UPDATE versions SET code = ?, source_hash = '' WHERE project_id = ?", dev, id)
	url := "/app/" + slug
	preview := api.json("GET", "/api/projects/"+id+"/versions/1/render", "owner", "", 200)["html"].(string)
	if strings.Contains(preview, themeRule) || !strings.Contains(preview, "atoms-probe") || !strings.Contains(preview, "legacy development") {
		t.Fatal("legacy React preview did not receive runtime-only injection")
	}
	if out := api.json("GET", url, "", "", 503); out["code"] != "compiler_unavailable" {
		t.Fatal(out)
	}
	withoutCompiler := api.h
	calls := 0
	api.h = httpapi.New(httpapi.Deps{Store: api.db, Compiler: publishCompiler(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
		calls++
		if in.Mode != bundle.ModePublish || in.Files["src/App.tsx"] != "published source" {
			t.Fatalf("unexpected build input: %+v", in)
		}
		return &bundle.BuildOutput{HTML: prod}, nil
	})})
	checkPage := func() {
		t.Helper()
		api.call("GET", url, "", "", 200)
		page := api.call("GET", url+"/doc", "", "", 200).Body.String()
		if !strings.Contains(page, "legacy production") || !strings.Contains(page, "atoms-db") || strings.Contains(page, "atoms-probe") ||
			strings.Contains(page, "legacy development") || strings.Contains(page, themeRule) {
			t.Fatal("legacy React publication did not receive the production build and bridge-only injection")
		}
	}
	checkPage()
	checkPage()
	api.h = withoutCompiler
	checkPage()
	if calls != 1 {
		t.Fatalf("compile calls = %d", calls)
	}

	vanillaID, err := api.db.CreateOwnedProject("owner", "Vanilla")
	noError(t, err)
	vanillaCode := "<!doctype html><html><head><!-- " + harness.ReactMarker + " --></head><body>Vanilla</body></html>"
	n, err = api.db.SaveVersion(vanillaID, engine.Version{Code: vanillaCode})
	noError(t, err)
	slug, _, err = api.db.Publish(vanillaID, n)
	noError(t, err)
	preview = api.json("GET", "/api/projects/"+vanillaID+"/versions/1/render", "owner", "", 200)["html"].(string)
	page := api.call("GET", "/app/"+slug+"/doc", "", "", 200).Body.String()
	if !strings.Contains(preview, themeRule) || !strings.Contains(page, themeRule) {
		t.Fatal("vanilla preview and publication should receive the theme despite the comment")
	}
}

// legacyRows rewrites stored rows directly, to stand in for data written by older servers.
func legacyRows(t *testing.T, api testAPI, query string, args ...any) {
	t.Helper()
	raw, err := sql.Open("sqlite", api.path)
	noError(t, err)
	defer raw.Close()
	_, err = raw.Exec(query, args...)
	noError(t, err)
}
