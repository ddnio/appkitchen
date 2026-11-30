package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func TestBuildFlowLiveE2E(t *testing.T) {
	if os.Getenv("RUN_BUILDFLOW_E2E") != "1" {
		t.Skip("set RUN_BUILDFLOW_E2E=1 with web/dist built and Chrome available")
	}
	root := filepath.Join("..", "..")
	dist := filepath.Join(root, "web", "dist")
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		t.Fatalf("buildflow requires a built web/dist: %v", err)
	}
	screenshots := filepath.Join(root, ".notes", "screenshots")
	buildFlowMust(t, os.MkdirAll(screenshots, 0755))

	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "buildflow.db"))
	buildFlowMust(t, err)
	defer db.Close()
	profile, err := createChromeProfile(t.TempDir())
	buildFlowMust(t, err)
	defer profile.close()
	checker, err := startVerifier(db, profile.path())
	buildFlowMust(t, err)
	defer checker.Close()
	resumeCoding, finishVerification := make(chan struct{}), make(chan struct{})
	turns, err := runner.New(db, runner.EngineBuilder{Deps: orchestrator.Deps{
		LLM: buildFlowLLM{resume: resumeCoding}, Checker: buildFlowChecker{checker, finishVerification},
	}})
	buildFlowMust(t, err)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := turns.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	server := httptest.NewServer(httpapi.New(httpapi.Deps{
		Store: db, Runner: turns, WebDir: dist, LLMConfigured: true,
		Models: llm.Models{Fast: "buildflow-fake", Strong: "buildflow-fake"},
	}))
	defer server.Close()

	const owner = "own_1234567890abcdef"
	projectID, err := db.CreateOwnedProject(owner, "构建流程验收")
	buildFlowMust(t, err)
	options := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	options = append(options, chromedp.WindowSize(1440, 900))
	if path := os.Getenv("CHROME_PATH"); path != "" {
		options = append(options, chromedp.ExecPath(path))
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("CHROME_NO_SANDBOX")), "true") {
		options = append(options, chromedp.NoSandbox)
	}
	allocator, cancelAllocator := chromedp.NewExecAllocator(context.Background(), options...)
	defer cancelAllocator()
	browser, cancelBrowser := chromedp.NewContext(allocator)
	defer cancelBrowser()
	ctx, cancel := context.WithTimeout(browser, 45*time.Second)
	defer cancel()

	eventPath := "/api/projects/" + projectID + "/events"
	trace := buildFlowNetwork{path: eventPath}
	chromedp.ListenTarget(browser, trace.record)
	buildFlowMust(t, chromedp.Run(ctx, network.Enable(), chromedp.ActionFunc(func(ctx context.Context) error {
		// Use the same project owner in both the initial document and the reload.
		seedOwner := "if (window === window.top && location.pathname.startsWith('/p/')) " +
			"localStorage.setItem('appkitchen_owner_id', " + strconv.Quote(owner) + ");"
		_, err := page.AddScriptToEvaluateOnNewDocument(seedOwner + buildFlowObserver).Do(ctx)
		return err
	}), chromedp.Navigate(server.URL+"/p/"+projectID)))
	defer func() {
		if t.Failed() {
			var png []byte
			if chromedp.Run(ctx, chromedp.CaptureScreenshot(&png)) == nil {
				_ = os.WriteFile(filepath.Join(screenshots, "buildflow-failure.png"), png, 0644)
			}
		}
	}()
	wait := func(phase, expression string) {
		t.Helper()
		err := chromedp.Run(ctx, chromedp.Poll("Boolean("+expression+")", nil,
			chromedp.WithPollingInterval(25*time.Millisecond), chromedp.WithPollingTimeout(8*time.Second)))
		if err != nil {
			var state buildFlowDOM
			_ = chromedp.Run(ctx, chromedp.Evaluate("window.buildFlow", &state))
			t.Fatalf("%s: %v (DOM observations: %+v)", phase, err, state)
		}
	}
	screenshot := func(phase string) {
		t.Helper()
		var png []byte
		buildFlowMust(t, chromedp.Run(ctx, chromedp.CaptureScreenshot(&png)))
		buildFlowMust(t, os.WriteFile(filepath.Join(screenshots, "buildflow-"+phase+".png"), png, 0644))
	}
	dom := func() (state buildFlowDOM) {
		t.Helper()
		buildFlowMust(t, chromedp.Run(ctx, chromedp.Evaluate("window.buildFlow", &state)))
		return state
	}

	const composer = "textarea"
	const stop = `document.querySelector('[aria-label="停止构建"], [role="progressbar"]')`
	const send = `[aria-label="发送消息"]`
	wait("composer ready", `document.querySelector('textarea:enabled')`)
	buildFlowMust(t, chromedp.Run(ctx,
		chromedp.SendKeys(composer, "创建构建流程验收应用", chromedp.ByQuery),
		chromedp.Click(send, chromedp.ByQuery),
	))

	wait("spec follow and build progress", `document.querySelector('[data-follow="spec"]') && `+stop)
	screenshot("spec")
	const streaming = `(document.querySelector('[data-follow="code"]') && document.querySelector('[data-stream-code]'))`
	wait("first streamed code", streaming+`?.textContent.length > 0`)
	var first, second int
	buildFlowMust(t, chromedp.Run(ctx, chromedp.Evaluate(streaming+".textContent.length", &first)))
	wait("streamed code growth", streaming+"?.textContent.length > "+strconv.Itoa(first))
	buildFlowMust(t, chromedp.Run(ctx, chromedp.Evaluate(streaming+".textContent.length", &second)))
	if second <= first {
		t.Fatalf("streamed code did not grow: %d → %d", first, second)
	}
	screenshot("code")

	before := dom()
	beforeWire := trace.snapshot()
	beforeState, err := db.LoadState(projectID)
	buildFlowMust(t, err)
	if beforeState.Current != nil || turns.Active(projectID) == nil {
		t.Fatal("expected an active build with no committed version before reload")
	}
	buildFlowMust(t, chromedp.Run(ctx, chromedp.Reload()))
	wait("reloaded build and replayed code", streaming+"?.textContent.length >= "+strconv.Itoa(second)+" && "+stop)
	screenshot("reloaded-code")
	close(resumeCoding)
	wait("post-reload streamed code growth", streaming+"?.textContent.length > "+strconv.Itoa(second))

	wait("verification follow", `document.querySelector('[data-follow="verify"]') && `+stop)
	screenshot("verify")
	close(finishVerification)
	const frame = `document.querySelector('iframe[title*="预览"]')`
	wait("finished v1 preview", `document.querySelector('[data-follow="preview"]') && `+frame+` &&
		window.buildFlow.frameReady && document.querySelector('textarea:enabled') && !(`+stop+`)`)
	screenshot("preview")
	after := dom()

	buildFlowMust(t, chromedp.Run(ctx, chromedp.SendKeys(composer, "构建后仍可输入", chromedp.ByQuery)))
	wait("composer accepts input after completion", `document.querySelector("textarea")?.value === "构建后仍可输入"`)
	buildFlowMust(t, chromedp.Run(ctx, chromedp.Click(`//nav[@aria-label="工作台面板切换"]//button[normalize-space(.)="代码"]`, chromedp.BySearch)))
	wait("highlighted committed source", `document.querySelector('.shiki')?.textContent.includes('buildflow-title')`)
	screenshot("highlighted-code")

	history, err := db.ListEventsAfter(projectID, 0)
	buildFlowMust(t, err)
	committed := buildFlowCheckEvents(t, ctx, history, beforeWire, trace.snapshot())
	buildFlowCheckDOM(t, before, after, committed)
	state, err := db.LoadState(projectID)
	buildFlowMust(t, err)
	if turns.Active(projectID) != nil || state.Current == nil || state.Current.N != 1 ||
		state.Current.Flagged || !state.Current.Report.Passed(1) {
		t.Fatalf("expected a finished and verified v1 (active: %t, version: %+v)", turns.Active(projectID) != nil, state.Current)
	}
	t.Logf("streamed code grew from %d to %d characters before reload; verified %d contiguous events", first, second, len(history))
}

func buildFlowMust(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type buildFlowLLM struct{ resume <-chan struct{} }

func (f buildFlowLLM) Complete(ctx context.Context, req llm.Req) (string, error) {
	var reply string
	var delay time.Duration
	switch req.Kind {
	case llm.Routing:
		delay = 350 * time.Millisecond
		reply = `{"route":"new_app","reason":"首个应用","instruction":"创建构建流程验收应用","user_facing":"我会开始构建。"}`
	case llm.Planning:
		delay = 800 * time.Millisecond
		reply = `{
			"app_name":"构建流程验收","summary":"显示构建完成标记",
			"features":[{"id":"F1","title":"完成标记"}],"data":[],
			"ui":{"layout":"单列","style":"卡片"},
			"testids":{"buildflow-title":{"desc":"预览标题","dynamic":false}},
			"acceptance_checks":[{"id":"A1","desc":"显示标题且无错误","steps":[
				{"op":"expect_exists","target":{"testid":"buildflow-title"}},
				{"op":"expect_no_error"}
			]}]
		}`
	case llm.Summarizing:
		delay = 350 * time.Millisecond
		reply = `{"summary":"构建流程验收应用已完成。","suggestions":[
			{"label":"精简文案","route":"small_edit","instruction":"精简说明"},
			{"label":"更新颜色","route":"small_edit","instruction":"更新主题颜色"},
			{"label":"调整布局","route":"small_edit","instruction":"调整卡片布局"}
		]}`
	default:
		return "", fmt.Errorf("unexpected completion kind %s", req.Kind)
	}
	return reply, buildFlowDelay(ctx, delay)
}

func (f buildFlowLLM) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	if req.Kind != llm.Coding {
		return "", fmt.Errorf("unexpected stream kind %s", req.Kind)
	}
	chunks := []string{
		"<atoms-file name=\"index.html\"><!doctype html>\n<html lang=\"zh\"><head>\n",
		"<meta charset=\"utf-8\"><title>构建流程验收</title>\n",
		"<style>main { margin: 3rem auto; max-width: 32rem; }</style>\n</head>\n",
		"<body><main class=\"card\">\n<h1 data-testid=\"buildflow-title\">构建完成</h1>\n",
		"<p>这是从 v1 加载的运行中预览。</p>\n</main>\n<script>\n",
		"async function main() {\n  await db.list('status');\n",
		"  window.parent.postMessage({channel: 'buildflow-fixture', ready: true}, '*');\n}\n",
		"main().catch(console.error);\n</script></body></html></atoms-file><atoms-summary>完成预览页面</atoms-summary>",
	}
	var output strings.Builder
	for i, chunk := range chunks {
		if i == 3 {
			select {
			case <-ctx.Done():
				return output.String(), ctx.Err()
			case <-f.resume:
			}
		}
		if err := buildFlowDelay(ctx, 380*time.Millisecond); err != nil {
			return output.String(), err
		}
		output.WriteString(chunk)
		delta(chunk)
	}
	return output.String(), nil
}

func buildFlowDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type buildFlowChecker struct {
	engine.Checker
	finish <-chan struct{}
}

func (c buildFlowChecker) Run(ctx context.Context, in engine.VerifyInput) (engine.Report, error) {
	report, err := c.Checker.Run(ctx, in)
	select {
	case <-c.finish:
		return report, err
	case <-ctx.Done():
		return report, errors.Join(err, ctx.Err())
	}
}

// Runs before each document loads so a transient loading label or duplicated
// header is recorded even if it disappears between Go-side observations.
const buildFlowObserver = `(() => {
  if (window !== window.top || !location.pathname.startsWith('/p/')) return;
  const observed = window.buildFlow = {
    follows: [], loadingAt: 0, duplicateAgent: '', agentCount: 0,
    frameReady: false, frameErrors: []
  };
  new MutationObserver(() => {
    const follow = document.querySelector('[data-follow]')?.dataset.follow;
    if (follow && observed.follows.at(-1) !== follow) observed.follows.push(follow);
    if (!observed.loadingAt && document.body?.textContent.includes('加载源码中…')) {
      observed.loadingAt = Date.now();
    }
    const agents = Array.from(document.querySelectorAll('[data-agent-header]'), el => el.getAttribute('data-agent'));
    observed.agentCount = Math.max(observed.agentCount, agents.length);
    for (let i = 0; i < agents.length; i++) {
      if (!agents[i] || (i > 0 && agents[i] === agents[i - 1])) {
        observed.duplicateAgent = agents[i] || '(missing data-agent)';
      }
    }
  }).observe(document, {childList: true, subtree: true, attributes: true, characterData: true});
  window.addEventListener('message', event => {
    const frame = document.querySelector('iframe[title*="预览"]');
    if (!frame || event.source !== frame.contentWindow) return;
    if (event.data?.channel === 'buildflow-fixture' && event.data.ready === true) observed.frameReady = true;
    if (event.data?.ch === 'atoms-probe' && event.data.t === 'error') observed.frameErrors.push(event.data.e);
  });
})();`

type buildFlowDOM struct {
	Follows        []string          `json:"follows"`
	LoadingAt      int64             `json:"loadingAt"`
	DuplicateAgent string            `json:"duplicateAgent"`
	AgentCount     int               `json:"agentCount"`
	FrameReady     bool              `json:"frameReady"`
	FrameErrors    []json.RawMessage `json:"frameErrors"`
}

func buildFlowCheckDOM(t *testing.T, before, after buildFlowDOM, committed time.Time) {
	t.Helper()
	for _, state := range []buildFlowDOM{before, after} {
		if state.LoadingAt != 0 && !time.UnixMilli(state.LoadingAt).After(committed) {
			t.Errorf("source loading label appeared before v1 commit: %+v", state)
		}
		if state.AgentCount < 2 || state.DuplicateAgent != "" {
			t.Errorf("expected consecutive distinct agent headers: %+v", state)
		}
	}
	if !buildFlowInOrder(before.Follows, "spec", "code") || !buildFlowInOrder(after.Follows, "code", "verify", "preview") {
		t.Errorf("unexpected Follow sequence before and after reload: %v → %v", before.Follows, after.Follows)
	}
	if !after.FrameReady || len(after.FrameErrors) != 0 {
		t.Errorf("preview iframe did not load cleanly: ready=%t errors=%s", after.FrameReady, after.FrameErrors)
	}
}

func buildFlowInOrder(observed []string, want ...string) bool {
	for _, stage := range observed {
		if len(want) != 0 && stage == want[0] {
			want = want[1:]
		}
	}
	return len(want) == 0
}

type buildFlowNetwork struct {
	path string
	mu   sync.Mutex
	wire buildFlowWire
}

type buildFlowWire struct {
	requests []buildFlowRequest
	frames   []network.EventEventSourceMessageReceived
}

type buildFlowRequest struct {
	id     network.RequestID
	path   string
	cursor string
}

func (n *buildFlowNetwork) record(raw any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch ev := raw.(type) {
	case *network.EventRequestWillBeSent:
		u, err := url.Parse(ev.Request.URL)
		if err == nil && (u.Path == n.path || u.Path == n.path+"/list") && ev.Request.Method == http.MethodGet {
			n.wire.requests = append(n.wire.requests, buildFlowRequest{ev.RequestID, u.Path, u.Query().Get("after_seq")})
		}
	case *network.EventEventSourceMessageReceived:
		if ev.EventID != "" {
			n.wire.frames = append(n.wire.frames, *ev)
		}
	}
}

func (n *buildFlowNetwork) snapshot() buildFlowWire {
	n.mu.Lock()
	defer n.mu.Unlock()
	return buildFlowWire{append([]buildFlowRequest(nil), n.wire.requests...),
		append([]network.EventEventSourceMessageReceived(nil), n.wire.frames...)}
}

func buildFlowCheckEvents(t *testing.T, ctx context.Context, history []events.Event, before, after buildFlowWire) time.Time {
	t.Helper()
	var committed time.Time
	for i, ev := range history {
		if ev.Seq != int64(i+1) || ev.RunID != history[0].RunID || ev.Type == events.RunError {
			t.Fatalf("unexpected SQLite event at index %d: %+v", i, ev)
		}
		if ev.Type == events.Custom {
			var payload struct{ Name string }
			buildFlowMust(t, json.Unmarshal(ev.Payload, &payload))
			if payload.Name == "version_committed" {
				var err error
				committed, err = time.Parse(time.RFC3339Nano, ev.TS)
				buildFlowMust(t, err)
			}
		}
	}
	if committed.IsZero() || len(history) == 0 || history[len(history)-1].Type != events.RunFinished {
		t.Fatal("SQLite event history does not contain a committed, finished run")
	}

	var live, replay []buildFlowRequest
	for _, req := range after.requests[len(before.requests):] {
		if strings.HasSuffix(req.path, "/list") {
			replay = append(replay, req)
		} else {
			live = append(live, req)
		}
	}
	if len(replay) != 1 || len(live) != 1 {
		t.Fatalf("expected one history fetch and one SSE connection after reload; requests=%+v", after.requests)
	}
	var body []byte
	buildFlowMust(t, chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		body, err = network.GetResponseBody(replay[0].id).Do(ctx)
		return err
	})))
	var restored struct{ Events []events.Event }
	buildFlowMust(t, json.Unmarshal(body, &restored))
	if len(before.frames) == 0 || len(restored.Events) < len(before.frames) || len(restored.Events) >= len(history) {
		t.Fatalf("reload did not bridge the active event stream: live before=%d replay=%d total=%d",
			len(before.frames), len(restored.Events), len(history))
	}
	for i, ev := range restored.Events {
		buildFlowCompareEvent(t, "replay", ev, history[i])
	}
	start := len(restored.Events)
	if cursor := strconv.FormatInt(history[start-1].Seq, 10); live[0].cursor != cursor {
		t.Fatalf("resumed SSE cursor = %q, want replay head %s", live[0].cursor, cursor)
	}
	for i, frame := range before.frames {
		buildFlowCompareFrame(t, frame, history[i])
	}
	for _, frame := range after.frames {
		if frame.RequestID != live[0].id {
			continue
		}
		if start >= len(history) {
			t.Fatalf("received duplicate or extra event after reload: %s %s", frame.EventID, frame.EventName)
		}
		buildFlowCompareFrame(t, frame, history[start])
		start++
	}
	if start != len(history) {
		t.Fatalf("resumed SSE ended at event %d of %d", start, len(history))
	}
	return committed
}

func buildFlowCompareFrame(t *testing.T, frame network.EventEventSourceMessageReceived, want events.Event) {
	t.Helper()
	if frame.EventID != strconv.FormatInt(want.Seq, 10) || frame.EventName != want.Type {
		t.Fatalf("SSE event %s %s, want %d %s", frame.EventID, frame.EventName, want.Seq, want.Type)
	}
	var got events.Event
	buildFlowMust(t, json.Unmarshal([]byte(frame.Data), &got))
	buildFlowCompareEvent(t, "SSE", got, want)
}

func buildFlowCompareEvent(t *testing.T, source string, got, want events.Event) {
	t.Helper()
	if got.Seq != want.Seq || got.RunID != want.RunID || got.ProjectID != want.ProjectID ||
		got.Type != want.Type || got.Agent != want.Agent || got.TS != want.TS || !bytes.Equal(got.Payload, want.Payload) {
		t.Fatalf("%s event = %+v, want SQLite event %+v", source, got, want)
	}
}
