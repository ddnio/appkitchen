package static

import (
	"net/url"
	"regexp"
	"strings"
)

// Navigation links and XML namespace declarations do not load page resources.
var resourceAttributes = map[string]map[string]bool{
	"src":        wordSet("audio embed frame iframe img input script source track video"),
	"srcset":     wordSet("img source"),
	"href":       wordSet("link feimage image mpath textpath use"),
	"xlink:href": wordSet("feimage image mpath textpath use"),
	"poster":     wordSet("video"),
	"data":       wordSet("object"),
	"background": wordSet("body table td th"),
}

const externalURL = `(?:https?:)?//[a-z0-9\[]`

var htmlExternal = regexp.MustCompile(`(?i)` + externalURL)
var cssExternal = regexp.MustCompile(`(?i)\burl\(\s*["']?\s*` + externalURL)
var cssImport = regexp.MustCompile(`(?i)@import\b`)
var cssNamespace = regexp.MustCompile(`(?i)@namespace\s+(?:[-\w]+\s+)?$`)
var scriptExternal = regexp.MustCompile(
	`(?i)(?:\b(?:fetch|importScripts|Worker|SharedWorker|EventSource|WebSocket|sendBeacon)\s*\(\s*|\bopen\s*\(\s*["'](?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)["']\s*,\s*|\.\s*(?:src|srcset|poster)\s*=\s*)["'\x60]\s*` + externalURL,
)

func firstCSSExternal(text string) int {
	for _, match := range cssExternal.FindAllStringIndex(text, -1) {
		if !cssNamespace.MatchString(text[:match[0]]) {
			return match[0]
		}
	}
	return -1
}

func htmlResource(tag, name, value string) bool {
	// Script and stylesheet files must be inline even when the URL is relative.
	if tag == "script" && name == "src" ||
		tag == "link" && name == "rel" && strings.Contains(strings.ToLower(value), "stylesheet") {
		return true
	}
	if tag == "img" && name == "src" {
		src, err := url.Parse(strings.TrimSpace(value))
		if err == nil && src.Scheme == "https" && src.Hostname() != "" && src.User == nil {
			return false
		}
	}
	return resourceAttributes[name][tag] && htmlExternal.MatchString(value)
}
