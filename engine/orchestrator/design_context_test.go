package orchestrator

import (
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/design"
)

func TestReactContextInjectsOnlyTheChosenArchetypeAndTheme(t *testing.T) {
	base := map[string]string{"src/App.tsx": "export default function App() { return null }\n"}
	spec := engine.Spec{AppName: "豆仓收银",
		Data:  []engine.Collection{{Collection: "products", Fields: []any{"name"}}},
		UI:    engine.UI{Layout: "左右分栏", Style: "温暖", Archetype: design.POSSplit, Icon: "Coffee", Tagline: `一杯一单 & "实时"`},
		Theme: &engine.ThemeSpec{Preset: design.Espresso, Radius: "lg", Density: "compact"}}
	doc := reactContext(spec, base, "full", "做收银", "")
	for _, want := range []string{
		`<theme preset="espresso" radius="lg" density="compact" archetype="pos-split" icon="Coffee" tagline="一杯一单 &amp; &#34;实时&#34;" />`,
		"<layout archetype=\"pos-split\">\n", strings.TrimSpace(design.ArchetypeGuide(design.POSSplit)),
		"<demo_data>", "常规业务表的演示数据由平台", "EmptyState",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("context missing %q:\n%s", want, doc)
		}
	}
	for _, other := range design.Archetypes() {
		if other != design.POSSplit && strings.Contains(doc, strings.TrimSpace(design.ArchetypeGuide(other))) {
			t.Errorf("context includes the %s guide", other)
		}
	}
	if !strings.HasPrefix(doc, "<project engine=\"react\">\n<file path=\"src/App.tsx\">") ||
		strings.Index(doc, "<layout") > strings.Index(doc, "</project>") || !strings.HasSuffix(doc, `<task mode="full">做收银</task>`) {
		t.Fatalf("design blocks are outside the project section:\n%s", doc)
	}

	plain := reactContext(engine.Spec{UI: engine.UI{Archetype: "unknown"}}, base, "patch", "改", "")
	if strings.Contains(plain, "<theme") || strings.Contains(plain, "<layout") || strings.Contains(plain, "<demo_data>") {
		t.Fatalf("unthemed spec without data got design blocks:\n%s", plain)
	}
}
