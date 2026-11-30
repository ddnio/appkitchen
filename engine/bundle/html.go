package bundle

import (
	"regexp"
	"strings"

	"appkitchen/harness"
)

const (
	scriptTag = "<script>"
	scriptURL = "app.js"
)

var (
	closeScript = regexp.MustCompile(`(?i)</script`)
	closeStyle  = regexp.MustCompile(`(?i)</style`)
)

func assembleHTML(js, css string, verify bool) (html string, jsLine int) {
	// Chrome normalizes these line endings before running an inline script.
	css = strings.ReplaceAll(strings.ReplaceAll(css, "\r\n", "\n"), "\r", "\n")
	var doc strings.Builder
	doc.Grow(len(js) + len(css) + 256)
	doc.WriteString(`<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8">` + harness.ReactMarker + `<meta name="viewport" content="width=device-width,initial-scale=1"><title>App</title><style>`)
	doc.WriteString(closeStyle.ReplaceAllStringFunc(css, escapeEndTag))
	doc.WriteString("</style></head><body><div id=\"root\"></div>\n")
	jsLine = strings.Count(doc.String(), "\n") + 1
	doc.WriteString(scriptTag)
	// esbuild escapes closing tags before producing the source map. Keep this
	// final guard at the HTML boundary as well.
	doc.WriteString(closeScript.ReplaceAllStringFunc(js, escapeEndTag))
	if verify {
		if !strings.HasSuffix(js, "\n") {
			doc.WriteByte('\n')
		}
		doc.WriteString("//# sourceURL=" + scriptURL + "\n")
	}
	doc.WriteString("</script></body></html>")
	return doc.String(), jsLine
}

func escapeEndTag(tag string) string {
	return "<\\" + tag[1:]
}
