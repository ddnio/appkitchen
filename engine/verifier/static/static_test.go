package static

import (
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/agents"
)

func TestStaticRules(t *testing.T) {
	page := func(body string) string {
		return "<!doctype html>\n<html><head></head><body>" + body + "</body></html>"
	}
	clean := page(`<p data-testid="todo">说明</p><script>const n = 1;</script>`)
	ids := map[string]engine.TestID{"todo": {Desc: "待办", Dynamic: true}}
	for _, tc := range []struct {
		rule, bad string
		ids       map[string]engine.TestID
	}{
		{"S1", page("<div>未闭合"), nil},
		{"S2", page("<p>正文</p><script>const n = ;</script>"), nil},
		{"S3", page("<p>正文</p><script>localStorage.setItem('x','y');</script>"), nil},
		{"S4", page(`<p data-testid="todo">正文</p>`), map[string]engine.TestID{"todo-missing": {Desc: "缺失", Dynamic: true}}},
		{"S5", page(" \n<!-- 空 -->\n<script>const n = 1;</script>"), nil},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			for _, issue := range Check(tc.bad, tc.ids) {
				if issue.Rule == tc.rule {
					return
				}
			}
			t.Fatalf("missing %s", tc.rule)
		})
	}
	if issues := Check(clean, ids); len(issues) != 0 {
		t.Fatalf("valid HTML: %+v", issues)
	}
	ids = map[string]engine.TestID{
		"todo-item": {Desc: "条目", Dynamic: true}, "todo-toggle": {Desc: "勾选", Dynamic: true},
		"todo-delete": {Desc: "删除", Dynamic: true}, "todo-input": {Desc: "输入"},
	}
	if issues := Check(agents.EngineerExample(), ids); len(issues) != 0 {
		t.Fatalf("example: %+v", issues)
	}
}

func TestStaticSourceSizeLimit(t *testing.T) {
	source := "<html><body><p>" + strings.Repeat("\n", 1200) + "正文</p></body></html>"
	if issues := Check(source, nil); len(issues) != 0 {
		t.Fatalf("long HTML: %+v", issues)
	}
	if issues := Check(source+strings.Repeat("a", maxSourceBytes), nil); len(issues) != 1 || issues[0].Rule != "S5" {
		t.Fatalf("oversized HTML: %+v", issues)
	}
}

func TestEsbuildGlobalPosition(t *testing.T) {
	for _, tc := range []struct {
		js        string
		line, col int
	}{
		{"let y = ;", 4, 17},
		{"\nlet y = ;", 5, 9},
	} {
		source := "<!doctype html>\n<html>\n<body><p>正文</p>\n<script>" + tc.js + "</script>\n</body>\n</html>"
		issues := Check(source, nil)
		if len(issues) != 1 || issues[0].Rule != "S2" || issues[0].Line != tc.line || issues[0].Col != tc.col {
			t.Fatalf("want syntax error at %d:%d, got %+v", tc.line, tc.col, issues)
		}
	}
}

func TestStaticBannedOperations(t *testing.T) {
	for _, js := range []string{
		`import x from "./x.js";`, `import("./m.js")`,
		`sessionStorage.getItem("x")`, `indexedDB.open("x")`, `document.cookie = "a=b"`,
		`navigator.locks.request("x", () => {})`, `navigator?.["locks"].request("x", () => {})`,
		`new BroadcastChannel("updates")`, `navigator.storage.persist()`, `navigator['storage'].estimate()`,
		`alert("a")`, `confirm("a")`, `prompt("a")`, `fetch("https://cdn.example/file")`,
	} {
		src := "<html><body><p>正文</p><script>" + js + "</script></body></html>"
		found := false
		for _, issue := range Check(src, nil) {
			found = found || issue.Rule == "S3"
		}
		if !found {
			t.Errorf("S3 missed %s", js)
		}
	}
}

func TestS3DistinguishesResourceLoadsFromLinksAndNamespaces(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		wantS3        bool
	}{
		{"important CSS", `<style>p { color: red !important; }</style>`, false},
		{"import-like identifiers", `<script>const importance = 1, important = 2;</script>`, false},
		{"SVG namespace", `<svg xmlns="http://www.w3.org/2000/svg"><circle r="5" /></svg>`, false},
		{"DOM namespace", `<script>document.createElementNS('http://www.w3.org/2000/svg', 'svg');</script>`, false},
		{"CSS namespace", `<style>@namespace svg url("https://www.w3.org/2000/svg");</style>`, false},
		{"navigation link", `<a href="https://example.com">作品</a>`, false},
		{"navigation link in script", `<script>const a = document.createElement('a'); a.href = 'https://example.com';</script>`, false},
		{"static import", `<script>import x from 'y';</script>`, true},
		{"script resource", `<script src="https://cdn.example.com/a.js"></script>`, true},
		{"link resource", `<link rel="preload" href="https://cdn.example.com/a.css" as="style">`, true},
		{"HTTPS image", `<img src="https://cdn.example.com/a.png">`, false},
		{"HTTP image", `<img src="http://cdn.example.com/a.png">`, true},
		{"scheme-relative image", `<img src="//cdn.example.com/a.png">`, true},
		{"image URL credentials", `<img src="https://user:pass@cdn.example.com/a.png">`, true},
		{"image resource set", `<img srcset="data:image/png;base64,AA 1x, //cdn.example.com/a.png 2x">`, true},
		{"CSS import", `<style>@import url("https://cdn.example.com/a.css");</style>`, true},
		{"CSS resource", `<style>p { background-image: url('https://cdn.example.com/a.png'); }</style>`, true},
		{"fetch", `<script>fetch("https://cdn.example.com/items");</script>`, true},
		{"XHR", `<script>new XMLHttpRequest().open("GET", "https://cdn.example.com/items");</script>`, true},
		{"W3C CSS resource", `<style>p { background-image: url('https://www.w3.org/a.png'); }</style>`, true},
		{"W3C fetch resource", `<script>fetch("https://www.w3.org/items");</script>`, true},
		{"namespace before actual fetch", `<script>document.createElementNS('http://www.w3.org/2000/svg', 'svg'); fetch('https://cdn.example.com/items');</script>`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := "<html><head></head><body><p>正文</p>" + tc.content + "</body></html>"
			issues := Check(src, nil)
			got := false
			for _, issue := range issues {
				got = got || issue.Rule == "S3"
			}
			if got != tc.wantS3 {
				t.Fatalf("S3=%v, want %v, issues=%+v", got, tc.wantS3, issues)
			}
		})
	}
}
