package antigame

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
	"golang.org/x/net/html"
)

type sourceContent struct {
	text         []string
	testIDs      map[string]bool
	literals     map[string]int
	noticeFields int
}

func inspect(files map[string]string) sourceContent {
	content := sourceContent{testIDs: make(map[string]bool), literals: make(map[string]int)}
	for file, source := range files {
		switch path.Ext(file) {
		case ".html", ".htm":
			content.readHTML(source)
		case ".tsx", ".jsx", ".ts", ".js", ".mjs":
			content.readScript(source, path.Ext(file))
		}
	}
	return content
}

func (c sourceContent) hasTestID(id string, dynamic bool) bool {
	if c.testIDs[id] {
		return true
	}
	if dynamic {
		for value := range c.testIDs {
			if strings.HasPrefix(value, id+"-") {
				return true
			}
		}
	}
	return false
}

func (c sourceContent) countText(value string) int {
	count := 0
	for _, text := range c.text {
		if strings.Contains(text, value) {
			count++
		}
	}
	return count
}

func (c *sourceContent) addText(text string) {
	if text = normalize(text); text != "" {
		c.text = append(c.text, text)
	}
}

func (c *sourceContent) readHTML(source string) {
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		switch node.Type {
		case html.ElementNode:
			for _, attr := range node.Attr {
				switch attr.Key {
				case "data-testid":
					c.testIDs[attr.Val] = true
				case "alt", "aria-label", "label", "placeholder", "title":
					c.addText(attr.Val)
				}
			}
		case html.TextNode:
			switch node.Parent.Data {
			case "script":
				c.readScript(node.Data, ".js")
			case "style":
			default:
				c.addText(node.Data)
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
}

var (
	// esbuild lowers JSX text and attributes to JS literals. Keep each JS
	// string separate and skip comments before looking for removed text.
	jsToken       = regexp.MustCompile("(?s)/\\*.*?\\*/|//[^\n]*|\"(?:\\\\.|[^\"\\\\])*\"|'(?:\\\\.|[^'\\\\])*'|`(?:\\\\.|[^`\\\\])*`")
	testIDContext = regexp.MustCompile(`(?i)(?:["']data-testid["']\s*:|\.dataset\.testid\s*=|\.setAttribute\(\s*["']data-testid["']\s*,)\s*$`)
	internalValue = regexp.MustCompile(`(?:\b(?:from|import)|\b(?:className|role|id|src|href|type|variant|key)\s*:|\b(?:getElementById|querySelector(?:All)?|addEventListener|removeEventListener|require|import|console\.\w+)\(\s*)\s*$`)
	noticeCall    = regexp.MustCompile(`(?im)\b(?:toast|showToast|notify|addToast)(?:\.\w+)?\(([^;\n]+)`)
	interpolation = regexp.MustCompile(`\$\{[^}]*\}`)
)

func (c *sourceContent) readScript(source, extension string) {
	loader := api.LoaderJS
	switch extension {
	case ".tsx":
		loader = api.LoaderTSX
	case ".jsx":
		loader = api.LoaderJSX
	case ".ts":
		loader = api.LoaderTS
	}
	result := api.Transform(source, api.TransformOptions{Loader: loader, Charset: api.CharsetUTF8, LegalComments: api.LegalCommentsNone})
	if len(result.Errors) == 0 {
		source = string(result.Code)
	}
	for _, call := range noticeCall.FindAllStringSubmatch(source, -1) {
		c.noticeFields += len(interpolation.FindAllString(call[1], -1))
	}
	for _, match := range jsToken.FindAllStringIndex(source, -1) {
		start, end := match[0], match[1]
		raw := source[start:end]
		if raw[0] == '/' {
			continue
		}
		text := scriptLiteral(raw)
		c.literals[text]++
		context := source[max(0, start-120):start]
		if testIDContext.MatchString(context) {
			if i := strings.Index(text, "${"); i >= 0 {
				text = text[:i]
			}
			c.testIDs[text] = true
			continue
		}
		prefix := strings.TrimSpace(context)
		suffix := strings.TrimSpace(source[end:])
		isKey := strings.HasPrefix(suffix, ":") && (strings.HasSuffix(prefix, "{") || strings.HasSuffix(prefix, ","))
		if isKey || internalValue.MatchString(prefix) {
			continue
		}
		text = interpolation.ReplaceAllString(text, "")
		if strings.HasPrefix(strings.TrimSpace(text), "<") && strings.Contains(text, ">") {
			c.readHTML(text)
		} else {
			c.addText(text)
		}
	}
}

func scriptLiteral(raw string) string {
	if raw[0] == '"' {
		if decoded, err := strconv.Unquote(raw); err == nil {
			return decoded
		}
	}
	return raw[1 : len(raw)-1]
}
