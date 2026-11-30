package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/store/memstore"
)

type checkFunc func(context.Context, engine.VerifyInput) (engine.Report, error)

func (f checkFunc) Run(ctx context.Context, in engine.VerifyInput) (engine.Report, error) {
	return f(ctx, in)
}

const markup = "<!doctype html>\n<html>\n<head><title>清单</title></head>\n<body>\n<p data-testid=\"todo-list\">待办清单</p>\n<script>\nconst count = 1;\n</script>\n</body>\n</html>"

func full(code string) string {
	return `<atoms-file name="index.html">` + code + "</atoms-file><atoms-summary>完成</atoms-summary>"
}
func edit(before, after string) string {
	return "<atoms-edit><atoms-search>" + before + "</atoms-search><atoms-replace>" + after + "</atoms-replace></atoms-edit>"
}

func fake(kind llm.Kind, output any) llm.FakeReply {
	text, ok := output.(string)
	if !ok {
		text = agents.Context(output)
	}
	return llm.FakeReply{Kind: kind, Text: text}
}

func spec() engine.Spec {
	return engine.Spec{AppName: "清单", Summary: "待办清单",
		Features:         []engine.Feature{{ID: "F1", Title: "清单"}},
		Data:             []engine.Collection{},
		TestIDs:          map[string]engine.TestID{"todo-list": {Desc: "待办列表"}},
		UI:               engine.UI{Layout: "单列", Style: "简洁"},
		AcceptanceChecks: []engine.Check{{ID: "A1", Desc: "列表存在", Steps: []engine.Step{{"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}}}},
	}
}

var summary = agents.Summary{Summary: "已提交待办清单。", Suggestions: []engine.Suggestion{
	{Label: "改颜色", Route: "small_edit", Instruction: "改变标题颜色"},
	{Label: "改标题", Route: "small_edit", Instruction: "改变标题文案"},
	{Label: "加字段", Route: "big_edit", Instruction: "增加截止日字段"},
}}

var newRoute = engine.Route{Route: "new_app", Reason: "新建", Instruction: "做一个清单", UserFacing: "开始做清单。"}

func deps(t *testing.T, client llm.Client, checker engine.Checker) (orchestrator.Deps, *memstore.Store, string, *[]events.Event) {
	t.Helper()
	store := memstore.New()
	id, err := store.CreateProject("本地测试")
	if err != nil {
		t.Fatal(err)
	}
	var emitted []events.Event
	d := orchestrator.Deps{Seeder: orchestrator.NoSeed, Store: store, Checker: checker, LLM: client, Sink: events.SinkFunc(func(e events.Event) { emitted = append(emitted, e) })}
	return d, store, id, &emitted
}

func goodReport(in engine.VerifyInput) engine.Report {
	report := engine.Report{}
	for _, c := range in.Checks {
		report.Checks = append(report.Checks, engine.CheckReport{ID: c.ID, Pass: true, FailedStep: -1})
	}
	return report
}

func customCount(list []events.Event, name string) int {
	count := 0
	for _, ev := range list {
		if ev.Type != events.Custom {
			continue
		}
		var payload struct{ Name string }
		_ = json.Unmarshal(ev.Payload, &payload)
		if payload.Name == name {
			count++
		}
	}
	return count
}

func TestNewAppRepairAndCommit(t *testing.T) {
	broken := strings.Replace(markup, "const count = 1;", "const count = ;", 1)
	client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(broken)),
		fake(llm.Coding, edit("const count = ;", "const count = 1;")), fake(llm.Summarizing, summary))
	checks := 0
	d, store, id, ev := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		checks++
		if !in.TestIDMode || in.HTML != markup {
			t.Fatalf("runtime ran unexpected source: %+v", in)
		}
		return goodReport(in), nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做一个清单", Source: "chat"})
	if err != nil || result.Status != "done" || result.Version != 1 || result.Attempts != 2 || checks != 1 {
		t.Fatalf("run %+v, checks %d, err %v", result, checks, err)
	}
	state, err := store.LoadState(id)
	if err != nil || state.Current.Flagged || state.Current.Unverified || state.Current.Code != markup || state.Current.Score != (engine.Score{1, 1, 1, 1, 1, -1}) {
		t.Fatalf("state %+v, err %v", state, err)
	}
	if !reflect.DeepEqual(state.Spec, state.Current.Spec) || customCount(*ev, "fix_brief") != 1 || customCount(*ev, "version_committed") != 1 {
		t.Fatalf("spec or event mismatch: %+v", *ev)
	}
	wantChanges := []engine.Change{{Version: 1, Route: "new_app", Change: newRoute.Instruction}}
	if !reflect.DeepEqual(state.Spec.Changelog, wantChanges) {
		t.Fatalf("changelog %+v, want %+v", state.Spec.Changelog, wantChanges)
	}
	for i, e := range *ev {
		if e.Seq != int64(i+1) || e.RunID != result.RunID {
			t.Fatalf("invalid event envelope: %+v", e)
		}
	}
}

type capture struct {
	llm.Client
	requests []llm.Req
}

func (c *capture) Complete(ctx context.Context, req llm.Req) (string, error) {
	c.requests = append(c.requests, req)
	return c.Client.Complete(ctx, req)
}
func (c *capture) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	c.requests = append(c.requests, req)
	return c.Client.Stream(ctx, req, delta)
}

func TestClarifyReturnsAndAnswersWithoutRouting(t *testing.T) {
	route := engine.Route{Route: "clarify", Reason: "缺少用途", UserFacing: "确认一下用途。",
		Clarify: &engine.Clarify{Questions: []engine.Question{{ID: "q1", Text: "用途", Options: []string{"活动页", "待办"}, Default: 0}}},
	}
	captured := &capture{Client: llm.NewFake(fake(llm.Routing, route), fake(llm.Planning, spec()), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary))}
	d, store, id, ev := deps(t, captured, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) { return goodReport(in), nil }))
	first, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做个网站", Source: "chat"})
	if err != nil || first.Status != "waiting_user" || first.Attempts != 0 || customCount(*ev, "clarify_card") != 1 {
		t.Fatalf("first run %+v, err %v", first, err)
	}
	state, err := store.LoadState(id)
	if err != nil || !state.ClarifyUsed || state.PendingClarify == nil || state.PendingClarify.Defaults["q1"] != 0 || state.Current != nil {
		t.Fatalf("pending state %+v, %v", state, err)
	}
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Source: "clarify_answer", ClarifyAnswers: map[string]int{"q1": 1}})
	if err != nil || result.Status != "done" || result.Version != 1 || len(captured.requests) != 4 || captured.requests[1].Kind != llm.Planning {
		t.Fatalf("result %+v, requests %v, err %v", result, len(captured.requests), err)
	}
	var contextBody map[string]any
	_ = json.Unmarshal([]byte(captured.requests[1].Messages[1].Content), &contextBody)
	expected := "原始需求：做个网站\n补充：用途=待办"
	if contextBody["instruction"] != expected || contextBody["user_message"] != expected {
		t.Fatalf("planner input %v", contextBody)
	}
	state, err = store.LoadState(id)
	if err != nil || state.PendingClarify != nil || state.Current.Route != "new_app" || state.Current.SourceMessage != expected {
		t.Fatalf("state %+v, err %v", state, err)
	}
}

func TestSmallEditFallbackPreservesRegressionChecksAndVersions(t *testing.T) {
	initial := spec()
	initial.Changelog = []engine.Change{{Version: 1, Route: "new_app", Change: newRoute.Instruction}}
	changed := strings.Replace(markup, "待办清单</p>", "待办清单</p>\n<button data-testid=\"new-control\">操作</button>", 1)
	client := llm.NewFake(fake(llm.Coding, edit("never matches", "changed")), fake(llm.Coding, full(changed)), fake(llm.Summarizing, summary))
	d, store, id, ev := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if !reflect.DeepEqual(in.StaticTestIDs, []string{"new-control", "todo-list"}) || !reflect.DeepEqual(in.Checks, initial.AcceptanceChecks) {
			t.Fatalf("regression inputs %+v", in)
		}
		return goodReport(in), nil
	}))
	if _, err := store.SaveVersion(id, engine.Version{Code: markup, Spec: initial}); err != nil {
		t.Fatal(err)
	}
	chip := &engine.Suggestion{Label: "添加操作", Route: "small_edit", Instruction: "增加一个操作按钮",
		NewTestIDs: map[string]engine.TestID{"new-control": {Desc: "操作"}},
	}
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Source: "chip", Chip: chip})
	if err != nil || result.Status != "done" || result.Version != 2 || result.Attempts != 1 || customCount(*ev, "patch_fallback") != 1 {
		t.Fatalf("result %+v, err %v", result, err)
	}
	current, err := store.Version(id, 2)
	wantChanges := []engine.Change{initial.Changelog[0], {Version: 2, Route: "small_edit", Change: chip.Instruction}}
	if err != nil || current.ParentN != 1 || !reflect.DeepEqual(current.Spec.Changelog, wantChanges) ||
		!reflect.DeepEqual(current.Spec.Features, initial.Features) || !reflect.DeepEqual(current.Spec.AcceptanceChecks, initial.AcceptanceChecks) {
		t.Fatalf("current %+v, err %v", current, err)
	}
	old, err := store.Version(id, 1)
	if err != nil || len(old.Spec.TestIDs) != 1 || !reflect.DeepEqual(old.Spec.Changelog, initial.Changelog) || old.Code != markup {
		t.Fatalf("previous version %+v, err %v", old, err)
	}
}

func TestBigEditAppendsChangelogFromPreviousVersion(t *testing.T) {
	initial := spec()
	initial.Changelog = []engine.Change{{Version: 1, Route: "new_app", Change: newRoute.Instruction}}
	updated := spec()
	updated.Summary = "更新后的清单"
	client := &capture{Client: llm.NewFake(fake(llm.Planning, updated), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary))}
	d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		return goodReport(in), nil
	}))
	if _, err := store.SaveVersion(id, engine.Version{Code: markup, Spec: initial}); err != nil {
		t.Fatal(err)
	}
	chip := &engine.Suggestion{Label: "调整应用", Route: "big_edit", Instruction: strings.Repeat("更新清单", 40)}
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Source: "chip", Chip: chip})
	if err != nil || result.Status != "done" || result.Version != 2 {
		t.Fatalf("result %+v, err %v", result, err)
	}
	if strings.Contains(client.requests[0].Messages[1].Content, `"changelog"`) {
		t.Fatal("planner received changelog in previous_spec")
	}
	current, err := store.Version(id, 2)
	wantChanges := []engine.Change{initial.Changelog[0], {Version: 2, Route: "big_edit", Change: strings.Repeat("更新清单", 30)}}
	if err != nil || current.ParentN != 1 || current.Spec.Summary != updated.Summary || !reflect.DeepEqual(current.Spec.Changelog, wantChanges) {
		t.Fatalf("current %+v, err %v", current, err)
	}
}

func TestUnverifiedCommitsWithoutRepair(t *testing.T) {
	client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary))
	d, store, id, ev := deps(t, client, checkFunc(func(context.Context, engine.VerifyInput) (engine.Report, error) {
		return engine.Report{}, errors.New("Chrome timed out")
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Status != "done" || result.Attempts != 1 || result.Report == nil || !result.Report.Unverified || customCount(*ev, "fix_brief") != 0 {
		t.Fatalf("result %+v, err %v", result, err)
	}
	v, err := store.Version(id, 1)
	if err != nil || !v.Unverified || !v.Flagged {
		t.Fatalf("version %+v, err %v", v, err)
	}
}

func TestRepairUsesBestCandidate(t *testing.T) {
	broken := strings.Replace(markup, "const count = 1;", "const count = 1;\nthrow new Error('count 4');", 1)
	client := &capture{Client: llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(broken)),
		fake(llm.Coding, edit("const count = 1;", "const count = ;")), fake(llm.Coding, edit("throw new Error('count 4');", "")),
		fake(llm.Summarizing, summary))}
	d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if strings.Contains(in.HTML, "throw new") {
			return engine.Report{Load: engine.LoadReport{FirstError: &engine.ProbeError{Msg: "count 4", Line: 8}}}, nil
		}
		return goodReport(in), nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Status != "done" || result.Attempts != 3 {
		t.Fatalf("result %+v, err %v", result, err)
	}
	var input map[string]any
	_ = json.Unmarshal([]byte(client.requests[4].Messages[1].Content), &input)
	if input["current_code"] == nil || strings.Contains(input["current_code"].(string), "const count = ;") {
		t.Fatalf("third attempt used worse intermediate version: %v", input)
	}
	v, err := store.Version(id, 1)
	if err != nil || v.Flagged || strings.Contains(v.Code, "throw new") {
		t.Fatalf("version %+v, err %v", v, err)
	}
}

func TestSameProblemStopsAfterOneRepair(t *testing.T) {
	client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(markup)),
		fake(llm.Coding, edit("const count = 1;", "const count = 2;")), fake(llm.Summarizing, summary))
	calls := 0
	d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		calls++
		message, line := "cannot read 'first' after 12 clicks", 10
		if calls == 2 {
			message, line = "cannot read 'second' after 7 clicks", 13
		}
		return engine.Report{Load: engine.LoadReport{FirstError: &engine.ProbeError{Kind: "error", Msg: message, Line: line}, ErrorCount: 1}}, nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Status != "done" || result.Attempts != 2 || calls != 2 {
		t.Fatalf("result %+v, err %v, checks %d", result, err, calls)
	}
	version, err := store.Version(id, 1)
	if err != nil || !version.Flagged || version.Code != markup {
		t.Fatalf("version %+v, err %v", version, err)
	}
}

func TestLintOnlyRepairBudgetFollowsRoute(t *testing.T) {
	for _, tc := range []struct {
		route string
		want  int
	}{
		{"new_app", 2},
		{"small_edit", 1},
	} {
		t.Run(tc.route, func(t *testing.T) {
			var replies []llm.FakeReply
			switch tc.route {
			case "new_app":
				replies = append(replies, fake(llm.Routing, newRoute), fake(llm.Planning, spec()),
					fake(llm.Coding, full(markup)), fake(llm.Coding, edit("const count = 1;", "const count = 2;")))
			case "small_edit":
				replies = append(replies, fake(llm.Routing, engine.Route{Route: "small_edit", Reason: "小改", Instruction: "调整标题", UserFacing: "我来调整标题。"}),
					fake(llm.Coding, edit("待办清单", "我的清单")))
			}
			replies = append(replies, fake(llm.Summarizing, summary))
			checks := 0
			d, store, id, emitted := deps(t, llm.NewFake(replies...), checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
				checks++
				report := goodReport(in)
				// Change the fingerprint on each attempt so repeat detection does not stop retries.
				selector := "main"
				if checks > 1 {
					selector = "article"
				}
				report.Lint = []engine.LintIssue{{Rule: "L4", Severity: "error", Viewport: "m375", Selector: selector}}
				return report, nil
			}))
			if tc.route == "small_edit" {
				if _, err := store.SaveVersion(id, engine.Version{Code: markup, Spec: spec()}); err != nil {
					t.Fatal(err)
				}
			}
			result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "清单"})
			if err != nil || result.Status != "done" || result.Report == nil || !result.Report.Passed(1) ||
				result.Attempts != tc.want || checks != tc.want || customCount(*emitted, "fix_brief") != tc.want-1 {
				t.Fatalf("result=%+v checks=%d err=%v", result, checks, err)
			}
		})
	}
}

func TestRepairGamingWarningDoesNotRejectPassingAcceptance(t *testing.T) {
	planned := spec()
	planned.Features[0].Title = "待办清单"
	client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, planned),
		fake(llm.Coding, full(markup)), fake(llm.Coding, edit("待办清单", "我的任务")), fake(llm.Summarizing, summary))
	d, store, id, emitted := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if strings.Contains(in.HTML, "我的任务") {
			return goodReport(in), nil
		}
		return engine.Report{Checks: []engine.CheckReport{{ID: "A1", FailedStep: 0, Reason: "修复交互"}}}, nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Version != 1 || result.Report == nil || !result.Report.Passed(1) || customCount(*emitted, "suspect_gaming") != 1 {
		t.Fatalf("result=%+v warning events=%d err=%v", result, customCount(*emitted, "suspect_gaming"), err)
	}
	v, err := store.Version(id, 1)
	if err != nil || v.Flagged || !strings.Contains(v.Code, "我的任务") {
		t.Fatalf("passing repair was discarded: version=%+v err=%v", v, err)
	}
}

func TestRepairBriefIncludesThreeFailedChecks(t *testing.T) {
	planned := spec()
	for _, id := range []string{"A2", "A3"} {
		planned.AcceptanceChecks = append(planned.AcceptanceChecks, engine.Check{
			ID: id, Desc: "运行检查", Steps: []engine.Step{{"op": "expect_no_error"}},
		})
	}
	client := &capture{Client: llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, planned), fake(llm.Coding, full(markup)),
		fake(llm.Coding, edit("const count = 1;", "const count = 2;")), fake(llm.Summarizing, summary))}
	d, _, id, emitted := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if strings.Contains(in.HTML, "const count = 1;") {
			return engine.Report{Checks: []engine.CheckReport{
				{ID: "A1", Reason: "missing list"}, {ID: "A2", Reason: "missing history"}, {ID: "A3", Reason: "wrong total"},
			}}, nil
		}
		return goodReport(in), nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Attempts != 2 || result.Report == nil || !result.Report.Passed(3) || customCount(*emitted, "fix_brief") != 1 {
		t.Fatalf("run %+v, err %v", result, err)
	}
	var input struct {
		Repair string `json:"fix_brief"`
	}
	if err := json.Unmarshal([]byte(client.requests[3].Messages[1].Content), &input); err != nil {
		t.Fatal(err)
	}
	for _, problem := range []string{"A1 missing list", "A2 missing history", "A3 wrong total"} {
		if !strings.Contains(input.Repair, problem) {
			t.Errorf("problem %q missing from brief %q", problem, input.Repair)
		}
	}
}

func TestEngineerLimitIncludesOneFallbackPerAttempt(t *testing.T) {
	first := strings.Replace(markup, "const count = 1;", "const count = ;", 1)
	second := strings.Replace(markup, "const count = 1;", "window.indexedDB.open('todo');", 1)
	final := strings.Replace(markup, "data-testid=\"todo-list\"", "data-testid=\"other-list\"", 1)
	script := []llm.FakeReply{fake(llm.Routing, newRoute), fake(llm.Planning, spec()),
		fake(llm.Coding, full(first)[:30]), fake(llm.Coding, full(first)),
		fake(llm.Coding, edit("absent", "changed")), fake(llm.Coding, full(second)),
		fake(llm.Coding, edit("also absent", "changed")), fake(llm.Coding, full(final)),
		fake(llm.Summarizing, summary),
	}
	captured := &capture{Client: llm.NewFake(script...)}
	d, _, id, ev := deps(t, captured, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		t.Fatal("static failure must skip Chrome")
		return engine.Report{}, nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	calls := 0
	for _, req := range captured.requests {
		if req.Kind == llm.Coding {
			calls++
		}
	}
	if err != nil || result.Attempts != 3 || result.Version != 1 || calls != 6 || customCount(*ev, "patch_fallback") != 3 {
		t.Fatalf("result %+v, calls %d, fallback %d, err %v", result, calls, customCount(*ev, "patch_fallback"), err)
	}
}

func TestStopRetainsCommittedVersion(t *testing.T) {
	client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(markup)))
	d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		return goodReport(in), nil
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sink := d.Sink
	d.Sink = events.SinkFunc(func(ev events.Event) {
		sink.Emit(ev)
		if customCount([]events.Event{ev}, "version_committed") != 0 {
			cancel()
		}
	})
	result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Status != "stopped" || result.Version != 1 {
		t.Fatalf("result %+v, err %v", result, err)
	}
	version, err := store.Version(id, 1)
	if err != nil || version.Code != markup {
		t.Fatalf("version %+v, err %v", version, err)
	}
}

func TestSmallEditAcceptsTaggedFullFileWithoutAnotherCall(t *testing.T) {
	changed := strings.Replace(markup, "待办清单</p>", "今日待办</p>", 1)
	client := &capture{Client: llm.NewFake(fake(llm.Coding, full(changed)), fake(llm.Summarizing, summary))}
	d, store, id, emitted := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if in.HTML != changed {
			t.Fatalf("checked HTML %q, want %q", in.HTML, changed)
		}
		return goodReport(in), nil
	}))
	if _, err := store.SaveVersion(id, engine.Version{Code: markup, Spec: spec()}); err != nil {
		t.Fatal(err)
	}
	input := orchestrator.RunInput{
		ProjectID: id, Source: "chip",
		Chip: &engine.Suggestion{Label: "改标题", Route: "small_edit", Instruction: "标题改为今日待办"},
	}
	result, err := orchestrator.Run(context.Background(), d, input)
	if err != nil || result.Status != "done" || result.Version != 2 || result.Attempts != 1 {
		t.Fatalf("run %+v, err %v", result, err)
	}
	if len(client.requests) != 2 || client.requests[0].Kind != llm.Coding || client.requests[1].Kind != llm.Summarizing ||
		customCount(*emitted, "patch_fallback") != 1 {
		t.Fatalf("requests %v, fallback count %d", len(client.requests), customCount(*emitted, "patch_fallback"))
	}
	expected := false
	for _, event := range *emitted {
		if event.Type != events.ToolCallResult || event.Agent != "engineer" {
			continue
		}
		var payload struct {
			OK     bool
			Result struct {
				Mode     string
				Fallback bool
			}
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		expected = payload.OK && payload.Result.Mode == "full" && payload.Result.Fallback
	}
	if !expected {
		t.Fatal("missing successful full write tool result with fallback set")
	}
}
