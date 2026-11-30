// Package design owns the platform's visual system: WCAG-checked theme presets,
// custom accent derivation, and the layout archetypes the engineer builds against.
package design

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var hexPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// RGB is an sRGB colour with 8-bit channels.
type RGB struct{ R, G, B uint8 }

// ParseHex parses a #RRGGBB colour.
func ParseHex(hex string) (RGB, error) {
	if !hexPattern.MatchString(hex) {
		return RGB{}, fmt.Errorf("颜色 %q 必须是 #RRGGBB", hex)
	}
	value, _ := strconv.ParseUint(hex[1:], 16, 32)
	return RGB{uint8(value >> 16), uint8(value >> 8), uint8(value)}, nil
}

func mustHex(hex string) RGB {
	c, err := ParseHex(hex)
	if err != nil {
		panic(err)
	}
	return c
}

func (c RGB) Hex() string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }

func linear(channel uint8) float64 {
	v := float64(channel) / 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func encode(v float64) uint8 {
	if v <= 0.0031308 {
		v *= 12.92
	} else {
		v = 1.055*math.Pow(v, 1/2.4) - 0.055
	}
	return uint8(math.Round(math.Min(1, math.Max(0, v)) * 255))
}

// Luminance is the WCAG 2.x relative luminance of an sRGB colour.
func Luminance(c RGB) float64 {
	return 0.2126*linear(c.R) + 0.7152*linear(c.G) + 0.0722*linear(c.B)
}

// Contrast is the WCAG 2.x contrast ratio, from 1 to 21.
func Contrast(a, b RGB) float64 {
	la, lb := Luminance(a), Luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// ContrastHex is Contrast for two #RRGGBB strings; malformed input scores 1.
func ContrastHex(a, b string) float64 {
	ca, errA := ParseHex(a)
	cb, errB := ParseHex(b)
	if errA != nil || errB != nil {
		return 1
	}
	return Contrast(ca, cb)
}

// oklch is a colour in the OKLCH space (L 0..1, C ≥ 0, H in radians).
type oklch struct{ L, C, H float64 }

func toOKLCH(c RGB) oklch {
	r, g, b := linear(c.R), linear(c.G), linear(c.B)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	L := 0.2104542553*l + 0.7936177850*m - 0.0040720468*s
	A := 1.9779984951*l - 2.4285922050*m + 0.4505937099*s
	B := 0.0259040371*l + 0.7827717662*m - 0.8086757660*s
	return oklch{L, math.Hypot(A, B), math.Atan2(B, A)}
}

// linearRGB converts OKLCH to linear sRGB, reporting whether it is inside the gamut.
func (o oklch) linearRGB() (r, g, b float64, inGamut bool) {
	A, B := o.C*math.Cos(o.H), o.C*math.Sin(o.H)
	l := math.Pow(o.L+0.3963377774*A+0.2158037573*B, 3)
	m := math.Pow(o.L-0.1055613458*A-0.0638541728*B, 3)
	s := math.Pow(o.L-0.0894841775*A-1.2914855480*B, 3)
	r = 4.0767416621*l - 3.3077115913*m + 0.2309699292*s
	g = -1.2684380046*l + 2.6097574011*m - 0.3413193965*s
	b = -0.0041960863*l - 0.7034186147*m + 1.7076147010*s
	const eps = 1e-4
	inGamut = r >= -eps && r <= 1+eps && g >= -eps && g <= 1+eps && b >= -eps && b <= 1+eps
	return r, g, b, inGamut
}

// rgb maps back to sRGB, reducing chroma until the colour fits the gamut.
func (o oklch) rgb() RGB {
	o.L = math.Min(1, math.Max(0, o.L))
	if _, _, _, ok := o.linearRGB(); !ok {
		low, high := 0.0, o.C
		for range 24 {
			o.C = (low + high) / 2
			if _, _, _, fits := o.linearRGB(); fits {
				low = o.C
			} else {
				high = o.C
			}
		}
		o.C = low
	}
	r, g, b, _ := o.linearRGB()
	return RGB{encode(r), encode(g), encode(b)}
}

// shiftLightness moves a colour's OKLCH lightness by delta, keeping hue.
func shiftLightness(c RGB, delta float64) RGB {
	o := toOKLCH(c)
	o.L += delta
	return o.rgb()
}

var (
	onLight = mustHex("#ffffff")
	onDark  = mustHex("#09090b")
)

// bestForeground picks #ffffff or #09090b, whichever contrasts more with bg.
func bestForeground(bg RGB) RGB {
	if Contrast(bg, onLight) >= Contrast(bg, onDark) {
		return onLight
	}
	return onDark
}

// hoverFor darkens a primary under a light foreground and lightens it under a
// dark one, so the hover state never loses contrast against its label.
func hoverFor(primary, foreground RGB) RGB {
	if Luminance(foreground) > Luminance(primary) {
		return shiftLightness(primary, -0.06)
	}
	return shiftLightness(primary, 0.06)
}

func normalizeHex(hex string) string { return strings.ToLower(strings.TrimSpace(hex)) }
