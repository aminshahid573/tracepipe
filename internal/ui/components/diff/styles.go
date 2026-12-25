package diff

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

type rowCellStyles struct {
	gap           lipgloss.Style
	marker        lipgloss.Style
	tree          lipgloss.Style
	label         lipgloss.Style
	statusSame    lipgloss.Style
	statusChanged lipgloss.Style
	statusOnlyA   lipgloss.Style
	statusOnlyB   lipgloss.Style
	dur           lipgloss.Style
	durMuted      lipgloss.Style
	durErr        lipgloss.Style
	deltaFaster   lipgloss.Style
	deltaSlower   lipgloss.Style
	deltaSevere   lipgloss.Style
	deltaNeutral  lipgloss.Style
	flagErrAdd    lipgloss.Style
	flagErrRes    lipgloss.Style
	flagErrBoth   lipgloss.Style
	flagAnomaly   lipgloss.Style
	services      []lipgloss.Style
}

func (r rowCellStyles) serviceStyle(name string) lipgloss.Style {
	idx := theme.ServiceColorIndex(name, len(r.services))
	if idx < 0 {
		return r.label
	}
	return r.services[idx]
}

// Styles holds precomputed, cached Lip Gloss styles for the two-trace diff view.
// Every style carries an explicit theme background when NO_COLOR is inactive,
// and emits zero ANSI sequences when NO_COLOR is active.
type Styles struct {
	Surface    lipgloss.Style
	Header     lipgloss.Style
	Blank      lipgloss.Style
	BannerInfo lipgloss.Style
	BannerWarn lipgloss.Style
	Empty      lipgloss.Style
	DetailVal  lipgloss.Style
	DetailErr  lipgloss.Style
	DetailGood lipgloss.Style
	DetailWarn lipgloss.Style
	Legend     lipgloss.Style

	normalRow   rowCellStyles
	zebraRow    rowCellStyles
	selectedRow rowCellStyles
}

// DefaultStyles returns diff styles for light or dark terminal mode.
func DefaultStyles(isDark bool) Styles {
	return StylesFromTheme(theme.Default(isDark))
}

// StylesFromTheme derives all diff styles strictly from theme roles with zero
// inline hex colors.
func StylesFromTheme(t theme.Theme) Styles {
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		plainServices := []lipgloss.Style{plain}
		plainRow := rowCellStyles{
			gap:           plain,
			marker:        plain,
			tree:          plain,
			label:         plain,
			statusSame:    plain,
			statusChanged: plain,
			statusOnlyA:   plain,
			statusOnlyB:   plain,
			dur:           plain,
			durMuted:      plain,
			durErr:        plain,
			deltaFaster:   plain,
			deltaSlower:   plain,
			deltaSevere:   plain,
			deltaNeutral:  plain,
			flagErrAdd:    plain,
			flagErrRes:    plain,
			flagErrBoth:   plain,
			flagAnomaly:   plain,
			services:      plainServices,
		}
		return Styles{
			Surface:     plain,
			Header:      plain,
			Blank:       plain,
			BannerInfo:  plain,
			BannerWarn:  plain,
			Empty:       plain,
			DetailVal:   plain,
			DetailErr:   plain,
			DetailGood:  plain,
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
			gap:           mk(p.FgBase),
			marker:        mk(p.Primary).Bold(true),
			tree:          mk(p.FgMostSubtle),
			label:         mk(p.FgBase),
			statusSame:    mk(p.FgMostSubtle),
			statusChanged: mk(p.Warning).Bold(true),
			statusOnlyA:   mk(p.WarningSubtle).Bold(true),
			statusOnlyB:   mk(p.Accent).Bold(true),
			dur:           mk(p.FgSubtle),
			durMuted:      mk(p.FgMostSubtle),
			durErr:        mk(p.Destructive).Bold(true),
			deltaFaster:   mk(p.Success).Bold(true),
			deltaSlower:   mk(p.Warning).Bold(true),
			deltaSevere:   mk(p.Destructive).Bold(true),
			deltaNeutral:  mk(p.FgMoreSubtle),
			flagErrAdd:    mk(p.Destructive).Bold(true),
			flagErrRes:    mk(p.Success).Bold(true),
			flagErrBoth:   mk(p.Destructive),
			flagAnomaly:   mk(p.WarningSubtle),
			services:      svcs,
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
		DetailVal:  onBase(p.FgBase),
		DetailErr:  onBase(p.Destructive).Bold(true),
		DetailGood: onBase(p.Success).Bold(true),
		DetailWarn: onBase(p.Warning),
		Legend:     onBase(p.FgMostSubtle),

		normalRow:   normalRow,
		zebraRow:    zebraRow,
		selectedRow: selectedRow,
	}
}
