package static

import (
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/evanw/esbuild/pkg/api"
	"golang.org/x/net/html"
	"appkitchen/engine"
)

var doctype = regexp.MustCompile(`(?i)^\s*<!doctype html>`)

const maxSourceBytes = 512 * 1024

func Normalize(source string) string {
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	if !doctype.MatchString(source) {
		source = "<!doctype html>" + source
	}
	return source
}

func LineCount(source string) int {
	if source == "" {
		return 0
	}
	return 1 + strings.Count(strings.TrimSuffix(source, "\n"), "\n")
}

type fragment struct {
	tag, text string
	offset    int
}

var voidTags = wordSet("area base br col embed hr img input link meta param source track wbr")
var optionalClose = wordSet("li dt dd p rt rp optgroup option colgroup thead tbody tfoot tr td th")
var pTriggers = wordSet("address article aside blockquote details div dl fieldset figcaption figure footer form h1 h2 h3 h4 h5 h6 header hgroup hr main menu nav ol p pre search section table ul")
var nonContent = wordSet("script style link meta title template")

func wordSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, word := range strings.Fields(s) {
		m[word] = true
	}
	return m
}

func implicitClose(open, next string) bool {
	if open == "p" {
		return pTriggers[next]
	}
	switch open {
	case "li", "option", "optgroup", "tr", "colgroup":
		return open == next || (open == "option" && next == "optgroup")
	case "dt", "dd":
		return next == "dt" || next == "dd"
	case "rt", "rp":
		return next == "rt" || next == "rp"
	case "thead", "tbody", "tfoot":
		return next == "tbody" || next == "tfoot"
	case "td", "th":
		return next == "td" || next == "th"
	}
	return false
}

func Check(source string, testIDs map[string]engine.TestID) []engine.Issue {
	if len(source) > maxSourceBytes {
		return []engine.Issue{{Rule: "S5", Message: "HTML 超过 512 KiB"}}
	}
	issues := []engine.Issue{}
	add := func(rule, msg string, offset int) {
		line, col := position(source, offset)
		issues = append(issues, engine.Issue{Rule: rule, Message: msg, Line: line, Col: col})
	}
	z := html.NewTokenizer(strings.NewReader(source))
	var stack []fragment
	var fragments []fragment
	offset := 0
	sawHTML, sawBody, hasBodyContent := false, false, false
	bodyDepth, ignoredDepth := 0, 0
	for {
		kind := z.Next()
		raw := string(z.Raw())
		start := offset
		offset += len(raw)
		if kind == html.ErrorToken {
			if z.Err() != io.EOF || strings.TrimSpace(raw) != "" {
				add("S1", "HTML 标签不完整", start)
			}
			break
		}
		switch kind {
		case html.TextToken:
			if len(stack) > 0 {
				tag := stack[len(stack)-1].tag
				if tag == "script" || tag == "style" {
					fragments = append(fragments, fragment{tag, raw, start})
				}
			}
			if bodyDepth > 0 && ignoredDepth == 0 && strings.TrimSpace(string(z.Text())) != "" {
				hasBodyContent = true
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			tag := t.Data
			if len(stack) > 0 && implicitClose(stack[len(stack)-1].tag, tag) {
				stack = stack[:len(stack)-1]
			}
			switch tag {
			case "html":
				if sawHTML || len(stack) > 0 {
					add("S1", "html 标签重复或位置不合法", start)
				}
				sawHTML = true
			case "head":
				if !sawHTML || sawBody {
					add("S1", "head 标签位置不合法", start)
				}
			case "body":
				if !sawHTML || sawBody {
					add("S1", "body 标签重复或位置不合法", start)
				}
				if len(stack) > 0 && stack[len(stack)-1].tag != "html" {
					add("S1", "body 标签必须在 html 内", start)
				}
				sawBody = true
			}
			if bodyDepth > 0 && ignoredDepth == 0 && !nonContent[tag] {
				hasBodyContent = true
			}
			for _, attr := range t.Attr {
				if htmlResource(tag, attr.Key, attr.Val) {
					add("S3", "禁用外链 "+tag+"["+attr.Key+"]", start)
				}
				if strings.HasPrefix(attr.Key, "on") {
					fragments = append(fragments, fragment{"handler", attr.Val, start})
				}
				if attr.Key == "style" {
					fragments = append(fragments, fragment{"style", attr.Val, start})
				}
			}
			isForeign := tag == "svg" || tag == "math"
			if !isForeign {
				for _, parent := range stack {
					if parent.tag == "svg" || parent.tag == "math" {
						isForeign = true
						break
					}
				}
			}
			if !voidTags[tag] && (kind != html.SelfClosingTagToken || !isForeign) {
				stack = append(stack, fragment{tag, "", start})
				if tag == "body" {
					bodyDepth++
				}
				if nonContent[tag] {
					ignoredDepth++
				}
			}
		case html.EndTagToken:
			tag := z.Token().Data
			for len(stack) > 0 && stack[len(stack)-1].tag != tag && optionalClose[stack[len(stack)-1].tag] {
				stack = stack[:len(stack)-1]
			}
			index := len(stack) - 1
			if index < 0 || stack[index].tag != tag {
				add("S1", "意外的闭合标签 </"+tag+">", start)
				continue
			}
			stack = stack[:index]
			if tag == "body" {
				bodyDepth--
			}
			if nonContent[tag] {
				ignoredDepth--
			}
		}
	}
	if !sawHTML {
		add("S1", "缺少 <html>", 0)
	}
	if !sawBody {
		add("S1", "缺少 <body>", 0)
	}
	for _, item := range stack {
		if !optionalClose[item.tag] {
			add("S1", "缺少 </"+item.tag+">", item.offset)
		}
	}
	for _, part := range fragments {
		checkFragment(source, part, &issues)
	}
	ids := make([]string, 0, len(testIDs))
	for id := range testIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		found := false
		for _, quote := range []string{"\"", "'", "`"} {
			if strings.Contains(source, quote+id+quote) {
				found = true
				break
			}
		}
		if !found {
			add("S4", "缺少 data-testid "+id, 0)
		}
	}
	if !hasBodyContent {
		add("S5", "body 为空", 0)
	}
	return issues
}

var bannedJS = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"import", regexp.MustCompile(`\bimport\b\s*(?:[({*"']|[a-zA-Z_$])`)},
	{"localStorage", regexp.MustCompile(`\blocalStorage\b`)},
	{"sessionStorage", regexp.MustCompile(`\bsessionStorage\b`)},
	{"indexedDB", regexp.MustCompile(`\bindexedDB\b`)},
	{"document.cookie", regexp.MustCompile(`\bdocument\s*(?:\.\s*cookie\b|\[\s*["']cookie["']\s*\])`)},
	{"navigator.locks", regexp.MustCompile(`\bnavigator\s*(?:\??\.\s*locks\b|(?:\?\.\s*)?\[\s*["'\x60]locks["'\x60]\s*\])`)},
	{"navigator.storage", regexp.MustCompile(`\bnavigator\s*(?:\??\.\s*storage\b|(?:\?\.\s*)?\[\s*["'\x60]storage["'\x60]\s*\])`)},
	{"BroadcastChannel", regexp.MustCompile(`\bBroadcastChannel\b`)},
	{"alert/confirm/prompt", regexp.MustCompile(`\b(?:alert|confirm|prompt)\s*\(`)},
}

func checkFragment(source string, part fragment, issues *[]engine.Issue) {
	if part.tag == "style" {
		hit := cssImport.FindStringIndex(part.text)
		offset := firstCSSExternal(part.text)
		if hit != nil && (offset < 0 || hit[0] < offset) {
			offset = hit[0]
		}
		if offset >= 0 {
			line, col := position(source, part.offset+offset)
			*issues = append(*issues, engine.Issue{Rule: "S3", Message: "禁用 CSS 外链或 @import", Line: line, Col: col})
		}
		return
	}
	if part.tag == "script" {
		result := api.Transform(part.text, api.TransformOptions{Loader: api.LoaderJS, Format: api.FormatIIFE})
		startLine, startCol := position(source, part.offset)
		for _, e := range result.Errors {
			line, col := startLine, startCol
			if loc := e.Location; loc != nil {
				line += loc.Line - 1
				col = loc.Column + 1
				if loc.Line == 1 {
					col += startCol - 1
				}
			}
			*issues = append(*issues, engine.Issue{Rule: "S2", Message: e.Text, Line: line, Col: col})
		}
	}
	addIssue := func(name string, hit int) {
		offset := part.offset
		if part.tag == "script" {
			offset += hit
		}
		line, col := position(source, offset)
		*issues = append(*issues, engine.Issue{Rule: "S3", Message: fmt.Sprintf("禁用 %s", name), Line: line, Col: col})
	}
	for _, rule := range bannedJS {
		if hit := rule.pattern.FindStringIndex(part.text); hit != nil {
			addIssue(rule.name, hit[0])
		}
	}
	if hit := scriptExternal.FindStringIndex(part.text); hit != nil {
		addIssue("外链", hit[0])
	}
}

func position(source string, offset int) (int, int) {
	prefix := source[:min(len(source), offset)]
	start := strings.LastIndexByte(prefix, '\n') + 1
	return strings.Count(prefix, "\n") + 1, 1 + len(utf16.Encode([]rune(prefix[start:])))
}
