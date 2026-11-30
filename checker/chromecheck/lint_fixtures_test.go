package chromecheck_test

import (
	"bytes"
	"context"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"appkitchen/checker/chromecheck"
	"appkitchen/engine"
	"appkitchen/harness"
	"appkitchen/httpapi"
	"appkitchen/store/memstore"
)

func TestChromeLintFixtures(t *testing.T) {
	db := memstore.NewDB()
	server := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer server.Close()
	checker := chromecheck.New(server.URL, db, 1)
	defer checker.Close()

	type finding struct{ rule, severity, viewport, selector string }
	fixtures := []struct {
		name, style, body string
		ids               []string
		want              []finding
	}{
		{
			name: "bad-oklch-contrast",
			style: `@layer utilities {.cta { color:color-mix(in oklch, oklch(48% .21 295) 99%, white);
				background:oklch(48% .21 295); padding:12px; }}`,
			body: `<button id="cta" class="cta">创建项目</button>`,
			want: []finding{{"L3", "error", "d1280", "#cta"}, {"L3", "error", "m375", "#cta"}},
		},
		{
			name:  "bad-crushed-label",
			style: `@media (max-width: 400px) {#category {display:block; width:1em; word-break:break-all}}`,
			body:  `<label id="category">分类</label>`,
			want:  []finding{{"L2", "error", "m375", "#category"}},
		},
		{
			name:  "bad-mobile-overflow",
			style: `@media (max-width: 400px) {#panel, #deep {width:450px;}} `,
			body:  `<div id="panel"><div id="deep">订单和结算</div></div>`,
			want:  []finding{{"L1", "error", "m375", "#deep"}},
		},
		{
			name: "bad-testid-geometry",
			style: `[data-testid=zero] {width:0;height:0}
				[data-testid=outside] {position:absolute;left:-120px;width:40px}
				[data-testid=covered], #overlay {position:absolute;top:40px;left:8px;width:150px;height:40px}
				#overlay {z-index:1;background:#fff}`,
			body: `<div data-testid="zero"></div><div data-testid="outside">外部</div>
				<div data-testid="covered">被遮挡</div><div id="overlay">浮层</div>`,
			ids: []string{"zero", "outside", "covered"},
			want: []finding{{"L4", "error", "m375", "[data-testid=zero]"},
				{"L4", "error", "m375", "[data-testid=outside]"}, {"L4", "error", "m375", "[data-testid=covered]"}},
		},
		{
			name:  "good-disabled-shadcn-button",
			style: `button {padding:12px 24px} button:disabled {pointer-events:none;opacity:.7}`,
			body:  `<main><button type="button" data-testid="checkout" disabled>结账</button></main>`,
			ids:   []string{"checkout"},
		},
		{
			name: "good-pos-split-inner-scroll",
			style: `html,body{margin:0}
				.h-dvh{height:100dvh}.overflow-y-auto{overflow-y:auto}
				main{display:grid;grid-template-columns:1fr 18rem}
				.catalog{min-height:1100px;padding:16px} aside{padding:16px}
				button{padding:12px 24px}
				@media(max-width:500px){main{grid-template-columns:1fr}}`,
			body: `<main class="h-dvh overflow-y-auto"><section class="catalog">饮品目录</section>
				<aside data-testid="cart-panel"><p data-testid="cart-total">合计 28 元</p>
				<button data-testid="checkout">结账</button></aside></main>`,
			ids: []string{"cart-panel", "cart-total", "checkout"},
		},
		{
			name: "bad-image",
			body: `<img id="broken" width="80" height="80" alt="产品照片" src="data:image/png;base64,broken">`,
			want: []finding{{"L5", "warn", "m375", "#broken"}, {"L5", "warn", "d1280", "#broken"}},
		},
		{
			name: "bad-tiny-focus-cta",
			style: `#tiny {width:16px;height:16px;padding:0;border:0}
				#name {min-height:28px}`,
			body: `<header><button id="tiny" aria-label="新建" onclick="document.querySelector('#name').focus()">+</button></header>
				<label for="name">名称</label><input id="name">`,
			want: []finding{{"L6", "warn", "m375", "#tiny"}, {"L7", "warn", "m375", "#tiny"}, {"L7", "warn", "d1280", "#tiny"}},
		},
		{
			name: "good-responsive-grid",
			style: `@layer base, utilities;
				@layer base {body {color:oklch(19% .06 285);background:oklch(98% .01 285)}}
				@layer utilities {.grid {display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:12px}
					a {display:inline-block;background:oklch(42% .18 285);color:white;padding:12px}}`,
			body: `<main><h1>工作台</h1><div class="grid"><article>订单</article><article>库存</article><article>客户</article></div>
				<a href="#help">查看帮助</a><p id="help">使用说明</p></main>`,
		},
		{
			name:  "good-local-scroll",
			style: `#scroll {max-width:100%;overflow-x:auto} table {width:760px} td,th {padding:12px}`,
			body: `<div id="scroll"><table><thead><tr><th>已确认的订单</th><th>分类</th></tr></thead>
				<tbody><tr><td>销售订单一</td><td>咖啡</td></tr></tbody></table></div>`,
		},
		{
			name: "good-alpha-and-gradient",
			style: `body {background:oklch(23% .08 300);color:white}
				article {background:rgb(32 12 52 / 40%);padding:16px}
				article p {color:color-mix(in oklch, white 90%, transparent)}
				h2 {background-image:linear-gradient(125deg,#111,#999);color:#fff}`,
			body: `<article><h1>订单面板</h1><p>等待确认</p><h2>近期订单</h2></article>`,
		},
		{
			name: "good-visible-testid",
			style: `#fold {margin-top:900px} [data-testid] {display:block;padding:12px}
				[data-testid] span {display:block}`,
			body: `<section data-testid="summary"><span>完整订单详情</span></section>
				<section id="fold" data-testid="archive"><span>订单归档</span></section>`,
			ids: []string{"summary", "archive"},
		},
		{
			name:  "good-functional-header",
			style: `header {display:flex;flex-wrap:wrap;gap:8px} button {min-height:32px}`,
			body: `<header><button onclick="document.querySelector('dialog').showModal()">查看说明</button>
				<button onclick="void db.list('orders')">检查库存</button>
				<button onclick="setTimeout(() => document.querySelector('output').textContent='已刷新', 40)">刷新订单</button></header>
				<dialog>订单使用说明</dialog><output>订单已就绪</output>
				<script>document.querySelector('dialog').addEventListener('focusin', () => setTimeout(() => document.querySelector('dialog').close(), 60))</script>`,
		},
		{
			name:  "good-native-form",
			style: `form {display:flex;flex-wrap:wrap;gap:8px} input, select, button {min-width:32px;min-height:32px}`,
			body: `<main><h1>添加标签</h1><form onsubmit="event.preventDefault();this.querySelector('output').textContent='已保存'">
				<label for="label">标签名称</label><input id="label" data-testid="label"><select aria-label="颜色"><option>紫色</option></select>
				<button>保存</button><output></output></form></main>`,
			ids: []string{"label"},
		},
	}
	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			limits := engine.DefaultLimits()
			limits.QuietMS = 75
			report, err := checker.Run(context.Background(), engine.VerifyInput{
				HTML: lintDocument(fixture.style, fixture.body), Engine: engine.EngineReact,
				AppPrefix: "verify-" + fixture.name, StaticTestIDs: fixture.ids, Limits: limits,
			})
			if err != nil || report.Unverified || len(report.Screenshots) != 2 {
				t.Fatalf("verification failed: load=%+v screenshots=%d err=%v", report.Load, len(report.Screenshots), err)
			}
			for _, want := range fixture.want {
				found := false
				for _, issue := range report.Lint {
					if (finding{issue.Rule, issue.Severity, issue.Viewport, issue.Selector}) == want && issue.Rect != nil && issue.Message != "" {
						found = true
					}
				}
				if !found {
					t.Errorf("missing %+v from %+v", want, report.Lint)
				}
			}
			for _, issue := range report.Lint {
				if len(fixture.want) == 0 && issue.Severity == "error" {
					t.Errorf("false-positive lint error: %+v", issue)
				}
				if fixture.name == "good-functional-header" && issue.Rule == "L7" {
					t.Errorf("flagged an action with observable effects: %+v", issue)
				}
				if fixture.name == "bad-mobile-overflow" && issue.Rule == "L1" && issue.Selector != "#deep" {
					t.Errorf("reported an ancestor of the deepest overflowing element: %+v", issue)
				}
			}
		})
	}
}

func TestChromeVisualTimeoutKeepsBehaviorAndScreenshots(t *testing.T) {
	db := memstore.NewDB()
	api := httpapi.New(httpapi.Deps{DB: db})
	// Only desktop action lint hangs, after Chrome has captured its PNG.
	visualPage := strings.Replace(harness.HTML(), "</body>", `<script>
		const lint = window.atomsHarness.lint;
		window.atomsHarness.lint = function (lookup, ms) {
			if (innerWidth > 1000 && lookup.actions) return new Promise(() => {});
			return lint(lookup, ms);
		};
		</script></body>`, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/harness.html" && r.URL.Query().Get("visual") == "1" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, visualPage)
			return
		}
		api.ServeHTTP(w, r)
	}))
	defer server.Close()
	checker := chromecheck.New(server.URL, db, 1)
	defer checker.Close()

	report, err := checker.Run(context.Background(), engine.VerifyInput{
		HTML:   lintDocument(`button{padding:12px}`, `<main><button data-testid="order" onclick="this.textContent='已下单'">下单</button></main>`),
		Engine: engine.EngineReact, AppPrefix: "verify-visual-timeout", TestIDMode: true,
		Checks: []engine.Check{{ID: "A1", Steps: []engine.Step{
			{"op": "click", "target": map[string]any{"testid": "order"}},
			{"op": "expect_text", "target": map[string]any{"testid": "order"}, "value": "已下单"},
		}}},
	})
	if err != nil || !report.Passed(1) || report.MS < 5000 {
		t.Fatalf("expected a timed-out visual pass after behavior passed: load=%+v checks=%+v ms=%d err=%v",
			report.Load, report.Checks, report.MS, err)
	}
	if len(report.Screenshots["d1280"]) == 0 || len(report.Screenshots["m375"]) == 0 ||
		!bytes.Equal(report.Screenshot, report.Screenshots["d1280"]) {
		t.Fatal("desktop timeout lost a captured screenshot or prevented the mobile pass")
	}
}

func TestChromeScreenshotsCaptureCleanSeededFirstScreen(t *testing.T) {
	db := memstore.NewDB()
	server := httptest.NewServer(httpapi.New(httpapi.Deps{DB: db}))
	defer server.Close()
	checker := chromecheck.New(server.URL, db, 1)
	defer checker.Close()

	style := `body{margin:0;padding:20px;background:#fff}
		body[data-state=seeded]{background:#abc}
		body[data-state=dirty]{background:#f98}
		button{min-height:30px}
		@media(max-width:400px){body[data-state=seeded]{background:#cba}}`
	body := `<header><button onclick="dirty()">创建订单</button></header>
		<button data-testid="acceptance" onclick="dirty()">确认操作</button><output>待处理</output>
		<script>
		const display = async () => {
			const rows = await db.list("orders");
			const seeded = rows.some(row => row.name === "种子订单");
			const dirty = rows.some(row => row.name === "验收订单");
			document.body.dataset.state = dirty ? "dirty" : seeded ? "seeded" : "empty";
			document.querySelector("output").textContent = dirty ? "验收订单" : seeded ? "种子订单" : "没有订单";
		};
		async function dirty() { await db.add("orders", {name:"验收订单"}); await display(); }
		display();
		</script>`
	const prefix = "verify-clean-screenshot"
	report, err := checker.Run(context.Background(), engine.VerifyInput{
		HTML: lintDocument(style, body), Engine: engine.EngineReact, AppPrefix: prefix, TestIDMode: true,
		Seed: map[string][]engine.Record{"orders": {{"id": "seed_orders_1", "name": "种子订单"}}},
		Checks: []engine.Check{{ID: "A1", Steps: []engine.Step{
			{"op": "expect_no_text", "value": "种子订单"},
			{"op": "click", "target": map[string]any{"testid": "acceptance"}},
			{"op": "expect_text", "value": "验收订单"},
		}}},
	})
	if err != nil || !report.Passed(1) {
		t.Fatalf("load=%+v checks=%+v err=%v", report.Load, report.Checks, err)
	}
	if !bytes.Equal(report.Screenshot, report.Screenshots["d1280"]) || len(report.Screenshots) != 2 {
		t.Fatal("missing desktop compatibility screenshot or one of the viewports")
	}
	for _, view := range []struct {
		key   string
		w, h  int
		pixel color.RGBA
	}{
		{"d1280", 1280, 800, color.RGBA{170, 187, 204, 255}},
		{"m375", 375, 812, color.RGBA{204, 187, 170, 255}},
	} {
		image, err := png.Decode(bytes.NewReader(report.Screenshots[view.key]))
		if err != nil {
			t.Fatalf("%s: %v", view.key, err)
		}
		if size := image.Bounds().Size(); size.X != view.w || size.Y != view.h {
			t.Errorf("%s dimensions: %v", view.key, size)
		}
		if pixel := color.RGBAModel.Convert(image.At(4, 4)); pixel != view.pixel {
			t.Errorf("%s first-screen background = %v, want %v", view.key, pixel, view.pixel)
		}
	}
	for _, suffix := range []string{"-A1", "-seeded", "-m375-seeded"} {
		rows, err := db.List(prefix+suffix, "orders")
		if err != nil || len(rows) != 0 {
			t.Errorf("namespace %s left %v: %v", suffix, rows, err)
		}
	}
}

func lintDocument(style, body string) string {
	return fmt.Sprintf("<!doctype html><html><head><meta charset=utf-8><style>%s</style></head><body>%s</body></html>", style, body)
}
