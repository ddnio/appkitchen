package patch

import (
	"errors"
	"strings"
	"testing"

	"appkitchen/engine/extract"
)

func TestApply(t *testing.T) {
	source := "one\n   two \nthree\nfour\nfive\nsix\n"
	for _, tc := range []struct {
		name, source  string
		edits         []extract.Edit
		want, problem string
	}{
		{"unique", source, []extract.Edit{{Search: "three", Replace: "new"}}, strings.Replace(source, "three", "new", 1), ""},
		{"whitespace", source, []extract.Edit{{Search: "\ttwo\t", Replace: "  new"}}, strings.Replace(source, "   two ", "   new", 1), ""},
		{"no match", source, []extract.Edit{{Search: "three", Replace: "new"}, {Search: "missing", Replace: "other"}}, source, "没有匹配"},
		{"multiple", "one\none\nthree\nfour\nfive", []extract.Edit{{Search: "one", Replace: "new"}}, "one\none\nthree\nfour\nfive", "匹配多处"},
		{"numbered", source, []extract.Edit{{Search: "  11| three\n  12| four", Replace: "  11| new\n  12|  changed"}}, strings.Replace(source, "three\nfour", "new\n changed", 1), ""},
		{"literal numeric prefix", "  11| literal\n", []extract.Edit{{Search: "  11| literal", Replace: "  11| edited"}}, "  11| edited\n", ""},
		{"more than half", source, []extract.Edit{{Search: "three\nfour\nfive\nsix", Replace: "new"}}, "one\n   two \nnew\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := Apply(tc.source, tc.edits)
			if result != tc.want {
				t.Fatalf("got %q, want %q", result, tc.want)
			}
			if tc.problem == "" && err != nil || tc.problem != "" && (err == nil || !strings.Contains(err.Error(), tc.problem)) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestFuzzyPatchStages(t *testing.T) {
	const source = "header\n  if (a && b) {\n    render(result.value, result.label);\n  } // end\nfooter\n"
	for _, tc := range []struct {
		name, search, replacement, want string
	}{
		{"HTML entities exact", "a &amp;&amp; b", "c && d", strings.Replace(source, "a && b", "c && d", 1)},
		{"HTML entities in both search and replace", "a &amp;&amp; b", "c &lt; d &amp;&amp; e &gt; 0", strings.Replace(source, "a && b", "c < d && e > 0", 1)},
		{"HTML entities preserve named JSX entities", "a &amp;&amp; b", "label(&quot;a&nbsp;b&quot;)", strings.Replace(source, "a && b", `label("a&nbsp;b")`, 1)},
		{"HTML entities then indentation", "if (a &amp;&amp; b) {\n\trender(result.value, result.label);\n} // end", "if (ready) {\n  show();\n}", "header\n  if (ready) {\n    show();\n  }\nfooter\n"},
		{"anchored typo", "if (a && b) {\n  render(result.value, result.lable);\n} // end", "if (ready) {\n  show();\n}", "header\n  if (ready) {\n    show();\n  }\nfooter\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Apply(source, []extract.Edit{{Search: tc.search, Replace: tc.replacement}})
			if err != nil || got != tc.want {
				t.Fatalf("got %q, want %q, err=%v", got, tc.want, err)
			}
		})
	}
	for _, tc := range []struct{ source, search, reason, nearest string }{
		{"one\none", "one", "匹配多处", "one"},
		{"  one\n    one", "\tone", "匹配多处", "  one"},
		{"one & two\none & two", "one &amp; two", "匹配多处", "one & two"},
		{source + source, "if (a && b) {\n  render(result.value, result.lable);\n} // end", "匹配多处",
			"  if (a && b) {\n    render(result.value, result.label);\n  } // end"},
		{source, "render(result.value, result.lable);", "没有匹配", "    render(result.value, result.label);"},
		{source, "if (a && b) {\n  return null;\n} // end", "没有匹配",
			"  if (a && b) {\n    render(result.value, result.label);\n  } // end"},
	} {
		got, err := Apply(tc.source, []extract.Edit{{Search: tc.search, Replace: "changed"}})
		var failure EditFailure
		if got != tc.source || !errors.As(err, &failure) || failure.Reason != tc.reason || failure.Nearest != tc.nearest {
			t.Fatalf("search %q: got %q, failure=%+v, err=%v", tc.search, got, failure, err)
		}
	}
}
