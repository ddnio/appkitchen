package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/design"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/platform/runner"
)

// planClient answers by request kind and schema, so parallel stage 2 order does not matter.
type planClient struct {
	mu      sync.Mutex
	replies map[string]string
	calls   map[string]int
	coding  func(context.Context) error
}

func (c *planClient) Complete(ctx context.Context, req llm.Req) (string, error) {
	return c.Stream(ctx, req, nil)
}

func (c *planClient) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	key := string(req.Kind)
	if req.Kind == llm.Planning {
		key = req.SchemaName
	}
	c.mu.Lock()
	c.calls[key]++
	text, ok := c.replies[key]
	coding := c.coding
	c.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("没有 %s 的预设回复", key)
	}
	if req.Kind == llm.Coding && coding != nil {
		if err := coding(ctx); err != nil {
			return "", err
		}
	}
	if delta != nil {
		delta(text)
	}
	return text, nil
}

func (c *planClient) count(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[key]
}

func (c *planClient) setCoding(f func(context.Context) error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.coding = f
}

type passChecker struct{}

func (passChecker) Run(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
	report := engine.Report{Screenshots: map[string][]byte{"d1280": []byte("d"), "m375": []byte("m")}}
	for _, c := range in.Checks {
		report.Checks = append(report.Checks, engine.CheckReport{ID: c.ID, Pass: true, FailedStep: -1})
	}
	return report, nil
}

func waitIdle(t *testing.T, api testAPI, path string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		detail := api.json("GET", path, "alice", "", 200)
		if detail["active_run"] == nil {
			return detail
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("run did not finish")
	return nil
}

func TestPlanGateHTTPFlow(t *testing.T) {
	markup := "<!doctype html>\n<html>\n<head><title>清单</title></head>\n<body>\n<p data-testid=\"todo-list\">待办清单</p>\n</body>\n</html>"
	core := engine.Spec{AppName: "清单", Summary: "待办清单",
		Features: []engine.Feature{{ID: "F1", Title: "添加待办"}, {ID: "F2", Title: "完成勾选"}},
		Data:     []engine.Collection{}, TestIDs: map[string]engine.TestID{"todo-list": {Desc: "待办列表"}},
		UI: engine.UI{Layout: "单列", Style: "简洁"}, Theme: &engine.ThemeSpec{Preset: design.Presets()[0]}}
	checks := agents.PlannerChecks{AcceptanceChecks: []engine.Check{{ID: "A1", Desc: "列表存在",
		Steps: []engine.Step{{"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}}}}}
	client := &planClient{calls: map[string]int{}, replies: map[string]string{
		string(llm.Routing):     agents.Context(engine.Route{Route: "new_app", Reason: "新建", Instruction: "做一个清单", UserFacing: "开始。"}),
		"spec":                  agents.Context(core),
		"planner_checks":        agents.Context(checks),
		string(llm.Coding):      `<atoms-file name="index.html">` + markup + "</atoms-file><atoms-summary>完成</atoms-summary>",
		string(llm.Summarizing): agents.Context(agents.Summary{Summary: "已完成。"}),
	}}
	api := newTestAPI(t, runner.EngineBuilder{Deps: orchestrator.Deps{LLM: client, Checker: passChecker{}, Seeder: orchestrator.NoSeed}})
	id, err := api.db.CreateOwnedProject("alice", "plan")
	noError(t, err)
	path := "/api/projects/" + id

	api.json("POST", path+"/runs", "alice", `{"message":"x","theme_preset":"`+design.Presets()[1]+`"}`, 400)
	api.json("POST", path+"/runs", "alice", `{"source":"plan_approve","theme_preset":"no-such-preset"}`, 400)
	api.json("POST", path+"/runs", "alice", `{"source":"plan_approve","edited_features":[{"title":"无 id"}]}`, 400)

	stale := func(runID string) {
		t.Helper()
		got := api.json("POST", path+"/runs", "alice", fmt.Sprintf(`{"source":"plan_approve","plan_run_id":%q}`, runID), 409)
		want := map[string]any{"error": "计划已更新或失效，请刷新后重试", "code": "plan_stale"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("stale response %+v", got)
		}
	}
	stale("run_missing")
	proposal := api.json("POST", path+"/runs", "alice", `{"message":"做一个清单","plan_gate":true}`, 202)
	detail := waitIdle(t, api, path)
	state := detail["state"].(map[string]any)
	plan, ok := state["pending_plan"].(map[string]any)
	if !ok || len(detail["versions"].([]any)) != 0 || client.count(string(llm.Coding)) != 0 {
		t.Fatalf("gated detail %+v, calls %v", detail, client.calls)
	}
	if plainChecks := plan["plain_checks"].([]any); len(plainChecks) < 3 || len(plainChecks) > 6 {
		t.Fatalf("plain checks %v", plainChecks)
	}
	listed := api.call("GET", path+"/events/list?after_seq=0", "alice", "", 200).Body.String()
	if !strings.Contains(listed, `"plan_proposed"`) || !strings.Contains(listed, `"waiting_user"`) {
		t.Fatalf("events %s", listed)
	}
	runID := plan["run_id"].(string)
	if runID != proposal["run_id"] || !strings.Contains(listed, `"run_id":"`+runID+`"`) {
		t.Fatalf("pending plan run %s is not the scheduled run", runID)
	}
	stale("run_old")
	stale("")
	assertPending := func(detail map[string]any) {
		t.Helper()
		if !reflect.DeepEqual(detail["state"].(map[string]any)["pending_plan"], plan) || len(detail["versions"].([]any)) != 0 {
			t.Fatalf("uncommitted run changed the plan or versions: %+v", detail)
		}
	}
	for _, source := range []string{"fix", "chip"} {
		api.json("POST", path+"/runs", "alice", fmt.Sprintf(`{"source":%q}`, source), 202)
		assertPending(waitIdle(t, api, path))
	}
	approval := fmt.Sprintf(`{"source":"plan_approve","plan_run_id":%q}`, runID)
	client.setCoding(func(context.Context) error { return errors.New("coding unavailable") })
	api.json("POST", path+"/runs", "alice", approval, 202)
	assertPending(waitIdle(t, api, path))

	codingStarted := make(chan struct{})
	client.setCoding(func(ctx context.Context) error {
		close(codingStarted)
		<-ctx.Done()
		return ctx.Err()
	})
	api.json("POST", path+"/runs", "alice", approval, 202)
	select {
	case <-codingStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("approval did not start coding")
	}
	assertPending(api.json("GET", path, "alice", "", 200))
	if got := api.json("POST", path+"/stop", "alice", "", 200); got["stopped"] != true {
		t.Fatalf("stop response %+v", got)
	}
	assertPending(waitIdle(t, api, path))
	client.setCoding(nil)

	preset := design.Presets()[1]
	api.json("POST", path+"/runs", "alice",
		fmt.Sprintf(`{"source":"plan_approve","plan_run_id":%q,"edited_features":[{"id":"F2","title":"标记完成"}],"theme_preset":%q}`, runID, preset), 202)
	detail = waitIdle(t, api, path)
	if _, pending := detail["state"].(map[string]any)["pending_plan"]; pending || len(detail["versions"].([]any)) != 1 {
		t.Fatalf("approved detail %+v\nevents %s", detail, api.call("GET", path+"/events/list?after_seq=0", "alice", "", 200).Body)
	}
	if client.count("spec") != 1 || client.count(string(llm.Routing)) != 1 || client.count(string(llm.Coding)) != 3 {
		t.Fatalf("approval calls %v", client.calls)
	}
	stale(runID)
	loaded, err := api.db.LoadState(id)
	noError(t, err)
	if loaded.Spec.Features[1].Title != "标记完成" || loaded.Spec.Theme.Preset != preset {
		t.Fatalf("committed spec %+v", loaded.Spec)
	}
	if png := api.call("GET", path+"/versions/1/screenshot?viewport=m375", "alice", "", 200).Body.String(); png != "m" {
		t.Fatalf("mobile screenshot %q", png)
	}
}

func TestScreenshotViewportsAndLintInVersion(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "shots")
	noError(t, err)
	lint := []engine.LintIssue{{Rule: "L1", Severity: "error", Viewport: "m375", Message: "横向溢出",
		Selector: "main", Rect: &engine.LintRect{W: 400, H: 20}}}
	_, err = api.db.SaveVersion(id, engine.Version{Code: "<html></html>", Report: engine.Report{Lint: lint,
		Screenshots: map[string][]byte{"d1280": []byte("desktop"), "m375": []byte("mobile")}}})
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: "<html></html>", Report: engine.Report{Screenshot: []byte("legacy")}})
	noError(t, err)
	path := "/api/projects/" + id + "/versions/"

	version := api.json("GET", path+"1", "alice", "", 200)["version"].(map[string]any)
	if !reflect.DeepEqual(version["screenshots"], []any{"d1280", "m375"}) {
		t.Fatalf("screenshots %v", version["screenshots"])
	}
	gotLint := version["report"].(map[string]any)["lint"].([]any)
	if len(gotLint) != 1 || gotLint[0].(map[string]any)["rule"] != "L1" || gotLint[0].(map[string]any)["rect"] == nil {
		t.Fatalf("lint %v", gotLint)
	}
	for query, want := range map[string]string{"": "desktop", "?viewport=d1280": "desktop", "?viewport=m375": "mobile"} {
		w := api.call("GET", path+"1/screenshot"+query, "alice", "", 200)
		if w.Body.String() != want || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatalf("screenshot%s = %q %v", query, w.Body, w.Header())
		}
	}
	api.call("GET", path+"1/screenshot?viewport=tablet", "alice", "", 400)
	api.call("GET", path+"9/screenshot", "alice", "", 404)

	if body := api.call("GET", path+"2/screenshot", "alice", "", 200).Body.String(); body != "legacy" {
		t.Fatalf("legacy fallback %q", body)
	}
	api.call("GET", path+"2/screenshot?viewport=m375", "alice", "", 404)
	legacy := api.json("GET", path+"2", "alice", "", 200)["version"].(map[string]any)
	if !reflect.DeepEqual(legacy["screenshots"], []any{"d1280"}) {
		t.Fatalf("legacy screenshots %v", legacy["screenshots"])
	}
	api.call("GET", path+"2/screenshot", "bob", "", 403)
	api.call("GET", path+"1/screenshot?owner=alice", "", "", 403)
	api.call("GET", path+"1/screenshot?owner=", "alice", "", 403)
}
