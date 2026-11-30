package extract

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	html := "<!doctype html><html><body>待办</body></html>"
	for _, tc := range []struct {
		name, raw, want string
		err             error
	}{
		{"complete", fileOpen + "\n" + html + "\n" + fileClose + summaryOpen + "摘要" + summaryClose, html, nil},
		{"fenced", "```text\n" + fileOpen + "\n```html\n" + html + "\n```\n" + fileClose + "\n```", html, nil},
		{"truncated", fileOpen + html + "</atoms-fi", "", ErrTruncated},
		{"truncated edit", editOpen + searchOpen + "a" + searchClose + replaceOpen + "b", "", ErrTruncated},
		{"truncated summary alone", summaryOpen + "摘要", "", ErrTruncated},
		{"untagged fence", "some\n```html\n" + html + "\n```\ntext", html, nil},
		{"untagged doctype", "leading " + html + " trailing", html, nil},
		{"untagged body", "leading <body>片段</body> trailing", "<html><body>片段</body></html>", nil},
		{"invalid file", `<atoms-file name="other.html">foo</atoms-file>`, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Parse(tc.raw)
			if tc.name == "invalid file" {
				if err == nil {
					t.Fatal("accepted an unsupported file")
				}
				return
			}
			if !errors.Is(err, tc.err) || out.HTML != tc.want {
				t.Fatalf("got %+v, %v", out, err)
			}
		})
	}
}

func TestFeedOneCharacter(t *testing.T) {
	html := "<html><body>多字节内容</body></html>"
	edits := editOpen + searchOpen + "\n  旧值\n" + searchClose + replaceOpen + "\n  新值\n" + replaceClose + editClose
	edits += editOpen + searchOpen + "删除" + searchClose + replaceOpen + replaceClose + editClose
	for _, tc := range []struct {
		raw, tool, args string
		want            Output
	}{
		{fileOpen + html + fileClose + summaryOpen + "完成" + summaryClose, "write_file", html, Output{HTML: html, TaggedFile: true, Summary: "完成"}},
		{fileOpen + html + fileClose + summaryOpen + "缺闭合</atoms-su", "write_file", html, Output{HTML: html, TaggedFile: true}},
		{edits + summaryOpen + "改动" + summaryClose, "apply_patch", edits, Output{Edits: []Edit{{Search: "  旧值", Replace: "  新值"}, {Search: "删除"}}, Summary: "改动"}},
		{edits + summaryOpen + "概要缺闭合", "apply_patch", edits, Output{Edits: []Edit{{Search: "  旧值", Replace: "  新值"}, {Search: "删除"}}}},
	} {
		start, end := 0, 0
		var delta strings.Builder
		p := New(Callbacks{
			Start: func(tool, path string) {
				start++
				if tool != tc.tool || path != "index.html" {
					t.Errorf("tool %s", tool)
				}
			},
			Args: func(text string) { delta.WriteString(text) },
			End:  func() { end++ },
		})
		for _, char := range tc.raw {
			p.Feed(string(char))
		}
		out, err := p.Finish()
		if err != nil || !reflect.DeepEqual(out, tc.want) || delta.String() != tc.args || start != 1 || end != 1 {
			t.Fatalf("out %+v, err %v, start/end %d/%d, args %q", out, err, start, end, delta.String())
		}
	}
}
