package artifact_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"reflect"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/artifact"
	"appkitchen/engine/bundle"
	"appkitchen/engine/design"
	"appkitchen/harness"
)

type buildFunc func(context.Context, bundle.BuildInput) (*bundle.BuildOutput, error)

func (f buildFunc) Build(ctx context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
	return f(ctx, in)
}

func TestSourceHashSortedPaths(t *testing.T) {
	first := artifact.Source{Files: map[string]string{"z": "end", "a": "first"}}
	second := artifact.Source{Files: map[string]string{"a": "first", "z": "end"}}
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("a\x00firstz\x00end")))
	if got := first.Hash(); got != expected || second.Hash() != got {
		t.Fatalf("hash = %s, want %s", got, expected)
	}
	second.Files["z"] = "different"
	if first.Hash() == second.Hash() {
		t.Fatal("source change did not change the hash")
	}
}

func TestRegistryDispatchesVanillaAndReact(t *testing.T) {
	ctx := context.Background()
	var modes []bundle.Mode
	registry := artifact.NewRegistry(buildFunc(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
		modes = append(modes, in.Mode)
		if in.Files["src/App.tsx"] != "export default () => null;" {
			t.Fatalf("compiler input %+v", in)
		}
		return &bundle.BuildOutput{
			HTML: string(in.Mode), ESBuildMS: 2, TailwindMS: 3, JSLineOffset: 4,
			SourceMap: []byte(`{"version":3,"sources":["src/App.tsx"],"names":[],"mappings":"AAAA"}`),
		}, nil
	}), agents.PromptSet{
		Planner:       agents.Prompt{Version: "custom-vanilla-planner"},
		ReactPlanner:  agents.Prompt{Version: "custom-react-planner"},
		Engineer:      agents.Prompt{Version: "custom-vanilla-engineer"},
		ReactEngineer: agents.Prompt{Version: "custom-react-engineer"},
	})
	const html = "<!doctype html><html><head></head><body><p>App</p></body></html>"
	vanilla := registry[engine.EngineVanilla]
	react := registry[engine.EngineReact]
	if vanilla.Name() != engine.EngineVanilla || vanilla.ParserOptions().Multi || vanilla.DefaultMode("small_edit", true) != "patch" ||
		vanilla.DefaultMode("big_edit", true) != "full" || vanilla.PlannerPrompt().Version != "custom-vanilla-planner" ||
		vanilla.EngineerPrompt().Version != "custom-vanilla-engineer" {
		t.Fatalf("wrong vanilla dispatch: %+v", vanilla)
	}
	if react.Name() != engine.EngineReact || !react.ParserOptions().Multi || react.DefaultMode("new_app", false) != "full" ||
		react.DefaultMode("big_edit", true) != "patch" || react.PlannerPrompt().Version != "custom-react-planner" ||
		react.EngineerPrompt().Version != "custom-react-engineer" {
		t.Fatalf("wrong React dispatch: %+v", react)
	}
	vanillaSrc := artifact.Source{Engine: vanilla.Name(), Files: map[string]string{artifact.IndexHTML: html}}
	issues, doc, err := vanilla.CheckStatic(ctx, vanillaSrc, engine.Spec{})
	if err != nil || len(issues) != 0 || doc.HTML != html {
		t.Fatalf("vanilla verify doc=%+v issues=%+v err=%v", doc, issues, err)
	}
	injected, _, _, _, err := harness.InjectFor(html, vanilla.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []artifact.Target{artifact.TargetVerify, artifact.TargetPreview, artifact.TargetPublish} {
		want := injected
		if target == artifact.TargetVerify {
			want = html
		}
		got, err := vanilla.Render(ctx, vanillaSrc, target)
		if err != nil || got.HTML != want || got.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(want))) {
			t.Fatalf("vanilla %s artifact mismatch, err=%v", target, err)
		}
	}
	unmapped := engine.ProbeError{Line: 1, Col: 1, Msg: "boom"}
	vanilla.MapError(doc, &unmapped)
	if unmapped.Line != 1 || unmapped.Col != 1 || unmapped.Msg != "boom" {
		t.Fatalf("vanilla changed a probe coordinate: %+v", unmapped)
	}
	reactSrc := artifact.Source{Engine: react.Name(), Files: map[string]string{
		"src/main.tsx": `document.getElementById("root");`, "src/App.tsx": "export default () => null;",
	}}
	issues, doc, err = react.CheckStatic(ctx, reactSrc, engine.Spec{})
	if err != nil || len(issues) != 0 || doc.HTML != "verify" || doc.JSLineOffset != 4 || doc.Timings.Total != 5 {
		t.Fatalf("React verify doc=%+v issues=%+v err=%v", doc, issues, err)
	}
	mapped := engine.ProbeError{Line: 1, Col: 1, Source: "app.js", Msg: "boom"}
	react.MapError(doc, &mapped)
	if mapped.File != "src/App.tsx" || mapped.Line != 1 || mapped.Col != 1 || mapped.Msg != "boom" {
		t.Fatalf("React mapping: %+v", mapped)
	}
	for _, target := range []artifact.Target{artifact.TargetVerify, artifact.TargetPreview, artifact.TargetPublish} {
		if _, err := react.Render(ctx, reactSrc, target); err != nil {
			t.Fatal(err)
		}
	}
	if want := []bundle.Mode{bundle.ModeVerify, bundle.ModeVerify, bundle.ModeVerify, bundle.ModePublish}; !reflect.DeepEqual(modes, want) {
		t.Fatalf("build modes = %v, want %v", modes, want)
	}
}

func TestReactThemeReachesEveryBuildAndBustsTheHash(t *testing.T) {
	ctx := context.Background()
	var extra []string
	registry := artifact.NewRegistry(buildFunc(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
		extra = append(extra, in.ExtraCSS)
		return &bundle.BuildOutput{HTML: "ok"}, nil
	}), agents.PromptSet{})
	react := registry[engine.EngineReact]
	files := map[string]string{"src/main.tsx": `document.getElementById("root");`, "src/App.tsx": "export default () => null;"}
	plain := artifact.Source{Engine: react.Name(), Files: files}
	espresso := artifact.Source{Engine: react.Name(), Files: files, Theme: &engine.ThemeSpec{Preset: design.Espresso}}
	ocean := artifact.Source{Engine: react.Name(), Files: files, Theme: &engine.ThemeSpec{Preset: design.Ocean}}

	if plain.Hash() != (artifact.Source{Files: files}).Hash() || plain.ThemeCSS() != "" {
		t.Fatal("an unthemed source must keep its historical hash")
	}
	if espresso.Hash() == plain.Hash() || espresso.Hash() == ocean.Hash() {
		t.Fatal("changing the theme did not change the source hash")
	}
	if espresso.Hash() != (artifact.Source{Files: files, Theme: &engine.ThemeSpec{Preset: design.Espresso}}).Hash() {
		t.Fatal("theme hash is not deterministic")
	}

	if _, _, err := react.CheckStatic(ctx, espresso, engine.Spec{}); err != nil {
		t.Fatal(err)
	}
	for _, target := range []artifact.Target{artifact.TargetVerify, artifact.TargetPublish} {
		if _, err := react.Render(ctx, espresso, target); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := react.Render(ctx, plain, artifact.TargetPreview); err != nil {
		t.Fatal(err)
	}
	want := design.RenderExtraCSS(espresso.Theme)
	if len(extra) != 4 || extra[0] != want || extra[1] != want || extra[2] != want || extra[3] != "" {
		t.Fatalf("extra css per build = %q", extra)
	}
}
