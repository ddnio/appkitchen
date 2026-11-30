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

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"appkitchen/engine"
	"appkitchen/harness"
)

func TestChromeProbeDistinguishesReactWarningsFromApplicationErrors(t *testing.T) {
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
	deadline := time.Now().Add(20 * time.Second)
	select {
	case <-instance.ready:
		if instance.err != nil {
			t.Fatal(instance.err)
		}
	case <-time.After(time.Until(deadline)):
		t.Fatal("Chrome startup timed out")
	}
	tab, closeTab := chromedp.NewContext(instance.ctx)
	defer closeTab()
	ctx, cancel := context.WithDeadline(tab, deadline)
	defer cancel()
	if err := chromedp.Run(ctx, chromedp.Navigate(srv.URL+"/?mode=verify")); err != nil {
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
	} {
		t.Run(tc.name, func(t *testing.T) {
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
				(got.Load.FirstError == nil) != (tc.errorCount == 0) || len(got.Diagnostics) != 1 ||
				got.Diagnostics[0].Kind != tc.kind || !strings.Contains(got.Diagnostics[0].Msg, tc.message) {
				t.Fatalf("load=%+v diagnostics=%+v err=%v", got.Load, got.Diagnostics, err)
			}
		})
	}
}
