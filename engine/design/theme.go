package design

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"appkitchen/engine"
)

// WCAG thresholds every rendered palette satisfies.
const (
	MinTextContrast    = 7.0 // foreground on background (AAA).
	MinPrimaryContrast = 4.5 // primary-foreground on primary (AA).
	MinMutedContrast   = 4.5 // muted-foreground on background (AA).
)

var (
	Radii     = []string{"sm", "md", "lg"}
	Fonts     = []string{"sans", "serif-display"}
	Densities = []string{"cozy", "compact"}
)

// ErrAccentContrast reports an accent with no readable foreground in some mode.
var ErrAccentContrast = errors.New("强调色在浅色或深色模式下对比度不足")

// ValidateTheme checks the enumerated fields of a theme. Empty fields are allowed.
func ValidateTheme(theme *engine.ThemeSpec) error {
	if theme == nil {
		return nil
	}
	if theme.Preset != "" && !ValidPreset(theme.Preset) {
		return fmt.Errorf("theme.preset 只能是 %s", strings.Join(Presets(), "、"))
	}
	if theme.Accent != "" && !hexPattern.MatchString(theme.Accent) {
		return fmt.Errorf("theme.accent 必须是 #RRGGBB")
	}
	for _, field := range []struct {
		name, value string
		allowed     []string
	}{
		{"radius", theme.Radius, Radii}, {"font", theme.Font, Fonts}, {"density", theme.Density, Densities},
	} {
		if field.value != "" && !slices.Contains(field.allowed, field.value) {
			return fmt.Errorf("theme.%s 只能是 %s", field.name, strings.Join(field.allowed, "、"))
		}
	}
	return nil
}

// AccentPalettes derives light and dark primary colours from a custom accent.
// It fails when either mode cannot reach MinPrimaryContrast.
func AccentPalettes(accent string) (light, dark Palette, err error) {
	base, err := ParseHex(normalizeHex(accent))
	if err != nil {
		return light, dark, err
	}
	// Dark surfaces need a lighter tone of the same hue.
	darkTone := toOKLCH(base)
	if darkTone.L < 0.72 {
		darkTone.L = 0.72
	}
	for i, tone := range []RGB{base, darkTone.rgb()} {
		fg := bestForeground(tone)
		if Contrast(tone, fg) < MinPrimaryContrast {
			return Palette{}, Palette{}, ErrAccentContrast
		}
		p := Palette{Primary: tone.Hex(), PrimaryForeground: fg.Hex(), PrimaryHover: hoverFor(tone, fg).Hex(), Ring: tone.Hex()}
		if i == 0 {
			light = p
		} else {
			dark = p
		}
	}
	return light, dark, nil
}

// Resolved is a theme with presets and accents applied.
type Resolved struct {
	Preset                string
	Light, Dark           Palette
	Radius, Font, Density string
	AccentApplied         bool
}

// Resolve applies a theme spec; unknown presets fall back to DefaultPreset and an
// accent that fails contrast is ignored.
func Resolve(theme engine.ThemeSpec) Resolved {
	preset, ok := LookupPreset(theme.Preset)
	if !ok {
		preset, _ = LookupPreset(DefaultPreset)
	}
	out := Resolved{Preset: preset.Name, Light: preset.Light, Dark: preset.Dark, Radius: theme.Radius, Font: theme.Font, Density: theme.Density}
	if !slices.Contains(Radii, out.Radius) {
		out.Radius = ""
	}
	if !slices.Contains(Fonts, out.Font) {
		out.Font = preset.Font
	}
	if !slices.Contains(Densities, out.Density) {
		out.Density = ""
	}
	if theme.Accent != "" {
		if light, dark, err := AccentPalettes(theme.Accent); err == nil {
			out.Light, out.Dark = overlayPrimary(out.Light, light), overlayPrimary(out.Dark, dark)
			out.AccentApplied = true
		}
	}
	return out
}

func overlayPrimary(p, accent Palette) Palette {
	p.Primary, p.PrimaryForeground, p.PrimaryHover, p.Ring = accent.Primary, accent.PrimaryForeground, accent.PrimaryHover, accent.Ring
	return p
}

// CheckPalette returns the WCAG violations of one palette mode.
func CheckPalette(p Palette) []string {
	var problems []string
	for _, pair := range []struct {
		name   string
		fg, bg string
		min    float64
	}{
		{"foreground/background", p.Foreground, p.Background, MinTextContrast},
		{"card-foreground/card", p.CardForeground, p.Card, MinTextContrast},
		{"primary-foreground/primary", p.PrimaryForeground, p.Primary, MinPrimaryContrast},
		{"primary-foreground/primary-hover", p.PrimaryForeground, p.PrimaryHover, MinPrimaryContrast},
		{"muted-foreground/background", p.MutedForeground, p.Background, MinMutedContrast},
		{"muted-foreground/card", p.MutedForeground, p.Card, MinMutedContrast},
		{"muted-foreground/muted", p.MutedForeground, p.Muted, MinMutedContrast},
		{"secondary-foreground/secondary", p.SecondaryForeground, p.Secondary, MinMutedContrast},
	} {
		if ratio := ContrastHex(pair.fg, pair.bg); ratio < pair.min {
			problems = append(problems, fmt.Sprintf("%s %.2f < %.1f", pair.name, ratio, pair.min))
		}
	}
	return problems
}

const serifStack = `"Iowan Old Style", "Palatino Linotype", "Noto Serif SC", "Source Han Serif SC", "Songti SC", "STSong", Georgia, serif`

var radiusScale = map[string][4]string{
	"sm": {"0.25rem", "0.375rem", "0.5rem", "0.625rem"},
	"lg": {"0.5rem", "0.75rem", "1rem", "1.25rem"},
}

// RenderExtraCSS renders a theme as Tailwind-compatible CSS that overrides the kit's
// semantic tokens. A nil theme renders nothing, so legacy specs keep the kit default.
func RenderExtraCSS(theme *engine.ThemeSpec) string {
	if theme == nil {
		return ""
	}
	r := Resolve(*theme)
	var css strings.Builder
	fmt.Fprintf(&css, "/* atoms-theme: %s */\n@layer base {\n  :root {\n", r.Preset)
	writePalette(&css, r.Light, "light")
	if scale, ok := radiusScale[r.Radius]; ok {
		for i, name := range []string{"sm", "md", "lg", "xl"} {
			fmt.Fprintf(&css, "    --radius-%s: %s;\n", name, scale[i])
		}
	}
	if r.Font == "serif-display" {
		fmt.Fprintf(&css, "    --atoms-font-display: %s;\n", serifStack)
	}
	css.WriteString("  }\n  .dark {\n")
	writePalette(&css, r.Dark, "dark")
	css.WriteString("  }\n")
	if r.Font == "serif-display" {
		css.WriteString("  h1, h2, h3, [data-atoms-display] {\n    font-family: var(--atoms-font-display);\n    letter-spacing: -0.01em;\n  }\n")
	}
	if r.Density == "compact" {
		css.WriteString("  body {\n    font-size: 13px;\n    line-height: 1.45;\n  }\n")
	}
	css.WriteString("}\n")
	return css.String()
}

func writePalette(css *strings.Builder, p Palette, scheme string) {
	for _, v := range [][2]string{
		{"background", p.Background}, {"foreground", p.Foreground},
		{"card", p.Card}, {"card-foreground", p.CardForeground}, {"popover", p.Card},
		{"muted", p.Muted}, {"muted-foreground", p.MutedForeground},
		{"accent", p.Muted}, {"accent-foreground", p.Foreground},
		{"primary", p.Primary}, {"primary-hover", p.PrimaryHover}, {"primary-foreground", p.PrimaryForeground},
		{"secondary", p.Secondary}, {"secondary-foreground", p.SecondaryForeground},
		{"border", p.Border}, {"input", inputBorder(p.Border, scheme)}, {"ring", p.Ring},
	} {
		fmt.Fprintf(css, "    --atoms-%s: %s;\n", v[0], v[1])
	}
	fmt.Fprintf(css, "    color-scheme: %s;\n", scheme)
}

// inputBorder makes form controls slightly more visible than plain dividers.
func inputBorder(border, scheme string) string {
	delta := -0.08
	if scheme == "dark" {
		delta = 0.08
	}
	return shiftLightness(mustHex(border), delta).Hex()
}

// Catalog describes the presets for the planner prompt, one per line.
func Catalog() string {
	var b strings.Builder
	for _, p := range presets {
		fmt.Fprintf(&b, "- %s（%s）：%s\n", p.Name, p.Label, p.Domains)
	}
	return strings.TrimSuffix(b.String(), "\n")
}
