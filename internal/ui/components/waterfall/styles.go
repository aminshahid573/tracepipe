package waterfall

import (
	"hash/fnv"
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

type rowCellStyles struct {
	gap         lipgloss.Style
	marker      lipgloss.Style
	tree        lipgloss.Style
	label       lipgloss.Style
	barCrit     lipgloss.Style
	barErr      lipgloss.Style
	barCritErr  lipgloss.Style
	point       lipgloss.Style
	pointErr    lipgloss.Style
	track       lipgloss.Style
	trackTick   lipgloss.Style
	dur         lipgloss.Style
	durCrit     lipgloss.Style
	durErr      lipgloss.Style
	offset      lipgloss.Style
	flagCrit    lipgloss.Style
	flagErr     lipgloss.Style
	flagAnomaly lipgloss.Style
	services    []lipgloss.Style
}

func (r rowCellStyles) serviceStyle(name string) lipgloss.Style {
	if name == "" || len(r.services) == 0 {
		return r.label
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return r.services[int(h.Sum32())%len(r.services)]
}

// Styles holds precomputed, cached Lip Gloss styles for the waterfall view.
// Every style carries an explicit theme background when NO_COLOR is inactive,
// and emits zero ANSI sequences when NO_COLOR is active.
type Styles struct {
	Surface    lipgloss.Style
	Header     lipgloss.Style
	Blank      lipgloss.Style
	BannerInfo lipgloss.Style
	BannerWarn lipgloss.Style
	Empty      lipgloss.Style
	DetailMeta lipgloss.Style
	DetailVal  lipgloss.Style
	DetailCrit lipgloss.Style
	DetailErr  lipgloss.Style
	DetailWarn lipgloss.Style
	Legend     lipgloss.Style

	normalRow   rowCellStyles
	zebraRow    rowCellStyles
	selectedRow rowCellStyles
}

// DefaultStyles returns waterfall styles for light or dark terminal mode.
func DefaultStyles(isDark bool) Styles {
	return StylesFromTheme(theme.Default(isDark))
}

// StylesFromTheme derives all waterfall styles strictly from theme roles with
// zero inline hex colors.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		plainServices := []lipgloss.Style{plain}
		plainRow := rowCellStyles{
			gap:         plain,
			marker:      plain,
			tree:        plain,
			label:       plain,
			barCrit:     plain,
			barErr:      plain,
			barCritErr:  plain,
			point:       plain,
			pointErr:    plain,
			track:       plain,
			trackTick:   plain,
			dur:         plain,
			durCrit:     plain,
			durErr:      plain,
			offset:      plain,
			flagCrit:    plain,
			flagErr:     plain,
			flagAnomaly: plain,
			services:    plainServices,
		}
		return Styles{
			Surface:     plain,
			Header:      plain,
			Blank:       plain,
			BannerInfo:  plain,
			BannerWarn:  plain,
			Empty:       plain,
			DetailMeta:  plain,
			DetailVal:   plain,
			DetailCrit:  plain,
			DetailErr:   plain,
			DetailWarn:  plain,
			Legend:      plain,
			normalRow:   plainRow,
			zebraRow:    plainRow,
			selectedRow: plainRow,
		}
	}

	p := t.Palette
	svcPalette := []color.Color{
		p.Primary,
		p.Accent,
		p.Secondary,
		p.Keyword,
		p.Info,
		p.Success,
		p.Warning,
	}

	buildRow := func(bg, fgOverride color.Color) rowCellStyles {
		mk := func(fg color.Color) lipgloss.Style {
			st := lipgloss.NewStyle()
			if bg != nil {
				st = st.Background(bg)
			}
			if fgOverride != nil {
				st = st.Foreground(fgOverride)
			} else if fg != nil {
				st = st.Foreground(fg)
			}
			return st
		}

		svcs := make([]lipgloss.Style, len(svcPalette))
		for i, c := range svcPalette {
			svcs[i] = mk(c)
		}

		return rowCellStyles{
			gap:         mk(p.FgBase),
			marker:      mk(p.Primary).Bold(true),
			tree:        mk(p.FgMostSubtle),
			label:       mk(p.FgBase),
			barCrit:     mk(p.Warning).Bold(true),
			barErr:      mk(p.Destructive).Bold(true),
			barCritErr:  mk(p.Destructive).Bold(true),
			point:       mk(p.Accent).Bold(true),
			pointErr:    mk(p.Destructive).Bold(true),
			track:       mk(p.Separator),
			trackTick:   mk(p.FgMostSubtle),
			dur:         mk(p.FgSubtle),
			durCrit:     mk(p.Warning).Bold(true),
			durErr:      mk(p.Destructive).Bold(true),
			offset:      mk(p.FgMoreSubtle),
			flagCrit:    mk(p.Warning).Bold(true),
			flagErr:     mk(p.Destructive).Bold(true),
			flagAnomaly: mk(p.WarningSubtle),
			services:    svcs,
		}
	}

	onBase := func(fg color.Color) lipgloss.Style {
		st := lipgloss.NewStyle().Background(p.BgBase)
		if fg != nil {
			st = st.Foreground(fg)
		}
		return st
	}

	return Styles{
		Surface:    lipgloss.NewStyle().Background(p.BgBase),
		Header:     lipgloss.NewStyle().Bold(true).Foreground(p.FgSubtle).Background(p.BgLeastVisible),
		Blank:      lipgloss.NewStyle().Background(p.BgBase),
		BannerInfo: lipgloss.NewStyle().Foreground(p.FgSubtle).Background(p.BgLeastVisible),
		BannerWarn: lipgloss.NewStyle().Foreground(p.Warning).Background(p.BgLeastVisible),
		Empty:      onBase(p.FgMoreSubtle),
		DetailMeta: onBase(p.FgMoreSubtle),
		DetailVal:  onBase(p.FgBase),
		DetailCrit: onBase(p.Warning).Bold(true),
		DetailErr:  onBase(p.Destructive).Bold(true),
		DetailWarn: onBase(p.WarningSubtle),
		Legend:     onBase(p.FgMostSubtle),

		normalRow:   buildRow(p.BgBase, nil),
		zebraRow:    buildRow(p.BgLeastVisible, nil),
		selectedRow: buildRow(p.Primary, p.OnPrimary),
	}
}
