package agents

import (
	"context"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/design"
	"appkitchen/engine/llm"
)

func TestReactPlannerHasItsOwnVersionAndDesignCatalog(t *testing.T) {
	prompts := DefaultPrompts()
	if prompts.ReactPlanner.Version != "react-planner@v1" || prompts.Planner.Version != "planner@v5" {
		t.Fatalf("planner versions = %q / %q", prompts.Planner.Version, prompts.ReactPlanner.Version)
	}
	if prompts.Versions()["react_planner"] != "react-planner@v1" {
		t.Fatalf("versions = %v", prompts.Versions())
	}
	text := prompts.ReactPlanner.System()
	for _, name := range append(design.Presets(), design.Archetypes()...) {
		if !strings.Contains(text, name) {
			t.Errorf("react planner prompt does not list %s", name)
		}
	}
	for _, want := range []string{"ui.icon", "ui.tagline", "禁止一律默认靛蓝"} {
		if !strings.Contains(text, want) {
			t.Errorf("react planner prompt missing %q", want)
		}
	}
	if strings.Contains(prompts.Planner.Text, "archetype") {
		t.Fatal("vanilla planner prompt should not ask for design fields")
	}
	engineer := prompts.ReactEngineer.Text
	for _, want := range []string{
		"<layout>", "<theme>", "禁止覆盖 --atoms-*", "演示数据由平台",
		"入口优先", "标准浏览器兼容 npm 包", "Node.js 服务端内置模块", "安全保护期",
	} {
		if !strings.Contains(engineer, want) {
			t.Errorf("react engineer prompt missing %q", want)
		}
	}
	if strings.Contains(engineer, "没有其他 npm 包") {
		t.Errorf("react engineer prompt still forbids external npm packages")
	}
	checks := prompts.PlannerChecks.Text
	for _, want := range []string{"实时游戏", "长 wait", "单独成一条检查"} {
		if !strings.Contains(checks, want) {
			t.Errorf("planner-checks prompt missing %q", want)
		}
	}
}

func TestCoreSpecSchemaAcceptsOptionalDesignFields(t *testing.T) {
	const base = `"app_name":"咖啡收银","summary":"点单","features":[{"id":"F1","title":"点单"}],"data":[],
		"testids":{"checkout":{"desc":"结账","dynamic":false}}`
	parse := func(extra string) (engine.Spec, error) {
		return llm.Structured(context.Background(),
			llm.NewFake(llm.FakeReply{Kind: llm.Planning, Text: "{" + base + "," + extra + "}"}),
			llm.Req{Kind: llm.Planning, Schema: CoreSpecSchema()}, ValidateCoreSpec, nil)
	}
	spec, err := parse(`"ui":{"layout":"左右分栏","style":"温暖","archetype":"pos-split","icon":"Coffee","tagline":"一杯一单"},
		"theme":{"preset":"espresso","radius":"lg","font":"sans","density":"compact","accent":"#8A4B1F"}`)
	if err != nil {
		t.Fatal(err)
	}
	if spec.Theme == nil || spec.Theme.Preset != "espresso" || spec.Theme.Density != "compact" ||
		spec.UI.Archetype != "pos-split" || spec.UI.Icon != "Coffee" || spec.UI.Tagline != "一杯一单" {
		t.Fatalf("design fields not decoded: %+v %+v", spec.UI, spec.Theme)
	}
	legacy, err := parse(`"ui":{"layout":"单列","style":"简洁"}`)
	if err != nil || legacy.Theme != nil || legacy.UI.Archetype != "" {
		t.Fatalf("legacy spec: %+v err=%v", legacy, err)
	}
	for _, bad := range []string{
		`"ui":{"layout":"单列","style":"简洁"},"theme":{"preset":"indigo"}`,
		`"ui":{"layout":"单列","style":"简洁","archetype":"masonry"}`,
		`"ui":{"layout":"单列","style":"简洁"},"theme":{"preset":"grove","accent":"green"}`,
	} {
		if _, err := llm.Structured(context.Background(),
			llm.NewFake(llm.FakeReply{Kind: llm.Planning, Text: "{" + base + "," + bad + "}"}),
			llm.Req{Kind: llm.Planning, Schema: CoreSpecSchema()}, ValidateCoreSpec, nil); err == nil {
			t.Errorf("schema accepted %s", bad)
		}
	}
}

func TestValidateDesign(t *testing.T) {
	spec := engine.Spec{UI: engine.UI{Archetype: "board-columns", Icon: "KanbanSquare", Tagline: "团队任务一目了然"},
		Theme: &engine.ThemeSpec{Preset: "graphite"}}
	if err := ValidateDesign(spec); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDesign(engine.Spec{}); err != nil {
		t.Fatalf("empty design rejected: %v", err)
	}
	for name, mutate := range map[string]func(*engine.Spec){
		"preset":    func(s *engine.Spec) { s.Theme = &engine.ThemeSpec{Preset: "neon"} },
		"archetype": func(s *engine.Spec) { s.UI.Archetype = "grid" },
		"icon":      func(s *engine.Spec) { s.UI.Icon = "coffee-cup" },
		"tagline":   func(s *engine.Spec) { s.UI.Tagline = strings.Repeat("长", maxTaglineRunes+1) },
	} {
		bad := spec
		mutate(&bad)
		if err := ValidateDesign(bad); err == nil {
			t.Errorf("%s: invalid design accepted", name)
		}
	}
}
