package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"appkitchen/checker/chromecheck"
	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/bundle"
	"appkitchen/engine/events"
	"appkitchen/engine/extract"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/engine/patch"
	"appkitchen/harness"
	"appkitchen/httpapi"
	"appkitchen/store/memstore"
	"appkitchen/store/sqlitestore"
)

const (
	appFile   = "src/App.tsx"
	chartFile = "src/components/OverviewChart.tsx"
	titleEdit = `<atoms-edit path="src/App.tsx"><atoms-search>data-testid="app-title">客户跟进</h1></atoms-search><atoms-replace>data-testid="app-title">客户跟进工作台</h1></atoms-replace></atoms-edit><atoms-summary>更新标题</atoms-summary>`
)

func reactSpec() engine.Spec {
	target := func(id string) map[string]any { return map[string]any{"testid": id} }
	click := func(id string) engine.Step { return engine.Step{"op": "click", "target": target(id)} }
	add := []engine.Step{
		click("customer-new"),
		{"op": "fill", "target": target("customer-name-input"), "value": "集成验收客户"},
		{"op": "fill", "target": target("customer-value-input"), "value": "1200"},
		click("customer-submit"),
	}
	testIDs := make(map[string]engine.TestID)
	for _, id := range strings.Fields("app-title customer-new stat-won") {
		testIDs[id] = engine.TestID{Desc: id}
	}
	for _, id := range strings.Fields("customer-item customer-name customer-win customer-name-input customer-value-input customer-submit") {
		testIDs[id] = engine.TestID{Desc: id, Dynamic: true}
	}
	withAdd := func(steps ...engine.Step) []engine.Step { return append(append([]engine.Step{}, add...), steps...) }
	return engine.Spec{
		AppName: "客户跟进", Summary: "新增客户、刷新保留并统计签约金额",
		Features: []engine.Feature{{ID: "F1", Title: "客户跟进", Desc: "新增客户并统计签约金额"}},
		Data: []engine.Collection{
			{Collection: "customers", Fields: []string{"name", "company", "value", "stage"}},
			{Collection: "activity", Fields: []string{"customer_id", "action"}},
		},
		UI: engine.UI{Layout: "表格", Style: "轻量卡片"}, TestIDs: testIDs,
		AcceptanceChecks: []engine.Check{
			{ID: "A1", Desc: "添加后客户数加一", Steps: append([]engine.Step{
				{"op": "snapshot_count", "name": "before", "target": target("customer-item")},
			}, withAdd(engine.Step{"op": "expect_count_delta", "target": target("customer-item"), "from": "before", "delta": 1})...)},
			{ID: "A2", Desc: "刷新仍有新增客户", Steps: withAdd(engine.Step{"op": "reload"},
				engine.Step{"op": "expect_text", "target": target("customer-name"), "value": "集成验收客户"})},
			{ID: "A3", Desc: "签约改变统计", Steps: withAdd(
				engine.Step{"op": "snapshot_text", "name": "before", "target": target("stat-won")}, click("customer-win"),
				engine.Step{"op": "expect_text_changed", "target": target("stat-won"), "from": "before"}, engine.Step{"op": "expect_no_error"},
			)},
		},
		Changelog: []engine.Change{},
	}
}

func reactReply(kind llm.Kind, value any) llm.FakeReply {
	return llm.FakeReply{Kind: kind, Text: agents.Context(value)}
}

func reactRoute(name string) llm.FakeReply {
	return reactReply(llm.Routing, engine.Route{Route: name, Reason: "验收", Instruction: "完成客户跟进操作", UserFacing: "正在构建。"})
}

func reactSummary() llm.FakeReply {
	return reactReply(llm.Summarizing, agents.Summary{Summary: "已验证。", Suggestions: []engine.Suggestion{
		{Label: "调整标题", Route: "small_edit", Instruction: "调整标题"},
		{Label: "调整主题", Route: "small_edit", Instruction: "调整主题"},
		{Label: "添加字段", Route: "big_edit", Instruction: "添加字段"},
	}})
}

func twoTurnReactLLM() llm.Client {
	return llm.NewFake(reactRoute("new_app"), reactReply(llm.Planning, reactSpec()),
		llm.FakeReply{Kind: llm.Coding, Text: agents.ReactExample()}, reactSummary(),
		reactRoute("small_edit"), llm.FakeReply{Kind: llm.Coding, Text: titleEdit}, reactSummary(),
	)
}

type builderFunc func(context.Context, bundle.BuildInput) (*bundle.BuildOutput, error)

func (f builderFunc) Build(ctx context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
	return f(ctx, in)
}

type checkerFunc func(context.Context, engine.VerifyInput) (engine.Report, error)

func (f checkerFunc) Run(ctx context.Context, in engine.VerifyInput) (engine.Report, error) {
	return f(ctx, in)
}

type capturingLLM struct {
	llm.Client
	requests []llm.Req
}

func (c *capturingLLM) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	c.requests = append(c.requests, req)
	return c.Client.Stream(ctx, req, delta)
}

func (c *capturingLLM) Complete(ctx context.Context, req llm.Req) (string, error) {
	c.requests = append(c.requests, req)
	return c.Client.Complete(ctx, req)
}

func TestNewReactAppRetriesInvalidArtifactWithRepairBrief(t *testing.T) {
	const invalidPath = "src/components/ui.tsx"
	const bad = `<atoms-file path="` + invalidPath + `">export {};</atoms-file>`
	store := memstore.New()
	id, err := store.CreateProjectWithEngine("客户跟进", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	client := &capturingLLM{Client: llm.NewFake(reactRoute("new_app"), reactReply(llm.Planning, reactSpec()),
		llm.FakeReply{Kind: llm.Coding, Text: bad}, llm.FakeReply{Kind: llm.Coding, Text: agents.ReactExample()}, reactSummary())}
	deps := orchestrator.Deps{Seeder: orchestrator.NoSeed,
		Store: store, LLM: client,
		Compiler: builderFunc(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
			if _, exists := in.Files[invalidPath]; exists || in.Files[appFile] == "" {
				t.Fatalf("unexpected compiled files: %+v", in.Files)
			}
			return &bundle.BuildOutput{HTML: "<!doctype html><html><body>compiled</body></html>"}, nil
		}),
		Checker: checkerFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
			if in.Engine != engine.EngineReact {
				t.Fatalf("checker engine = %q", in.Engine)
			}
			return engine.Report{Checks: []engine.CheckReport{{ID: "A1", Pass: true}, {ID: "A2", Pass: true}, {ID: "A3", Pass: true}}}, nil
		}),
	}
	result, err := orchestrator.Run(context.Background(), deps, orchestrator.RunInput{ProjectID: id, Message: "验收"})
	if err != nil || result.Version != 1 || result.Attempts != 2 || result.Report == nil || !result.Report.Passed(3) {
		t.Fatalf("result=%+v, err=%v", result, err)
	}
	var coding []llm.Req
	for _, req := range client.requests {
		if req.Kind == llm.Coding {
			coding = append(coding, req)
		}
	}
	if len(coding) != 2 {
		t.Fatalf("coding requests = %d", len(coding))
	}
	repair := coding[1].Messages[1].Content
	if !strings.Contains(repair, `<task mode="full">`) || !strings.Contains(repair, "<fix_brief>") || !strings.Contains(repair, invalidPath) {
		t.Fatalf("unexpected retry prompt: %s", repair)
	}
}

func TestReactOrchestratorToolEventsAndPromptContext(t *testing.T) {
	store := memstore.New()
	id, err := store.CreateProjectWithEngine("客户跟进", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	var received []events.Event
	var compiled []map[string]string
	client := &capturingLLM{Client: twoTurnReactLLM()}
	deps := orchestrator.Deps{Seeder: orchestrator.NoSeed,
		Store: store, LLM: client,
		Sink: events.SinkFunc(func(e events.Event) { received = append(received, e) }),
		Compiler: builderFunc(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
			if in.Mode != bundle.ModeVerify {
				t.Fatalf("exercised mode %s", in.Mode)
			}
			compiled = append(compiled, maps.Clone(in.Files))
			return &bundle.BuildOutput{HTML: "<!doctype html><html><body>compiled</body></html>", ESBuildMS: 16, TailwindMS: 4}, nil
		}),
		Checker: checkerFunc(func(_ context.Context, input engine.VerifyInput) (engine.Report, error) {
			if !strings.Contains(input.HTML, "compiled") {
				t.Fatal("checker received source instead of compiled HTML")
			}
			return engine.Report{Checks: []engine.CheckReport{{ID: "A1", Pass: true}, {ID: "A2", Pass: true}, {ID: "A3", Pass: true}}}, nil
		}),
	}
	for i := 1; i <= 2; i++ {
		result, err := orchestrator.Run(context.Background(), deps, orchestrator.RunInput{ProjectID: id, Message: "验收"})
		if err != nil || result.Version != i || result.Attempts != 1 || result.Report == nil || !result.Report.Passed(3) {
			t.Fatalf("turn %d: %+v, %v", i, result, err)
		}
	}
	if len(compiled) != 2 || len(compiled[0]) != 4 || len(compiled[1]) != 4 ||
		compiled[0][chartFile] != compiled[1][chartFile] || !strings.Contains(compiled[1][appFile], "客户跟进工作台") {
		t.Fatal("second build did not patch and retain the file set")
	}
	var planner, coding []llm.Req
	for _, req := range client.requests {
		switch req.Kind {
		case llm.Planning:
			planner = append(planner, req)
		case llm.Coding:
			coding = append(coding, req)
		}
	}
	if len(planner) != 1 || len(coding) != 2 {
		t.Fatalf("unexpected calls: %d planning, %d coding", len(planner), len(coding))
	}
	if system := planner[0].Messages[0].Content; strings.Contains(system, "单文件 HTML") || !strings.Contains(system, "Tailwind v4、Lucide、Recharts、@/components/ui 和 @/lib/db") {
		t.Fatal("planner missing React engine constraints")
	}
	for i, req := range coding {
		if !strings.HasPrefix(req.Messages[0].Content, "react-engineer@v4") || req.MaxTokens != 32000 || req.Timeout != 15*time.Minute {
			t.Fatalf("coding request %d has incorrect prompt or limits", i)
		}
	}
	input := coding[1].Messages[1].Content
	if !strings.HasPrefix(input, "<project engine=\"react\">\n<file path=") ||
		strings.Index(input, "\n<spec>") <= strings.LastIndex(input, "\n</file>") ||
		!strings.HasSuffix(input, "</project>\n<task mode=\"patch\">完成客户跟进操作</task>") ||
		!strings.Contains(input, "<file path=\""+appFile+"\">\n"+compiled[0][appFile]+"</file>") ||
		strings.Count(input, "<file path=") != 4 || strings.Contains(input, "   1| ") {
		t.Fatal("patch context did not contain the raw source and task in order")
	}

	var writes, patches, compileResults, commits int
	calls := make(map[string]string)
	for _, e := range received {
		var payload struct {
			ID     string `json:"tool_call_id"`
			Tool   string `json:"tool"`
			File   string `json:"file"`
			OK     bool   `json:"ok"`
			Name   string `json:"name"`
			Result struct {
				File   string            `json:"file"`
				Lines  int               `json:"lines"`
				Timing *engine.CompileMS `json:"compile_ms"`
			} `json:"result"`
			Value struct {
				Timing *engine.CompileMS `json:"compile_ms"`
			} `json:"value"`
		}
		if e.Type != events.ToolCallStart && e.Type != events.ToolCallResult && e.Type != events.Custom {
			continue
		}
		if e.Type == events.Custom && !strings.Contains(string(e.Payload), "version_committed") {
			continue
		}
		if err := json.Unmarshal(e.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		switch e.Type {
		case events.ToolCallStart:
			switch payload.Tool {
			case "write_file":
				writes++
				calls[payload.ID] = payload.File
			case "patch_file":
				patches++
				calls[payload.ID] = payload.File
				if payload.File != appFile {
					t.Fatal(payload.File)
				}
			}
		case events.ToolCallResult:
			if path, exists := calls[payload.ID]; exists {
				if !payload.OK || payload.Result.File != path || payload.Result.Lines <= 0 {
					t.Fatalf("wrong per-file result: %s", e.Payload)
				}
				delete(calls, payload.ID)
			}
			if payload.Result.Timing != nil {
				if payload.Result.Timing.Total != 20 {
					t.Fatalf("wrong timing: %s", e.Payload)
				}
				compileResults++
			}
		case events.Custom:
			if payload.Name == "version_committed" {
				if payload.Value.Timing == nil || payload.Value.Timing.Total != 20 {
					t.Fatalf("missing commit timing: %s", e.Payload)
				}
				commits++
			}
		}
	}
	if writes != 4 || patches != 1 || compileResults != 4 || commits != 2 || len(calls) != 0 {
		t.Fatalf("events: %d writes, %d patches, %d compile results, %d commits, unresolved %v", writes, patches, compileResults, commits, calls)
	}
}

func TestReactOrchestratorInfrastructureFailureIsUnverified(t *testing.T) {
	store := memstore.New()
	id, err := store.CreateProjectWithEngine("客户跟进", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	client := llm.NewFake(reactRoute("new_app"), reactReply(llm.Planning, reactSpec()),
		llm.FakeReply{Kind: llm.Coding, Text: agents.ReactExample()}, reactSummary())
	deps := orchestrator.Deps{Seeder: orchestrator.NoSeed, Store: store, LLM: client,
		Compiler: builderFunc(func(context.Context, bundle.BuildInput) (*bundle.BuildOutput, error) {
			return nil, errors.New("start tailwind sidecar: unavailable")
		}),
		Checker: checkerFunc(func(context.Context, engine.VerifyInput) (engine.Report, error) {
			t.Fatal("checker called without a compiled artifact")
			return engine.Report{}, nil
		}),
	}
	result, err := orchestrator.Run(context.Background(), deps, orchestrator.RunInput{ProjectID: id, Message: "验收"})
	if err != nil || result.Report == nil || !result.Report.Unverified || result.Report.Load.HarnessError == nil ||
		!strings.Contains(*result.Report.Load.HarnessError, "编译器不可用") || len(result.Report.Issues) != 0 {
		t.Fatalf("infrastructure treated as a source failure: %+v, %v", result.Report, err)
	}
	v, err := store.Version(id, result.Version)
	if err != nil || len(v.Files) != 4 {
		t.Fatalf("candidate sources lost: %d files, %v", len(v.Files), err)
	}
}

func TestReactOrchestratorChromeE2E(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := db.CreateProjectWithEngine("test-owner", "客户跟进", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(httpapi.NewHarness(db))
	defer server.Close()
	checker := chromecheck.New(server.URL, db, 1)
	defer checker.Close()
	var devHTML string
	verify := checkerFunc(func(ctx context.Context, in engine.VerifyInput) (engine.Report, error) {
		devHTML = in.HTML
		return checker.Run(ctx, in)
	})
	deps := orchestrator.Deps{Seeder: orchestrator.NoSeed, Store: db, LLM: twoTurnReactLLM(), Checker: verify, Compiler: compiler}
	var versions []engine.Version
	for n := 1; n <= 2; n++ {
		started := time.Now()
		result, err := orchestrator.Run(ctx, deps, orchestrator.RunInput{ProjectID: id, Message: "验收"})
		if err != nil || result.Version != n || result.Attempts != 1 || result.Report == nil || !result.Report.Passed(3) {
			t.Fatalf("turn %d: result=%+v, report=%+v, err=%v", n, result, result.Report, err)
		}
		v, err := db.Version(id, n)
		if err != nil || len(v.Files) != 4 || v.CompileMS == nil || v.Unverified || v.Flagged ||
			!strings.Contains(devHTML, "//# sourceURL=app.js") {
			t.Fatalf("v%d: files=%d compile=%+v flagged=%t unverified=%t err=%v", n, len(v.Files), v.CompileMS, v.Flagged, v.Unverified, err)
		}
		versions = append(versions, v)
		t.Logf("v%d three checks passed with %d runtime errors, turn=%dms Chrome=%dms esbuild=%dms Tailwind=%dms", n,
			result.Report.Load.ErrorCount, time.Since(started).Milliseconds(), result.Report.MS, v.CompileMS.ESBuild, v.CompileMS.Tailwind)
	}
	v1, v2 := versions[0], versions[1]
	for path, source := range v1.Files {
		if path == appFile {
			expected := strings.Replace(source, ">客户跟进</h1>", ">客户跟进工作台</h1>", 1)
			if expected == source || v2.Files[path] != expected {
				t.Fatal("patch did not make the one expected source change")
			}
		} else if v2.Files[path] != source {
			t.Fatalf("untouched file changed: %s", path)
		}
	}
	api := httpapi.New(httpapi.Deps{Store: db, Compiler: compiler})
	req := httptest.NewRequest(http.MethodPost, "/api/projects/"+id+"/publish", nil)
	req.Header.Set("X-Owner", "test-owner")
	response := httptest.NewRecorder()
	publishStarted := time.Now()
	api.ServeHTTP(response, req)
	var published struct {
		URL     string `json:"url"`
		Version int    `json:"version_n"`
	}
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &published) != nil || published.Version != 2 {
		t.Fatalf("publish status %d: %s", response.Code, response.Body)
	}
	publication, err := db.PublishedDocument(strings.TrimPrefix(published.URL, "/app/"))
	if err != nil || publication.Hash == "" {
		t.Fatalf("publication has no pinned artifact: %+v, err=%v", publication, err)
	}
	pinned, err := db.Artifact(publication.Hash)
	if err != nil || !pinned.Pinned {
		t.Fatalf("artifact %s is not pinned: %v", publication.Hash, err)
	}
	raw, err := pinned.HTML()
	prod := string(raw)
	if err != nil || len(prod) >= len(devHTML)/2 || !strings.Contains(prod, "<script>") ||
		strings.Contains(prod, "sourceURL=app.js") || strings.Contains(prod, "react.development.js") {
		t.Fatalf("expected minified production HTML: dev=%d prod=%d err=%v", len(devHTML), len(prod), err)
	}
	page := httptest.NewRecorder()
	docURL := published.URL + "/doc?h=" + publication.Hash
	api.ServeHTTP(page, httptest.NewRequest(http.MethodGet, published.URL, nil))
	if page.Code != 200 || !strings.Contains(page.Body.String(), "live_") ||
		!strings.Contains(page.Body.String(), docURL) || strings.Contains(page.Body.String(), "sourceURL=app.js") {
		t.Fatalf("live page did not reference the published document: status %d", page.Code)
	}
	docResponse := httptest.NewRecorder()
	api.ServeHTTP(docResponse, httptest.NewRequest(http.MethodGet, docURL, nil))
	if docResponse.Code != 200 || docResponse.Body.String() != prod {
		t.Fatalf("published document did not serve pinned bytes: status %d", docResponse.Code)
	}
	// The verifier supplies its own bridge and probe to the production bundle.
	htmlForProbe := strings.Replace(prod, harness.PublishRuntime(), "", 1)
	prodReport, err := checker.Run(ctx, engine.VerifyInput{
		HTML: htmlForProbe, Engine: engine.EngineReact, AppPrefix: "react-prod-e2e", TestIDMode: true, StaticTestIDs: v2.Spec.StaticTestIDs(),
		Checks: v2.Spec.AcceptanceChecks,
	})
	if err != nil || !prodReport.Passed(3) {
		t.Fatalf("production build failed Chrome checks: %+v, %v", prodReport, err)
	}
	t.Logf("publish and Chrome verification=%dms, production HTML %d bytes, verify HTML %d bytes", time.Since(publishStarted).Milliseconds(), len(prod), len(devHTML))
}

func TestReactOrchestratorMapsChromeStackToSource(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	compiler, err := bundle.NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	defer compiler.Close()
	out, err := extract.ParseWith(agents.ReactExample(), extract.Options{Multi: true})
	if err != nil {
		t.Fatal(err)
	}
	files, err := patch.ApplyFiles(nil, out, "full")
	if err != nil {
		t.Fatal(err)
	}
	store := memstore.New()
	id, err := store.CreateProjectWithEngine("客户跟进", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	spec := reactSpec()
	spec.AcceptanceChecks = []engine.Check{{ID: "A1", Desc: "运行时无错", Steps: []engine.Step{{"op": "expect_no_error"}}}}
	_, err = store.SaveVersion(id, engine.Version{Files: files, Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	const injection = `setTimeout(async () => { throw new Error("chart-stack-proof"); }, 0);`
	client := &capturingLLM{Client: llm.NewFake(reactRoute("small_edit"),
		llm.FakeReply{Kind: llm.Coding, Text: `<atoms-file path="` + chartFile + `">` + injection + "\n" + files[chartFile] + `</atoms-file>`},
		llm.FakeReply{Kind: llm.Coding, Text: `<atoms-edit path="` + chartFile + `"><atoms-search>` + injection + `</atoms-search><atoms-replace></atoms-replace></atoms-edit>`},
		reactSummary(),
	)}
	db := memstore.NewDB()
	server := httptest.NewServer(httpapi.NewHarness(db))
	defer server.Close()
	chrome := chromecheck.New(server.URL, db, 1)
	defer chrome.Close()
	var raw *engine.ProbeError
	checker := checkerFunc(func(ctx context.Context, in engine.VerifyInput) (engine.Report, error) {
		report, err := chrome.Run(ctx, in)
		if raw == nil && report.Load.FirstError != nil {
			copy := *report.Load.FirstError
			raw = &copy
		}
		return report, err
	})
	result, err := orchestrator.Run(ctx, orchestrator.Deps{Seeder: orchestrator.NoSeed, Store: store, LLM: client, Checker: checker, Compiler: compiler},
		orchestrator.RunInput{ProjectID: id, Message: "验证源文件堆栈"})
	if err != nil || result.Attempts != 2 || result.Report == nil || !result.Report.Passed(1) || raw == nil || raw.Source != "app.js" || raw.Kind != "rejection" {
		t.Fatalf("source-map repair: %+v, err=%v, raw error=%+v", result, err, raw)
	}
	var brief string
	for _, req := range client.requests {
		if req.Kind == llm.Coding && strings.Contains(req.Messages[1].Content, "fix_brief") {
			brief = req.Messages[1].Content
		}
	}
	if !strings.Contains(brief, "@"+chartFile+":1") || !strings.Contains(brief, "chart-stack-proof") {
		t.Fatalf("repair briefing missed the source file and line: %q", brief)
	}
	t.Logf("Chrome rejection %s:%d:%d mapped to %s:1; repair passed", raw.Source, raw.Line, raw.Col, chartFile)
}

func TestReactBigEditFileBlocksOverlayTheExistingProject(t *testing.T) {
	store := memstore.New()
	id, err := store.CreateProjectWithEngine("客户跟进", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	out, err := extract.ParseWith(agents.ReactExample(), extract.Options{Multi: true})
	if err != nil {
		t.Fatal(err)
	}
	files, err := patch.ApplyFiles(nil, out, "full")
	if err != nil {
		t.Fatal(err)
	}
	const unused = "src/Old.ts"
	files[unused] = "export {};\r\n"
	spec := reactSpec()
	if _, err := store.SaveVersion(id, engine.Version{Files: files, Spec: spec}); err != nil {
		t.Fatal(err)
	}

	client := &capturingLLM{Client: llm.NewFake(reactRoute("big_edit"), reactReply(llm.Planning, spec),
		llm.FakeReply{Kind: llm.Coding, Text: `<atoms-file path="src/main.tsx">` + files["src/main.tsx"] + `</atoms-file>` +
			`<atoms-file path="src/App.tsx">` + strings.Replace(files[appFile], ">客户跟进</h1>", ">客户台账</h1>", 1) + `</atoms-file>`}, reactSummary(),
	)}
	builds := 0
	deps := orchestrator.Deps{Seeder: orchestrator.NoSeed, Store: store, LLM: client,
		Compiler: builderFunc(func(_ context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
			builds++
			if in.Files[unused] != files[unused] || in.Files[chartFile] != files[chartFile] ||
				!strings.Contains(in.Files[appFile], ">客户台账</h1>") {
				t.Fatal("patch file blocks did not preserve unmentioned source files and apply App")
			}
			return &bundle.BuildOutput{HTML: "<!doctype html><html><body>compiled</body></html>"}, nil
		}),
		Checker: checkerFunc(func(context.Context, engine.VerifyInput) (engine.Report, error) {
			return engine.Report{Checks: []engine.CheckReport{{ID: "A1", Pass: true}, {ID: "A2", Pass: true}, {ID: "A3", Pass: true}}}, nil
		}),
	}
	result, err := orchestrator.Run(context.Background(), deps, orchestrator.RunInput{ProjectID: id, Message: "验收大改"})
	if err != nil || result.Version != 2 || result.Attempts != 1 || builds != 1 {
		t.Fatalf("run = %+v, err = %v, builds = %d", result, err, builds)
	}
	var coding []string
	for _, req := range client.requests {
		if req.Kind == llm.Coding {
			coding = append(coding, req.Messages[1].Content)
		}
	}
	if len(coding) != 1 || !strings.Contains(coding[0], `<task mode="patch">`) {
		t.Fatalf("expected one patch-mode request, got %d", len(coding))
	}
}
