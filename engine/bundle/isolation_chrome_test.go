package bundle_test

import (
	"context"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/harness"
)

// A compiled React app gets the runtime without vanilla base.css, fragment links
// scroll in place instead of navigating the srcdoc frame, React dev warnings are
// not runtime errors, and untargeted text checks ignore toasts.
func TestReactRuntimeIsolationInChrome(t *testing.T) {
	ctx := context.Background()
	c := bundle.NewTestCompiler(t)
	out, err := c.Build(ctx, bundle.BuildInput{Mode: bundle.ModeVerify, Files: map[string]string{
		"src/main.tsx": `import { createRoot } from "react-dom/client";

function App() {
  const items = ["甲项", "乙项"];
  return (
    <main>
      <nav><a href="#details">查看详情</a> <a href="#top">回到顶部</a> <a href="#">首页</a></nav>
      <div className="hidden md:flex">桌面导航</div>
      <ul>{items.map(item => <li>{item}</li>)}</ul>
      <div style={{ height: 3000 }} />
      <section id="details">详情区域</section>
      <div data-atoms-toast="" role="status">已保存提示</div>
    </main>
  );
}

createRoot(document.getElementById("root")!).render(<App />);
`,
	}})
	if err != nil {
		t.Fatalf("compile: %v, %+v", err, bundle.BuildTestDiagnostics(out))
	}
	if !strings.Contains(out.HTML, harness.ReactMarker) {
		t.Fatal("compiled HTML lacks the React engine marker")
	}
	injected, _, _, _, err := harness.Inject(out.HTML)
	if err != nil || strings.Contains(injected, ".hidden{display:none!important}") || !strings.Contains(injected, "window.db") {
		t.Fatalf("React injection: err=%v", err)
	}

	checker, _ := newG1Checker(t)
	link := func(text string) map[string]any { return map[string]any{"role": "link", "text": text} }
	text := func(value string) map[string]any { return map[string]any{"text": value} }
	report, err := checker.Run(ctx, engine.VerifyInput{
		HTML: out.HTML, AppPrefix: "bundle-isolation",
		Checks: []engine.Check{
			{ID: "anchor", Steps: []engine.Step{
				{"op": "click", "target": link("查看详情")},
				{"op": "click", "target": link("回到顶部")},
				{"op": "click", "target": link("首页")},
				{"op": "expect_exists", "target": text("详情区域")},
				{"op": "expect_no_error"},
			}},
			// Tailwind's md:flex beats .hidden at 1280px only without vanilla base.css.
			{ID: "tailwind", Steps: []engine.Step{{"op": "expect_exists", "target": text("桌面导航")}}},
			{ID: "toast", Steps: []engine.Step{
				{"op": "expect_no_text", "value": "已保存提示"},
				{"op": "expect_text", "value": "详情区域"},
				{"op": "expect_text", "target": text("已保存提示"), "value": "已保存提示"},
			}},
		},
	})
	if err != nil || !report.Passed(3) || report.Load.ErrorCount != 0 {
		t.Fatalf("load=%+v first error=%+v checks=%+v err=%v", report.Load, report.Load.FirstError, report.Checks, err)
	}

	failing, err := checker.Run(ctx, engine.VerifyInput{
		HTML: out.HTML, AppPrefix: "bundle-isolation-neg",
		Checks: []engine.Check{{ID: "toast-only", Steps: []engine.Step{{"op": "expect_text", "value": "已保存提示"}}}},
	})
	if err != nil || failing.Passed(1) {
		t.Fatalf("untargeted text matched a toast: %+v, %v", failing.Checks, err)
	}

	// Control: injected as vanilla, base.css's .hidden !important hides the nav.
	vanilla, err := checker.Run(ctx, engine.VerifyInput{
		HTML: strings.Replace(out.HTML, harness.ReactMarker, "", 1), AppPrefix: "bundle-isolation-vanilla",
		Checks: []engine.Check{{ID: "tailwind", Steps: []engine.Step{{"op": "expect_exists", "target": text("桌面导航")}}}},
	})
	if err != nil || vanilla.Passed(1) {
		t.Fatalf("control check passed with vanilla base.css injected: %+v, %v", vanilla.Checks, err)
	}
}
