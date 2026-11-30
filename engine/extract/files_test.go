package extract

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMultiFileStreamAtEveryByte(t *testing.T) {
	edit := func(path, value string) string {
		return `<atoms-edit path="` + path + `"><atoms-search>` + value + `</atoms-search><atoms-replace>更新</atoms-replace></atoms-edit>`
	}
	a := edit("src/App.tsx", "标题") + edit("src/App.tsx", "按钮")
	b := edit("src/components/Chart.tsx", "图表")
	raw := `<atoms-file path="src/main.tsx">入口代码</atoms-file>` + a + b +
		`<atoms-delete path="src/Old.tsx"> 　</atoms-delete><atoms-delete path="src/Unused.ts"/><atoms-summary>完成</atoms-summary>`
	want := Output{
		TaggedFile: true,
		Files:      []File{{"src/main.tsx", "入口代码"}},
		Edits:      []Edit{{"src/App.tsx", "标题", "更新"}, {"src/App.tsx", "按钮", "更新"}, {"src/components/Chart.tsx", "图表", "更新"}},
		Deletes:    []string{"src/Old.tsx", "src/Unused.ts"}, Summary: "完成",
	}
	type call struct{ tool, path, args string }
	callsWant := []call{{"write_file", "src/main.tsx", "入口代码"}, {"patch_file", "src/App.tsx", a},
		{"patch_file", "src/components/Chart.tsx", b}, {"delete_file", "src/Old.tsx", ""}, {"delete_file", "src/Unused.ts", ""}}
	for i := 0; i <= len(raw); i++ {
		var calls []call
		var active *call
		p := NewWith(Callbacks{
			Start: func(tool, path string) {
				if active != nil {
					t.Fatal("overlapping calls")
				}
				active = &call{tool: tool, path: path}
			},
			Args: func(delta string) {
				if active == nil || !utf8.ValidString(delta) {
					t.Fatalf("invalid delta %q", delta)
				}
				active.args += delta
			},
			End: func() { calls = append(calls, *active); active = nil },
		}, Options{Multi: true})
		p.Feed(raw[:i])
		p.Feed(raw[i:])
		out, err := p.Finish()
		if err != nil || !reflect.DeepEqual(out, want) || !reflect.DeepEqual(calls, callsWant) || active != nil {
			t.Fatalf("split %d: out=%+v calls=%+v err=%v", i, out, calls, err)
		}
	}
}

func TestMultiFileProtocolRejectsInvalidPathsAndOperations(t *testing.T) {
	for _, path := range []string{"../App.tsx", "/src/App.tsx", "src/../App.tsx", "src/a/../App.tsx", "outside/App.tsx",
		"src/components/ui/T.tsx", "src/components/ui.tsx", "src/components/ui.ts", "src/lib/db.ts", "src/App.js",
		"src/" + strings.Repeat("a", 115) + ".tsx"} {
		if _, err := ParseWith(`<atoms-file path="`+path+`">a</atoms-file>`, Options{Multi: true}); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
	block := `<atoms-file path="src/App.tsx">a</atoms-file>`
	for _, raw := range []string{
		block + block, block + `<atoms-delete path="src/App.tsx"/>`,
		block + `<atoms-edit path="src/App.tsx"><atoms-search>a</atoms-search><atoms-replace>b</atoms-replace></atoms-edit>`,
		`<atoms-edit><atoms-search>a</atoms-search><atoms-replace>b</atoms-replace></atoms-edit>`,
		`<atoms-delete path="src/App.tsx">not empty</atoms-delete>`,
		`<atoms-summary>完成</atoms-summary>` + block, `<atoms-file name="index.html">html</atoms-file>`,
	} {
		if _, err := ParseWith(raw, Options{Multi: true}); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if _, err := ParseWith(`<html><body>fallback</body></html>`, Options{Multi: true}); !errors.Is(err, ErrNoFiles) {
		t.Fatalf("raw HTML should have no React artifact, got %v", err)
	}
	if _, err := ParseWith(`<atoms-delete path="src/Old.tsx">`, Options{Multi: true}); !errors.Is(err, ErrTruncated) {
		t.Fatalf("unfinished delete should be truncated, got %v", err)
	}
	out, err := Parse(`<atoms-file path="index.html">legacy</atoms-file>`)
	if err != nil || out.HTML != "legacy" || len(out.Files) != 0 {
		t.Fatalf("legacy path alias: %+v, %v", out, err)
	}
}

func TestTruncatedMultiFilePreservesOnlyClosedFiles(t *testing.T) {
	const content = `const value = useState<Category | "all">("all"); const visible = a && b;`
	full := `<atoms-file path="src/App.tsx">` + content + `</atoms-file>`
	second := `<atoms-file path="src/main.tsx">unfinished</atoms-file>`
	for size := len("<atoms-"); size < len(second); size++ {
		out, err := ParseWith(full+second[:size], Options{Multi: true})
		if !errors.Is(err, ErrTruncated) || !reflect.DeepEqual(out.Files, []File{{Path: "src/App.tsx", Content: content}}) {
			t.Fatalf("size %d: files=%+v err=%v", size, out.Files, err)
		}
	}
}
