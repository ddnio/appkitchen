package harness

import (
	_ "embed"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf16"

	"appkitchen/store/seeddata"
)

//go:generate go run gen.go

//go:embed harness.html
var shell string

// runtime is bridge.js + probe.js, injected into every app.
//
//go:embed runtime.gen.txt
var runtime string

// vanillaTheme is base.css, injected only into vanilla apps.
//
//go:embed vanilla-theme.gen.txt
var vanillaTheme string

// publishRuntime is bridge.js only: published apps carry no probe.
//
//go:embed publish-runtime.gen.txt
var publishRuntime string

//go:embed export-runtime.gen.txt
var exportRuntime string

// hostJS is the parent-page side of the atoms-db bridge, served at /atoms-host.js.
//
//go:embed atoms-host.js
var hostJS string

// injection is the vanilla injection, byte-identical to the former single asset.
var injection = vanillaTheme + runtime

// ReactMarker marks HTML assembled by engine/bundle; such documents never get base.css.
const ReactMarker = `<meta name="appkitchen-engine" content="react">`

var (
	doctypePattern = regexp.MustCompile("(?i)^[\\t\\n\\v\\f\\r \\x{00a0}\\x{1680}\\x{2000}-\\x{200a}\\x{2028}\\x{2029}\\x{202f}\\x{205f}\\x{3000}\\x{feff}]*<!doctype html>")
	headPattern    = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	htmlPattern    = regexp.MustCompile(`(?i)<html\b[^>]*>`)
)

// Injection returns the vanilla injection.
func Injection() string { return injection }

// Runtime returns the engine-neutral injection (bridge + probe, no theme).
func Runtime() string { return runtime }

// InjectionFor returns what Inject inserts into source.
func InjectionFor(source string) string {
	if strings.Contains(source, ReactMarker) {
		return runtime
	}
	return injection
}

// Inject uses the HTML marker when no trusted engine is available.
func Inject(source string) (html string, line, col, length int, err error) {
	return InjectFor(source, "")
}

// PublishRuntime returns the bridge-only runtime injected into published apps.
func PublishRuntime() string { return publishRuntime }

// HostJS returns the shared host bridge script.
func HostJS() string { return hostJS }

// Fingerprint covers every injected asset, so a change to any of them changes build keys.
func Fingerprint() []string {
	return []string{runtime, publishRuntime, exportRuntime, vanillaTheme, ReactMarker}
}

// InjectPublish prepares a published document: vanilla gets the bridge and the vanilla theme,
// React gets the bridge only. Neither gets the probe.
func InjectPublish(source, eng string) (string, error) {
	react := eng == "react" || (eng != "vanilla" && strings.Contains(source, ReactMarker))
	inserted := publishRuntime
	if !react {
		inserted = vanillaTheme + publishRuntime
	}
	html, _, _, _, err := insert(source, inserted)
	return html, err
}

func InjectExport(source, eng, appID string, seed []seeddata.Row) (string, error) {
	if seed == nil {
		seed = []seeddata.Row{}
	}
	config, err := json.Marshal(struct {
		AppID string         `json:"appID"`
		Seed  []seeddata.Row `json:"seed"`
	}{appID, seed})
	if err != nil {
		return "", err
	}
	inserted := `<script type="application/json">` + string(config) + "</script>" + exportRuntime
	if eng != "react" {
		inserted = vanillaTheme + inserted
	}
	html, _, _, _, err := insert(source, inserted)
	return html, err
}

// InjectFor uses the project's engine and mirrors the harness's UTF-16 offsets.
func InjectFor(source, eng string) (html string, line, col, length int, err error) {
	inserted := injection
	if eng == "react" {
		inserted = runtime
	} else if eng != "vanilla" {
		inserted = InjectionFor(source)
	}
	return insert(source, inserted)
}

func insert(source, inserted string) (html string, line, col, length int, err error) {
	source = strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n")
	if !doctypePattern.MatchString(source) {
		source = "<!doctype html>" + source
	}
	match := headPattern.FindStringIndex(source)
	if match == nil {
		match = htmlPattern.FindStringIndex(source)
	}
	if match == nil {
		return "", 0, 0, 0, errors.New("缺少 <html>")
	}
	offset := match[1]
	prefix := source[:offset]
	line = strings.Count(prefix, "\n") + 1
	col = len(utf16.Encode([]rune(prefix[strings.LastIndexByte(prefix, '\n')+1:]))) + 1
	return prefix + inserted + source[offset:], line, col, len(utf16.Encode([]rune(inserted))), nil
}

func HTML() string {
	// JSON encoding escapes HTML script sentinels in the inline JavaScript string.
	quoted, _ := json.Marshal(map[string]string{"runtime": runtime, "theme": vanillaTheme, "marker": ReactMarker})
	return strings.NewReplacer("/*ATOMS_INJECTION*/", string(quoted), "/*ATOMS_HOST*/", hostJS).Replace(shell)
}
