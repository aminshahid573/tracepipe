// Package theme provides TracePipe's role-based color palettes and pre-built
// Lip Gloss v2 style groups.
package theme

import (
	"fmt"
	"image/color"
	"math"
	"os"
	"strings"

	"charm.land/lipgloss/v2"
)

// Theme bundles a resolved Palette with pre-built, cached style groups.
// Models hold a Theme value and rebuild it only when the active theme or
// terminal background changes—never inside View().
type Theme struct {
	Palette Palette

	Chrome ChromeStyles
	Status StatusStyles
	Trace  TraceStyles
	Search SearchStyles
	Footer FooterStyles
	Dialog DialogStyles
}

// Default returns TracePipe's default theme for dark (tracepipe-conduit) or
// light (rose-pine-dawn) terminal backgrounds.
func Default(isDark bool) Theme {
	if isDark {
		return Build(tracepipeConduitPalette())
	}
	return Build(rosePineDawnPalette())
}

// NoColor returns a Theme that emits no ANSI color or attribute sequences.
func NoColor() Theme {
	return Build(noColorPalette())
}

// EnvNoColor reports whether the standard NO_COLOR environment variable is set
// to a non-empty value.
func EnvNoColor() bool {
	return os.Getenv("NO_COLOR") != ""
}

// ByName resolves a built-in theme by name (case-insensitive). It also accepts
// "no-color" / "nocolor". An empty name returns tracepipe-conduit.
func ByName(name string) (Theme, error) {
	key := normalizeName(name)
	if key == "" {
		return Build(tracepipeConduitPalette()), nil
	}
	if key == "no-color" || key == "nocolor" {
		return NoColor(), nil
	}
	fn, ok := builtinPalettes[key]
	if !ok {
		return Theme{}, fmt.Errorf("unknown theme %q; available themes: %s", name, strings.Join(BuiltinNames(), ", "))
	}
	return Build(fn()), nil
}

// Name returns the theme's canonical identifier.
func (t Theme) Name() string {
	return t.Palette.Name
}

// DisplayName returns the theme's human-readable label.
func (t Theme) DisplayName() string {
	if t.Palette.DisplayName != "" {
		return t.Palette.DisplayName
	}
	return t.Palette.Name
}

// IsDark reports whether the theme targets a dark terminal background.
func (t Theme) IsDark() bool {
	return t.Palette.IsDark
}

// IsNoColor reports whether ANSI color and attribute emission is disabled.
func (t Theme) IsNoColor() bool {
	return t.Palette.NoColor
}

// RenderGradientRule renders count copies of glyph across a smooth horizontal
// foreground blend from from to to, sitting on bg. When NoColor is active, it
// returns plain repeated glyphs with zero ANSI sequences.
func (t Theme) RenderGradientRule(count int, glyph string, from, to, bg color.Color) string {
	if count <= 0 || glyph == "" {
		return ""
	}
	if t.Palette.NoColor {
		return strings.Repeat(glyph, count)
	}
	if count == 1 {
		st := lipgloss.NewStyle()
		if from != nil {
			st = st.Foreground(from)
		}
		if bg != nil {
			st = st.Background(bg)
		}
		return st.Render(glyph)
	}
	stops := lipgloss.Blend1D(count, from, to)
	base := lipgloss.NewStyle()
	if bg != nil {
		base = base.Background(bg)
	}
	var b strings.Builder
	b.Grow(count * (len(glyph) + 24))
	for _, c := range stops {
		b.WriteString(base.Foreground(c).Render(glyph))
	}
	return b.String()
}

// RenderBoldGradientText renders text in bold with a smooth horizontal
// foreground blend from from to to on bg. When NoColor is active, it returns
// plain text with zero ANSI sequences.
func (t Theme) RenderBoldGradientText(text string, from, to, bg color.Color) string {
	if text == "" || t.Palette.NoColor {
		return text
	}
	runes := []rune(text)
	if len(runes) == 1 {
		st := lipgloss.NewStyle().Bold(true)
		if from != nil {
			st = st.Foreground(from)
		}
		if bg != nil {
			st = st.Background(bg)
		}
		return st.Render(text)
	}
	stops := lipgloss.Blend1D(len(runes), from, to)
	base := lipgloss.NewStyle().Bold(true)
	if bg != nil {
		base = base.Background(bg)
	}
	var b strings.Builder
	b.Grow(len(runes) * 28)
	for i, r := range runes {
		b.WriteString(base.Foreground(stops[i]).Render(string(r)))
	}
	return b.String()
}

// ContrastInk picks whichever of inkA or inkB achieves higher WCAG 2 contrast
// against fill. Returns nil when fill is nil.
func ContrastInk(fill, inkA, inkB color.Color) color.Color {
	if fill == nil {
		return nil
	}
	if inkA == nil {
		return inkB
	}
	if inkB == nil {
		return inkA
	}
	if contrastRatio(inkA, fill) >= contrastRatio(inkB, fill) {
		return inkA
	}
	return inkB
}

func contrastRatio(a, b color.Color) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	hi, lo := la, lb
	if lo > hi {
		hi, lo = lo, hi
	}
	return (hi + 0.05) / (lo + 0.05)
}

func relativeLuminance(c color.Color) float64 {
	r, g, b, _ := c.RGBA()
	lin := func(v uint32) float64 {
		s := float64(v) / 0xffff
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}
