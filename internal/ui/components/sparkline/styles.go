package sparkline

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Styles holds precomputed, cached Lip Gloss v2 styles for the 60-second
// volume and error sparkline. Every style uses Palette.BgBase as its
// background when color is enabled, and emits zero ANSI sequences in NoColor.
type Styles struct {
	Label      lipgloss.Style
	Space      lipgloss.Style
	Empty      lipgloss.Style
	Volume     lipgloss.Style
	Error      lipgloss.Style
	ErrorBadge lipgloss.Style
}

// DefaultStyles returns sparkline styles for light or dark terminal mode.
func DefaultStyles(isDark bool) Styles {
	return StylesFromTheme(theme.Default(isDark))
}

// StylesFromTheme derives all sparkline styles strictly from theme roles with
// zero inline hex colors.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		return Styles{
			Label:      plain,
			Space:      plain,
			Empty:      plain,
			Volume:     plain,
			Error:      plain,
			ErrorBadge: plain,
		}
	}

	p := t.Palette
	onBase := func(fg color.Color) lipgloss.Style {
		return t.On(fg, p.BgBase)
	}

	return Styles{
		Label:      onBase(p.FgMoreSubtle),
		Space:      t.Bg(p.BgBase),
		Empty:      onBase(p.FgMostSubtle),
		Volume:     onBase(p.Info),
		Error:      onBase(p.Destructive),
		ErrorBadge: onBase(p.Destructive).Bold(true),
	}
}
