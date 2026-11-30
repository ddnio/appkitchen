package bundle_test

import (
	"context"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"appkitchen/checker/chromecheck"
	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/httpapi"
	"appkitchen/store/sqlitestore"
)

func newG1Checker(t *testing.T) (*chromecheck.Checker, *sqlitestore.Store) {
	t.Helper()
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	t.Cleanup(server.Close)
	checker := chromecheck.New(server.URL, db, 1)
	t.Cleanup(checker.Close)
	return checker, db
}

func TestGateG1FixtureChromeVerify(t *testing.T) {
	ctx := context.Background()
	c := bundle.NewTestCompiler(t)
	out, err := c.Build(ctx, bundle.BuildInput{
		Files: bundle.LoadTestFixture(t, c),
		Mode:  bundle.ModeVerify,
		// The checker supports test-id locators. Keep the fixture's chart test-id
		// hidden until Recharts mounts both an actual bar and an axis tick.
		ExtraCSS: `[data-testid="priority-chart"]:not(:has(svg.recharts-surface .recharts-bar-rectangle .recharts-rectangle)),
			[data-testid="priority-chart"]:not(:has(svg.recharts-surface .recharts-cartesian-axis-tick-value)) { visibility: hidden; }`,
	})
	if err != nil {
		t.Fatalf("compile fixture: %v, %+v", err, bundle.BuildTestDiagnostics(out))
	}

	checker, db := newG1Checker(t)
	const prefix = "bundle-g1"
	// Each acceptance check runs in a separate DB scope. A nonzero datum makes
	// A1 verify a rendered bar as well as the container and axis.
	if _, err := db.Add(prefix+"-A1", "tasks", engine.Record{
		"title": "Seed chart bar", "priority": "high", "status": "todo",
	}); err != nil {
		t.Fatal(err)
	}
	target := func(id string) map[string]any { return map[string]any{"testid": id} }
	const task = "G1 persistence proof"
	create := []engine.Step{
		{"op": "expect_exists", "target": target("empty-state")},
		{"op": "fill", "target": target("task-input"), "value": task},
		{"op": "click", "target": target("add-task")},
		{"op": "expect_text", "target": target("task-title"), "value": task},
	}
	persist := append(append([]engine.Step{}, create...),
		engine.Step{"op": "expect_text", "target": target("task-status"), "value": "To do"},
		engine.Step{"op": "click", "target": target("task-toggle")},
		engine.Step{"op": "expect_text", "target": target("task-status"), "value": "Done"},
		engine.Step{"op": "reload"},
		engine.Step{"op": "expect_text", "target": target("task-title"), "value": task},
		engine.Step{"op": "expect_text", "target": target("task-status"), "value": "Done"},
		engine.Step{"op": "expect_text", "target": target("stat-done"), "value": "1"},
		engine.Step{"op": "expect_no_error"},
	)
	report, err := checker.Run(ctx, engine.VerifyInput{
		HTML: out.HTML, AppPrefix: prefix, TestIDMode: true,
		StaticTestIDs: []string{"app-title", "main-tabs", "stat-total", "task-input", "add-task"},
		Checks: []engine.Check{
			{ID: "A1", Steps: []engine.Step{
				{"op": "expect_text", "target": target("app-title"), "value": "Team Tasks"},
				{"op": "click", "target": target("tab-insights")},
				{"op": "expect_exists", "target": target("priority-chart")},
				{"op": "expect_no_error"},
			}},
			{ID: "A2", Steps: append(create, engine.Step{"op": "expect_no_error"})},
			{ID: "A3", Steps: persist},
		},
	})
	if err != nil || !report.Passed(3) {
		t.Fatalf("Gate G1: load=%+v, first error=%+v, checks=%+v, err=%v", report.Load, report.Load.FirstError, report.Checks, err)
	}
	t.Logf("Gate G1: %d/3 PASS, %d runtime errors, ESBuildMS=%d, TailwindMS=%d, bundle=%.2f KiB HTML (%.2f KiB JS), Chrome verify=%dms",
		report.PassedChecks(), report.Load.ErrorCount, out.ESBuildMS, out.TailwindMS,
		float64(len(out.HTML))/1024, float64(len(out.JS))/1024, report.MS)
}

func TestGateG1RuntimeErrorMapping(t *testing.T) {
	ctx := context.Background()
	c := bundle.NewTestCompiler(t)
	files := bundle.LoadTestFixture(t, c)
	const source = "src/components/TaskBoard.tsx"
	const anchor = "const priorityBadge ="
	insert := strings.Index(files[source], anchor)
	if insert < 0 {
		t.Fatalf("missing fixture anchor %q", anchor)
	}
	expectedLine := strings.Count(files[source][:insert], "\n") + 1
	// Include V8's stack in the test error message because the probe forwards
	// window.onerror's document coordinates without the source URL or stack.
	files[source] = files[source][:insert] + `setTimeout(() => { const error = new Error("g1_injected_boom"); error.message += "\n" + error.stack; throw error; }, 0);` + "\n" + files[source][insert:]
	out, err := c.Build(ctx, bundle.BuildInput{Files: files, Mode: bundle.ModeVerify})
	if err != nil {
		t.Fatalf("compile fixture: %v, %+v", err, bundle.BuildTestDiagnostics(out))
	}

	checker, _ := newG1Checker(t)
	sourceURLFrame := regexp.MustCompile(`\bapp\.js:(\d+):(\d+)`)
	for _, tc := range []struct{ name, html string }{
		{"source-url", out.HTML},
		{"srcdoc", strings.Replace(out.HTML, "//# sourceURL=app.js", "", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, err := checker.Run(ctx, engine.VerifyInput{HTML: tc.html, AppPrefix: "bundle-g1-" + tc.name})
			got := report.Load.FirstError
			if err != nil || report.Unverified || report.Load.ErrorCount != 1 || got == nil ||
				!strings.Contains(got.Msg, "g1_injected_boom") {
				t.Fatalf("expected injected runtime error: load=%+v, first error=%+v, err=%v", report.Load, got, err)
			}
			assertMapping := func(line, col int, url string) {
				t.Helper()
				mapped, ok := bundle.MapRuntimeError(out, line, col, url)
				if !ok || mapped.File != source || mapped.Line != expectedLine {
					t.Fatalf("%q:%d:%d, JS offset %d, mapped to %+v; want %s:%d", url, line, col, out.JSLineOffset, mapped, source, expectedLine)
				}
				t.Logf("runtime error %q:%d:%d mapped to %s:%d:%d; Chrome verify=%dms",
					url, line, col, mapped.File, mapped.Line, mapped.Col, report.MS)
			}
			if tc.name == "srcdoc" {
				assertMapping(got.Line, got.Col, "about:srcdoc")
				return
			}
			assertMapping(got.Line, got.Col, "")
			match := sourceURLFrame.FindStringSubmatch(got.Msg)
			if match == nil {
				t.Fatalf("expected an app.js frame in the error: %s", got.Msg)
			}
			line, _ := strconv.Atoi(match[1])
			col, _ := strconv.Atoi(match[2])
			assertMapping(line, col, "app.js")
		})
	}
}
