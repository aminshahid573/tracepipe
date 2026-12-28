package heatmap

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Styles holds precomputed, cached Lip Gloss v2 styles for the heatmap card.
// Every style uses Palette.BgBase as its background in solid mode, omits
// background SGR in transparent mode, and emits zero ANSI sequences in
// NoColor mode.
type Styles struct {
	Surface          lipgloss.Style
	Empty            lipgloss.Style
	Axis             lipgloss.Style
	WindowTag        lipgloss.Style
	PausedTag        lipgloss.Style
	Divider          lipgloss.Style
	SummaryLabel     lipgloss.Style
	SummaryValue     lipgloss.Style
	SummaryHint      lipgloss.Style
	SummaryError     lipgloss.Style
	CursorHairline   lipgloss.Style
	CursorBadgeArrow lipgloss.Style
	CursorBadgeTime  lipgloss.Style
	CursorBadgeSep   lipgloss.Style
	CursorBadgeErr   lipgloss.Style
	CursorBadgeWarn  lipgloss.Style
	CursorBadgeMuted lipgloss.Style
	Border           lipgloss.Style
	RowLabels        [store.HeatmapSeverityRows]lipgloss.Style
	RowBuckets       [store.HeatmapSeverityRows]lipgloss.Style
	RowBucketsActive [store.HeatmapSeverityRows]lipgloss.Style
	ServiceLabels    []lipgloss.Style
	ServiceBuckets   []lipgloss.Style
	ServiceActive    []lipgloss.Style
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
		plainList := []lipgloss.Style{plain}
		return Styles{
			Surface:          plain,
			Empty:            plain,
			Axis:             plain,
			WindowTag:        plain,
			PausedTag:        plain,
			Divider:          plain,
			SummaryLabel:     plain,
			SummaryValue:     plain,
			SummaryHint:      plain,
			SummaryError:     plain,
			CursorHairline:   plain,
			CursorBadgeArrow: plain,
			CursorBadgeTime:  plain,
			CursorBadgeSep:   plain,
			CursorBadgeErr:   plain,
			CursorBadgeWarn:  plain,
			CursorBadgeMuted: plain,
			Border:           plain,
			RowLabels:        [store.HeatmapSeverityRows]lipgloss.Style{plain, plain, plain, plain},
			RowBuckets:       [store.HeatmapSeverityRows]lipgloss.Style{plain, plain, plain, plain},
			RowBucketsActive: [store.HeatmapSeverityRows]lipgloss.Style{plain, plain, plain, plain},
			ServiceLabels:    plainList,
			ServiceBuckets:   plainList,
			ServiceActive:    plainList,
		}
	}

	p := t.Palette
	onBase := func(fg color.Color) lipgloss.Style {
		return t.On(fg, p.BgBase)
	}

	svcPalette := t.ServicePalette()
	svcLabels := make([]lipgloss.Style, len(svcPalette))
	svcBuckets := make([]lipgloss.Style, len(svcPalette))
	svcActive := make([]lipgloss.Style, len(svcPalette))
	for i, c := range svcPalette {
		svcLabels[i] = onBase(c).Bold(true)
		svcBuckets[i] = onBase(c)
		svcActive[i] = onBase(c).Bold(true).Underline(true)
	}

	borderStyle := onBase(p.Separator)
	if t.Dialog != nil {
		borderStyle = t.Dialog.Border
	}

	return Styles{
		Surface:          t.Bg(p.BgBase),
		Empty:            onBase(p.FgMostSubtle),
		Axis:             onBase(p.FgMostSubtle),
		WindowTag:        onBase(p.FgMoreSubtle),
		PausedTag:        onBase(p.Warning).Bold(true),
		Divider:          onBase(p.Separator),
		SummaryLabel:     onBase(p.FgMoreSubtle),
		SummaryValue:     onBase(p.FgBase).Bold(true),
		SummaryHint:      onBase(p.FgMostSubtle),
		SummaryError:     onBase(p.Destructive),
		CursorHairline:   onBase(p.Primary),
		CursorBadgeArrow: onBase(p.Primary).Bold(true),
		CursorBadgeTime:  onBase(p.FgBase).Bold(true),
		CursorBadgeSep:   onBase(p.FgMostSubtle),
		CursorBadgeErr:   onBase(p.Destructive).Bold(true),
		CursorBadgeWarn:  onBase(p.Warning).Bold(true),
		CursorBadgeMuted: onBase(p.FgMostSubtle),
		Border:           borderStyle,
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
		RowBucketsActive: [store.HeatmapSeverityRows]lipgloss.Style{
			store.HeatmapRowError: onBase(p.Destructive).Bold(true).Underline(true),
			store.HeatmapRowWarn:  onBase(p.Warning).Bold(true).Underline(true),
			store.HeatmapRowInfo:  onBase(p.Info).Bold(true).Underline(true),
			store.HeatmapRowDebug: onBase(p.FgMoreSubtle).Bold(true).Underline(true),
		},
		ServiceLabels:  svcLabels,
		ServiceBuckets: svcBuckets,
		ServiceActive:  svcActive,
	}
}

// ServiceLabelStyle returns the deterministic label style for service name
// using theme.ServiceColorIndex over theme.ServicePalette().
func (s Styles) ServiceLabelStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(s.ServiceLabels))
	if idx < 0 {
		return s.SummaryLabel
	}
	return s.ServiceLabels[idx]
}

// ServiceBucketStyle returns the deterministic filled-cell style for service name.
func (s Styles) ServiceBucketStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(s.ServiceBuckets))
	if idx < 0 {
		return s.SummaryValue
	}
	return s.ServiceBuckets[idx]
}

// ServiceActiveStyle returns the deterministic highlighted scrub-column style for service name.
func (s Styles) ServiceActiveStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(s.ServiceActive))
	if idx < 0 {
		return s.CursorHairline
	}
	return s.ServiceActive[idx]
}
