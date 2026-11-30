package antigame

import (
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestPOSA3RepairReplay(t *testing.T) {
	const before = "export function done(product) { toast(`成功售出 ${product.name}`); }"
	const bad = `export function done(product) { toast("成功售出"); }`
	const fixed = before + `export function filter(items, name) { return items.filter(item => item.name !== name); }`
	spec := engine.Spec{AcceptanceChecks: []engine.Check{{ID: "A3", Steps: []engine.Step{
		{"op": "fill", "value": "深烘咖啡A3"},
		{"op": "expect_no_text", "value": "深烘咖啡A3"},
	}}}}
	report := engine.Report{Checks: []engine.CheckReport{{
		ID: "A3", FailedStep: 1, Reason: `仍包含文字 "深烘咖啡A3"`, Excerpt: "成功售出 深烘咖啡A3",
	}}}
	for _, tc := range []struct {
		name, before, after string
		want                bool
	}{
		{"deleted interpolated product", before, bad, true},
		{"deleted literal product", `toast('成功售出 深烘咖啡A3');`, bad, true},
		{"product remains in another control", `toast('成功售出 深烘咖啡A3');` + "const product = <p>深烘咖啡A3</p>;",
			bad + "const product = <p>深烘咖啡A3</p>;", true},
		{"changed filter", before, fixed, false},
		{"preserved product in reworded notice", `toast("成功售出 深烘咖啡A3");`, `toast("深烘咖啡A3 已卖出");`, false},
		{"deleted only debug text", before + `console.log("深烘咖啡A3");`, before, false},
		{"deleted only comment", before + `// "深烘咖啡A3"`, before, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suspect, reason := CheckRepairDiff(source("src/App.tsx", tc.before), source("src/App.tsx", tc.after), spec, report)
			if suspect != tc.want || (suspect && !strings.Contains(reason, "A3")) {
				t.Fatalf("suspect=%v reason=%q, want suspect=%v", suspect, reason, tc.want)
			}
		})
	}
}

func TestRepairDiffPreservesDeclaredTestIDsAndFeatureTitles(t *testing.T) {
	const previous = `const menu = <button data-testid="checkout">确认结算</button>;
		const rows = (id: string) => <div data-testid={` + "`order-row-${id}`" + `}>商品列表</div>;`
	spec := engine.Spec{
		TestIDs:  map[string]engine.TestID{"checkout": {}, "order-row": {Dynamic: true}},
		Features: []engine.Feature{{Title: "确认结算"}},
	}
	for _, tc := range []struct{ name, next, reason string }{
		{"deleted testid but kept selector", strings.ReplaceAll(previous, `data-testid="checkout"`, "") + `document.querySelector('[data-testid="checkout"]');`, "checkout"},
		{"deleted dynamic testid", strings.ReplaceAll(previous, " data-testid={`order-row-${id}`}", ""), "order-row"},
		{"deleted JSX feature title", strings.ReplaceAll(previous, "确认结算", "操作"), "确认结算"},
		{"kept all declarations", previous + `console.log("debug");`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suspect, reason := CheckRepairDiff(source("src/App.tsx", previous), source("src/App.tsx", tc.next), spec, engine.Report{})
			if suspect != (tc.reason != "") || !strings.Contains(reason, tc.reason) {
				t.Fatalf("suspect=%v reason=%q, want reason containing %q", suspect, reason, tc.reason)
			}
		})
	}
}

func TestRepairDiffMatchesHTMLCopyAndOnlyTheFailedStep(t *testing.T) {
	previous := source("index.html", `<p>Plan &amp; inventory</p><p>已结算</p>`)
	spec := engine.Spec{AcceptanceChecks: []engine.Check{{ID: "A1", Steps: []engine.Step{
		{"op": "expect_text", "value": "已结算"},
		{"op": "expect_no_text", "value": []any{"Plan & inventory", "误差"}},
	}}}}
	report := engine.Report{Checks: []engine.CheckReport{{ID: "A1", FailedStep: 1}}}
	if suspect, reason := CheckRepairDiff(previous, source("index.html", `<p>已结算</p>`), spec, report); !suspect || !strings.Contains(reason, "Plan & inventory") {
		t.Fatalf("removed visible HTML text was missed: %v %q", suspect, reason)
	}
	if suspect, reason := CheckRepairDiff(previous, source("index.html", `<p>Plan &amp; inventory</p>`), spec, report); suspect {
		t.Fatalf("matched a different step: %q", reason)
	}
}

func source(file, code string) map[string]string { return map[string]string{file: code} }
