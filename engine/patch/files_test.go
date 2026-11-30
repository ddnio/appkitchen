package patch

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"appkitchen/engine/extract"
)

func TestApplyFilesFullAndPatch(t *testing.T) {
	base := map[string]string{"src/main.tsx": "entry", "src/App.tsx": "old\r\n", "src/Old.ts": "old helper"}
	original := maps.Clone(base)
	raw := `<atoms-edit path="src/App.tsx"><atoms-search>old</atoms-search><atoms-replace>new</atoms-replace></atoms-edit>
<atoms-file path="src/New.ts">new helper</atoms-file><atoms-delete path="src/Old.ts"/>`
	out, err := extract.ParseWith(raw, extract.Options{Multi: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := ApplyFiles(base, out, "patch")
	want := map[string]string{"src/main.tsx": "entry", "src/App.tsx": "new\n", "src/New.ts": "new helper\n"}
	if err != nil || !maps.Equal(got, want) || !maps.Equal(base, original) {
		t.Fatalf("got %v, base %v, err %v", got, base, err)
	}
	got, err = ApplyFiles(base, extract.Output{Files: []extract.File{{Path: "src/App.tsx", Content: "replacement\r\n"}}}, "full")
	if err != nil || !maps.Equal(got, map[string]string{"src/App.tsx": "replacement\n"}) {
		t.Fatalf("full got %v, err %v", got, err)
	}
	for _, tc := range []struct {
		out  extract.Output
		mode string
	}{
		{out, "full"},
		{extract.Output{Edits: []extract.Edit{{Path: "src/Missing.ts"}}}, "patch"},
		{extract.Output{Deletes: []string{"src/Missing.ts"}}, "patch"},
		{extract.Output{Deletes: []string{"src/main.tsx"}}, "patch"},
		{extract.Output{Deletes: []string{"src/App.tsx"}}, "patch"},
	} {
		got, err := ApplyFiles(base, tc.out, tc.mode)
		if err == nil || !maps.Equal(got, original) || !maps.Equal(base, original) {
			t.Fatalf("invalid operation changed base: %v, %v", got, err)
		}
	}
}

func TestApplyFilesLargeReplacementIsAdvisory(t *testing.T) {
	const file = "src/App.tsx"
	var content strings.Builder
	for line := 1; line <= 70; line++ {
		fmt.Fprintln(&content, line)
	}
	source := content.String()
	small := strings.Join(strings.Split(source, "\n")[:30], "\n")
	for _, source := range []string{small, source} {
		lines := strings.Split(source, "\n")
		search := strings.Join(lines[:len(lines)-1], "\n")
		got, err := ApplyFiles(map[string]string{file: source}, extract.Output{
			Edits: []extract.Edit{{Path: file, Search: search, Replace: "new"}},
		}, "patch")
		if err != nil || !strings.HasPrefix(got[file], "new\n") {
			t.Fatalf("large edit was rejected: %v, %v", got, err)
		}
	}
}

func TestApplyFilesPartialRollsBackOnlyFailedFiles(t *testing.T) {
	const a, b, c = "src/A.ts", "src/B.ts", "src/C.ts"
	base := map[string]string{a: "fruit\r\nberry\r\n", b: "snake\r\nlizard\r\n", c: "untouched\r\n"}
	got, failed, err := ApplyFilesPartial(base, extract.Output{Edits: []extract.Edit{
		{Path: a, Search: "berry", Replace: "peach"},
		{Path: b, Search: "snake\nlizard", Replace: "gecko"},
		{Path: a, Search: "fruits", Replace: "grapes"},
		{Path: "src/Missing.ts", Search: "old", Replace: "new"},
	}}, "patch")
	if err != nil || got[a] != base[a] || got[b] != "gecko\n" || got[c] != base[c] || len(got) != len(base) ||
		len(failed) != 2 || failed[0].Path != a || failed[0].Index != 2 || failed[0].Nearest != "fruit" || failed[1].Index != 3 {
		t.Fatalf("files=%q failures=%+v err=%v", got, failed, err)
	}
	got, failed, err = ApplyFilesPartial(base, extract.Output{Edits: []extract.Edit{
		{Path: a, Search: "berry", Replace: "berry"},
	}}, "patch")
	if err != nil || len(failed) > 0 || !maps.Equal(base, got) {
		t.Fatalf("no-op rewrote source: %q, %+v, %v", got, failed, err)
	}
}
