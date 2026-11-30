package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/artifact"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

func TestReactContextKeepsSortedByteIdenticalFilesAndStablePrefix(t *testing.T) {
	const app = `const state = useState<Category | "all">("all"); const visible = a && b;` + "\r\n"
	const helper = "export const a = 'ä';\n"
	const instruction = "保留 <main> 并应用 a && b"
	spec := engine.Spec{Summary: "React <TSX> & events"}
	base := map[string]string{"src/main.tsx": helper, "src/App.tsx": app}
	filePrefix := "<project engine=\"react\">\n" +
		"<file path=\"src/App.tsx\">\n" + app + "</file>\n<file path=\"src/main.tsx\">\n" + helper +
		"</file>\n<spec>"
	stable := filePrefix + agents.Context(spec) + "</spec>\n</project>\n<task mode=\"patch\">" + instruction + "</task>"
	withoutRepair := reactContext(spec, base, "patch", instruction, "")
	withRepair := reactContext(spec, base, "patch", instruction, "   2| error")
	if withoutRepair != stable || withRepair != stable+"\n<fix_brief>   2| error</fix_brief>" ||
		strings.Contains(stable, "\\u003c") || strings.Contains(stable, "\\u0026") {
		t.Fatalf("unexpected document: %s", withRepair)
	}
	spec.TestIDs = map[string]engine.TestID{"new-control": {Desc: "New control"}}
	if got := reactContext(spec, base, "patch", instruction, ""); !strings.HasPrefix(got, filePrefix) || !strings.Contains(got, "new-control") {
		t.Fatalf("changing testids altered the file prefix or dropped the updated spec: %s", got)
	}
}

func TestNewReactAppDoesNotRetryLLMErrorAfterPartialArtifact(t *testing.T) {
	streamErr := errors.New("model unavailable")
	calls := 0
	r, log := reactFileTestRun(t, func(_ llm.Req, delta func(string)) (string, error) {
		calls++
		raw := atomsEdit("src/App.tsx", "before", "after")
		delta(raw)
		return raw, streamErr
	})
	r.result.StageMS = make(map[string]int)
	got, err := r.candidates(ProjectState{}, engine.Route{Route: "new_app"}, &engine.Spec{}, func() error { return nil })
	if got != nil || !errors.Is(err, streamErr) || calls != 1 {
		t.Fatalf("candidate=%v, err=%v, stream calls=%d", got, err, calls)
	}
	if got := log.retries(t); !reflect.DeepEqual(got, []retryEvent{{"llm_error", false}}) {
		t.Fatalf("unexpected retry events: %+v", got)
	}
}

func TestReactEditPreservesSuccessfulFilesThroughTargetedRecovery(t *testing.T) {
	const app, chart, filter, helper = "src/App.tsx", "src/Chart.tsx", "src/Filter.tsx", "src/Helper.ts"
	base := map[string]string{
		app: "const appTitle = 'Old title';\n", chart: "const chartHeading = 'Old chart';\nconst palette = 'blue';\n",
		filter: "const initialFilter = 'all';\n", helper: "export {};\r\n",
	}
	first := atomsEdit(app, "'Old title'", "'New title'") + atomsEdit(chart, "'blue'", "'orange'") +
		atomsEdit(chart, "const chartHeadng = 'Old chart';", "const chartHeading = 'New chart';") +
		atomsEdit(filter, "const initalFilter = 'all';", "const initialFilter = 'active';")
	second := atomsEdit(chart, "const chartHeading = 'Old chart';", "const chartHeading = 'New chart';") +
		atomsEdit(filter, "missing again", "const initialFilter = 'active';") + atomsFile(app, "overwritten")
	third := atomsFile(filter, "const initialFilter = 'active';") + atomsFile(chart, "overwritten again")
	var requests []llm.Req
	r, log := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
		raw := []string{first, second, third}[len(requests)]
		requests = append(requests, req)
		delta(raw)
		return raw, nil
	})
	got, _, err := r.codeFiles(engine.Route{Route: "small_edit", Instruction: "update title and filters"}, engine.Spec{}, base, "patch", "", false)
	want := map[string]string{
		app: "const appTitle = 'New title';\n", chart: "const chartHeading = 'New chart';\nconst palette = 'orange';\n",
		filter: "const initialFilter = 'active';\n", helper: "export {};\r\n",
	}
	if err != nil || !maps.Equal(got, want) || len(requests) != 3 {
		t.Fatalf("files=%q requests=%d err=%v", got, len(requests), err)
	}
	if !reflect.DeepEqual(requests[0].Messages, requests[1].Messages[:2]) ||
		!reflect.DeepEqual(requests[1].Messages, requests[2].Messages[:4]) ||
		requests[1].Messages[2].Role != "assistant" {
		t.Fatal("recovery replaced the original conversation")
	}
	targeted := requests[1].Messages[3].Content
	if strings.Contains(targeted, app) || strings.Contains(targeted, "const palette") ||
		!strings.Contains(targeted, "<nearest>\nconst chartHeading = 'Old chart';") ||
		!strings.Contains(targeted, "<nearest>\nconst initialFilter = 'all';") {
		t.Fatalf("targeted feedback: %s", targeted)
	}
	rewrite := requests[2].Messages[5].Content
	if !strings.Contains(rewrite, filter) || strings.Contains(rewrite, chart) || strings.Contains(rewrite, app) {
		t.Fatalf("rewrite was not limited to the remaining file: %s", rewrite)
	}
	if got := log.retries(t); !reflect.DeepEqual(got, []retryEvent{{"patch_mismatch", true}, {"patch_mismatch", true}}) {
		t.Fatalf("unexpected retry events: %+v", got)
	}
}

func TestReactEditReportsExhaustedRecoveryAndRetainsPartialResult(t *testing.T) {
	const a, b = "src/App.tsx", "src/Helper.ts"
	base := map[string]string{a: "const data = 1;\n", b: "const start = 0;\r\n"}
	calls := 0
	r, log := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
		if strings.Contains(req.Messages[1].Content, `<task mode="full">`) {
			t.Fatal("edit requested full mode")
		}
		raw := []string{atomsEdit(a, "data = 1", "data = 2") + atomsEdit(b, "missing", "new"),
			atomsEdit(b, "still missing", "new"), atomsFile(a, "not requested")}[calls]
		calls++
		delta(raw)
		return raw, nil
	})
	got, _, err := r.codeFiles(engine.Route{Route: "big_edit"}, engine.Spec{}, base, "patch", "repair", false)
	if err == nil || calls != 3 || got[a] != "const data = 2;\n" || got[b] != base[b] {
		t.Fatalf("files=%q calls=%d err=%v", got, calls, err)
	}
	if got := log.retries(t); !reflect.DeepEqual(got, []retryEvent{{"patch_mismatch", true}, {"patch_mismatch", true}, {"patch_mismatch", false}}) {
		t.Fatalf("unexpected retry events: %+v", got)
	}
}

func TestNewReactStreamResumesOnlyRemainingFiles(t *testing.T) {
	const main, app = "src/main.tsx", "src/App.tsx"
	const closedMain = "document.getElementById('root');"
	const closedApp = "export default () => null;"
	first := atomsFile(main, closedMain) + `<atoms-file path="src/App.tsx">unfinished`
	continued := atomsFile(main, "duplicate should be ignored") + atomsFile(app, closedApp)
	for _, mode := range []string{"transport_reset", "closed_blocks_then_length_limit", "abrupt_eof"} {
		t.Run(mode, func(t *testing.T) {
			count := 0
			var resumeMessages []llm.Message
			r, log := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
				count++
				switch {
				case mode == "transport_reset":
					delta(first)
					req.ResetStream(io.ErrUnexpectedEOF)
					resumeMessages = req.ResumeStream()
					delta(continued)
					return continued, nil
				case count == 1:
					if mode == "closed_blocks_then_length_limit" {
						raw := atomsFile(main, closedMain)
						delta(raw)
						return raw, llm.ErrStreamTruncated
					}
					delta(first)
					return first, io.ErrUnexpectedEOF
				default:
					resumeMessages = req.Messages
					delta(continued)
					return continued, nil
				}
			})
			got, _, err := r.codeFiles(engine.Route{Route: "new_app", Instruction: "build"}, engine.Spec{}, nil, "full", "", false)
			if err != nil || !maps.Equal(got, map[string]string{main: closedMain + "\n", app: closedApp + "\n"}) {
				t.Fatalf("files=%q err=%v", got, err)
			}
			if len(resumeMessages) != 4 || !strings.Contains(resumeMessages[2].Content, closedMain) ||
				strings.Contains(resumeMessages[2].Content, "unfinished") || !strings.Contains(resumeMessages[3].Content, "仅输出尚未接收的文件") ||
				!strings.Contains(resumeMessages[3].Content, main) {
				t.Fatalf("resume conversation %+v", resumeMessages)
			}
			wantKind := "truncation"
			if mode == "transport_reset" {
				wantKind = "stream_reset"
			}
			if got := log.retries(t); !reflect.DeepEqual(got, []retryEvent{{wantKind, true}}) {
				t.Fatalf("unexpected retry events: %+v", got)
			}
		})
	}
}

func TestNewReactResumeRequiresTheInterruptedFile(t *testing.T) {
	const path = "src/Helper.ts"
	closed := atomsFile("src/main.tsx", "main") + atomsFile("src/App.tsx", "app")
	first := closed + `<atoms-file path="src/Helper.ts">unfinished`
	calls := 0
	r, log := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
		calls++
		if calls == 1 {
			delta(first)
			return first, io.ErrUnexpectedEOF
		}
		if brief := req.Messages[len(req.Messages)-1].Content; !strings.Contains(brief, "待补全："+path) {
			t.Fatalf("resume lost the interrupted path: %s", brief)
		}
		const skipped = `<atoms-summary>完成</atoms-summary>`
		delta(skipped)
		return skipped, nil
	})
	files, _, err := r.codeFiles(engine.Route{Route: "new_app"}, engine.Spec{}, nil, "full", "", false)
	if err == nil || !strings.Contains(err.Error(), path) || calls != 1+maxReactResumes {
		t.Fatalf("files=%q calls=%d err=%v", files, calls, err)
	}
	// Monotonic retention (A1): already-closed files must be returned alongside the error so
	// verification.go can carry them forward as base instead of discarding them.
	if files["src/main.tsx"] != "main\n" || files["src/App.tsx"] != "app\n" {
		t.Fatalf("closed files were lost after exhausting resumes: %+v", files)
	}
	wantRetries := []retryEvent{
		{"truncation", true},
		{"truncation", true},
		{"truncation", true},
		{"truncation", false},
	}
	if got := log.retries(t); !reflect.DeepEqual(got, wantRetries) {
		t.Fatalf("unexpected retry events: %+v", got)
	}
}

func TestReactEditRetriesOnceOnTruncatedStream(t *testing.T) {
	const app = "src/App.tsx"
	base := map[string]string{app: "export default function App() { return <p>v1</p>; }\n"}
	calls := 0
	r, log := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
		calls++
		if calls == 1 {
			partial := `<atoms-edit path="src/App.tsx"><atoms-search>v1</atoms-search><atoms-replace>v2`
			delta(partial)
			return partial, io.ErrUnexpectedEOF
		}
		full := atomsEdit(app, "v1", "v2") + `<atoms-summary>更新标题</atoms-summary>`
		delta(full)
		return full, nil
	})
	got, _, err := r.codeFiles(engine.Route{Route: "small_edit", Instruction: "改为 v2"}, engine.Spec{}, base, "patch", "", false)
	if err != nil || calls != 2 || !strings.Contains(got[app], "v2") {
		t.Fatalf("files=%q calls=%d err=%v", got, calls, err)
	}
	if retries := log.retries(t); !reflect.DeepEqual(retries, []retryEvent{{"truncation", true}}) {
		t.Fatalf("unexpected retry events: %+v", retries)
	}
}

func TestNewReactAutoContinuesWhenAppEntryMissingAfterStreamReset(t *testing.T) {
	const mainPath = "src/main.tsx"
	const renderPath = "src/game/render.ts"
	const appPath = "src/App.tsx"
	calls := 0
	var resetResumeBrief string
	var secondBrief string
	r, _ := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
		calls++
		if calls == 1 {
			// Stream drops mid-render.ts; onReset resumes and model only closes render.ts, forgetting src/App.tsx.
			part1 := atomsFile(mainPath, "import App from './App';") + `<atoms-file path="src/game/render.ts">half`
			delta(part1)
			req.ResetStream(io.ErrUnexpectedEOF)
			resumed := req.ResumeStream()
			resetResumeBrief = resumed[len(resumed)-1].Content
			part2 := atomsFile(renderPath, "export const render = () => {};") + `<atoms-summary>补全 render.ts</atoms-summary>`
			delta(part2)
			return part2, nil
		}
		secondBrief = req.Messages[len(req.Messages)-1].Content
		final := atomsFile(appPath, "export default function App() { return null; }") + `<atoms-summary>补全 App.tsx</atoms-summary>`
		delta(final)
		return final, nil
	})
	got, _, err := r.codeFiles(engine.Route{Route: "new_app", Instruction: "build 3D game"}, engine.Spec{}, nil, "full", "", false)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if !strings.Contains(resetResumeBrief, "src/App.tsx") {
		t.Fatalf("transport reset resume brief did not remind about missing src/App.tsx: %s", resetResumeBrief)
	}
	if !strings.Contains(secondBrief, "待补全：src/App.tsx") {
		t.Fatalf("continuation brief did not request missing src/App.tsx: %s", secondBrief)
	}
	if got[mainPath] == "" || got[renderPath] == "" || !strings.Contains(got[appPath], "function App") {
		t.Fatalf("missing expected files after continuation: %+v", got)
	}
}

func TestCompileFixTimeoutAndNoPoisonOnFailure(t *testing.T) {
	calls := 0
	var seenTimeouts []time.Duration
	var seenMsgCounts []int
	r, _ := reactFileTestRun(t, func(req llm.Req, delta func(string)) (string, error) {
		calls++
		seenTimeouts = append(seenTimeouts, req.Timeout)
		seenMsgCounts = append(seenMsgCounts, len(req.Messages))
		if calls == 1 {
			partial := `<atoms-file path="src/App.tsx">export default function App() { // timed out`
			delta(partial)
			return partial, context.DeadlineExceeded
		}
		fixed := atomsFile("src/App.tsx", "export default function App() { return <div>ok</div>; }") + `<atoms-summary>补全入口</atoms-summary>`
		delta(fixed)
		return fixed, nil
	})
	conv := fileConversation{
		req: llm.Req{
			Kind:  llm.Coding,
			Model: "gpt-6.2-sol",
			Messages: []llm.Message{
				{Role: "system", Content: "sys"},
				{Role: "user", Content: "build"},
			},
		},
		raw: atomsFile("src/main.tsx", "import App from './App';"),
	}
	c := &candidate{
		attempt: 1,
		src: artifact.Source{
			Engine: engine.EngineReact,
			Files:  map[string]string{"src/main.tsx": "import App from './App';\n"},
		},
		report: engine.Report{
			Issues: []engine.Issue{{File: "src/App.tsx", Rule: "S1", Message: "缺少入口文件 src/App.tsx"}},
		},
	}
	changed1, err1 := r.compileFix(c, &conv, 1)
	if err1 != nil || changed1 {
		t.Fatalf("round 1 = (changed=%t, err=%v), want (false, nil)", changed1, err1)
	}
	changed2, err2 := r.compileFix(c, &conv, 2)
	if err2 != nil || !changed2 {
		t.Fatalf("round 2 = (changed=%t, err=%v), want (true, nil)", changed2, err2)
	}
	if len(seenTimeouts) != 2 || seenTimeouts[0] < 15*time.Minute || seenTimeouts[1] < 15*time.Minute {
		t.Fatalf("compileFix timeouts = %v, want >= 15m", seenTimeouts)
	}
	// Because round 1 failed, round 2 MUST start from the clean pre-round conversation (same message count).
	if seenMsgCounts[0] != seenMsgCounts[1] {
		t.Fatalf("failed round 1 polluted conversation: msg counts = %v", seenMsgCounts)
	}
	if !strings.Contains(c.src.Files["src/App.tsx"], "return <div>ok</div>") {
		t.Fatalf("src/App.tsx not applied on round 2: %+v", c.src.Files)
	}
}

func atomsEdit(path, search, replace string) string {
	return fmt.Sprintf("<atoms-edit path=%q><atoms-search>%s</atoms-search><atoms-replace>%s</atoms-replace></atoms-edit>", path, search, replace)
}

func atomsFile(path, content string) string {
	return fmt.Sprintf("<atoms-file path=%q>%s</atoms-file>", path, content)
}

type streamScript func(llm.Req, func(string)) (string, error)

func (script streamScript) Stream(_ context.Context, req llm.Req, delta func(string)) (string, error) {
	return script(req, delta)
}

func (script streamScript) Complete(context.Context, llm.Req) (string, error) {
	panic("unexpected complete")
}

type retryEvent struct {
	Kind      string `json:"kind"`
	WillRetry bool   `json:"will_retry"`
}

type reactEventLog []events.Event

func (log *reactEventLog) AppendEvent(e events.Event) (int64, error) {
	*log = append(*log, e)
	return int64(len(*log)), nil
}

func (log *reactEventLog) retries(t *testing.T) []retryEvent {
	t.Helper()
	var found []retryEvent
	for _, e := range *log {
		if e.Type == events.SubagentError {
			var retry retryEvent
			if err := json.Unmarshal(e.Payload, &retry); err != nil {
				t.Fatal(err)
			}
			found = append(found, retry)
		}
	}
	return found
}

func reactFileTestRun(t *testing.T, script streamScript) (*run, *reactEventLog) {
	t.Helper()
	log := new(reactEventLog)
	emitter := events.NewEmitter(log, nil, "project", "run")
	t.Cleanup(func() { _ = emitter.Flush() })
	prompts := agents.DefaultPrompts()
	return &run{ctx: context.Background(), deps: Deps{LLM: script, Prompts: prompts},
		eng:     artifact.NewRegistry(nil, prompts)[engine.EngineReact],
		emitter: emitter, result: &RunResult{RunID: "run", StageMS: map[string]int{}}}, log
}
