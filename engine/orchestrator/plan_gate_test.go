package orchestrator_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/design"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
)

// routedClient answers by request kind and schema, so parallel stage 2 order does not matter.
type routedClient struct {
	mu       sync.Mutex
	replies  map[string]string
	calls    map[string]int
	requests map[string][]string
}

func newRoutedClient(replies map[string]any) *routedClient {
	c := &routedClient{replies: map[string]string{}, calls: map[string]int{}, requests: map[string][]string{}}
	for key, value := range replies {
		text, ok := value.(string)
		if !ok {
			text = agents.Context(value)
		}
		c.replies[key] = text
	}
	return c
}

func (c *routedClient) key(req llm.Req) string {
	if req.Kind == llm.Planning {
		return req.SchemaName
	}
	return string(req.Kind)
}

func (c *routedClient) Complete(ctx context.Context, req llm.Req) (string, error) {
	return c.Stream(ctx, req, nil)
}

func (c *routedClient) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	key := c.key(req)
	c.mu.Lock()
	c.calls[key]++
	c.requests[key] = append(c.requests[key], req.Messages[len(req.Messages)-1].Content)
	text, ok := c.replies[key]
	c.mu.Unlock()
	if !ok {
		return "", fmt.Errorf("没有 %s 的预设回复", key)
	}
	if delta != nil {
		delta(text)
	}
	return text, nil
}

func (c *routedClient) count(key string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[key]
}

func gatedSpec() engine.Spec {
	core := spec()
	core.AcceptanceChecks = nil
	core.Data = []engine.Collection{{Collection: "todos", Fields: map[string]any{"title": "string"}}}
	core.Features = append(core.Features, engine.Feature{ID: "F2", Title: "完成勾选", Desc: "勾选已完成"})
	core.Theme = &engine.ThemeSpec{Preset: design.Presets()[0], Accent: "#123456"}
	return core
}

func planCard(t *testing.T, list []events.Event) map[string]any {
	t.Helper()
	for _, ev := range list {
		var payload struct {
			Name  string         `json:"name"`
			Value map[string]any `json:"value"`
		}
		if ev.Type == events.Custom && json.Unmarshal(ev.Payload, &payload) == nil && payload.Name == "plan_proposed" {
			return payload.Value
		}
	}
	t.Fatal("没有 plan_proposed 事件")
	return nil
}

func TestPlanGatePausesThenApproveBuildsEditedSpec(t *testing.T) {
	checks := spec().AcceptanceChecks
	checks = append(checks, engine.Check{ID: "A2", Desc: "刷新后列表仍在", Steps: []engine.Step{
		{"op": "reload"}, {"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}}})
	client := newRoutedClient(map[string]any{
		string(llm.Routing): newRoute, "spec": gatedSpec(),
		"planner_checks":        agents.PlannerChecks{AcceptanceChecks: checks},
		string(llm.Coding):      full(markup),
		string(llm.Summarizing): summary,
	})
	chrome := 0
	d, store, id, emitted := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		chrome++
		return goodReport(in), nil
	}))

	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做一个清单", PlanGate: true})
	if err != nil || result.Status != "waiting_user" || result.Version != 0 {
		t.Fatalf("gated run %+v, err %v", result, err)
	}
	if client.count(string(llm.Coding)) != 0 || client.count("planner_checks") != 0 || chrome != 0 {
		t.Fatalf("gated run coded: calls %v, chrome %d", client.calls, chrome)
	}
	state, err := store.LoadState(id)
	if err != nil || state.Current != nil || state.PendingPlan == nil {
		t.Fatalf("state %+v, err %v", state, err)
	}
	pp := state.PendingPlan
	if pp.RunID != result.RunID || pp.OriginalMessage != "做一个清单" || pp.Route.Route != "new_app" ||
		pp.Spec.AppName != "清单" || pp.Spec.AcceptanceChecks == nil || len(pp.Spec.AcceptanceChecks) != 0 {
		t.Fatalf("pending plan %+v", pp)
	}
	if n := len(pp.PlainChecks); n < 3 || n > 6 {
		t.Fatalf("plain checks %v", pp.PlainChecks)
	}
	for _, check := range pp.PlainChecks {
		if !strings.HasPrefix(check, "在浏览器验证：") {
			t.Fatalf("plain check %q", check)
		}
	}
	if !strings.Contains(strings.Join(pp.PlainChecks, "\n"), "刷新页面后数据保留") {
		t.Fatalf("data persistence check missing: %v", pp.PlainChecks)
	}
	card := planCard(t, *emitted)
	for _, field := range []string{"app_name", "summary", "features", "data", "theme", "archetype", "plain_checks", "swatch"} {
		if _, ok := card[field]; !ok {
			t.Fatalf("plan_proposed missing %s: %v", field, card)
		}
	}
	finished := (*emitted)[len(*emitted)-1]
	if finished.Type != events.RunFinished || !strings.Contains(string(finished.Payload), `"waiting_user"`) {
		t.Fatalf("last event %+v", finished)
	}

	preset := design.Presets()[1]
	*emitted = nil
	result, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Source: "plan_approve", Message: "按钮用圆角",
		EditedFeatures: []engine.Feature{{ID: "F2", Title: "标记完成"}}, ThemePreset: preset,
	})
	if err != nil || result.Status != "done" || result.Version != 1 || chrome != 1 {
		t.Fatalf("approved run %+v, chrome %d, err %v", result, chrome, err)
	}
	if client.count(string(llm.Routing)) != 1 || client.count("spec") != 1 {
		t.Fatalf("approval replanned or rerouted: %v", client.calls)
	}
	if client.count(string(llm.Coding)) != 1 || client.count("planner_checks") != 1 {
		t.Fatalf("approval did not build: %v", client.calls)
	}
	stage2 := client.requests["planner_checks"][0]
	if !strings.Contains(stage2, "标记完成") || strings.Contains(stage2, "完成勾选") || !strings.Contains(stage2, "按钮用圆角") {
		t.Fatalf("stage 2 did not use the edited spec: %s", stage2)
	}
	state, err = store.LoadState(id)
	if err != nil || state.PendingPlan != nil || state.Current == nil {
		t.Fatalf("state %+v, err %v", state, err)
	}
	got := state.Current.Spec
	if got.Features[1] != (engine.Feature{ID: "F2", Title: "标记完成", Desc: "勾选已完成"}) ||
		got.Theme == nil || got.Theme.Preset != preset || got.Theme.Accent != "" || len(got.AcceptanceChecks) != len(checks) {
		t.Fatalf("committed spec %+v", got)
	}
	if customCount(*emitted, "plan_proposed") != 0 || customCount(*emitted, "spec_updated") != 1 || customCount(*emitted, "checks_ready") != 1 {
		t.Fatalf("approval events %+v", *emitted)
	}
}

func TestPlanGateChatReplansAndApproveNeedsPlan(t *testing.T) {
	client := newRoutedClient(map[string]any{string(llm.Routing): newRoute, "spec": gatedSpec()})
	d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		return goodReport(in), nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Source: "plan_approve"})
	if err == nil || result.Status != "failed" || !strings.Contains(err.Error(), "没有待确认的计划") {
		t.Fatalf("approve without plan: %+v, %v", result, err)
	}
	if _, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做一个清单", PlanGate: true}); err != nil {
		t.Fatal(err)
	}
	result, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "再加一个截止日", PlanGate: true})
	if err != nil || result.Status != "waiting_user" {
		t.Fatalf("replan %+v, err %v", result, err)
	}
	if client.count(string(llm.Routing)) != 1 || client.count("spec") != 2 {
		t.Fatalf("calls %v", client.calls)
	}
	if planner := client.requests["spec"][1]; !strings.Contains(planner, "做一个清单") || !strings.Contains(planner, "再加一个截止日") {
		t.Fatalf("replan lost context: %s", planner)
	}
	state, _ := store.LoadState(id)
	if state.PendingPlan == nil || state.PendingPlan.RunID != result.RunID {
		t.Fatalf("pending plan %+v", state.PendingPlan)
	}
	result, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Source: "plan_approve",
		EditedFeatures: []engine.Feature{{ID: "F9", Title: "不存在"}}})
	if err == nil || result.Status != "failed" || !strings.Contains(err.Error(), "F9") {
		t.Fatalf("unknown feature: %+v, %v", result, err)
	}
	if state, _ := store.LoadState(id); state.PendingPlan == nil {
		t.Fatal("an invalid edit discarded the pending plan")
	}
}

func TestSmartPlanGateAutoPlanExplicitSkipAndThemeOverrides(t *testing.T) {
	simpleSpec := gatedSpec() // 1 collection, 2 features -> below AutoPlan complexity gate.
	complexSpec := gatedSpec()
	complexSpec.Data = []engine.Collection{
		{Collection: "customers", Fields: map[string]any{"name": "string"}},
		{Collection: "deals", Fields: map[string]any{"amount": "number"}},
	}
	complexSpec.Features = []engine.Feature{
		{ID: "F1", Title: "客户列表"},
		{ID: "F2", Title: "跟进记录"},
		{ID: "F3", Title: "商机漏斗"},
		{ID: "F4", Title: "回款统计"},
	}
	checks := spec().AcceptanceChecks
	checks = append(checks, engine.Check{ID: "A2", Desc: "刷新后仍在", Steps: []engine.Step{
		{"op": "reload"}, {"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}}})

	newClient := func(sp engine.Spec) *routedClient {
		return newRoutedClient(map[string]any{
			string(llm.Routing):     newRoute,
			"spec":                  sp,
			"planner_checks":        agents.PlannerChecks{AcceptanceChecks: checks},
			string(llm.Coding):      full(markup),
			string(llm.Summarizing): summary,
		})
	}
	okChecker := checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		return goodReport(in), nil
	})

	// 1. Simple app with AutoPlan bypasses plan gate immediately.
	client := newClient(simpleSpec)
	d, _, id, _ := deps(t, client, okChecker)
	res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "做一个清单", AutoPlan: true,
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("simple AutoPlan should build directly: %+v, err %v", res, err)
	}

	// 2. Complex app with AutoPlan pauses for review, then approves with full theme overrides.
	client = newClient(complexSpec)
	d, store, id, _ := deps(t, client, okChecker)
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "做一个销售 CRM", AutoPlan: true,
	})
	if err != nil || res.Status != "waiting_user" || res.Version != 0 {
		t.Fatalf("complex AutoPlan should pause: %+v, err %v", res, err)
	}
	preset := design.Presets()[2]
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Source: "plan_approve",
		ThemePreset: preset, ThemeRadius: "lg", ThemeFont: "serif-display", ThemeDensity: "compact",
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("approve with theme concept overrides: %+v, err %v", res, err)
	}
	state, err := store.LoadState(id)
	if err != nil || state.Current == nil || state.Current.Spec.Theme == nil {
		t.Fatalf("loaded state %+v, err %v", state, err)
	}
	gotTheme := state.Current.Spec.Theme
	if gotTheme.Preset != preset || gotTheme.Radius != "lg" || gotTheme.Font != "serif-display" || gotTheme.Density != "compact" {
		t.Fatalf("committed theme %+v", gotTheme)
	}

	// 3. Complex app with AutoPlan + SkipPlanGate builds immediately.
	client = newClient(complexSpec)
	d, _, id, _ = deps(t, client, okChecker)
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "做一个销售 CRM", AutoPlan: true, SkipPlanGate: true,
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("SkipPlanGate should bypass AutoPlan: %+v, err %v", res, err)
	}

	// 4. Simple app with explicit plan phrase pauses when AutoPlan is enabled.
	client = newClient(simpleSpec)
	d, _, id, _ = deps(t, client, okChecker)
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "先出方案，帮我做一个清单", AutoPlan: true,
	})
	if err != nil || res.Status != "waiting_user" || res.Version != 0 {
		t.Fatalf("explicit plan request with AutoPlan should pause: %+v, err %v", res, err)
	}

	// 5. Non-interactive caller (AutoPlan: false, PlanGate: false) with "show plan" does NOT pause.
	client = newClient(simpleSpec)
	d, _, id, _ = deps(t, client, okChecker)
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "show plan details page in a dashboard",
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("non-interactive caller should never pause on phrase match: %+v, err %v", res, err)
	}

	// 6. Negated phrase with AutoPlan enabled does NOT pause.
	client = newClient(simpleSpec)
	d, _, id, _ = deps(t, client, okChecker)
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "不要先出方案，直接构建", AutoPlan: true,
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("negated plan phrase should not pause: %+v, err %v", res, err)
	}

	// 7. Explicit plan phrase + AutoPlan + SkipPlanGate builds immediately.
	client = newClient(simpleSpec)
	d, _, id, _ = deps(t, client, okChecker)
	res, err = orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "plan first: build a todo", AutoPlan: true, SkipPlanGate: true,
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("SkipPlanGate should bypass explicit phrase: %+v, err %v", res, err)
	}
}

func TestApprovePlanWithConceptIDAndRaceBeforeIdeator(t *testing.T) {
	checks := spec().AcceptanceChecks
	checks = append(checks, engine.Check{ID: "A2", Desc: "刷新后仍在", Steps: []engine.Step{
		{"op": "reload"}, {"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}}})
	okChecker := checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		return goodReport(in), nil
	})
	newClient := func() *routedClient {
		return newRoutedClient(map[string]any{
			string(llm.Routing):     newRoute,
			"spec":                  gatedSpec(),
			"planner_checks":        agents.PlannerChecks{AcceptanceChecks: checks},
			string(llm.Coding):      full(markup),
			string(llm.Summarizing): summary,
		})
	}

	// Case 1: Concept c2 exists on PendingPlan; explicit ThemeRadius overrides c2's radius while c2's style & other theme fields apply.
	client := newClient()
	d, store, id, _ := deps(t, client, okChecker)
	planRes, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Message: "做一个清单", PlanGate: true,
	})
	if err != nil || planRes.Status != "waiting_user" {
		t.Fatalf("plan run: %+v, %v", planRes, err)
	}
	err = store.UpdatePendingPlan(id, planRes.RunID, func(pp *engine.PendingPlan) bool {
		pp.ConceptsStatus = "ready"
		pp.Concepts = []engine.PlanConcept{
			{
				ID:             "c1",
				Name:           "默认风格",
				StyleDirection: "默认方向",
				Theme:          &engine.ThemeSpec{Preset: design.Espresso, Radius: "md", Font: "sans", Density: "cozy"},
			},
			{
				ID:             "c2",
				Name:           "墨赭刊物",
				StyleDirection: "暖纸底色搭配衬线标题与克制赭红强调，大留白卡片呈现清单节奏。",
				Theme:          &engine.ThemeSpec{Preset: design.Editorial, Radius: "lg", Font: "serif-display", Density: "compact"},
			},
			{
				ID:             "c3",
				Name:           "海洋蓝",
				StyleDirection: "清透海蓝层次",
				Theme:          &engine.ThemeSpec{Preset: design.Ocean, Radius: "md", Font: "sans", Density: "cozy"},
			},
		}
		return true
	})
	if err != nil {
		t.Fatalf("UpdatePendingPlan: %v", err)
	}

	// Malformed concept_id fails cleanly without consuming PendingPlan.
	badRes, badErr := orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Source: "plan_approve", ConceptID: "c9",
	})
	if badErr == nil || badRes.Status != "failed" || !strings.Contains(badErr.Error(), "无效的风格方案") {
		t.Fatalf("invalid concept_id: %+v, %v", badRes, badErr)
	}

	// Approve with c2 + explicit radius override "sm".
	res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{
		ProjectID: id, Source: "plan_approve", ConceptID: "c2", ThemeRadius: "sm",
	})
	if err != nil || res.Status != "done" || res.Version != 1 {
		t.Fatalf("approve c2: %+v, %v", res, err)
	}
	state, err := store.LoadState(id)
	if err != nil || state.Current == nil {
		t.Fatalf("load state: %+v, %v", state, err)
	}
	gotSpec := state.Current.Spec
	if gotSpec.UI.Style != "暖纸底色搭配衬线标题与克制赭红强调，大留白卡片呈现清单节奏。" {
		t.Fatalf("spec.UI.Style = %q", gotSpec.UI.Style)
	}
	if gotSpec.Theme == nil || gotSpec.Theme.Preset != design.Editorial || gotSpec.Theme.Font != "serif-display" ||
		gotSpec.Theme.Density != "compact" || gotSpec.Theme.Radius != "sm" || gotSpec.Theme.Accent != "" {
		t.Fatalf("spec.Theme = %+v", gotSpec.Theme)
	}

	// Case 2: Race — user approves with ConceptID "c1" before Ideator has populated PendingPlan.Concepts.
	client2 := newClient()
	d2, store2, id2, _ := deps(t, client2, okChecker)
	planRes2, err := orchestrator.Run(context.Background(), d2, orchestrator.RunInput{
		ProjectID: id2, Message: "做一个清单", PlanGate: true,
	})
	if err != nil || planRes2.Status != "waiting_user" {
		t.Fatalf("plan run 2: %+v, %v", planRes2, err)
	}
	res2, err := orchestrator.Run(context.Background(), d2, orchestrator.RunInput{
		ProjectID: id2, Source: "plan_approve", ConceptID: "c1",
	})
	if err != nil || res2.Status != "done" || res2.Version != 1 {
		t.Fatalf("approve before ideator finished should succeed: %+v, %v", res2, err)
	}
	state2, err := store2.LoadState(id2)
	if err != nil || state2.Current == nil {
		t.Fatalf("state2: %+v, %v", state2, err)
	}
	if state2.Current.Spec.UI.Style != gatedSpec().UI.Style || state2.Current.Spec.Theme.Preset != gatedSpec().Theme.Preset {
		t.Fatalf("expected planner original style/theme when concepts empty, got %+v", state2.Current.Spec)
	}
}
