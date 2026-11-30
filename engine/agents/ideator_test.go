package agents_test

import (
	"context"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/design"
	"appkitchen/engine/llm"
)

func sampleConcepts() []engine.PlanConcept {
	return []engine.PlanConcept{
		{
			ID:             "c1",
			Name:           "石板青 · 专业后台",
			StyleDirection: "浅灰蓝底面配纯白卡片，石板青强调关键操作与指标状态，层次克制清晰。",
			Theme:          &engine.ThemeSpec{Preset: design.Ledger, Radius: "md", Font: "sans", Density: "cozy"},
			ImagePrompt:    "Focused primary app screen of a clean CRM dashboard in slate teal. App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text, generous whitespace, high-craft modern visual design.",
		},
		{
			ID:             "c2",
			Name:           "石墨钴蓝 · 紧凑极速",
			StyleDirection: "高对比中性灰与钴蓝点缀，紧凑行高与俐落边框，强调信息扫描速度。",
			Theme:          &engine.ThemeSpec{Preset: design.Graphite, Radius: "sm", Font: "sans", Density: "compact"},
			ImagePrompt:    "Focused primary app screen of a compact productivity workspace in graphite and cobalt blue. App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text, generous whitespace, high-craft modern visual design.",
		},
		{
			ID:             "c3",
			Name:           "墨赭暖纸 · 刊物叙事",
			StyleDirection: "暖纸底色搭配衬线标题与赭红强调，留白充裕，弱化冰冷工具感。",
			Theme:          &engine.ThemeSpec{Preset: design.Editorial, Radius: "lg", Font: "serif-display", Density: "cozy"},
			ImagePrompt:    "Focused primary app screen of an editorial workspace on warm ivory surfaces with terracotta accents. App screen content only, NO browser chrome, NO address bar, NO device bezel or monitor frame, minimal or no embedded text, generous whitespace, high-craft modern visual design.",
		},
	}
}

func TestIdeatorPromptAndStructuredSchema(t *testing.T) {
	p := agents.IdeatorPrompt()
	if p.Version != "ideator@v1" {
		t.Fatalf("version = %q", p.Version)
	}
	for _, want := range []string{"NO browser chrome", "c1", "c2", "c3", design.Espresso, design.Ledger, design.Editorial} {
		if !strings.Contains(p.Text, want) {
			t.Fatalf("IdeatorPrompt missing %q", want)
		}
	}
	if agents.DefaultPrompts().Versions()["ideator"] != "ideator@v1" {
		t.Fatalf("PromptSet missing ideator version")
	}

	raw := agents.Context(agents.IdeatorResult{
		Concepts: []agents.PlanConceptDraft{
			{
				ID:             "c3",
				Name:           "墨赭暖纸 · 刊物叙事",
				StyleDirection: "暖纸底色搭配衬线标题与赭红强调，留白充裕。",
				Theme:          &engine.ThemeSpec{Preset: design.Editorial, Radius: "lg", Font: "serif-display", Density: "cozy"},
				ImagePrompt:    "Focused primary app screen in warm ivory. App screen content only, NO browser chrome.",
			},
			{
				ID:             "c1",
				Name:           "石板青 · 专业后台",
				StyleDirection: "浅灰蓝底面配纯白卡片，层次克制清晰。",
				Theme:          &engine.ThemeSpec{Preset: design.Ledger, Radius: "md", Font: "sans", Density: "cozy"},
				ImagePrompt:    "Focused primary app screen in slate teal. App screen content only, NO browser chrome.",
			},
			{
				ID:             "c2",
				Name:           "石墨钴蓝 · 紧凑极速",
				StyleDirection: "高对比中性灰与钴蓝点缀，强调信息扫描速度。",
				Theme:          &engine.ThemeSpec{Preset: design.Graphite, Radius: "sm", Font: "sans", Density: "compact"},
				ImagePrompt:    "Focused primary app screen in graphite. App screen content only, NO browser chrome.",
			},
		},
	})
	fake := llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: raw})
	res, err := llm.Structured(context.Background(), fake, llm.Req{
		Kind:       llm.Routing,
		SchemaName: "plan_concepts",
		Schema:     agents.IdeatorSchema(),
		Messages:   []llm.Message{{Role: "system", Content: p.System()}, {Role: "user", Content: "{}"}},
	}, agents.ValidateIdeatorResult, nil)
	if err != nil {
		t.Fatalf("llm.Structured failed: %v", err)
	}
	concepts := res.PlanConcepts()
	if len(concepts) != 3 || concepts[0].ID != "c1" || concepts[1].ID != "c2" || concepts[2].ID != "c3" {
		t.Fatalf("expected canonical c1,c2,c3 ordering, got %+v", concepts)
	}
	if concepts[0].ImagePrompt == "" {
		t.Fatal("expected internal ImagePrompt to be preserved in struct")
	}
}

func TestValidatePlanConcepts(t *testing.T) {
	if err := agents.ValidatePlanConcepts(sampleConcepts()); err != nil {
		t.Fatalf("valid concepts rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func([]engine.PlanConcept) []engine.PlanConcept
	}{
		{
			name:   "wrong count",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept { return c[:2] },
		},
		{
			name: "duplicate id",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[1].ID = "c1"
				return c
			},
		},
		{
			name: "unknown id",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[2].ID = "c4"
				return c
			},
		},
		{
			name: "name too long",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[0].Name = strings.Repeat("风", 25)
				return c
			},
		},
		{
			name: "empty style direction",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[0].StyleDirection = "   "
				return c
			},
		},
		{
			name: "empty image prompt",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[1].ImagePrompt = ""
				return c
			},
		},
		{
			name: "missing theme",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[2].Theme = nil
				return c
			},
		},
		{
			name: "invalid preset",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[2].Theme = &engine.ThemeSpec{Preset: "neon-cyberpunk"}
				return c
			},
		},
		{
			name: "invalid radius",
			mutate: func(c []engine.PlanConcept) []engine.PlanConcept {
				c[2].Theme = &engine.ThemeSpec{Preset: design.Ocean, Radius: "xl"}
				return c
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.mutate(sampleConcepts())
			if err := agents.ValidatePlanConcepts(in); err == nil {
				t.Fatalf("case %s: expected validation error", tc.name)
			}
		})
	}
}

func TestDiversifyConceptThemesRepairsCollisionsWithoutRejecting(t *testing.T) {
	t.Run("near-twin warm-red coral and editorial", func(t *testing.T) {
		concepts := sampleConcepts()
		concepts[0].Theme.Preset = design.Ocean
		concepts[1].Theme.Preset = design.Coral
		concepts[2].Theme.Preset = design.Editorial
		agents.DiversifyConceptThemes(concepts)
		if concepts[0].Theme.Preset != design.Ocean {
			t.Fatalf("c1 preset must be preserved, got %q", concepts[0].Theme.Preset)
		}
		if concepts[1].Theme.Preset != design.Coral {
			t.Fatalf("c2 non-colliding preset must be preserved, got %q", concepts[1].Theme.Preset)
		}
		if concepts[2].Theme.Preset == design.Editorial || concepts[2].Theme.Preset == design.Coral || concepts[2].Theme.Preset == design.Rose {
			t.Fatalf("expected c3 to move out of warm-red family, got %q", concepts[2].Theme.Preset)
		}
	})

	t.Run("duplicate and near-twin blue presets", func(t *testing.T) {
		concepts := sampleConcepts()
		concepts[0].Theme.Preset = design.Ocean
		concepts[1].Theme.Preset = design.Ocean
		concepts[2].Theme.Preset = design.Graphite
		agents.DiversifyConceptThemes(concepts)
		if concepts[0].Theme.Preset != design.Ocean {
			t.Fatalf("c1 preset must be preserved, got %q", concepts[0].Theme.Preset)
		}
		seen := map[string]bool{concepts[0].Theme.Preset: true}
		for _, c := range concepts[1:] {
			if seen[c.Theme.Preset] || c.Theme.Preset == design.Graphite {
				t.Fatalf("expected distinct non-blue preset, got %+v", concepts)
			}
			seen[c.Theme.Preset] = true
		}
	})
}
