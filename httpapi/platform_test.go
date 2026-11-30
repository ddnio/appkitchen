package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/orchestrator"
	"appkitchen/harness"
	"appkitchen/httpapi"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

type testAPI struct {
	t    *testing.T
	h    http.Handler
	db   *sqlitestore.Store
	path string // SQLite file behind db.
}

func newTestAPI(t *testing.T, builder runner.Builder) testAPI {
	t.Helper()
	path := filepath.Join(t.TempDir(), "api.db")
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
	web := t.TempDir()
	noError(t, os.WriteFile(filepath.Join(web, "index.html"), []byte("<main>workspace</main>"), 0600))
	noError(t, os.WriteFile(filepath.Join(web, "main.js"), []byte("/* asset */"), 0600))
	return testAPI{t, httpapi.New(httpapi.Deps{Store: db, Runner: runs, WebDir: web}), db, path}
}

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (api testAPI) call(method, path, owner, body string, status int) *httptest.ResponseRecorder {
	api.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if owner != "" {
		req.Header.Set("X-Owner", owner)
	}
	w := httptest.NewRecorder()
	api.h.ServeHTTP(w, req)
	if w.Code != status {
		api.t.Fatalf("%s %s: status %d, want %d, body %s", method, path, w.Code, status, w.Body)
	}
	return w
}

func (api testAPI) json(method, path, owner, body string, status int) map[string]any {
	api.t.Helper()
	w := api.call(method, path, owner, body, status)
	var out map[string]any
	noError(api.t, json.Unmarshal(w.Body.Bytes(), &out))
	return out
}

func TestOwnerIsolationAndProjectLifecycle(t *testing.T) {
	api := newTestAPI(t, nil)
	health := api.json("GET", "/api/health", "", "", 200)
	if health["ok"] != true || health["llm_configured"] != false || health["model_fast"] != "" || health["model_strong"] != "" {
		t.Fatalf("health: %+v", health)
	}
	project := api.json("POST", "/api/projects", "alice", `{"name":"私有项目"}`, 201)["project"].(map[string]any)
	id := project["id"].(string)
	path := "/api/projects/" + id
	if project["version_count"] != float64(0) || project["publish_slug"] != "" || project["has_screenshot"] != false {
		t.Fatalf("new project: %+v", project)
	}
	api.json("POST", "/api/projects", "", "{}", 403)
	bob := api.json("POST", "/api/projects", "bob", "", 201)["project"].(map[string]any)
	for who, want := range map[string]string{"alice": id, "bob": bob["id"].(string)} {
		list := api.json("GET", "/api/projects", who, "", 200)["projects"].([]any)
		if len(list) != 1 || list[0].(map[string]any)["id"] != want {
			t.Fatalf("%s project list: %+v", who, list)
		}
	}
	if list := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any); len(list) != 0 {
		t.Fatalf("unpublished project exposed: %+v", list)
	}

	dev := "/api/db/dev_" + id + "/tasks"
	for _, check := range []struct{ method, path string }{
		{"GET", path}, {"PATCH", path}, {"DELETE", path}, {"POST", path + "/clone"},
		{"POST", path + "/runs"}, {"POST", path + "/stop"}, {"GET", path + "/events"},
		{"GET", path + "/events/list"}, {"GET", path + "/versions/1"}, {"GET", path + "/versions/1/render"},
		{"GET", path + "/versions/1/screenshot"}, {"POST", path + "/versions/1/restore"},
		{"GET", path + "/data"}, {"GET", path + "/data?env=live"}, {"DELETE", path + "/data/tasks/r_any"},
		{"POST", path + "/publish"}, {"DELETE", path + "/publish"},
		{"GET", dev}, {"POST", dev}, {"PATCH", dev + "/r_any"}, {"DELETE", dev + "/r_any"},
	} {
		separator := "?"
		if strings.Contains(check.path, "?") {
			separator = "&"
		}
		api.json(check.method, check.path+separator+"owner=alice", "bob", "{}", 403)
	}

	api.json("GET", path+"?owner=alice", "", "", 403)
	detail := api.json("GET", path, "alice", "", 200)
	if detail["active_run"] != nil || len(detail["versions"].([]any)) != 0 {
		t.Fatalf("empty detail: %+v", detail)
	}
	renamed := api.json("PATCH", path, "alice", `{"name":"新标题"}`, 200)["project"].(map[string]any)
	if renamed["name"] != "新标题" {
		t.Fatalf("renamed project: %+v", renamed)
	}
	one := engine.Version{
		Code:   "<html>\r\n<head data-test='😊'><title>v1</title></head><body>第一版</body></html>",
		Spec:   engine.Spec{AppName: "v1", AcceptanceChecks: []engine.Check{{ID: "A1"}}},
		Report: engine.Report{Checks: []engine.CheckReport{{ID: "A1", Pass: true}}, MS: 11, Screenshot: []byte("fake png")},
		Route:  "new_app", Score: engine.Score{1, 1},
	}
	_, err := api.db.SaveVersion(id, one)
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: "<html><body>第二版</body></html>", Spec: engine.Spec{AppName: "v2"}, ParentN: 1})
	noError(t, err)
	render := api.json("GET", path+"/versions/1/render", "alice", "", 200)
	prefix := "<!doctype html><html>\n<head data-test='😊'>"
	if render["html"] != prefix+harness.Injection()+"<title>v1</title></head><body>第一版</body></html>" ||
		render["inject_line"] != float64(2) || render["inject_col"] != float64(22) || render["inject_len"].(float64) <= 0 ||
		strings.Contains(harness.Injection(), "\n") {
		t.Fatalf("injection coordinates: line=%v col=%v len=%v", render["inject_line"], render["inject_col"], render["inject_len"])
	}
	version := api.json("GET", path+"/versions/1", "alice", "", 200)["version"].(map[string]any)
	if version["code"] != one.Code || version["score"].([]any)[0] != float64(1) || version["report"].(map[string]any)["ms"] != float64(11) {
		t.Fatalf("version response: %+v", version)
	}
	image := api.call("GET", path+"/versions/1/screenshot", "alice", "", 200)
	if image.Header().Get("Content-Type") != "image/png" || image.Body.String() != "fake png" {
		t.Fatalf("screenshot response: %+v", image)
	}
	api.json("GET", path+"/versions/2/screenshot", "alice", "", 404)

	first := api.json("POST", dev, "alice", `{"title":"dev only"}`, 201)["item"].(map[string]any)
	data := api.json("GET", path+"/data", "alice", "", 200)
	if data["env"] != "dev" || data["app_id"] != "dev_"+id || len(data["collections"].(map[string]any)["tasks"].([]any)) != 1 {
		t.Fatalf("data viewer: %+v", data)
	}
	restored := api.json("POST", path+"/versions/1/restore", "alice", "", 200)["version"].(map[string]any)
	if restored["n"] != float64(3) || restored["parent_n"] != float64(1) || restored["checks_passed"] != float64(1) ||
		restored["checks_total"] != float64(1) || restored["has_screenshot"] != true {
		t.Fatalf("restore response: %+v", restored)
	}
	detail = api.json("GET", path, "alice", "", 200)
	state := detail["state"].(map[string]any)
	if state["current"].(map[string]any)["n"] != float64(3) || state["spec"].(map[string]any)["app_name"] != "v1" {
		t.Fatalf("restore did not become current: %+v", state)
	}
	api.json("DELETE", path+"/data/tasks/"+first["id"].(string), "alice", "", 200)
	if remaining := api.json("GET", path+"/data", "alice", "", 200)["collections"].(map[string]any); len(remaining) != 0 {
		t.Fatalf("unexpected collections: %+v", remaining)
	}
	api.json("DELETE", path, "alice", "", 200)
	api.json("GET", path, "alice", "", 404)
}

func TestPublicationCloneAndLiveData(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", `应用 <tag>`)
	noError(t, err)
	path := "/api/projects/" + id
	first := "<!doctype html><html><head></head><body>发布 v1<script>window.mark = '安全内容';</script></body></html>"
	second := "<html><body>未发布草稿 v2</body></html>"
	_, err = api.db.SaveVersion(id, engine.Version{Code: first, Spec: engine.Spec{AppName: "published"}})
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: second, Spec: engine.Spec{
		AppName: "latest",
		Changelog: []engine.Change{
			{Version: 1, Route: "new_app"}, {Version: 2, Route: "small_edit"},
		},
	}})
	noError(t, err)
	_, err = api.db.Add("dev_"+id, "tasks", engine.Record{"title": "private"})
	noError(t, err)

	pub := api.json("POST", path+"/publish", "alice", `{"version_n":1}`, 200)
	slug, url := pub["publish_slug"].(string), pub["url"].(string)
	if slug == "" || url != "/app/"+slug || pub["version_n"] != float64(1) {
		t.Fatalf("publish response: %+v", pub)
	}
	projects := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any)
	if len(projects) != 1 || projects[0].(map[string]any)["id"] != id {
		t.Fatalf("published projects: %+v", projects)
	}
	page := api.call("GET", url, "", "", 200).Body.String()
	for _, want := range []string{`sandbox="allow-scripts allow-forms`, "复制一份来改", `<script src="/atoms-host.js">`,
		"AtomsHost.attach(frame", "live_" + slug, "frame.src =", "应用 &lt;tag&gt;", "/app/" + slug + "/doc?h="} {
		if !strings.Contains(page, want) {
			t.Fatalf("published shell missing %q", want)
		}
	}
	if strings.Contains(page, "未发布草稿 v2") || strings.Contains(page, "window.mark") || strings.Contains(page, "发布 v1") {
		t.Fatal("published shell used the draft or embedded app code outside the sandbox")
	}
	app := api.call("GET", url+"/doc", "", "", 200)
	if body := app.Body.String(); !strings.Contains(body, "发布 v1") || !strings.Contains(body, "atoms-db") ||
		strings.Contains(body, "atoms-probe") || strings.Contains(body, "未发布草稿 v2") {
		t.Fatalf("published document: %.300s", body)
	}
	if csp := app.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") {
		t.Fatalf("published document CSP %q", csp)
	}
	api.json("GET", path, "bob", "", 403)
	api.json("POST", "/api/db/live_madeup/tasks", "", "{}", 404)
	api.json("POST", "/api/db/verify_run/tasks", "", "{}", 404)
	live := "/api/db/live_" + slug + "/tasks"
	item := api.json("POST", live, "", `{"title":"live","done":false}`, 201)["item"].(map[string]any)
	rid := item["id"].(string)
	item = api.json("PATCH", live+"/"+rid, "", `{"done":true,"id":"spoof"}`, 200)["item"].(map[string]any)
	if item["id"] != rid || item["done"] != true {
		t.Fatalf("updated live item: %+v", item)
	}
	got := api.json("GET", live, "", "", 200)["items"].([]any)
	if len(got) != 1 || got[0].(map[string]any)["title"] != "live" {
		t.Fatalf("live listing: %+v", got)
	}
	if result := api.json("GET", path+"/data?env=live", "alice", "", 200); result["app_id"] != "live_"+slug ||
		len(result["collections"].(map[string]any)["tasks"].([]any)) != 1 {
		t.Fatalf("live viewer: %+v", result)
	}

	clone := api.json("POST", path+"/clone", "bob", `{"name":"My copy"}`, 201)["project"].(map[string]any)
	cloneID := clone["id"].(string)
	cloned := api.json("GET", "/api/projects/"+cloneID+"/versions/1", "bob", "", 200)["version"].(map[string]any)
	if cloneID == id || clone["name"] != "My copy" || clone["publish_slug"] != "" || cloned["code"] != first ||
		cloned["spec"].(map[string]any)["app_name"] != "published" {
		t.Fatalf("cloned summary %+v version %+v", clone, cloned)
	}
	checkCloneHistory := func(version map[string]any) {
		t.Helper()
		changes := version["spec"].(map[string]any)["changelog"].([]any)
		if len(changes) != 1 || changes[0].(map[string]any)["version"] != float64(1) ||
			changes[0].(map[string]any)["route"] != "clone" {
			t.Fatalf("cloned changelog: %+v", changes)
		}
	}
	checkCloneHistory(cloned)
	if rows := api.json("GET", "/api/db/dev_"+cloneID+"/tasks", "bob", "", 200)["items"].([]any); len(rows) != 0 {
		t.Fatalf("clone copied app rows: %+v", rows)
	}

	api.json("DELETE", path+"/publish", "alice", "", 200)
	api.json("GET", url, "", "", 404)
	api.json("POST", live, "", "{}", 404)
	api.json("POST", path+"/clone", "bob", "{}", 403)
	ownedClone := api.json("POST", path+"/clone", "alice", "{}", 201)["project"].(map[string]any)
	ownedVersion := api.json("GET", "/api/projects/"+ownedClone["id"].(string)+"/versions/1", "alice", "", 200)["version"].(map[string]any)
	if ownedVersion["code"] != second || ownedVersion["spec"].(map[string]any)["app_name"] != "latest" {
		t.Fatalf("owner clone did not use latest draft: %+v", ownedVersion)
	}
	checkCloneHistory(ownedVersion)
	repub := api.json("POST", path+"/publish", "alice", "{}", 200)
	if repub["publish_slug"] != slug || repub["version_n"] != float64(2) {
		t.Fatalf("republish response %+v", repub)
	}
	if rows := api.json("GET", live, "", "", 200)["items"].([]any); len(rows) != 1 {
		t.Fatalf("live data after republication %+v", rows)
	}
	api.json("DELETE", live+"/"+rid, "", "", 200)
	api.json("DELETE", live+"/"+rid, "", "", 200)
	api.json("DELETE", path, "alice", "", 200)
	api.json("GET", live, "", "", 404)
}

func TestStaticFallback(t *testing.T) {
	api := newTestAPI(t, nil)
	for _, path := range []string{"/", "/p/p_something", "/projects"} {
		if body := api.call("GET", path, "", "", 200).Body.String(); body != "<main>workspace</main>" {
			t.Fatalf("%s body %q", path, body)
		}
	}
	if body := api.call("GET", "/main.js", "", "", 200).Body.String(); body != "/* asset */" {
		t.Fatalf("asset body %q", body)
	}
	api.call("GET", "/api/unhandled", "", "", 404)
	api.call("GET", "/app/unhandled", "", "", 404)
	api.call("POST", "/harness.html", "", "", 405)
}

type testBuilder func(context.Context, orchestrator.RunInput) (orchestrator.RunResult, error)

func (b testBuilder) RunTurn(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
	return b(ctx, in)
}

func TestRunConflictStopAndSSECursor(t *testing.T) {
	type observed struct {
		ctx context.Context
		in  orchestrator.RunInput
	}
	inputs := make(chan observed, 1)
	api := newTestAPI(t, testBuilder(func(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
		inputs <- observed{ctx, in}
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))
	id, err := api.db.CreateOwnedProject("alice", "run")
	noError(t, err)
	_, err = api.db.AppendEvent(events.Event{ProjectID: id, RunID: "old", Type: events.Custom})
	noError(t, err)
	path := "/api/projects/" + id
	run := api.json("POST", path+"/runs", "alice",
		`{"message":"fix this","source":"fix","fix_error":{"kind":"error","msg":"failed","line":4,"col":7}}`, 202)
	runID := run["run_id"].(string)
	if runID == "" || run["status"] != "running" {
		t.Fatalf("start response %+v", run)
	}
	var input observed
	select {
	case input = <-inputs:
	case <-time.After(5 * time.Second):
		t.Fatal("run never started")
	}
	if input.in.Message != "fix this" || input.in.Source != "fix" || input.in.FixError == nil || input.in.FixError.Col != 7 {
		t.Fatalf("builder input: %+v", input.in)
	}
	api.json("POST", path+"/runs", "alice", "{}", 409)
	api.json("DELETE", path, "alice", "", 409)
	api.json("POST", path+"/versions/1/restore", "alice", "", 409)
	active := api.json("GET", path, "alice", "", 200)["active_run"].(map[string]any)
	if active["run_id"] != runID || active["status"] != "running" || active["started_at"] == "" {
		t.Fatalf("active run: %+v", active)
	}

	server := httptest.NewServer(api.h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL+path+"/events?owner=alice&after_seq=0", nil)
	noError(t, err)
	req.Header.Set("Last-Event-ID", "1")
	resp, err := server.Client().Do(req)
	noError(t, err)
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("X-Accel-Buffering") != "no" || resp.Header.Get("Cache-Control") != "no-cache" ||
		resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("SSE headers: status=%d %+v", resp.StatusCode, resp.Header)
	}
	read := bufio.NewReader(resp.Body)
	event := func() string {
		t.Helper()
		var b strings.Builder
		for {
			line, err := read.ReadString('\n')
			if err != nil && err != io.EOF {
				t.Fatal(err)
			}
			if line == "\n" || err == io.EOF {
				return b.String()
			}
			b.WriteString(line)
		}
	}
	if e := event(); !strings.HasPrefix(e, "id: 2\nevent: RUN_STARTED\n") || !strings.Contains(e, runID) {
		t.Fatalf("started event %q", e)
	}
	noError(t, runner.Emit(input.ctx, events.Event{Type: events.StateSnapshot}))
	if e := event(); !strings.HasPrefix(e, "event: STATE_SNAPSHOT\n") || strings.Contains(e, "id:") || !strings.Contains(e, `"seq":0`) {
		t.Fatalf("snapshot event %q", e)
	}
	if out := api.json("POST", path+"/stop", "alice", "", 200); out["stopped"] != true {
		t.Fatalf("stop response %+v", out)
	}
	if e := event(); !strings.HasPrefix(e, "id: 3\nevent: RUN_FINISHED\n") || !strings.Contains(e, `"status":"stopped"`) {
		t.Fatalf("finished event %q", e)
	}
	if detail := api.json("GET", path, "alice", "", 200); detail["active_run"] != nil {
		t.Fatalf("run remained active: %+v", detail)
	}
	list := api.json("GET", path+"/events/list?after_seq=2", "alice", "", 200)["events"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["type"] != events.RunFinished {
		t.Fatalf("persisted events %+v", list)
	}
}
