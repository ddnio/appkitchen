package orchestrator_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
)

func TestReactCompileFixRepairsBeforeChromeAndStopsAfterTwoRounds(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()
	const appFile = "src/App.tsx"
	const mainFile = `import * as React from "react";
import {createRoot} from "react-dom/client";
import App from "./App";
createRoot(document.getElementById("root")!).render(<App/>);`
	const broken = `export default () => <p>List</p> + ;`
	const syntaxFixed = `export default () => <p>List</p>;`
	const fixed = `export default () => <p data-testid="todo-list">List</p>;`
	file := func(path, source string) string { return `<atoms-file path="` + path + `">` + source + "</atoms-file>" }
	for _, tc := range []struct {
		name     string
		lastFile string
		chrome   int
	}{
		{name: "esbuild then testid repaired", lastFile: fixed, chrome: 1},
		{name: "no Chrome on unresolved static issue", lastFile: syntaxFixed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			client := &capture{Client: llm.NewFake(
				fake(llm.Routing, newRoute), fake(llm.Planning, spec()),
				fake(llm.Coding, file("src/main.tsx", mainFile)+file(appFile, broken)),
				fake(llm.Coding, file(appFile, syntaxFixed)), fake(llm.Coding, file(appFile, tc.lastFile)), fake(llm.Summarizing, summary),
			)}
			chromeCalls := 0
			d, store, _, ev := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
				chromeCalls++
				if len(client.requests) != 5 || !strings.Contains(in.HTML, "todo-list") || !strings.Contains(in.HTML, "sourceURL=app.js") {
					t.Error("Chrome did not receive the build produced by the two compile fixes")
				}
				return goodReport(in), nil
			}))
			id, err := store.CreateProjectWithEngine("Compile fix", engine.EngineReact)
			if err != nil {
				t.Fatal(err)
			}
			d.Compiler = compiler
			result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
			if err != nil || result.Version != 1 || result.Attempts != 1 || chromeCalls != tc.chrome || customCount(*ev, "compile_fix") != 2 {
				t.Fatalf("result=%+v, Chrome calls=%d, compile fixes=%d, err=%v", result, chromeCalls, customCount(*ev, "compile_fix"), err)
			}
			v, err := store.Version(id, 1)
			if err != nil || v.Files[appFile] != tc.lastFile+"\n" || v.Flagged != (tc.chrome == 0) {
				t.Fatalf("files=%+v, flagged=%t, err=%v", v.Files, v.Flagged, err)
			}
			first, second := client.requests[3], client.requests[4]
			diagnostics := func(req llm.Req) string { return req.Messages[len(req.Messages)-1].Content }
			// Two-tier diagnostics (A5): round 1 has a blocking syntax error so S4 testid noise is suppressed;
			// round 2 has 0 blocking issues and sends only the remaining S4 diagnostic.
			if !strings.Contains(diagnostics(first), "src/App.tsx:1:") ||
				strings.Contains(diagnostics(first), "缺少 data-testid todo-list") ||
				diagnostics(second) != "<diagnostics>\nproject:0: 缺少 data-testid todo-list\n</diagnostics>" {
				t.Fatalf("diagnostics first=%q second=%q", diagnostics(first), diagnostics(second))
			}
			for _, req := range []llm.Req{first, second} {
				if req.Messages[0] != client.requests[2].Messages[0] || !strings.HasPrefix(diagnostics(req), "<diagnostics>\n") ||
					!strings.HasSuffix(diagnostics(req), "\n</diagnostics>") {
					t.Fatalf("compile fix did not preserve the system prompt and diagnostics-only followup: %+v", req.Messages)
				}
			}
		})
	}
}
