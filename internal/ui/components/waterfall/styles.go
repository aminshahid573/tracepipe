package waterfall

import (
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
	idx := theme.ServiceColorIndex(name, len(r.services))
	if idx < 0 {
		return r.label
	}
	return r.services[idx]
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
	transparent := t.IsTransparent()
	svcPalette := t.ServicePalette()

	buildRow := func(bg, fgOverride color.Color, keepBG bool) rowCellStyles {
		mk := func(fg color.Color) lipgloss.Style {
			resolvedFG := fg
			if fgOverride != nil {
				resolvedFG = fgOverride
			}
			if keepBG {
				st := lipgloss.NewStyle()
				if resolvedFG != nil {
					st = st.Foreground(resolvedFG)
				}
				if bg != nil {
					st = st.Background(bg)
				}
				return st
			}
			return t.On(resolvedFG, bg)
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
		return t.On(fg, p.BgBase)
	}

	var normalRow, zebraRow rowCellStyles
	if transparent {
		normalRow = buildRow(nil, nil, false)
		zebraRow = normalRow
	} else {
		normalRow = buildRow(p.BgBase, nil, false)
		zebraRow = buildRow(p.BgLeastVisible, nil, false)
	}
	selectedRow := buildRow(p.Primary, p.OnPrimary, true)

	return Styles{
		Surface:    t.Bg(p.BgBase),
		Header:     t.On(p.FgSubtle, p.BgLeastVisible).Bold(true),
		Blank:      t.Bg(p.BgBase),
		BannerInfo: t.On(p.FgSubtle, p.BgLeastVisible),
		BannerWarn: t.On(p.Warning, p.BgLeastVisible),
		Empty:      onBase(p.FgMoreSubtle),
		DetailMeta: onBase(p.FgMoreSubtle),
		DetailVal:  onBase(p.FgBase),
		DetailCrit: onBase(p.Warning).Bold(true),
		DetailErr:  onBase(p.Destructive).Bold(true),
		DetailWarn: onBase(p.WarningSubtle),
		Legend:     onBase(p.FgMostSubtle),

		normalRow:   normalRow,
		zebraRow:    zebraRow,
		selectedRow: selectedRow,
	}
}
