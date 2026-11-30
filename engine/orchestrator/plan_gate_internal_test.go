package orchestrator

import (
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/design"
)

func TestExplicitPlanRequest(t *testing.T) {
	yes := []string{
		"先看计划，帮我做一个咖啡收银系统",
		"帮我做个 CRM，先出方案",
		"先给方案再写代码",
		"先出个方案看看",
		"先看方案",
		"先出计划",
		"Plan First please: build a CRM",
		"please show plan before coding",
		"不要深色主题，先出方案再做",
		"特别想先看计划",
		"don't use dark mode, please show plan",
	}
	for _, msg := range yes {
		if !explicitPlanRequest(msg) {
			t.Errorf("explicitPlanRequest(%q) = false, want true", msg)
		}
	}
	no := []string{
		"做一个待办清单",
		"做个年度计划表应用",
		"帮我做一个健身打卡工具",
		"build a simple timer",
		"不要先出方案，直接构建",
		"不用先看计划，直接生成",
		"别先出计划，马上写代码",
		"跳过先看方案，直接开始",
		"无需先给方案",
		"不需先看计划",
		"不需要先出个方案",
		"don't show plan, just build",
		"no plan first, build directly",
		"skip plan first",
		"skip show plan",
	}
	for _, msg := range no {
		if explicitPlanRequest(msg) {
			t.Errorf("explicitPlanRequest(%q) = true, want false", msg)
		}
	}
}

func TestShouldAutoGatePlan(t *testing.T) {
	makeSpec := func(collections, features int) engine.Spec {
		s := engine.Spec{
			Data:     make([]engine.Collection, collections),
			Features: make([]engine.Feature, features),
		}
		return s
	}
	cases := []struct {
		name        string
		collections int
		features    int
		want        bool
	}{
		{"empty simple", 0, 2, false},
		{"single collection 5 features", 1, 5, false},
		{"two collections 3 features", 2, 3, false},
		{"two collections 4 features", 2, 4, true},
		{"three collections 1 feature", 3, 1, true},
		{"zero collections 6 features", 0, 6, true},
	}
	for _, tc := range cases {
		if got := shouldAutoGatePlan(makeSpec(tc.collections, tc.features)); got != tc.want {
			t.Errorf("%s (data=%d, features=%d): got %v, want %v", tc.name, tc.collections, tc.features, got, tc.want)
		}
	}
}

func TestApplyPlanEditsThemeConceptOverrides(t *testing.T) {
	baseSpec := func(theme *engine.ThemeSpec) engine.Spec {
		return engine.Spec{
			AppName:  "清单",
			Summary:  "待办清单",
			Features: []engine.Feature{{ID: "F1", Title: "添加待办"}},
			Data:     []engine.Collection{},
			TestIDs:  map[string]engine.TestID{"todo-list": {Desc: "列表"}},
			UI:       engine.UI{Layout: "单列", Style: "简洁"},
			Theme:    theme,
		}
	}

	// Override radius/font/density without changing preset keeps preset and accent.
	s := baseSpec(&engine.ThemeSpec{Preset: design.Espresso, Accent: "#8a4b1f"})
	if err := applyPlanEdits(&s, nil, engine.ThemeSpec{Radius: "lg", Font: "serif-display", Density: "compact"}); err != nil {
		t.Fatalf("concept override failed: %v", err)
	}
	if s.Theme.Preset != design.Espresso || s.Theme.Accent != "#8a4b1f" ||
		s.Theme.Radius != "lg" || s.Theme.Font != "serif-display" || s.Theme.Density != "compact" {
		t.Fatalf("unexpected theme: %+v", s.Theme)
	}

	// Changing preset clears planned accent while applying new concept overrides.
	if err := applyPlanEdits(&s, nil, engine.ThemeSpec{Preset: design.Grove, Radius: "sm"}); err != nil {
		t.Fatalf("preset + radius override failed: %v", err)
	}
	if s.Theme.Preset != design.Grove || s.Theme.Accent != "" || s.Theme.Radius != "sm" ||
		s.Theme.Font != "serif-display" || s.Theme.Density != "compact" {
		t.Fatalf("unexpected theme after preset change: %+v", s.Theme)
	}

	// Nil theme gets default preset when only concept overrides are provided.
	nilThemeSpec := baseSpec(nil)
	if err := applyPlanEdits(&nilThemeSpec, nil, engine.ThemeSpec{Density: "cozy"}); err != nil {
		t.Fatalf("nil theme override failed: %v", err)
	}
	if nilThemeSpec.Theme == nil || nilThemeSpec.Theme.Preset != design.DefaultPreset || nilThemeSpec.Theme.Density != "cozy" {
		t.Fatalf("unexpected nil-theme result: %+v", nilThemeSpec.Theme)
	}

	// Invalid overrides are rejected cleanly.
	for _, bad := range []engine.ThemeSpec{
		{Radius: "xl"},
		{Font: "mono"},
		{Density: "spacious"},
		{Preset: "unknown"},
	} {
		check := baseSpec(&engine.ThemeSpec{Preset: design.Espresso})
		if err := applyPlanEdits(&check, nil, bad); err == nil {
			t.Errorf("expected error for invalid override %+v", bad)
		}
	}
}
