package table

import (
	"hash/fnv"
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

// Styles defines the visual styles for the virtualized log table.
type Styles struct {
	Header      lipgloss.Style
	Row         lipgloss.Style
	ZebraBG     color.Color
	SelectedBG  color.Color
	Marker      lipgloss.Style
	Time        lipgloss.Style
	Trace       lipgloss.Style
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
}

// DefaultStyles returns the default restrained table styles adapted to a dark
// or light terminal background.
func DefaultStyles(isDark bool) Styles {
	ld := lipgloss.LightDark(isDark)

	headerFG := ld(lipgloss.Color("#4c4f69"), lipgloss.Color("#bac2de"))
	headerBG := ld(lipgloss.Color("#e6e9ef"), lipgloss.Color("#1e1e2e"))
	textFG := ld(lipgloss.Color("#4c4f69"), lipgloss.Color("#cdd6f4"))
	mutedFG := ld(lipgloss.Color("#6c6f85"), lipgloss.Color("#7f849c"))
	timeFG := ld(lipgloss.Color("#5c5f77"), lipgloss.Color("#a6adc8"))
	traceFG := ld(lipgloss.Color("#7287fd"), lipgloss.Color("#b4befe"))
	markerFG := ld(lipgloss.Color("#1e66f5"), lipgloss.Color("#89b4fa"))

	slate := ld(lipgloss.Color("#6c6f85"), lipgloss.Color("#9399b2"))
	sky := ld(lipgloss.Color("#04a5e5"), lipgloss.Color("#89dceb"))
	amber := ld(lipgloss.Color("#df8e1d"), lipgloss.Color("#f9e2af"))
	rose := ld(lipgloss.Color("#d20f39"), lipgloss.Color("#f38ba8"))
	teal := ld(lipgloss.Color("#179299"), lipgloss.Color("#94e2d5"))

	svcPalette := []color.Color{
		ld(lipgloss.Color("#1e66f5"), lipgloss.Color("#89b4fa")), // blue
		ld(lipgloss.Color("#179299"), lipgloss.Color("#94e2d5")), // teal
		ld(lipgloss.Color("#40a02b"), lipgloss.Color("#a6e3a1")), // green
		ld(lipgloss.Color("#fe640b"), lipgloss.Color("#fab387")), // peach
		ld(lipgloss.Color("#8839ef"), lipgloss.Color("#cba6f7")), // mauve
		ld(lipgloss.Color("#209fb5"), lipgloss.Color("#74c7ec")), // sapphire
		ld(lipgloss.Color("#dd7878"), lipgloss.Color("#f2cdcd")), // flamingo
		ld(lipgloss.Color("#df8e1d"), lipgloss.Color("#f9e2af")), // yellow
	}
	services := make([]lipgloss.Style, len(svcPalette))
	for i, c := range svcPalette {
		services[i] = lipgloss.NewStyle().Foreground(c)
	}

	return Styles{
		Header:      lipgloss.NewStyle().Bold(true).Foreground(headerFG).Background(headerBG),
		Row:         lipgloss.NewStyle().Foreground(textFG),
		ZebraBG:     ld(lipgloss.Color("#eff1f5"), lipgloss.Color("#24273a")),
		SelectedBG:  ld(lipgloss.Color("#ccd0da"), lipgloss.Color("#313244")),
		Marker:      lipgloss.NewStyle().Bold(true).Foreground(markerFG),
		Time:        lipgloss.NewStyle().Foreground(timeFG),
		Trace:       lipgloss.NewStyle().Foreground(traceFG),
		Message:     lipgloss.NewStyle().Foreground(textFG),
		Truncated:   lipgloss.NewStyle().Foreground(amber),
		Empty:       lipgloss.NewStyle().Foreground(mutedFG),
		LevelDebug:  lipgloss.NewStyle().Foreground(slate),
		LevelInfo:   lipgloss.NewStyle().Foreground(sky),
		LevelWarn:   lipgloss.NewStyle().Bold(true).Foreground(amber),
		LevelError:  lipgloss.NewStyle().Bold(true).Foreground(rose),
		LevelOther:  lipgloss.NewStyle().Foreground(mutedFG),
		DeltaFast:   lipgloss.NewStyle().Foreground(teal),
		DeltaMedium: lipgloss.NewStyle().Foreground(amber),
		DeltaSlow:   lipgloss.NewStyle().Foreground(rose),
		DeltaNeg:    lipgloss.NewStyle().Foreground(mutedFG),
		Services:    services,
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
	if name == "" || len(s.Services) == 0 {
		return s.Row
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return s.Services[int(h.Sum32())%len(s.Services)]
}
