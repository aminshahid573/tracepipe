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
	NormalBG    color.Color
	ZebraBG     color.Color
	SelectedBG  color.Color
	SelectedFG  color.Color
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

// DefaultStyles returns the default table styles using the rose-pine-dawn
// (light) and charmtone-panther (dark) palettes.
func DefaultStyles(isDark bool) Styles {
	ld := lipgloss.LightDark(isDark)

	primary := ld(lipgloss.Color("#907AA9"), lipgloss.Color("#6B50FF"))
	secondary := ld(lipgloss.Color("#D7827E"), lipgloss.Color("#FF60FF"))
	accent := ld(lipgloss.Color("#56949F"), lipgloss.Color("#68FFD6"))
	keyword := ld(lipgloss.Color("#B4637A"), lipgloss.Color("#F947E3"))
	fgBase := ld(lipgloss.Color("#464261"), lipgloss.Color("#ECEBF0"))
	fgSubtle := ld(lipgloss.Color("#575279"), lipgloss.Color("#BFBCC8"))
	fgMoreSubtle := ld(lipgloss.Color("#797593"), lipgloss.Color("#858392"))
	fgMostSubtle := ld(lipgloss.Color("#9893A5"), lipgloss.Color("#605F6B"))
	bgBase := ld(lipgloss.Color("#FAF4ED"), lipgloss.Color("#201F26"))
	bgLeastVisible := ld(lipgloss.Color("#F2E9E1"), lipgloss.Color("#2D2C36"))
	onPrimary := ld(lipgloss.Color("#161219"), lipgloss.Color("#FFFAF1"))
	destructive := ld(lipgloss.Color("#B4637A"), lipgloss.Color("#FF577D"))
	warning := ld(lipgloss.Color("#EA9D34"), lipgloss.Color("#F5EF34"))
	success := ld(lipgloss.Color("#286983"), lipgloss.Color("#00FFB2"))
	info := ld(lipgloss.Color("#286983"), lipgloss.Color("#00A4FF"))

	svcPalette := []color.Color{
		primary,
		accent,
		secondary,
		keyword,
		info,
		success,
		warning,
	}
	services := make([]lipgloss.Style, len(svcPalette))
	for i, c := range svcPalette {
		services[i] = lipgloss.NewStyle().Foreground(c)
	}

	return Styles{
		Header:      lipgloss.NewStyle().Bold(true).Foreground(fgSubtle).Background(bgLeastVisible),
		Row:         lipgloss.NewStyle().Foreground(fgBase).Background(bgBase),
		NormalBG:    bgBase,
		ZebraBG:     bgLeastVisible,
		SelectedBG:  primary,
		SelectedFG:  onPrimary,
		Marker:      lipgloss.NewStyle().Bold(true).Foreground(primary),
		Time:        lipgloss.NewStyle().Foreground(fgMoreSubtle),
		Trace:       lipgloss.NewStyle().Foreground(accent),
		Message:     lipgloss.NewStyle().Foreground(fgBase),
		Truncated:   lipgloss.NewStyle().Foreground(warning),
		Empty:       lipgloss.NewStyle().Foreground(fgMoreSubtle).Background(bgBase),
		LevelDebug:  lipgloss.NewStyle().Foreground(fgMoreSubtle),
		LevelInfo:   lipgloss.NewStyle().Foreground(info),
		LevelWarn:   lipgloss.NewStyle().Bold(true).Foreground(warning),
		LevelError:  lipgloss.NewStyle().Bold(true).Foreground(destructive),
		LevelOther:  lipgloss.NewStyle().Foreground(fgMostSubtle),
		DeltaFast:   lipgloss.NewStyle().Foreground(success),
		DeltaMedium: lipgloss.NewStyle().Foreground(warning),
		DeltaSlow:   lipgloss.NewStyle().Foreground(destructive),
		DeltaNeg:    lipgloss.NewStyle().Foreground(fgMostSubtle),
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
