package design

import (
	"math"
	"regexp"
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestContrastMatchesWCAGReferenceValues(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want float64
	}{
		{"#000000", "#ffffff", 21},
		{"#ffffff", "#ffffff", 1},
		{"#777777", "#ffffff", 4.48},
		{"#4f46e5", "#ffffff", 6.29},
	} {
		if got := ContrastHex(tc.a, tc.b); math.Abs(got-tc.want) > 0.01 {
			t.Errorf("contrast(%s, %s) = %.3f, want %.2f", tc.a, tc.b, got, tc.want)
		}
		if ContrastHex(tc.a, tc.b) != ContrastHex(tc.b, tc.a) {
			t.Errorf("contrast(%s, %s) is not symmetric", tc.a, tc.b)
		}
	}
	if ContrastHex("#fff", "#000000") != 1 {
		t.Error("malformed colours must not report contrast")
	}
}

func TestEveryPresetMeetsWCAGInBothModes(t *testing.T) {
	if len(Presets()) != 10 {
		t.Fatalf("want 10 presets, got %v", Presets())
	}
	hex := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	for _, name := range Presets() {
		preset, ok := LookupPreset(name)
		if !ok {
			t.Fatalf("lookup %s failed", name)
		}
		for mode, p := range map[string]Palette{"light": preset.Light, "dark": preset.Dark} {
			if fg := ContrastHex(p.Foreground, p.Background); fg < 7 {
				t.Errorf("%s/%s foreground vs background = %.2f, want ≥ 7", name, mode, fg)
			}
			if pf := ContrastHex(p.PrimaryForeground, p.Primary); pf < 4.5 {
				t.Errorf("%s/%s primary-foreground vs primary = %.2f, want ≥ 4.5", name, mode, pf)
			}
			if mf := ContrastHex(p.MutedForeground, p.Background); mf < 4.5 {
				t.Errorf("%s/%s muted-foreground vs background = %.2f, want ≥ 4.5", name, mode, mf)
			}
			if problems := CheckPalette(p); len(problems) != 0 {
				t.Errorf("%s/%s: %v", name, mode, problems)
			}
			for _, value := range []string{p.Background, p.Foreground, p.Card, p.CardForeground, p.Muted, p.MutedForeground,
				p.Primary, p.PrimaryHover, p.PrimaryForeground, p.Secondary, p.SecondaryForeground, p.Border, p.Ring} {
				if !hex.MatchString(value) {
					t.Errorf("%s/%s has malformed colour %q", name, mode, value)
				}
			}
		}
		if Luminance(mustHex(preset.Dark.Background)) >= Luminance(mustHex(preset.Light.Background)) {
			t.Errorf("%s dark background is not darker than light", name)
		}
	}
}

func TestPresetsAreDistinctAndNotKitIndigo(t *testing.T) {
	seen := map[string]string{}
	for _, name := range Presets() {
		primary, bg := PresetSwatch(name)
		if primary == "" || bg == "" {
			t.Fatalf("%s has no swatch", name)
		}
		if primary == "#4f46e5" {
			t.Errorf("%s reuses the kit's default indigo", name)
		}
		if other, dup := seen[primary]; dup {
			t.Errorf("%s and %s share primary %s", name, other, primary)
		}
		seen[primary] = name
	}
	if p, bg := PresetSwatch("nope"); p != "" || bg != "" {
		t.Error("unknown preset returned a swatch")
	}
}

func TestAccentDerivesReadableModesAndRejectsLowContrast(t *testing.T) {
	for _, accent := range []string{"#e11d48", "#0EA5E9", "#7c3aed", "#166534", "#facc15"} {
		light, dark, err := AccentPalettes(accent)
		if err != nil {
			t.Fatalf("accent %s rejected: %v", accent, err)
		}
		for mode, p := range map[string]Palette{"light": light, "dark": dark} {
			if c := ContrastHex(p.PrimaryForeground, p.Primary); c < 4.5 {
				t.Errorf("accent %s %s: primary contrast %.2f", accent, mode, c)
			}
			if c := ContrastHex(p.PrimaryForeground, p.PrimaryHover); c < 4.5 {
				t.Errorf("accent %s %s: hover contrast %.2f", accent, mode, c)
			}
			if p.PrimaryForeground != "#ffffff" && p.PrimaryForeground != "#09090b" {
				t.Errorf("accent %s %s: foreground %s", accent, mode, p.PrimaryForeground)
			}
		}
		if Luminance(mustHex(dark.Primary)) < Luminance(mustHex(light.Primary)) {
			t.Errorf("accent %s: dark tone %s is darker than light %s", accent, dark.Primary, light.Primary)
		}
	}
	// #777777 sits in the luminance band where neither #ffffff (4.48) nor #09090b (4.43) reaches 4.5.
	if _, _, err := AccentPalettes("#777777"); err != ErrAccentContrast {
		t.Fatalf("mid-grey accent: err = %v, want ErrAccentContrast", err)
	}
	if _, _, err := AccentPalettes("red"); err == nil {
		t.Fatal("malformed accent accepted")
	}

	ignored := Resolve(engine.ThemeSpec{Preset: Grove, Accent: "#777777"})
	grove, _ := LookupPreset(Grove)
	if ignored.AccentApplied || ignored.Light.Primary != grove.Light.Primary {
		t.Fatalf("failing accent was applied: %+v", ignored)
	}
	applied := Resolve(engine.ThemeSpec{Preset: Grove, Accent: "#e11d48"})
	if !applied.AccentApplied || applied.Light.Primary != "#e11d48" || applied.Light.Background != grove.Light.Background {
		t.Fatalf("accent overlay: %+v", applied.Light)
	}
	if problems := append(CheckPalette(applied.Light), CheckPalette(applied.Dark)...); len(problems) != 0 {
		t.Fatalf("accent produced violations: %v", problems)
	}
}

func TestRenderExtraCSS(t *testing.T) {
	if RenderExtraCSS(nil) != "" {
		t.Fatal("nil theme must render nothing")
	}
	css := RenderExtraCSS(&engine.ThemeSpec{Preset: Espresso})
	espresso, _ := LookupPreset(Espresso)
	for _, want := range []string{
		"@layer base {", ":root {", ".dark {", "color-scheme: light;", "color-scheme: dark;",
		"--atoms-background: " + espresso.Light.Background + ";",
		"--atoms-primary: " + espresso.Dark.Primary + ";",
		"--atoms-primary-hover: " + espresso.Light.PrimaryHover + ";",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("css missing %q:\n%s", want, css)
		}
	}
	for _, token := range []string{"background", "foreground", "card", "card-foreground", "muted", "muted-foreground", "primary",
		"primary-hover", "primary-foreground", "secondary", "secondary-foreground", "border", "ring"} {
		if n := strings.Count(css, "--atoms-"+token+":"); n != 2 {
			t.Errorf("--atoms-%s appears %d times, want once per mode", token, n)
		}
	}
	if strings.Count(css, "{") != strings.Count(css, "}") {
		t.Fatalf("unbalanced braces:\n%s", css)
	}
	if strings.Contains(css, "--radius") || strings.Contains(css, "font-display") || strings.Contains(css, "font-size") {
		t.Fatalf("defaults should not emit optional rules:\n%s", css)
	}
	if css != RenderExtraCSS(&engine.ThemeSpec{Preset: Espresso}) {
		t.Fatal("render is not deterministic")
	}

	styled := RenderExtraCSS(&engine.ThemeSpec{Preset: Ocean, Radius: "lg", Font: "serif-display", Density: "compact"})
	for _, want := range []string{"--radius-md: 0.75rem;", "--atoms-font-display:", "h1, h2, h3", "font-size: 13px;"} {
		if !strings.Contains(styled, want) {
			t.Errorf("styled css missing %q", want)
		}
	}
	if !strings.Contains(RenderExtraCSS(&engine.ThemeSpec{Preset: Editorial}), "--atoms-font-display:") {
		t.Error("editorial should default to a serif display face")
	}
	fallback := RenderExtraCSS(&engine.ThemeSpec{Preset: "neon", Radius: "xl}body{", Font: "comic"})
	if !strings.Contains(fallback, "atoms-theme: "+DefaultPreset) || strings.Contains(fallback, "body{") || strings.Contains(fallback, "--radius") {
		t.Fatalf("invalid fields leaked into css:\n%s", fallback)
	}
	if RenderExtraCSS(&engine.ThemeSpec{Preset: Rose, Accent: "#e11d48"}) == RenderExtraCSS(&engine.ThemeSpec{Preset: Rose}) {
		t.Fatal("accent did not change the css")
	}
}

func TestValidateTheme(t *testing.T) {
	for _, ok := range []*engine.ThemeSpec{nil, {}, {Preset: Citrus, Radius: "sm", Font: "sans", Density: "cozy", Accent: "#AABBCC"}} {
		if err := ValidateTheme(ok); err != nil {
			t.Errorf("ValidateTheme(%+v) = %v", ok, err)
		}
	}
	for _, bad := range []engine.ThemeSpec{{Preset: "indigo"}, {Accent: "#abc"}, {Radius: "xl"}, {Font: "rounded"}, {Density: "airy"}} {
		if err := ValidateTheme(&bad); err == nil {
			t.Errorf("ValidateTheme(%+v) accepted", bad)
		}
	}
}

func TestArchetypeGuides(t *testing.T) {
	want := []string{DashboardSidebar, ToolFocus, LandingSections, POSSplit, TrackerList, BoardColumns}
	if strings.Join(Archetypes(), ",") != strings.Join(want, ",") {
		t.Fatalf("archetypes = %v", Archetypes())
	}
	seen := map[string]bool{}
	for _, name := range want {
		guide := ArchetypeGuide(name)
		lines := strings.Count(strings.TrimSpace(guide), "\n") + 1
		if !ValidArchetype(name) || lines < 20 || lines > 40 {
			t.Errorf("%s guide has %d lines", name, lines)
		}
		for _, must := range []string{"骨架：", "bg-background", "EmptyState", "spec.ui.icon"} {
			if !strings.Contains(guide, must) {
				t.Errorf("%s guide missing %q", name, must)
			}
		}
		if seen[guide] {
			t.Errorf("%s duplicates another guide", name)
		}
		seen[guide] = true
		for _, raw := range []string{"bg-white", "text-black", "#4f46e5", "indigo"} {
			if strings.Contains(guide, raw) {
				t.Errorf("%s guide hard-codes %q", name, raw)
			}
		}
		if !strings.Contains(ArchetypeCatalog(), "- "+name+"：") {
			t.Errorf("catalog missing %s", name)
		}
	}
	if ArchetypeGuide("nope") != "" || ValidArchetype("") {
		t.Fatal("unknown archetype produced a guide")
	}
	for _, name := range Presets() {
		if !strings.Contains(Catalog(), "- "+name+"（") {
			t.Errorf("preset catalog missing %s", name)
		}
	}
}
