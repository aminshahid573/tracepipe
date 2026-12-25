package table

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

type rowCellStyles struct {
	gap         lipgloss.Style
	marker      lipgloss.Style
	time        lipgloss.Style
	trace       lipgloss.Style
	pinned      lipgloss.Style
	message     lipgloss.Style
	levelDebug  lipgloss.Style
	levelInfo   lipgloss.Style
	levelWarn   lipgloss.Style
	levelError  lipgloss.Style
	levelOther  lipgloss.Style
	deltaFast   lipgloss.Style
	deltaMedium lipgloss.Style
	deltaSlow   lipgloss.Style
	deltaNeg    lipgloss.Style
	services    []lipgloss.Style
	traces      []lipgloss.Style
}

func (r rowCellStyles) levelStyle(lvl parser.Level) lipgloss.Style {
	switch lvl {
	case parser.LevelDebug:
		return r.levelDebug
	case parser.LevelInfo:
		return r.levelInfo
	case parser.LevelWarn:
		return r.levelWarn
	case parser.LevelError:
		return r.levelError
	default:
		return r.levelOther
	}
}

func (r rowCellStyles) serviceStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(r.services))
	if idx < 0 {
		return r.gap
	}
	return r.services[idx]
}

func (r rowCellStyles) traceStyle(id string) lipgloss.Style {
	idx := theme.TraceColorIndex(id, len(r.traces))
	if idx < 0 {
		return r.trace
	}
	return r.traces[idx]
}

// Styles defines the visual styles for the virtualized log table.
type Styles struct {
	Header      lipgloss.Style
	Row         lipgloss.Style
	Blank       lipgloss.Style
	NormalBG    color.Color
	ZebraBG     color.Color
	SelectedBG  color.Color
	SelectedFG  color.Color
	Marker      lipgloss.Style
	Time        lipgloss.Style
	Trace       lipgloss.Style
	Pinned      lipgloss.Style
	Message     lipgloss.Style
	Truncated   lipgloss.Style
	Empty       lipgloss.Style
	LevelDebug  lipgloss.Style
	LevelInfo   lipgloss.Style
	LevelWarn   lipgloss.Style
	LevelError  lipgloss.Style
	LevelOther  lipgloss.Style
	DeltaFast   lipgloss.Style
	DeltaMedium lipgloss.Style
	DeltaSlow   lipgloss.Style
	DeltaNeg    lipgloss.Style
	Services    []lipgloss.Style
	Traces      []lipgloss.Style

	normalRow   rowCellStyles
	zebraRow    rowCellStyles
	selectedRow rowCellStyles
}

// DefaultStyles returns the default table styles using the rose-pine-dawn
// (light) and tracepipe-conduit (dark) palettes.
func DefaultStyles(isDark bool) Styles {
	return StylesFromTheme(theme.Default(isDark))
}

// StylesFromTheme builds cached table styles from t with zero inline hex
// colors. When t.IsNoColor() is true, all styles emit zero ANSI sequences.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		plainServices := []lipgloss.Style{plain}
		plainRow := rowCellStyles{
			gap:         plain,
			marker:      plain,
			time:        plain,
			trace:       plain,
			pinned:      plain,
			message:     plain,
			levelDebug:  plain,
			levelInfo:   plain,
			levelWarn:   plain,
			levelError:  plain,
			levelOther:  plain,
			deltaFast:   plain,
			deltaMedium: plain,
			deltaSlow:   plain,
			deltaNeg:    plain,
			services:    plainServices,
			traces:      plainServices,
		}
		return Styles{
			Header:      plain,
			Row:         plain,
			Blank:       plain,
			Marker:      plain,
			Time:        plain,
			Trace:       plain,
			Pinned:      plain,
			Message:     plain,
			Truncated:   plain,
			Empty:       plain,
			LevelDebug:  plain,
			LevelInfo:   plain,
			LevelWarn:   plain,
			LevelError:  plain,
			LevelOther:  plain,
			DeltaFast:   plain,
			DeltaMedium: plain,
			DeltaSlow:   plain,
			DeltaNeg:    plain,
			Services:    plainServices,
			Traces:      plainServices,
			normalRow:   plainRow,
			zebraRow:    plainRow,
			selectedRow: plainRow,
		}
	}

	p := t.Palette
	svcPalette := t.ServicePalette()
	services := make([]lipgloss.Style, len(svcPalette))
	for i, c := range svcPalette {
		services[i] = lipgloss.NewStyle().Foreground(c)
	}
	tracePalette := t.TracePalette()
	traces := make([]lipgloss.Style, len(tracePalette))
	for i, c := range tracePalette {
		traces[i] = lipgloss.NewStyle().Foreground(c).Background(p.BgLessVisible)
	}

	s := Styles{
		Header:      lipgloss.NewStyle().Bold(true).Foreground(p.FgSubtle).Background(p.BgLeastVisible),
		Row:         lipgloss.NewStyle().Foreground(p.FgBase).Background(p.BgBase),
		Blank:       lipgloss.NewStyle().Background(p.BgBase),
		NormalBG:    p.BgBase,
		ZebraBG:     p.BgLeastVisible,
		SelectedBG:  p.Primary,
		SelectedFG:  p.OnPrimary,
		Marker:      lipgloss.NewStyle().Bold(true).Foreground(p.Primary),
		Time:        lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		Trace:       lipgloss.NewStyle().Foreground(p.Accent),
		Pinned:      lipgloss.NewStyle().Foreground(p.FgSubtle),
		Message:     lipgloss.NewStyle().Foreground(p.FgBase),
		Truncated:   lipgloss.NewStyle().Foreground(p.Warning),
		Empty:       lipgloss.NewStyle().Foreground(p.FgMoreSubtle).Background(p.BgBase),
		LevelDebug:  lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		LevelInfo:   lipgloss.NewStyle().Foreground(p.Info),
		LevelWarn:   lipgloss.NewStyle().Bold(true).Foreground(p.Warning),
		LevelError:  lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		LevelOther:  lipgloss.NewStyle().Foreground(p.FgMostSubtle),
		DeltaFast:   lipgloss.NewStyle().Foreground(p.Success),
		DeltaMedium: lipgloss.NewStyle().Foreground(p.Warning),
		DeltaSlow:   lipgloss.NewStyle().Foreground(p.Destructive),
		DeltaNeg:    lipgloss.NewStyle().Foreground(p.FgMostSubtle),
		Services:    services,
		Traces:      traces,
	}

	s.normalRow = buildRowCellStyles(s, p.BgBase, nil)
	s.zebraRow = buildRowCellStyles(s, p.BgLeastVisible, nil)
	s.selectedRow = buildRowCellStyles(s, p.Primary, p.OnPrimary)
	return s
}

func buildRowCellStyles(s Styles, bg, fgOverride color.Color) rowCellStyles {
	apply := func(st lipgloss.Style) lipgloss.Style {
		if bg != nil {
			st = st.Background(bg)
		}
		if fgOverride != nil {
			st = st.Foreground(fgOverride)
		}
		return st
	}
	svcs := make([]lipgloss.Style, len(s.Services))
	for i, st := range s.Services {
		svcs[i] = apply(st)
	}
	traces := make([]lipgloss.Style, len(s.Traces))
	for i, st := range s.Traces {
		if fgOverride != nil {
			traces[i] = apply(st)
		} else {
			traces[i] = st
		}
	}
	return rowCellStyles{
		gap:         apply(s.Row),
		marker:      apply(s.Marker),
		time:        apply(s.Time),
		trace:       apply(s.Trace),
		pinned:      apply(s.Pinned),
		message:     apply(s.Message),
		levelDebug:  apply(s.LevelDebug),
		levelInfo:   apply(s.LevelInfo),
		levelWarn:   apply(s.LevelWarn),
		levelError:  apply(s.LevelError),
		levelOther:  apply(s.LevelOther),
		deltaFast:   apply(s.DeltaFast),
		deltaMedium: apply(s.DeltaMedium),
		deltaSlow:   apply(s.DeltaSlow),
		deltaNeg:    apply(s.DeltaNeg),
		services:    svcs,
		traces:      traces,
	}
}

// LevelStyle returns the semantic style for lvl.
func (s Styles) LevelStyle(lvl parser.Level) lipgloss.Style {
	switch lvl {
	case parser.LevelDebug:
		return s.LevelDebug
	case parser.LevelInfo:
		return s.LevelInfo
	case parser.LevelWarn:
		return s.LevelWarn
	case parser.LevelError:
		return s.LevelError
	default:
		return s.LevelOther
	}
}

// ServiceStyle returns a deterministic style for a service name.
func (s Styles) ServiceStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(s.Services))
	if idx < 0 {
		return s.Row
	}
	return s.Services[idx]
}

// TraceStyle returns the deterministic badge style for a correlation ID.
func (s Styles) TraceStyle(id string) lipgloss.Style {
	idx := theme.TraceColorIndex(id, len(s.Traces))
	if idx < 0 {
		return s.Trace
	}
	return s.Traces[idx]
}
