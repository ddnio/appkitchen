package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/bundle"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/store/memstore"
)

type chaosFile struct {
	path    string
	content string
}

func chaosGameFixture() []chaosFile {
	return []chaosFile{
		{
			path: "src/main.tsx",
			content: `import * as React from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
createRoot(document.getElementById("root")!).render(<App />);`,
		},
		{
			path: "src/game/config.ts",
			content: `export const GAME_TITLE = "Arena Blitz";
export const SAFE_WINDOW_MS = 9000;`,
		},
		{
			path: "src/game/map.ts",
			content: `export const LANES = ["north", "mid", "south"] as const;
export type Lane = (typeof LANES)[number];`,
		},
		{
			path:    "src/game/audio.ts",
			content: `export function cueLabel(active: boolean): string { return active ? "sound-on" : "muted"; }`,
		},
		{
			path: "src/game/session.ts",
			content: `import { LANES } from "./map";
export function initialScore(): number { return LANES.length; }`,
		},
		{
			path: "src/App.tsx",
			content: `import * as React from "react";
import { GAME_TITLE, SAFE_WINDOW_MS } from "./game/config";
import { cueLabel } from "./game/audio";
import { initialScore } from "./game/session";

export default function App() {
  const [score, setScore] = React.useState(initialScore());
  return (
    <main data-testid="game-root">
      <h1>{GAME_TITLE}</h1>
      <span data-testid="safe-window">{SAFE_WINDOW_MS}</span>
      <span data-testid="audio-state">{cueLabel(true)}</span>
      <button type="button" data-testid="score-btn" onClick={() => setScore((s) => s + 1)}>
        Score: {score}
      </button>
    </main>
  );
}`,
		},
	}
}

func chaosGameSpec() engine.Spec {
	return engine.Spec{
		AppName:  "Arena Blitz",
		Summary:  "多文件实时游戏",
		Features: []engine.Feature{{ID: "F1", Title: "开始与计分"}},
		Data:     []engine.Collection{},
		TestIDs: map[string]engine.TestID{
			"game-root": {Desc: "游戏主容器"},
			"score-btn": {Desc: "计分按钮"},
		},
		UI: engine.UI{Layout: "居中画布", Style: "暗色竞技"},
		AcceptanceChecks: []engine.Check{
			{ID: "A1", Desc: "主容器与按钮存在", Steps: []engine.Step{
				{"op": "expect_exists", "target": map[string]any{"testid": "game-root"}},
				{"op": "expect_exists", "target": map[string]any{"testid": "score-btn"}},
			}},
		},
	}
}

func formatChaosFiles(files []chaosFile) string {
	var b strings.Builder
	for _, f := range files {
		fmt.Fprintf(&b, "<atoms-file path=%q>\n%s\n</atoms-file>\n", f.path, f.content)
	}
	return b.String()
}

type chaosFault struct {
	phase    string // "coding", "resume", "compile_fix"
	cutPoint string // "file_boundary", "mid_file", "before_summary"
	err      error
}

// chaosClient wraps deterministic responses for routing/planning/summary while injecting
// realistic stream cuts and transport/timeout errors into coding, resume, and compile_fix turns.
type chaosClient struct {
	mu           sync.Mutex
	fixture      []chaosFile
	spec         engine.Spec
	fault        chaosFault
	codingCalls  int
	resumeCalls  int
	fixCalls     int
	seenRequests []llm.Req
}

func (c *chaosClient) Complete(ctx context.Context, req llm.Req) (string, error) {
	return c.Stream(ctx, req, nil)
}

func (c *chaosClient) Stream(_ context.Context, req llm.Req, delta func(string)) (string, error) {
	c.mu.Lock()
	c.seenRequests = append(c.seenRequests, req)
	c.mu.Unlock()

	emit := func(text string) {
		if delta != nil && text != "" {
			delta(text)
		}
	}

	switch req.Kind {
	case llm.Routing:
		text := agents.Context(engine.Route{Route: "new_app", Reason: "新建", Instruction: "做 3D 竞技游戏", UserFacing: "开始构建。"})
		emit(text)
		return text, nil
	case llm.Planning:
		text := agents.Context(c.spec)
		emit(text)
		return text, nil
	case llm.Summarizing:
		text := agents.Context(summary)
		emit(text)
		return text, nil
	case llm.Coding:
		return c.handleCoding(req, emit)
	default:
		return "", fmt.Errorf("unexpected llm kind %q", req.Kind)
	}
}

func (c *chaosClient) handleCoding(req llm.Req, emit func(string)) (string, error) {
	lastMsg := req.Messages[len(req.Messages)-1].Content
	isDiagnostics := strings.HasPrefix(lastMsg, "<diagnostics>")
	isResume := strings.Contains(lastMsg, "上次输出中断")

	c.mu.Lock()
	c.codingCalls++
	if isResume {
		c.resumeCalls++
	}
	if isDiagnostics {
		c.fixCalls++
	}
	codingCall := c.codingCalls
	resumeCall := c.resumeCalls
	fixCall := c.fixCalls
	c.mu.Unlock()

	// Determine which fixture files are not yet received according to the resume/context prompt.
	remaining := func() []chaosFile {
		var out []chaosFile
		for _, f := range c.fixture {
			if isResume && strings.Contains(lastMsg, "已完整接收：") {
				header, _, _ := strings.Cut(lastMsg, "。仅输出")
				if strings.Contains(header, f.path) {
					continue
				}
			}
			out = append(out, f)
		}
		return out
	}

	cutStream := func(files []chaosFile, cutPoint string, err error) (string, error) {
		switch cutPoint {
		case "file_boundary":
			split := max(1, len(files)/2)
			raw := formatChaosFiles(files[:split])
			emit(raw)
			return raw, err
		case "mid_file":
			split := max(1, len(files)/2)
			target := files[split]
			half := target.content[:max(1, len(target.content)/2)]
			raw := formatChaosFiles(files[:split]) + fmt.Sprintf("<atoms-file path=%q>\n%s", target.path, half)
			emit(raw)
			return raw, err
		case "before_summary":
			raw := formatChaosFiles(files)
			emit(raw)
			return raw, err
		default:
			panic("unknown cutPoint: " + cutPoint)
		}
	}

	if c.fault.phase == "compile_fix" {
		if !isDiagnostics && codingCall == 1 {
			// Initial coding emits everything cleanly except a syntax error in src/App.tsx
			// so compile_fix is triggered immediately.
			broken := make([]chaosFile, len(c.fixture))
			copy(broken, c.fixture)
			for i := range broken {
				if broken[i].path == "src/App.tsx" {
					broken[i].content = `export default function App() { return <div> + ; }`
				}
			}
			raw := formatChaosFiles(broken) + "<atoms-summary>初版</atoms-summary>"
			emit(raw)
			return raw, nil
		}
		if isDiagnostics && fixCall == 1 {
			// Emit complete closed src/App.tsx, then inject fault before/mid a second file!
			app := c.fixture[len(c.fixture)-1]
			extra := chaosFile{path: "src/game/hud.ts", content: "export const HUD_VERSION = 2;\nexport const HUD_LABEL = 'Ready';"}
			return cutStream([]chaosFile{app, extra}, c.fault.cutPoint, c.fault.err)
		}
		// Any subsequent fix round returns cleanly.
		raw := formatChaosFiles([]chaosFile{c.fixture[len(c.fixture)-1]}) + "<atoms-summary>修复完成</atoms-summary>"
		emit(raw)
		return raw, nil
	}

	if c.fault.phase == "coding" && codingCall == 1 {
		return cutStream(c.fixture, c.fault.cutPoint, c.fault.err)
	}

	if c.fault.phase == "resume" {
		if codingCall == 1 {
			// First cut drops after first 2 files.
			raw := formatChaosFiles(c.fixture[:2]) + fmt.Sprintf("<atoms-file path=%q>\n// cut", c.fixture[2].path)
			emit(raw)
			return raw, c.fault.err
		}
		if isResume && resumeCall == 1 {
			// Second cut happens INSIDE the resume turn!
			rem := remaining()
			if len(rem) >= 2 {
				return cutStream(rem, c.fault.cutPoint, c.fault.err)
			}
		}
	}

	// Complete any remaining files cleanly.
	rem := remaining()
	raw := formatChaosFiles(rem) + "<atoms-summary>构建完成</atoms-summary>"
	emit(raw)
	return raw, nil
}

func TestChaosReplayAndCutMatrix(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()

	fixture := chaosGameFixture()
	gameSpec := chaosGameSpec()

	faultErrors := []struct {
		name string
		err  error
	}{
		{"deadline_exceeded", context.DeadlineExceeded},
		{"unexpected_eof", io.ErrUnexpectedEOF},
		{"stream_idle", llm.ErrStreamIdle},
		{"stream_truncated", llm.ErrStreamTruncated},
	}
	cutPoints := []string{"file_boundary", "mid_file", "before_summary"}
	phases := []string{"coding", "resume", "compile_fix"}

	for _, phase := range phases {
		for _, cutPoint := range cutPoints {
			for _, fe := range faultErrors {
				name := fmt.Sprintf("%s/%s/%s", phase, cutPoint, fe.name)
				t.Run(name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()

					client := &chaosClient{
						fixture: fixture,
						spec:    gameSpec,
						fault:   chaosFault{phase: phase, cutPoint: cutPoint, err: fe.err},
					}
					store := memstore.New()
					id, err := store.CreateProjectWithEngine("Chaos Game", engine.EngineReact)
					if err != nil {
						t.Fatal(err)
					}
					d := orchestrator.Deps{
						Seeder:   orchestrator.NoSeed,
						Store:    store,
						Compiler: compiler,
						LLM:      client,
						Checker: checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
							return goodReport(in), nil
						}),
					}
					res, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做多文件 3D 游戏"})
					if err != nil {
						t.Fatalf("Run failed: %v", err)
					}
					if res.Status != "done" || res.Version != 1 {
						t.Fatalf("unexpected result: %+v", res)
					}
					v, err := store.Version(id, 1)
					if err != nil {
						t.Fatal(err)
					}
					if v.Flagged || v.Score[0] != 1 {
						t.Fatalf("version failed compilation/checks: flagged=%t score=%v issues=%+v", v.Flagged, v.Score, v.Report.Issues)
					}
					for _, f := range fixture {
						if strings.TrimSpace(v.Files[f.path]) == "" {
							t.Fatalf("monotonic retention violated: missing %s in final files %v", f.path, v.Files)
						}
					}
					if client.codingCalls > 6 {
						t.Fatalf("excessive coding calls: %d", client.codingCalls)
					}
				})
			}
		}
	}
}

func TestChaosMultiTurnResumeRecoversMissingAppAfterPriorTruncation(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()

	fixture := chaosGameFixture()
	gameSpec := chaosGameSpec()

	codingCalls := 0
	var resumeBriefs []string
	client := llm.NewFake()
	_ = client // replaced by dynamic script below

	scripted := &funcLLM{
		spec: gameSpec,
		coding: func(req llm.Req, delta func(string)) (string, error) {
			codingCalls++
			lastMsg := req.Messages[len(req.Messages)-1].Content
			switch codingCalls {
			case 1:
				// Initial stream closes main + config + map + audio, then hits per-request DeadlineExceeded mid-session.ts.
				raw := formatChaosFiles(fixture[:4]) + `<atoms-file path="src/game/session.ts">export function initialScore() { // cut`
				delta(raw)
				return raw, context.DeadlineExceeded
			case 2:
				// First resume finishes session.ts and emits summary, FORGETTING src/App.tsx (exact aca8f96 blind spot!).
				resumeBriefs = append(resumeBriefs, lastMsg)
				raw := formatChaosFiles([]chaosFile{fixture[4]}) + `<atoms-summary>补全 session.ts</atoms-summary>`
				delta(raw)
				return raw, nil
			case 3:
				// Unconditional entrypoint invariant (A3) MUST trigger a second continuation turn specifically for src/App.tsx!
				resumeBriefs = append(resumeBriefs, lastMsg)
				raw := formatChaosFiles([]chaosFile{fixture[5]}) + `<atoms-summary>补全 App.tsx</atoms-summary>`
				delta(raw)
				return raw, nil
			default:
				return "", fmt.Errorf("unexpected extra coding call %d", codingCalls)
			}
		},
	}

	store := memstore.New()
	id, err := store.CreateProjectWithEngine("Postmortem Entrypoint", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	d := orchestrator.Deps{
		Seeder:   orchestrator.NoSeed,
		Store:    store,
		Compiler: compiler,
		LLM:      scripted,
		Checker: checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
			return goodReport(in), nil
		}),
	}
	res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做多文件游戏"})
	if err != nil || res.Version != 1 || res.Attempts != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if codingCalls != 3 {
		t.Fatalf("codingCalls = %d, want 3 (initial + truncation resume + missing-App resume)", codingCalls)
	}
	if len(resumeBriefs) != 2 || !strings.Contains(resumeBriefs[1], "待补全：src/App.tsx") {
		t.Fatalf("second continuation did not explicitly target missing src/App.tsx: %q", resumeBriefs)
	}
	v, err := store.Version(id, 1)
	if err != nil || v.Flagged || v.Score[0] != 1 || len(v.Files) != len(fixture) {
		t.Fatalf("v=%+v err=%v", v, err)
	}
}

func TestChaosCompileFixTwoTierAndRetainsClosedAppOnTruncation(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()

	spec := chaosGameSpec()
	spec.TestIDs["hud-panel"] = engine.TestID{Desc: "HUD 面板"}

	mainSrc := `import * as React from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
createRoot(document.getElementById("root")!).render(<App />);`
	appSrc := `import * as React from "react";
import { Hud } from "./Hud";
export default function App() {
  return <main data-testid="game-root"><button data-testid="score-btn">Go</button><Hud /></main>;
}`
	hudNoTestID := `import * as React from "react";
export function Hud() { return <section>HUD</section>; }`
	hudWithTestID := `import * as React from "react";
export function Hud() { return <section data-testid="hud-panel">HUD</section>; }`

	codingCalls := 0
	var diagPrompts []string
	scripted := &funcLLM{
		spec: spec,
		coding: func(req llm.Req, delta func(string)) (string, error) {
			codingCalls++
			lastMsg := req.Messages[len(req.Messages)-1].Content
			if strings.HasPrefix(lastMsg, "<diagnostics>") {
				diagPrompts = append(diagPrompts, lastMsg)
			}
			switch codingCalls {
			case 1:
				// Initial build emits main.tsx + placeholder App.tsx with broken syntax, missing Hud.tsx and hud-panel testid.
				raw := formatChaosFiles([]chaosFile{
					{path: "src/main.tsx", content: mainSrc},
					{path: "src/App.tsx", content: `export default function App() { return <div> + ; }`},
				}) + `<atoms-summary>初版</atoms-summary>`
				delta(raw)
				return raw, nil
			case 2:
				// compile_fix #1: closes complete src/App.tsx (which imports ./Hud), then times out mid src/Hud.tsx!
				// Monotonic retention MUST keep src/App.tsx, and fair budget grants 1 extra retry for this timeout.
				raw := formatChaosFiles([]chaosFile{{path: "src/App.tsx", content: appSrc}}) +
					`<atoms-file path="src/Hud.tsx">export function Hud() { // timed out`
				delta(raw)
				return raw, context.DeadlineExceeded
			case 3:
				// compile_fix #2: src/App.tsx is already saved! Only ./Hud is missing (still blocking, so no S4 noise).
				raw := formatChaosFiles([]chaosFile{{path: "src/Hud.tsx", content: hudNoTestID}}) + `<atoms-summary>补全 Hud</atoms-summary>`
				delta(raw)
				return raw, nil
			case 4:
				// compile_fix #3: 0 blocking issues remain; now S4 (hud-panel) is sent cleanly!
				raw := formatChaosFiles([]chaosFile{{path: "src/Hud.tsx", content: hudWithTestID}}) + `<atoms-summary>补全 testid</atoms-summary>`
				delta(raw)
				return raw, nil
			default:
				return "", fmt.Errorf("unexpected coding call %d", codingCalls)
			}
		},
	}

	store := memstore.New()
	id, err := store.CreateProjectWithEngine("CompileFix Retention", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	d := orchestrator.Deps{
		Seeder:   orchestrator.NoSeed,
		Store:    store,
		Compiler: compiler,
		LLM:      scripted,
		Checker: checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
			return goodReport(in), nil
		}),
	}
	res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做 HUD 游戏"})
	if err != nil || res.Version != 1 || res.Attempts != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(diagPrompts) != 3 {
		t.Fatalf("expected 3 compile_fix prompts (1 timeout + 2 model rounds), got %d: %q", len(diagPrompts), diagPrompts)
	}
	// Round 1 & 2 had blocking compile errors -> MUST NOT contain S4 testid noise.
	if strings.Contains(diagPrompts[0], "缺少 data-testid") {
		t.Fatalf("round 1 leaked S4 during blocking compile error: %s", diagPrompts[0])
	}
	if !strings.Contains(diagPrompts[1], "./Hud") || strings.Contains(diagPrompts[1], "缺少 data-testid") {
		t.Fatalf("round 2 should target only missing ./Hud after retaining src/App.tsx: %s", diagPrompts[1])
	}
	// Round 3 has 0 blocking errors -> sends ONLY S4!
	if diagPrompts[2] != "<diagnostics>\nproject:0: 缺少 data-testid hud-panel\n</diagnostics>" {
		t.Fatalf("round 3 diagnostics = %q", diagPrompts[2])
	}
	v, err := store.Version(id, 1)
	if err != nil || v.Flagged || v.Score[0] != 1 {
		t.Fatalf("version=%+v err=%v", v, err)
	}
}

func TestChaosExhaustedResumesCarriesClosedFilesToNextAttemptInPatchMode(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()

	fixture := chaosGameFixture()
	gameSpec := chaosGameSpec()

	codingCalls := 0
	var attempt1Prompt string
	scripted := &funcLLM{
		spec: gameSpec,
		coding: func(req llm.Req, delta func(string)) (string, error) {
			codingCalls++
			lastMsg := req.Messages[len(req.Messages)-1].Content
			switch codingCalls {
			case 1:
				// Attempt 0 initial: writes first 3 files, then truncates mid-4th file.
				raw := formatChaosFiles(fixture[:3]) + `<atoms-file path="src/game/audio.ts">export function cue`
				delta(raw)
				return raw, context.DeadlineExceeded
			case 2, 3, 4:
				// Attempt 0 resumes #1, #2, #3 all keep hitting DeadlineExceeded on audio.ts!
				raw := `<atoms-file path="src/game/audio.ts">export function cue`
				delta(raw)
				return raw, context.DeadlineExceeded
			case 5:
				// Attempt 1 MUST start in patch mode with the 3 closed files from Attempt 0 preserved in <project>!
				attempt1Prompt = lastMsg
				raw := formatChaosFiles(fixture[3:]) + `<atoms-summary>补全剩余文件</atoms-summary>`
				delta(raw)
				return raw, nil
			default:
				return "", fmt.Errorf("unexpected coding call %d", codingCalls)
			}
		},
	}

	store := memstore.New()
	id, err := store.CreateProjectWithEngine("Partial Carryover", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	d := orchestrator.Deps{
		Seeder:   orchestrator.NoSeed,
		Store:    store,
		Compiler: compiler,
		LLM:      scripted,
		Checker: checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
			return goodReport(in), nil
		}),
	}
	res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做多文件游戏"})
	if err != nil || res.Version != 1 || res.Attempts != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if !strings.Contains(attempt1Prompt, `<task mode="patch">`) {
		t.Fatalf("attempt 1 did not switch to patch mode with partial base: %s", attempt1Prompt)
	}
	for _, kept := range fixture[:3] {
		if !strings.Contains(attempt1Prompt, fmt.Sprintf(`<file path=%q>`, kept.path)) {
			t.Fatalf("attempt 1 lost already-closed file %s from attempt 0", kept.path)
		}
	}
	v, err := store.Version(id, 1)
	if err != nil || v.Flagged || v.Score[0] != 1 || len(v.Files) != len(fixture) {
		t.Fatalf("v=%+v err=%v", v, err)
	}
}

func TestChaosPartialBaseSurvivesExistingBestAcrossCandidateRetries(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()

	fixture := chaosGameFixture()
	gameSpec := chaosGameSpec()

	codingCalls := 0
	var attempt2Prompt string
	scripted := &funcLLM{
		spec: gameSpec,
		coding: func(req llm.Req, delta func(string)) (string, error) {
			codingCalls++
			lastMsg := req.Messages[len(req.Messages)-1].Content
			switch codingCalls {
			case 1:
				// Attempt 0: compiles cleanly and becomes best, but fails A1 in runtime verification.
				raw := formatChaosFiles(fixture) + `<atoms-summary>初版</atoms-summary>`
				delta(raw)
				return raw, nil
			case 2:
				// Attempt 1 (first stream): closes a valid edit to src/game/config.ts, then truncates mid-src/game/audio.ts!
				raw := `<atoms-file path="src/game/config.ts">` + "\n" +
					`export const GAME_TITLE = "Arena Blitz Fixed";` + "\n" +
					`export const SAFE_WINDOW_MS = 12000;` + "\n" +
					`</atoms-file>` + "\n" +
					`<atoms-file path="src/game/audio.ts">export function cueLabel`
				delta(raw)
				return raw, context.DeadlineExceeded
			case 3:
				// Attempt 1 (inner truncation retry): times out again on audio.ts -> editReactFiles returns
				// recovered src/game/config.ts alongside errArtifact!
				raw := `<atoms-file path="src/game/audio.ts">export function cueLabel`
				delta(raw)
				return raw, context.DeadlineExceeded
			case 4:
				// Attempt 2: MUST receive Attempt 1's recovered src/game/config.ts ("Arena Blitz Fixed"),
				// NOT revert to Attempt 0's best.src ("Arena Blitz")!
				attempt2Prompt = lastMsg
				raw := `<atoms-file path="src/game/audio.ts">` + "\n" +
					`export function cueLabel(active: boolean): string { return active ? "fixed-audio" : "muted"; }` + "\n" +
					`</atoms-file><atoms-summary>完成剩余修复</atoms-summary>`
				delta(raw)
				return raw, nil
			default:
				return "", fmt.Errorf("unexpected coding call %d", codingCalls)
			}
		},
	}

	checks := 0
	d, store, _, ev := deps(t, scripted, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		checks++
		if checks == 1 {
			return engine.Report{
				Checks: []engine.CheckReport{{ID: "A1", Pass: false, FailedStep: 0, Reason: "needs title fix"}},
			}, nil
		}
		if !strings.Contains(in.HTML, "Arena Blitz Fixed") || !strings.Contains(in.HTML, "fixed-audio") {
			t.Errorf("final build lost recovered edits from attempt 1 or attempt 2")
		}
		return goodReport(in), nil
	}))
	id, err := store.CreateProjectWithEngine("Partial Over Best", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	d.Compiler = compiler
	res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "修复游戏"})
	if err != nil || res.Version != 1 || res.Attempts != 3 || checks != 2 {
		t.Fatalf("res=%+v checks=%d err=%v", res, checks, err)
	}
	if !strings.Contains(attempt2Prompt, `GAME_TITLE = "Arena Blitz Fixed"`) {
		t.Fatalf("attempt 2 reverted to best.src instead of keeping attempt 1 partial closed file: %s", attempt2Prompt)
	}
	if !strings.Contains(attempt2Prompt, "<fix_brief>truncated") {
		t.Fatalf("attempt 2 did not receive partial truncation brief: %s", attempt2Prompt)
	}
	// Verify every SubagentError emitted during attempt 1's truncation reported will_retry=true
	// (matching the outer candidate loop's decision to continue to attempt 2).
	var subagentErrors int
	for _, e := range *ev {
		if e.Type != events.SubagentError || e.Agent != "engineer" {
			continue
		}
		subagentErrors++
		var payload struct {
			Kind      string `json:"kind"`
			WillRetry bool   `json:"will_retry"`
		}
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if !payload.WillRetry {
			t.Fatalf("expected will_retry=true on attempt 1 artifact error, got %+v", payload)
		}
	}
	if subagentErrors == 0 {
		t.Fatal("expected truncation SubagentError events from attempt 1")
	}
	v, err := store.Version(id, 1)
	if err != nil || v.Flagged || !strings.Contains(v.Files["src/game/config.ts"], "Arena Blitz Fixed") ||
		!strings.Contains(v.Files["src/game/audio.ts"], "fixed-audio") {
		t.Fatalf("final version missing expected files: %+v err=%v", v.Files, err)
	}
}

func TestChaosFlakyAcceptanceCheckStopsAfterTwoIdenticalCleanFailures(t *testing.T) {
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()

	fixture := chaosGameFixture()
	gameSpec := chaosGameSpec()
	gameSpec.AcceptanceChecks = []engine.Check{
		{ID: "A1", Desc: "主容器存在", Steps: []engine.Step{{"op": "expect_exists", "target": map[string]any{"testid": "game-root"}}}},
		{ID: "A2", Desc: "局内跳跃控件", Steps: []engine.Step{{"op": "click", "target": map[string]any{"testid": "score-btn"}}}},
	}

	t.Run("no_progress_trips_circuit_breaker", func(t *testing.T) {
		codingCalls := 0
		scripted := &funcLLM{
			spec: gameSpec,
			coding: func(req llm.Req, delta func(string)) (string, error) {
				codingCalls++
				if codingCalls == 1 {
					raw := formatChaosFiles(fixture) + `<atoms-summary>初版</atoms-summary>`
					delta(raw)
					return raw, nil
				}
				raw := `<atoms-edit path="src/game/config.ts"><atoms-search>SAFE_WINDOW_MS = 9000;</atoms-search><atoms-replace>SAFE_WINDOW_MS = 10000;</atoms-replace></atoms-edit><atoms-summary>延长保护期</atoms-summary>`
				delta(raw)
				return raw, nil
			},
		}

		checks := 0
		d, store, _, ev := deps(t, scripted, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
			checks++
			// Attempt 0 and Attempt 1 both pass A1 and fail A2 at the exact same (id, failed_step, reason)
			// with 0 JS load errors and zero score progress.
			return engine.Report{
				Checks: []engine.CheckReport{
					{ID: "A1", Pass: true, FailedStep: -1},
					{ID: "A2", Pass: false, FailedStep: 3, Reason: "target not found: score-btn"},
				},
			}, nil
		}))
		id, err := store.CreateProjectWithEngine("Flaky Check No Progress", engine.EngineReact)
		if err != nil {
			t.Fatal(err)
		}
		d.Compiler = compiler
		res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做跑酷游戏"})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if res.Attempts != 2 || checks != 2 {
			t.Fatalf("expected early stop at 2 attempts on repeated clean check failure, got attempts=%d checks=%d", res.Attempts, checks)
		}
		if customCount(*ev, "check_suspect") != 1 {
			t.Fatalf("expected 1 check_suspect event, got %d", customCount(*ev, "check_suspect"))
		}
	})

	t.Run("score_improved_continues_repair", func(t *testing.T) {
		codingCalls := 0
		scripted := &funcLLM{
			spec: gameSpec,
			coding: func(req llm.Req, delta func(string)) (string, error) {
				codingCalls++
				switch codingCalls {
				case 1:
					raw := formatChaosFiles(fixture) + `<atoms-summary>初版</atoms-summary>`
					delta(raw)
					return raw, nil
				case 2:
					raw := `<atoms-edit path="src/game/config.ts"><atoms-search>SAFE_WINDOW_MS = 9000;</atoms-search><atoms-replace>SAFE_WINDOW_MS = 10000;</atoms-replace></atoms-edit><atoms-summary>修 A1</atoms-summary>`
					delta(raw)
					return raw, nil
				default:
					raw := `<atoms-edit path="src/game/config.ts"><atoms-search>SAFE_WINDOW_MS = 10000;</atoms-search><atoms-replace>SAFE_WINDOW_MS = 12000;</atoms-replace></atoms-edit><atoms-summary>修 A2</atoms-summary>`
					delta(raw)
					return raw, nil
				}
			},
		}

		checks := 0
		d, store, _, ev := deps(t, scripted, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
			checks++
			switch checks {
			case 1:
				// Attempt 0: A1 fails AND A2 fails (0/2 passed).
				return engine.Report{
					Checks: []engine.CheckReport{
						{ID: "A1", Pass: false, FailedStep: 0, Reason: "initial layout"},
						{ID: "A2", Pass: false, FailedStep: 3, Reason: "target not found: score-btn"},
					},
				}, nil
			case 2:
				// Attempt 1: A1 fixed (score improved 0/2 -> 1/2!), A2 still fails -> MUST NOT trip check_suspect!
				return engine.Report{
					Checks: []engine.CheckReport{
						{ID: "A1", Pass: true, FailedStep: -1},
						{ID: "A2", Pass: false, FailedStep: 3, Reason: "target not found: score-btn"},
					},
				}, nil
			default:
				// Attempt 2: A2 fixed! All pass.
				return goodReport(in), nil
			}
		}))
		id, err := store.CreateProjectWithEngine("Check Progress Continues", engine.EngineReact)
		if err != nil {
			t.Fatal(err)
		}
		d.Compiler = compiler
		res, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做跑酷游戏"})
		if err != nil {
			t.Fatalf("Run failed: %v", err)
		}
		if res.Attempts != 3 || checks != 3 || res.Report == nil || !res.Report.Passed(2) {
			t.Fatalf("expected attempt 2 to continue after score progress and pass, got res=%+v checks=%d", res, checks)
		}
		if customCount(*ev, "check_suspect") != 0 {
			t.Fatalf("unexpected check_suspect when score improved: %d", customCount(*ev, "check_suspect"))
		}
	})
}

type funcLLM struct {
	spec   engine.Spec
	coding func(llm.Req, func(string)) (string, error)
}

func (f *funcLLM) Complete(ctx context.Context, req llm.Req) (string, error) {
	return f.Stream(ctx, req, nil)
}

func (f *funcLLM) Stream(_ context.Context, req llm.Req, delta func(string)) (string, error) {
	switch req.Kind {
	case llm.Routing:
		return agents.Context(engine.Route{Route: "new_app", Reason: "新建", Instruction: "做游戏", UserFacing: "开始。"}), nil
	case llm.Planning:
		return agents.Context(f.spec), nil
	case llm.Summarizing:
		return agents.Context(summary), nil
	case llm.Coding:
		return f.coding(req, delta)
	default:
		return "", errors.New("unexpected kind")
	}
}
