package harness

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestInjectSingleLine(t *testing.T) {
	if strings.ContainsAny(injection, "\n\r") || len(injection) >= 24*1024 {
		t.Fatalf("invalid injection size or line breaks: %d", len(injection))
	}
	if strings.Contains(runtime, "//") {
		t.Fatal("injection contains line comment")
	}
	scripts := regexp.MustCompile(`<script>(.*?)</script>`).FindAllStringSubmatch(injection, -1)
	if len(scripts) != 2 || strings.Count(strings.ToLower(injection), "</script") != 2 {
		t.Fatal("expected two safely inlined scripts")
	}
	for _, script := range scripts {
		if strings.Contains(strings.ToLower(script[1]), "</script") {
			t.Fatal("script contains HTML terminator")
		}
	}
	if shell := HTML(); strings.Contains(shell, "/*ATOMS_INJECTION*/") ||
		strings.Contains(shell, "/*ATOMS_HOST*/") || !strings.Contains(shell, "<script>"+HostJS()+"</script>") {
		t.Fatal("verification shell is missing its inlined runtime or host")
	}
	if strings.Contains(strings.ToLower(HostJS()), "</script") {
		t.Fatal("host script contains an HTML terminator")
	}
}

// The vanilla theme is frozen: base.css must reach vanilla apps byte-for-byte as
// it did before the runtime/theme split, and everything around the runtime
// scripts in an injected vanilla document must be unchanged.
func TestInjectVanillaGolden(t *testing.T) {
	theme, err := os.ReadFile("testdata/vanilla-theme.golden")
	if err != nil {
		t.Fatal(err)
	}
	if vanillaTheme != string(theme) || injection != vanillaTheme+runtime {
		t.Fatal("vanilla theme bytes changed")
	}
	source, err := os.ReadFile("../contracts/engineer-example.html")
	if err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile("testdata/engineer-example.injected.golden")
	if err != nil {
		t.Fatal(err)
	}
	html, line, col, length, err := Inject(string(source))
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(string(golden), "{{RUNTIME}}", runtime, 1); html != want {
		t.Fatal("vanilla injected HTML differs from golden")
	}
	if line != 3 || col != 7 || length != len([]rune(injection)) {
		t.Fatalf("coordinates line=%d col=%d len=%d", line, col, length)
	}
}

func TestInjectReactSkipsVanillaTheme(t *testing.T) {
	source := "<!doctype html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\">" + ReactMarker +
		"<title>App</title><style>@layer utilities{.hidden{display:none}}</style></head><body><div id=\"root\"></div>\n<script>1</script></body></html>"
	html, line, col, length, err := Inject(source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(html, "<head>"+runtime+"<meta charset") || length != len([]rune(runtime)) || line != 2 || col != 26 {
		t.Fatalf("runtime not injected after <head>: line=%d col=%d len=%d", line, col, length)
	}
	if !strings.Contains(html, "window.db") || !strings.Contains(html, "atoms-probe") {
		t.Fatal("React document is missing the bridge or probe")
	}
	for _, rule := range []string{vanillaTheme, "--primary:", "a{color:var(--primary)", ".hidden{display:none!important}", ".btn-primary"} {
		if strings.Contains(html, rule) {
			t.Fatalf("React document contains vanilla base.css rule %q", rule)
		}
	}
	if !strings.Contains(vanillaTheme, "a{color:var(--primary)") || !strings.Contains(vanillaTheme, ".hidden{display:none!important}") {
		t.Fatal("negative assertions no longer match the minified base.css")
	}
	if InjectionFor("<html><head></head></html>") != injection || InjectionFor(source) != runtime {
		t.Fatal("InjectionFor picked the wrong asset")
	}
}

func TestInjectForUsesTrustedEngine(t *testing.T) {
	for _, tc := range []struct{ engine, head, want string }{
		{"react", "", runtime},
		{"vanilla", "<!-- " + ReactMarker + " -->", injection},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			const prefix = "<!doctype html><html><head>"
			tail := tc.head + "</head><body></body></html>"
			got, _, _, _, err := InjectFor(prefix+tail, tc.engine)
			if err != nil || got != prefix+tc.want+tail {
				t.Fatalf("wrong injection for %s: %v", tc.engine, err)
			}
		})
	}
}

func TestPublishRuntimeIsBridgeOnly(t *testing.T) {
	if !strings.HasPrefix(runtime, publishRuntime) || !strings.Contains(publishRuntime, "atoms-db") {
		t.Fatal("publish runtime must be the bridge script of the full runtime")
	}
	for _, probe := range []string{"atoms-probe", "MutationObserver", "console.error"} {
		if strings.Contains(publishRuntime, probe) {
			t.Fatalf("publish runtime contains probe code %q", probe)
		}
	}
	react := "<!doctype html>\n<html><head><meta charset=\"utf-8\">" + ReactMarker + "</head><body></body></html>"
	html, err := InjectPublish(react, "react")
	if err != nil || !strings.Contains(html, "<head>"+publishRuntime+"<meta") || strings.Contains(html, vanillaTheme) || strings.Contains(html, "atoms-probe") {
		t.Fatalf("React publish injection: %v", err)
	}
	vanilla := "<!doctype html><html><head></head><body>v</body></html>"
	html, err = InjectPublish(vanilla, "vanilla")
	if err != nil || !strings.Contains(html, "<head>"+vanillaTheme+publishRuntime+"</head>") || strings.Contains(html, "atoms-probe") {
		t.Fatalf("vanilla publish injection: %v", err)
	}
	// Without a trusted engine the marker decides, as for previews.
	if html, _ := InjectPublish(react, ""); strings.Contains(html, vanillaTheme) {
		t.Fatal("marker-detected React publish received the vanilla theme")
	}
	if _, err := InjectPublish("no document", "vanilla"); err == nil {
		t.Fatal("document without <html> was accepted")
	}
}

func TestHostScriptAndFingerprint(t *testing.T) {
	for _, want := range []string{"window.AtomsHost", "AbortController", "pagehide", "revoke", "contentWindow"} {
		if !strings.Contains(HostJS(), want) {
			t.Fatalf("atoms-host.js missing %q", want)
		}
	}
	if !strings.Contains(publishRuntime, "doc:") {
		t.Fatal("bridge messages must carry the document token used by atoms-host.js")
	}
	fingerprint := strings.Join(Fingerprint(), "")
	for _, asset := range []string{runtime, publishRuntime, vanillaTheme} {
		if !strings.Contains(fingerprint, asset) {
			t.Fatal("fingerprint misses an injected asset")
		}
	}
}
