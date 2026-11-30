package httpapi_test

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
)

func TestStandaloneReactExportOffline(t *testing.T) {
	api := newTestAPI(t, nil)
	compiler, err := bundle.NewCompiler("")
	noError(t, err)
	t.Cleanup(func() { noError(t, compiler.Close()) })
	api = withCompiler(api, compiler, "export-test")
	id, err := api.db.CreateProjectWithEngine("alice", "Local export", engine.EngineReact)
	noError(t, err)
	const source = `import { useEffect, useState } from "react";
import { db } from "@/lib/db";
export default function App() {
    const [count, setCount] = useState(-1);
    useEffect(() => { db.count("products").then(setCount); }, []);
    return <main id="ready">Offline stock: {count}</main>;
}`
	_, err = api.db.SaveVersion(id, engine.Version{
		Files: map[string]string{
			"src/App.tsx": source,
			"src/main.tsx": `import { createRoot } from "react-dom/client";
import App from "./App";
createRoot(document.getElementById("root")!).render(<App />);`,
		},
		Seed: map[string][]engine.Record{
			"products": {{"id": "seed_products_1", "stock": 5, "name": "Widget"}},
			"related":  {{"product_id": "$ref:products:0"}},
		},
	})
	noError(t, err)
	path := "/api/projects/" + id + "/versions/1/doc"
	ticket := api.json("POST", path+"-ticket", "alice", "", 200)["ticket"].(string)
	api.call("GET", path+"?target=export&ticket="+ticket, "", "", 403)
	api.call("GET", path+"?target=export&owner=alice", "", "", 403)
	api.call("GET", path+"?target=export", "bob", "", 403)
	exported := api.call("GET", path+"?target=export", "alice", "", 200)
	if headers := exported.Header(); headers.Get("Content-Type") != "text/html; charset=utf-8" ||
		!strings.HasPrefix(headers.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("export headers %+v", headers)
	}
	html := exported.Body.String()
	for _, want := range []string{"window.db", "localStorage", "Offline stock:", "seed_products_1"} {
		if !strings.Contains(html, want) {
			t.Errorf("export missing %q", want)
		}
	}
	for _, unwanted := range []string{"atoms-probe", "atoms-db", "parent.postMessage", "react.development.js",
		"//# sourceURL=app.js", source, ".btn-primary{", `<script src="`} {
		if strings.Contains(html, unwanted) {
			t.Errorf("export contained %q", unwanted)
		}
	}

	file := filepath.Join(t.TempDir(), "Downloaded app.html")
	noError(t, os.WriteFile(file, exported.Body.Bytes(), 0600))
	fileURL := (&url.URL{Scheme: "file", Path: file}).String()

	options := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	if path := os.Getenv("CHROME_PATH"); path != "" {
		options = append(options, chromedp.ExecPath(path))
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("CHROME_NO_SANDBOX")), "true") {
		options = append(options, chromedp.NoSandbox)
	}
	alloc, closeAlloc := chromedp.NewExecAllocator(context.Background(), options...)
	defer closeAlloc()
	browser, closeBrowser := chromedp.NewContext(alloc, chromedp.WithErrorf(t.Logf))
	defer closeBrowser()
	ctx, cancel := context.WithTimeout(browser, 20*time.Second)
	defer cancel()
	await := func(p *runtime.EvaluateParams) *runtime.EvaluateParams { return p.WithAwaitPromise(true) }
	var checkout string
	noError(t, chromedp.Run(ctx,
		network.EmulateNetworkConditions(true, 0, 0, 0),
		chromedp.Navigate(fileURL),
		chromedp.Poll(`document.querySelector("#ready")?.textContent === "Offline stock: 1"`, nil),
		chromedp.Evaluate(`(async () => {
			const stock = "seed_products_1";
			const ops = [
				{op:"add", collection:"orders", data:{status:"paid"}, ref:"o"},
				{op:"add", collection:"order_items", data:{order_id:"$o.id", label:"$$o.id"}},
				{op:"update", collection:"products", id:stock, if:{stock:{gte:3}}, inc:{stock:-3}}
			];
			const [order, item, product] = await db.batch(ops);
			if (product.item.stock !== 2 || item.item.order_id !== order.id || item.item.label !== "$o.id") {
				throw Error("unexpected checkout results");
			}
			try {
				await db.batch(ops);
				throw Error("expected conditional failure");
			} catch (error) {
				if (error.code !== "condition_failed" || error.op_index !== 2) throw error;
			}
			const related = await db.query("related", {where:{product_id:stock}, limit:1});
			if (related.length !== 1 || navigator.onLine) throw Error("expected seeded offline page");
			return order.id;
		})()`, &checkout, await),
		chromedp.Reload(),
		chromedp.WaitVisible("#ready", chromedp.ByQuery),
	))
	var verified bool
	verify := `(async () => {
		const product = await db.get("products", "seed_products_1");
		const orders = await db.list("orders");
		const items = await db.query("order_items", {sort:{created_at:"desc"}});
		return product.stock === 2 && orders.length === 1 && orders[0].id === items[0].order_id &&
			await db.get("products","missing") === null && await db.count("related") === 1;
	})()`
	noError(t, chromedp.Run(ctx, chromedp.Evaluate(verify, &verified, await)))
	if !verified || checkout == "" {
		t.Fatalf("checkout did not persist across offline reload, id %q", checkout)
	}
	noError(t, chromedp.Run(ctx, chromedp.Evaluate(`db.remove("products", "seed_products_1")`, nil, await),
		chromedp.Reload(), chromedp.Poll(`document.querySelector("#ready")?.textContent === "Offline stock: 0"`, nil)))
}

func TestVanillaExportEmbedsThemeAndEscapedSeed(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "Vanilla")
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{
		Code: "<html><head></head><body>Vanilla export</body></html>",
		Seed: map[string][]engine.Record{"items": {{"note": `</script><script>throw 1</script>`}}},
	})
	noError(t, err)
	html := api.call("GET", "/api/projects/"+id+"/versions/1/doc?target=export", "alice", "", 200).Body.String()
	if !strings.Contains(html, ".btn-primary") || !strings.Contains(html, `\u003c/script\u003e`) ||
		strings.Contains(html, `<script>throw 1</script>`) || strings.Contains(html, "atoms-probe") ||
		strings.Contains(html, "parent.postMessage") {
		t.Fatal("vanilla export theme, runtime or seed bootstrap is incorrect")
	}
}
