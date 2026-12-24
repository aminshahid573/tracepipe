package inspector

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Styles defines the cached visual styles for the JSON inspector component.
// Every style carries an explicit theme background when NO_COLOR is inactive,
// and emits zero ANSI sequences when NO_COLOR is active.
type Styles struct {
	Surface lipgloss.Style

	MetaLabel    lipgloss.Style
	MetaValue    lipgloss.Style
	MetaSubtle   lipgloss.Style
	WarningBadge lipgloss.Style

	LevelDebug lipgloss.Style
	LevelInfo  lipgloss.Style
	LevelWarn  lipgloss.Style
	LevelError lipgloss.Style
	LevelOther lipgloss.Style

	JSONKey    lipgloss.Style
	JSONString lipgloss.Style
	JSONNumber lipgloss.Style
	JSONBool   lipgloss.Style
	JSONNull   lipgloss.Style
	JSONPunct  lipgloss.Style

	StackHeader lipgloss.Style
	StackFrame  lipgloss.Style
	RawText     lipgloss.Style
	Notice      lipgloss.Style

	Services []lipgloss.Style
	Traces   []lipgloss.Style
}

// DefaultStyles returns the default inspector styles for light or dark mode.
func DefaultStyles(isDark bool) Styles {
	return StylesFromTheme(theme.Default(isDark))
}

// StylesFromTheme builds cached inspector styles strictly from theme roles
// with zero inline hex colors.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		return Styles{
			Surface:      plain,
			MetaLabel:    plain,
			MetaValue:    plain,
			MetaSubtle:   plain,
			WarningBadge: plain,
			LevelDebug:   plain,
			LevelInfo:    plain,
			LevelWarn:    plain,
			LevelError:   plain,
			LevelOther:   plain,
			JSONKey:      plain,
			JSONString:   plain,
			JSONNumber:   plain,
			JSONBool:     plain,
			JSONNull:     plain,
			JSONPunct:    plain,
			StackHeader:  plain,
			StackFrame:   plain,
			RawText:      plain,
			Notice:       plain,
			Services:     []lipgloss.Style{plain},
			Traces:       []lipgloss.Style{plain},
		}
	}

	p := t.Palette
	onSurface := func(fg color.Color) lipgloss.Style {
		st := lipgloss.NewStyle().Background(p.BgBase)
		if fg != nil {
			st = st.Foreground(fg)
		}
		return st
	}

	svcPalette := t.ServicePalette()
	services := make([]lipgloss.Style, len(svcPalette))
	for i, c := range svcPalette {
		services[i] = onSurface(c)
	}
	tracePalette := t.TracePalette()
	traces := make([]lipgloss.Style, len(tracePalette))
	for i, c := range tracePalette {
		traces[i] = lipgloss.NewStyle().Foreground(c).Background(p.BgLessVisible)
	}

	return Styles{
		Surface: lipgloss.NewStyle().Background(p.BgBase),

		MetaLabel:    onSurface(p.FgMoreSubtle),
		MetaValue:    onSurface(p.FgBase),
		MetaSubtle:   onSurface(p.FgSubtle),
		WarningBadge: onSurface(p.Warning).Bold(true),

		LevelDebug: onSurface(p.FgMoreSubtle),
		LevelInfo:  onSurface(p.Info),
		LevelWarn:  onSurface(p.Warning).Bold(true),
		LevelError: onSurface(p.Destructive).Bold(true),
		LevelOther: onSurface(p.FgMostSubtle),

		JSONKey:    onSurface(p.Primary),
		JSONString: onSurface(p.Accent),
		JSONNumber: onSurface(p.Info),
		JSONBool:   onSurface(p.Keyword),
		JSONNull:   onSurface(p.FgMoreSubtle),
		JSONPunct:  onSurface(p.FgMoreSubtle),

		StackHeader: onSurface(p.Destructive).Bold(true),
		StackFrame:  onSurface(p.FgSubtle),
		RawText:     onSurface(p.FgBase),
		Notice:      onSurface(p.FgMoreSubtle),

		Services: services,
		Traces:   traces,
	}
}

// ServiceStyle returns the deterministic role style for a service name on the
// dialog surface.
func (s Styles) ServiceStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(s.Services))
	if idx < 0 {
		return s.MetaValue
	}
	return s.Services[idx]
}

// TraceStyle returns the deterministic badge style for a correlation ID.
func (s Styles) TraceStyle(id string) lipgloss.Style {
	idx := theme.TraceColorIndex(id, len(s.Traces))
	if idx < 0 {
		return s.MetaValue
	}
	return s.Traces[idx]
}

// LevelStyle returns the semantic style for lvl on the dialog surface.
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
