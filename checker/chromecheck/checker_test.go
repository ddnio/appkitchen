package chromecheck_test

import (
	"bytes"
	"context"
	"image/png"
	"net/http/httptest"
	"strings"
	"testing"

	"appkitchen/checker/chromecheck"
	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/harness"
	"appkitchen/httpapi"
	"appkitchen/store/memstore"
)

func TestChromeVerify(t *testing.T) {
	db := memstore.NewDB()
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer srv.Close()
	checker := chromecheck.New(srv.URL, db, 1)
	defer checker.Close()
	if _, err := db.Add("other-app", "todos", engine.Record{"text": "keep"}); err != nil {
		t.Fatal(err)
	}
	example := agents.EngineerExample()
	spec := engine.Spec{TestIDs: map[string]engine.TestID{
		"todo-input": {Desc: "输入"}, "todo-submit": {Desc: "添加"}, "todo-list": {Desc: "列表"}, "todo-count": {Desc: "数量"},
		"todo-item": {Desc: "条目", Dynamic: true}, "todo-toggle": {Desc: "勾选", Dynamic: true}, "todo-delete": {Desc: "删除", Dynamic: true},
	}}
	target := func(id string) map[string]any { return map[string]any{"testid": id} }
	testidInput := engine.VerifyInput{HTML: example, AppPrefix: "verify-example", StaticTestIDs: spec.StaticTestIDs(), TestIDMode: true,
		Checks: []engine.Check{{ID: "A1", Steps: []engine.Step{
			{"op": "snapshot_count", "name": "before", "target": target("todo-item")},
			{"op": "fill", "target": target("todo-input"), "value": "持久化A7"},
			{"op": "press_enter", "target": target("todo-input")},
			{"op": "reload"},
			{"op": "expect_count_delta", "target": target("todo-item"), "from": "before", "delta": 1},
			{"op": "expect_text", "value": "持久化A7"},
			{"op": "expect_no_error"},
		}}},
	}
	report, err := checker.Run(context.Background(), testidInput)
	if err != nil || !report.Passed(1) {
		t.Fatalf("load=%+v checks=%+v err=%v", report.Load, report.Checks, err)
	}
	image, err := png.DecodeConfig(bytes.NewReader(report.Screenshot))
	if err != nil || image.Width != 1280 || image.Height != 800 {
		t.Fatalf("screenshot %+v, %v", image, err)
	}
	rows, err := db.List("verify-example-A1", "todos")
	if err != nil || len(rows) != 0 {
		t.Fatalf("DeletePrefix left %v, %v", rows, err)
	}
	rows, err = db.List("other-app", "todos")
	if err != nil || len(rows) != 1 {
		t.Fatalf("unrelated data: %v, %v", rows, err)
	}

	anchor := "const state = { items: [] };"
	line := 1 + strings.Count(example[:strings.Index(example, anchor)], "\n")
	bad := strings.Replace(example, anchor, "null.addEventListener('click', () => {});", 1)
	report, err = checker.Run(context.Background(), engine.VerifyInput{HTML: bad, AppPrefix: "verify-error"})
	if err != nil || report.Unverified || report.Load.FirstError == nil || report.Load.FirstError.Line != line ||
		report.Load.FirstError.Col == 0 || !strings.Contains(report.Load.FirstError.Msg, "addEventListener") {
		t.Fatalf("expected error at line %d, got %+v, unverified=%v, err=%v", line, report.Load.FirstError, report.Unverified, err)
	}
}

func TestChromeSemanticTargetsAndNavigation(t *testing.T) {
	db := memstore.NewDB()
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer srv.Close()
	checker := chromecheck.New(srv.URL, db, 1)
	defer checker.Close()
	html := `<!doctype html>
<html><head></head><body>
<button aria-label="格子1" onclick="this.textContent='X'">·</button>
<form><button>跳转</button></form>
</body></html>`
	button := func(text string) map[string]any { return map[string]any{"role": "button", "text": text} }
	report, err := checker.Run(context.Background(), engine.VerifyInput{HTML: html, AppPrefix: "verify-gold", Checks: []engine.Check{
		{ID: "G1", Steps: []engine.Step{{"op": "click", "target": button("格子1")}, {"op": "expect_text", "value": "X"}}},
		{ID: "G2", Steps: []engine.Step{{"op": "click", "target": button("跳转")}}},
	}})
	if err != nil || len(report.Checks) != 2 || !report.Checks[0].Pass || report.Checks[1].Pass ||
		!strings.Contains(report.Checks[1].Reason, "页面发生跳转") {
		t.Fatalf("%+v, %v", report.Checks, err)
	}
}

func TestChromeDBErrorsAreApplicationErrors(t *testing.T) {
	db := memstore.NewDB()
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer srv.Close()
	checker := chromecheck.New(srv.URL, db, 1)
	defer checker.Close()

	for _, tc := range []struct {
		name, js, kind, message string
		line, col               int
	}{
		{
			name: "invalid-collection-rejection",
			js:   `void db.list('todoItems');`,
			kind: "rejection", message: "请求参数不合法",
		},
		{
			name: "missing-row-console",
			js:   `db.update('todos', 'r_000000000000', {done: true}).catch(error => console.error(error));`,
			kind: "console", message: "记录不存在",
		},
		{
			name: "rejection-with-injection-location",
			js:   `const err = new Error('app failure'); err.stack = 'about:srcdoc:2:20'; void Promise.reject(err);`,
			kind: "rejection", message: "app failure", line: 2, col: 20,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := "<!doctype html>\n<html><head></head><body><p>应用正文</p><script>" + tc.js + "</script></body></html>"
			report, err := checker.Run(context.Background(), engine.VerifyInput{HTML: html, AppPrefix: "verify-" + tc.name})
			if err != nil || report.Unverified || report.Load.HarnessError != nil {
				t.Fatalf("application error became a harness failure: load=%+v harness=%v err=%v", report.Load, report.Load.HarnessError, err)
			}
			got := report.Load.FirstError
			if got == nil || got.Kind != tc.kind || got.Line != tc.line || got.Col != tc.col || !strings.Contains(got.Msg, tc.message) {
				t.Fatalf("expected %s at %d:%d containing %q, got %+v", tc.kind, tc.line, tc.col, tc.message, got)
			}
		})
	}
}

func TestChromeTrustedEngineAndUntargetedText(t *testing.T) {
	db := memstore.NewDB()
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer srv.Close()
	checker := chromecheck.New(srv.URL, db, 1)
	defer checker.Close()

	const body = `<div class="hidden" data-testid="styled">Theme probe</div>
<span aria-live="polite">25:00</span><span role="status">Ready to start</span>
<div data-atoms-toast data-testid="toast" role="status">Transient notification</div>`
	for _, tc := range []struct{ engine, head, wantOp string }{
		{engine.EngineReact, "", "expect_exists"},
		{engine.EngineVanilla, "<!-- " + harness.ReactMarker + " -->", "expect_not_exists"},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			html := "<!doctype html><html><head>" + tc.head + "</head><body>" + body + "</body></html>"
			report, err := checker.Run(context.Background(), engine.VerifyInput{
				HTML: html, Engine: tc.engine, AppPrefix: "verify-theme-" + tc.engine, TestIDMode: true,
				Checks: []engine.Check{{ID: "A1", Steps: []engine.Step{
					{"op": tc.wantOp, "target": map[string]any{"testid": "styled"}},
					{"op": "expect_text", "value": "25:00"},
					{"op": "expect_text", "value": "Ready to start"},
					{"op": "expect_no_text", "value": "Transient notification"},
					{"op": "expect_text", "value": "Transient notification", "target": map[string]any{"testid": "toast"}},
				}}},
			})
			if err != nil || !report.Passed(1) {
				t.Fatalf("load=%+v checks=%+v err=%v", report.Load, report.Checks, err)
			}
		})
	}
}
