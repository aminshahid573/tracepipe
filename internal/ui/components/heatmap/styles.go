package heatmap

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Styles holds precomputed, cached Lip Gloss v2 styles for the 60-second
// severity heatmap card. Every style uses Palette.BgBase as its background in
// solid mode, omits background SGR in transparent mode, and emits zero ANSI
// sequences in NoColor mode.
type Styles struct {
	Surface    lipgloss.Style
	Empty      lipgloss.Style
	Axis       lipgloss.Style
	WindowTag  lipgloss.Style
	PausedTag  lipgloss.Style
	RowLabels  [store.HeatmapSeverityRows]lipgloss.Style
	RowBuckets [store.HeatmapSeverityRows]lipgloss.Style
}

// DefaultStyles returns heatmap styles for light or dark terminal mode.
func DefaultStyles(isDark bool) Styles {
	return StylesFromTheme(theme.Default(isDark))
}

// StylesFromTheme derives all heatmap styles strictly from theme roles with
// zero inline hex colors.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		return Styles{
			Surface:    plain,
			Empty:      plain,
			Axis:       plain,
			WindowTag:  plain,
			PausedTag:  plain,
			RowLabels:  [store.HeatmapSeverityRows]lipgloss.Style{plain, plain, plain, plain},
			RowBuckets: [store.HeatmapSeverityRows]lipgloss.Style{plain, plain, plain, plain},
		}
	}

	p := t.Palette
	onBase := func(fg color.Color) lipgloss.Style {
		return t.On(fg, p.BgBase)
	}

	return Styles{
		Surface:   t.Bg(p.BgBase),
		Empty:     onBase(p.FgMostSubtle),
		Axis:      onBase(p.FgMostSubtle),
		WindowTag: onBase(p.FgMoreSubtle),
		PausedTag: onBase(p.Warning).Bold(true),
		RowLabels: [store.HeatmapSeverityRows]lipgloss.Style{
			store.HeatmapRowError: onBase(p.Destructive).Bold(true),
			store.HeatmapRowWarn:  onBase(p.Warning).Bold(true),
			store.HeatmapRowInfo:  onBase(p.Info),
			store.HeatmapRowDebug: onBase(p.FgMoreSubtle),
		},
		RowBuckets: [store.HeatmapSeverityRows]lipgloss.Style{
			store.HeatmapRowError: onBase(p.Destructive),
			store.HeatmapRowWarn:  onBase(p.Warning),
			store.HeatmapRowInfo:  onBase(p.Info),
			store.HeatmapRowDebug: onBase(p.FgMoreSubtle),
		},
	}
}
