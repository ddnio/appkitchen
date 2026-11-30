package static_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/bundle"
	"appkitchen/engine/extract"
	"appkitchen/engine/patch"
	"appkitchen/engine/verifier/static"
)

func TestCheckFilesCanonicalExample(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "false")
	out, err := extract.ParseWith(agents.ReactExample(), extract.Options{Multi: true})
	if err != nil {
		t.Fatal(err)
	}
	files, err := patch.ApplyFiles(nil, out, "full")
	if err != nil {
		t.Fatal(err)
	}
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = compiler.Close() })
	cacheDir := t.TempDir()
	compiler.SetPkgCacheDir(cacheDir)
	pkgDir := filepath.Join(cacheDir, "pkgs", "sample-lib", "node_modules", "sample-lib")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"sample-lib","type":"module","main":"index.js"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "index.js"), []byte(`export const answer = 42;`), 0o644); err != nil {
		t.Fatal(err)
	}
	testIDs := make(map[string]engine.TestID)
	for _, id := range strings.Fields(`app-title theme-toggle customer-new stat-total stat-pipeline stat-won
tab-customers tab-overview customer-search stage-filter customer-list customer-item customer-name customer-stage customer-win
customer-delete empty-state overview-chart customer-dialog customer-name-input customer-company-input
customer-value-input customer-stage-select customer-submit delete-dialog delete-confirm`) {
		testIDs[id] = engine.TestID{}
	}
	const app = "src/App.tsx"
	const chart = "src/components/OverviewChart.tsx"
	for _, tc := range []struct {
		name, rule, file string
		mutate           func(map[string]string)
	}{
		{"canonical", "", "", nil},
		{"allow HTTPS JSX image", "", "", func(f map[string]string) {
			f[app] += "\n" + `const image = <img src={"https://example.com/picture.png"} />;`
		}},
		{"comments", "", "", func(f map[string]string) {
			f[app] = "// never confirm() or fetch()\n/* localStorage; import x from \"axios\" */\n" + f[app]
		}},
		{"more than 3000 lines", "", "", func(f map[string]string) {
			f[app] += strings.Repeat("\n", 3001)
		}},
		{"byte limit", "S5", "", func(f map[string]string) {
			f[app] += strings.Repeat(" ", 512*1024)
		}},
		{"delegated button", "", "", func(f map[string]string) {
			f[app] += "\n" + `const toolbar = <div onClick={() => alertToolbar()}><Button>查看</Button></div>;
function alertToolbar() { console.info("查看"); }`
		}},
		{"storage", "S3", app, func(f map[string]string) { f[app] = "\nlocalStorage.getItem('x');\n" + f[app] }},
		{"allow cached npm package", "", "", func(f map[string]string) { f[app] = `import { answer } from "sample-lib"; void answer;` + "\n" + f[app] }},
		{"allow dynamic local import", "", "", func(f map[string]string) { f[app] += "\nvoid import('./components/OverviewChart');" }},
		{"node builtin dependency", "S3", app, func(f map[string]string) { f[app] = `import fs from "fs"; console.log(fs);` + "\n" + f[app] }},
		{"node protocol builtin", "S3", app, func(f map[string]string) { f[app] = `import cp from "node:child_process"; console.log(cp);` + "\n" + f[app] }},
		{"side effect node builtin", "S3", app, func(f map[string]string) { f[app] = `import"fs";` + "\n" + f[app] }},
		{"external url import", "S3", app, func(f map[string]string) { f[app] = `import x from "https://cdn.example.com/lib.js"; console.log(x);` + "\n" + f[app] }},
		{"invalid npm package traversal", "S3", app, func(f map[string]string) { f[app] = `import x from "three/../../package.json"; console.log(x);` + "\n" + f[app] }},
		{"missing dependency", "S2", app, func(f map[string]string) { f[app] = `import "@/components/Gone";` + "\n" + f[app] }},
		{"syntax", "S2", app, func(f map[string]string) { f[app] = "const broken = (1 + 2;\n" + f[app] }},
		{"missing testid in chart", "S4", "", func(f map[string]string) {
			f[chart] = strings.ReplaceAll(f[chart], `"overview-chart"`, `"other-chart"`) + "\n// \"overview-chart\""
		}},
		{"missing entry", "S1", "src/main.tsx", func(f map[string]string) { delete(f, "src/main.tsx") }},
		{"missing root mount", "S1", "src/main.tsx", func(f map[string]string) {
			f["src/main.tsx"] = strings.ReplaceAll(f["src/main.tsx"], `"root"`, `"other"`)
		}},
		{"reserved path", "S1", "src/lib/local.ts", func(f map[string]string) { f["src/lib/local.ts"] = "export {};" }},
		{"http image", "S3", app, func(f map[string]string) {
			f[app] += "\n" + `const image = <img src="http://example.com/picture.png" />;`
		}},
		{"external media", "S3", app, func(f map[string]string) {
			f[app] += "\n" + `const media = <video src="https://example.com/video.mp4" />;`
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trial := maps.Clone(files)
			if tc.mutate != nil {
				tc.mutate(trial)
			}
			build, issues, err := static.CheckFiles(context.Background(), compiler, trial, testIDs)
			if err != nil {
				t.Fatal(err)
			}
			if tc.rule == "" {
				if len(issues) != 0 || build.HTML == "" {
					t.Fatalf("issues %+v, HTML size %d", issues, len(build.HTML))
				}
				return
			}
			if len(issues) != 1 || issues[0].Rule != tc.rule || issues[0].File != tc.file {
				t.Fatalf("want %s @%s; got %+v", tc.rule, tc.file, issues)
			}
			if (tc.rule == "S2" || tc.rule == "S3") && (issues[0].Line < 1 || issues[0].Col < 1) {
				t.Fatalf("missing position %+v", issues[0])
			}
		})
	}
}

func TestCheckFilesDoesNotBlockOnDeadButtons(t *testing.T) {
	const path = "src/App.tsx"
	files := map[string]string{
		"src/main.tsx": `document.getElementById("root");`,
		path: `const quoted = '<Button>Text only</Button>';
export default function App() {
  return <>
    {/* <Button>Comment</Button> */}
    <Button aria-label="onClick">Dead outside</Button>
    <Button onClick={() => 2 > 1 && go()}>Works</Button>
    <Button form="editor">Associated form</Button>
    <Button asChild><a href="#details">Details</a></Button>
    <Button disabled>Disabled</Button>
    <Button type={"submit"}>Explicit submit</Button>
    <form id="editor">
      <div>{ready && <Button>Implicit submit</Button>}</div>
      <Button type="button">Dead inside</Button>
    </form>
    <Button className={ready ? "disabled" : "onClick"} />
    <Button {...props}>Spread</Button>
    <Button onPointerDown={start}>Pointer action</Button>
    <Button onMouseDown={start}>Mouse action</Button>
    <Button onKeyDown={start}>Keyboard action</Button>
  </>;
}`,
	}
	_, issues, err := static.CheckFiles(context.Background(), unavailableCompiler{}, files, nil)
	if err == nil {
		t.Fatal("fixture compiler should remain unavailable")
	}
	if len(issues) != 0 {
		t.Fatalf("dead-button hints were returned as static failures: %+v", issues)
	}
}

type unavailableCompiler struct{}

func (unavailableCompiler) Build(context.Context, bundle.BuildInput) (*bundle.BuildOutput, error) {
	return &bundle.BuildOutput{Diagnostics: []bundle.BuildDiagnostic{{Message: "sidecar failed"}}}, errors.New("start tailwind sidecar: failed")
}

func TestCheckFilesDistinguishesCompilerInfrastructure(t *testing.T) {
	_, issues, err := static.CheckFiles(context.Background(), unavailableCompiler{}, map[string]string{
		"src/main.tsx": `document.getElementById("root");`,
		"src/App.tsx":  `export default () => null;`,
	}, nil)
	if err == nil || len(issues) != 0 {
		t.Fatalf("issues = %+v, err = %v", issues, err)
	}
}

func TestTSXLexicalScanner(t *testing.T) {
	const file = "src/App.tsx"
	for _, tc := range []struct {
		name, source, rule, word string
		line, column             int
		ids                      map[string]engine.TestID
	}{
		{
			name:   "JSX apostrophe and testid on the same line",
			source: `export default () => <><p>Don't panic</p><p data-testid="still-visible">OK</p></>;`,
			ids:    map[string]engine.TestID{"still-visible": {}},
		},
		{
			name:   "URL and API names in JSX text",
			source: `export default () => <p>https://example.com fetch() localStorage</p>;`,
		},
		{
			name:   "HTTPS image attribute",
			source: `export default () => <img src="https://example.com/picture.png" alt="Don't panic" />;`,
		},
		{
			name:   "fetch after URL and apostrophe in JSX text",
			source: `const text = <p>Don't visit https://example.com</p>; fetch("https://example.com");`,
			rule:   "S3", word: "fetch", line: 1, column: 54,
		},
		{
			name: "storage in comments, JSX text, and literal strings",
			source: "const s = 'localStorage'; // localStorage\r\n" +
				"const t = \"localStorage\"; /* localStorage\nlocalStorage */\n" +
				"const template = `localStorage \\${ignored}`;\n" +
				"export default () => <p>Don't use localStorage{/* localStorage */}</p>;",
		},
		{
			name:   "storage in a nested template expression",
			source: "const v = `literal localStorage ${/* localStorage */ `nested ${\n  localStorage.getItem(\"x\")}`}`;",
			rule:   "S3", word: "localStorage", line: 2, column: 3,
		},
		{
			name:   "UTF-16 coordinates after JSX text",
			source: `const x = <p>😊 It's OK</p>; localStorage.clear();`,
			rule:   "S3", word: "localStorage", line: 1, column: 30,
		},
		{
			name:   "JSX text and comments cannot declare a testid",
			source: `const x = <p>Don't claim "missing-id"</p>; /* data-testid="missing-id" */`,
			rule:   "S4", word: "missing-id", ids: map[string]engine.TestID{"missing-id": {}},
		},
		{
			name:   "regex literal is ignored while template expressions stay visible",
			source: "const pattern = /localStorage[\\/]/; const x = `before ${fetch(\"https://example.com\")}`;",
			rule:   "S3", word: "fetch", line: 1, column: 57,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, issues, _ := static.CheckFiles(context.Background(), unavailableCompiler{}, map[string]string{
				"src/main.tsx": `document.getElementById("root");`,
				file:           tc.source,
			}, tc.ids)
			if tc.rule == "" {
				if len(issues) != 0 {
					t.Fatalf("unexpected issues: %+v", issues)
				}
				return
			}
			if len(issues) != 1 || issues[0].Rule != tc.rule || !strings.Contains(issues[0].Message, tc.word) ||
				issues[0].Line != tc.line || issues[0].Col != tc.column || (tc.line != 0 && issues[0].File != file) {
				t.Fatalf("issues=%+v, want %s %s at %d:%d", issues, tc.rule, tc.word, tc.line, tc.column)
			}
		})
	}
}
