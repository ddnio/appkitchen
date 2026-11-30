package chromecheck

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/harness"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

func TestChromeProbeClassifiesDiagnostics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, harness.HTML())
	}))
	defer srv.Close()
	c := New(srv.URL, nil, 1)
	defer c.Close()
	instance, err := c.getBrowser()
	if err != nil {
		t.Fatal(err)
	}
	// Startup and each case get separate budgets, so adding cases never starves later ones.
	select {
	case <-instance.ready:
		if instance.err != nil {
			t.Fatal(instance.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Chrome startup timed out")
	}
	tab, closeTab := chromedp.NewContext(instance.ctx)
	defer closeTab()
	navCtx, cancelNav := context.WithTimeout(tab, 10*time.Second)
	defer cancelNav()
	if err := chromedp.Run(navCtx, chromedp.Navigate(srv.URL+"/?mode=verify")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, js, kind, message string
		errorCount              int
	}{
		{"react-warning", `console.error('Warning: Each child in a list should have a unique "key" prop.%s', '\n    at App');`,
			"warning", "Each child in a list", 0},
		{"react-19-warning", `console.error('Each child in a list should have a unique "key" prop.%s%s', '', '');`,
			"warning", "Each child in a list", 0},
		{"formatted-error", `console.error("Could not load %s", "preferences");`, "console", "preferences", 1},
		{"prefixed-error", `console.error("Warning: Could not load %s", "preferences");`, "console", "preferences", 1},
		{"anonymous-window-error", `const error = new EvalError('injected');
			error.stack = 'EvalError: injected\n    at new Function (<anonymous>)\n    at <anonymous>:1:28\n    at <anonymous>:1:73';
			window.onerror(error.message, 'https://preview.example/api/projects/p_1/versions/2/doc?ticket=test', 1, 28, error);`, "", "", 0},
		{"anonymous-rejection", `const error = new Error('injected');
			error.stack = 'Error: injected\n    at <anonymous>:1:28';
			void Promise.reject(error);`, "", "", 0},
		{"app-eval-window-error", "eval('42');\n//# sourceURL=app.js\n", "error", "EvalError", 1},
		{"app-eval-rejection", "void (async () => eval('42'))();\n//# sourceURL=app.js\n", "rejection", "Content Security Policy", 1},
		{"named-inline-window-error", "throw new Error('game throw');\n//# sourceURL=game.js\n", "error", "game throw", 1},
		{"named-inline-rejection", "void Promise.reject(new Error('game rejection'));\n//# sourceURL=game.js\n", "rejection", "game rejection", 1},
		{"app-stack-after-anonymous", `const error = new Error('from preview');
			error.stack = 'Error: from preview\n    at <anonymous>:1:28\n    at test (https://preview.example/api/projects/p_1/versions/2/doc?ticket=test:2:15)';
			void Promise.reject(error);`, "rejection", "from preview", 1},
		{"stackless-window-error", `throw 'raw app error';`, "error", "raw app error", 1},
		{"stackless-rejection", `void Promise.reject('raw app rejection');`, "rejection", "raw app rejection", 1},
		{"syntax-error", `const invalid = ;`, "error", "SyntaxError", 1},
		{"extension-window-error", `const error = new Error('from extension');
			error.stack = 'Error: from extension\n    at setup (app.js:1:4)';
			window.onerror(error.message, 'chrome-extension://fixture/content.js', 1, 28, error);`, "", "", 0},
		{"extension-rejection", `const error = new Error('from extension');
			error.stack = 'Error: from extension\n    at setup (chrome-extension://fixture/app.js:1:28)';
			void Promise.reject(error);`, "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A case takes ~0.35s locally (mostly the 300ms quiet window).
			ctx, cancel := context.WithTimeout(tab, 5*time.Second)
			defer cancel()
			html := "<!doctype html><html><head></head><body><p>Diagnostic fixture</p><script>" + tc.js + "</script></body></html>"
			input, err := json.Marshal(engine.VerifyInput{HTML: html, Engine: engine.EngineReact, AppPrefix: "verify-" + tc.name, Limits: engine.DefaultLimits()})
			if err != nil {
				t.Fatal(err)
			}
			script := `(async () => {
  const diagnostics = [];
  const observe = event => {
    if (event.data?.ch === 'atoms-probe' && ['error', 'warning'].includes(event.data.t)) diagnostics.push(event.data.e);
  };
  addEventListener('message', observe);
  try {
    const { load } = await window.atomsHarness.verify(` + string(input) + `);
    return { load, diagnostics };
  } finally {
    removeEventListener('message', observe);
  }
})()`
			var got struct {
				Load        engine.LoadReport
				Diagnostics []engine.ProbeError
			}
			err = chromedp.Run(ctx, chromedp.Evaluate(script, &got, func(params *runtime.EvaluateParams) *runtime.EvaluateParams {
				return params.WithAwaitPromise(true)
			}))
			if err != nil || got.Load.HarnessError != nil || got.Load.ErrorCount != tc.errorCount ||
				(got.Load.FirstError == nil) != (tc.errorCount == 0) {
				t.Fatalf("load=%+v diagnostics=%+v err=%v", got.Load, got.Diagnostics, err)
			}
			if tc.kind == "" {
				if len(got.Diagnostics) != 0 {
					t.Fatalf("unexpected diagnostics: %+v", got.Diagnostics)
				}
				return
			}
			if len(got.Diagnostics) != 1 || got.Diagnostics[0].Kind != tc.kind ||
				!strings.Contains(got.Diagnostics[0].Msg, tc.message) {
				t.Fatalf("expected %s containing %q, got %+v", tc.kind, tc.message, got.Diagnostics)
			}
		})
	}
}
