package diff

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	markerWidth = 2 // "> " or "  "
	statusColW  = 1 // "=", "~", "-", "+"
	durColW     = 7 // "999.9ms"
	deltaColW   = 8 // "+999.9ms" / "only A" / "only B"

	severeDeltaThreshold = 500 * time.Millisecond
)

// RowLayout describes the exact vertical row indices of each section within
// the diff viewport (all 0-based relative to the top of the component).
type RowLayout struct {
	BannerCount   int
	HeaderRow     int // -1 when hidden
	BodyStartRow  int
	BodyHeight    int
	ShowScrollbar bool
	ShowDetail    bool
	DetailRow     int // -1 when hidden
}

type internalLayout struct {
	bannerCount   int
	headerY       int
	bodyStartY    int
	bodyH         int
	showScrollbar bool
	showDetail    bool
	detailY       int
}

// Layout returns the current component-relative vertical row layout.
func (m Model) Layout() RowLayout {
	l := m.computeLayout()
	return RowLayout{
		BannerCount:   l.bannerCount,
		HeaderRow:     l.headerY,
		BodyStartRow:  l.bodyStartY,
		BodyHeight:    l.bodyH,
		ShowScrollbar: l.showScrollbar,
		ShowDetail:    l.showDetail,
		DetailRow:     l.detailY,
	}
}

func (m Model) computeLayout() internalLayout {
	if m.width <= 0 || m.height <= 0 {
		return internalLayout{headerY: -1, detailY: -1}
	}

	rem := m.height
	headerH := 1
	rem -= headerH

	bannerCount := 0
	for i := 0; i < len(m.banners) && rem > 1; i++ {
		bannerCount++
		rem--
	}

	if len(m.rows) == 0 {
		headerY := bannerCount
		bodyStartY := headerY + 1
		return internalLayout{
			bannerCount: bannerCount,
			headerY:     headerY,
			bodyStartY:  bodyStartY,
			bodyH:       max(0, rem),
			detailY:     -1,
		}
	}

	showDetail := false
	if rem >= 5 {
		showDetail = true
		rem -= 2
	}

	bodyH := rem
	if bodyH < 0 {
		bodyH = 0
	}

	headerY := bannerCount
	bodyStartY := headerY + 1
	detailY := -1
	if showDetail {
		detailY = bodyStartY + bodyH
	}

	showScrollbar := len(m.rows) > bodyH && bodyH > 0 && m.width >= 10
	return internalLayout{
		bannerCount:   bannerCount,
		headerY:       headerY,
		bodyStartY:    bodyStartY,
		bodyH:         bodyH,
		showScrollbar: showScrollbar,
		showDetail:    showDetail,
		detailY:       detailY,
	}
}

type colLayout struct {
	showMarker bool
	statusW    int
	labelW     int
	durAW      int
	durBW      int
	deltaW     int
}

func computeColumns(width int) colLayout {
	if width <= 0 {
		return colLayout{}
	}
	if width < 10 {
		return colLayout{labelW: width}
	}

	c := colLayout{
		showMarker: true,
		statusW:    statusColW,
	}
	rem := width - markerWidth - statusColW - 1 // marker + status + gap after status

	if width >= 30 {
		c.deltaW = deltaColW
		rem -= deltaColW + 1
	}
	if width >= 54 {
		c.durAW = durColW
		c.durBW = durColW
		rem -= (durColW + 1) * 2
	}
	if rem < 1 {
		rem = 1
	}
	c.labelW = rem
	return c
}

// View renders the aligned two-trace diff view strictly from cached state.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return m.PlainText()
	}

	lay := m.computeLayout()
	rowW := m.width
	if lay.showScrollbar {
		rowW = m.width - 1
	}
	cols := computeColumns(rowW)

	lines := make([]string, 0, m.height)
	blankFull := m.styles.Blank.Render(strings.Repeat(" ", m.width))

	// 1. Optional diagnostic banners (evicted/missing traces, slow flags, anomalies).
	for i := 0; i < lay.bannerCount; i++ {
		b := m.banners[i]
		st := m.styles.BannerInfo
		if b.warn {
			st = m.styles.BannerWarn
		}
		prefix := " "
		if m.width < 12 {
			prefix = ""
		}
		lines = append(lines, st.Render(padRightWithIcons(prefix+b.text, m.width, m.theme.Icons)))
	}

	// 2. Column header row.
	if lay.headerY >= 0 {
		lines = append(lines, m.renderHeaderRow(cols, rowW, lay.showScrollbar))
	}

	// 3. Body rows (or empty state).
	if len(m.rows) == 0 {
		if lay.bodyH > 0 {
			empty := m.emptyText
			if empty == "" {
				empty = "No spans to compare."
			}
			lines = append(lines, m.styles.Empty.Render(padRightWithIcons(empty, m.width, m.theme.Icons)))
			for i := 1; i < lay.bodyH; i++ {
				lines = append(lines, blankFull)
			}
		}
		for len(lines) < m.height {
			lines = append(lines, blankFull)
		}
		return strings.Join(lines[:m.height], "\n")
	}

	var sbCols []string
	if lay.showScrollbar {
		sbCols = overlays.RenderScrollbarColumn(m.theme, lay.bodyH, len(m.rows), lay.bodyH, m.offset)
	}
	blankRow := m.styles.Blank.Render(strings.Repeat(" ", rowW))

	for i := 0; i < lay.bodyH; i++ {
		idx := m.offset + i
		var rowStr string
		if idx >= 0 && idx < len(m.rows) {
			selected := idx == m.cursor
			zebra := !selected && (i%2 == 1)
			rowStr = m.renderDiffRow(cols, rowW, m.rows[idx], selected, zebra)
		} else {
			rowStr = blankRow
		}
		if lay.showScrollbar && i < len(sbCols) {
			rowStr += sbCols[i]
		}
		lines = append(lines, rowStr)
	}

	// 4. Optional selected-row detail strip.
	if lay.showDetail {
		lines = append(lines, m.renderDetailSectionRule(m.width))
		lines = append(lines, m.renderDetailLine(m.width))
	}

	for len(lines) < m.height {
		lines = append(lines, blankFull)
	}
	return strings.Join(lines[:m.height], "\n")
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (m Model) PlainText() string {
	var b strings.Builder
	if m.diff != nil {
		fmt.Fprintf(&b, "Diff #%s vs #%s (%d vs %d spans)\n",
			sanitizeSingleLine(m.diff.IDA),
			sanitizeSingleLine(m.diff.IDB),
			m.diff.SpanCountA,
			m.diff.SpanCountB,
		)
	}
	for _, bn := range m.banners {
		b.WriteString(bn.text)
		b.WriteByte('\n')
	}
	if len(m.rows) == 0 {
		if m.emptyText != "" {
			b.WriteString(m.emptyText)
		} else {
			b.WriteString("No spans to compare.")
		}
		return strings.TrimRight(b.String(), "\n")
	}
	for i, r := range m.rows {
		mark := "  "
		if i == m.cursor {
			mark = "> "
		}
		name := r.label
		if r.service != "" && name != "" {
			name = r.service + " " + name
		} else if r.service != "" {
			name = r.service
		}
		fmt.Fprintf(&b, "%s%s %s%s  A:%s  B:%s  %s", mark, r.statusText, r.treePrefix, name, r.durAText, r.durBText, r.deltaText)
		if r.flagsText != "" {
			b.WriteByte(' ')
			b.WriteString(r.flagsText)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) renderHeaderRow(cols colLayout, rowW int, hasScrollbar bool) string {
	var b strings.Builder
	if cols.showMarker {
		b.WriteString("  ")
	}

	needGap := false
	writeCol := func(text string, w int, rightAlign bool) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteByte(' ')
		}
		if rightAlign {
			b.WriteString(padLeftWithIcons(text, w, m.theme.Icons))
		} else {
			b.WriteString(padRightWithIcons(text, w, m.theme.Icons))
		}
		needGap = true
	}

	writeCol("S", cols.statusW, false)
	writeCol("SPAN", cols.labelW, false)
	writeCol("A", cols.durAW, true)
	writeCol("B", cols.durBW, true)
	writeCol("DELTA", cols.deltaW, true)

	totalW := rowW
	if hasScrollbar {
		totalW++
	}
	return m.styles.Header.Render(padRightWithIcons(b.String(), totalW, m.theme.Icons))
}

func (m Model) renderDiffRow(
	cols colLayout,
	rowW int,
	r diffRowView,
	selected bool,
	zebra bool,
) string {
	var rs rowCellStyles
	switch {
	case selected:
		rs = m.styles.selectedRow
	case zebra:
		rs = m.styles.zebraRow
	default:
		rs = m.styles.normalRow
	}

	var b strings.Builder
	if cols.showMarker {
		if selected {
			b.WriteString(rs.marker.Render("> "))
		} else {
			b.WriteString(rs.gap.Render("  "))
		}
	}

	needGap := false
	writeGap := func() {
		if needGap {
			b.WriteString(rs.gap.Render(" "))
		}
		needGap = true
	}

	// 1. Non-color diff status indicator (=, ~, -, +).
	if cols.statusW > 0 {
		writeGap()
		st := rs.statusSame
		switch r.row.Kind {
		case trace.DiffOnlyA:
			st = rs.statusOnlyA
		case trace.DiffOnlyB:
			st = rs.statusOnlyB
		default:
			if r.row.Changed() {
				st = rs.statusChanged
			}
		}
		b.WriteString(st.Render(padRightWithIcons(r.statusText, cols.statusW, m.theme.Icons)))
	}

	// 2. Tree prefix + service + label + error/anomaly flags.
	if cols.labelW > 0 {
		writeGap()
		b.WriteString(renderLabelCell(rs, r, cols.labelW, m.theme.Icons))
	}

	// 3. Trace A duration.
	if cols.durAW > 0 {
		writeGap()
		st := rs.dur
		switch {
		case r.row.SpanA == nil || !r.row.HasDurationA:
			st = rs.durMuted
		case r.row.ErrorA:
			st = rs.durErr
		}
		b.WriteString(st.Render(padLeftWithIcons(r.durAText, cols.durAW, m.theme.Icons)))
	}

	// 4. Trace B duration.
	if cols.durBW > 0 {
		writeGap()
		st := rs.dur
		switch {
		case r.row.SpanB == nil || !r.row.HasDurationB:
			st = rs.durMuted
		case r.row.ErrorB:
			st = rs.durErr
		}
		b.WriteString(st.Render(padLeftWithIcons(r.durBText, cols.durBW, m.theme.Icons)))
	}

	// 5. Delta / presence column.
	if cols.deltaW > 0 {
		writeGap()
		st := deltaCellStyle(rs, r.row)
		b.WriteString(st.Render(padLeftWithIcons(r.deltaText, cols.deltaW, m.theme.Icons)))
	}

	rowStr := b.String()
	if w := lipgloss.Width(rowStr); w < rowW {
		rowStr += rs.gap.Render(strings.Repeat(" ", rowW-w))
	}
	return rowStr
}

func deltaCellStyle(rs rowCellStyles, r trace.DiffRow) lipgloss.Style {
	switch r.Kind {
	case trace.DiffOnlyA:
		return rs.statusOnlyA
	case trace.DiffOnlyB:
		return rs.statusOnlyB
	default:
		if !r.HasDelta || r.Delta == 0 {
			return rs.deltaNeutral
		}
		if r.Delta < 0 {
			return rs.deltaFaster
		}
		if r.Delta > severeDeltaThreshold {
			return rs.deltaSevere
		}
		return rs.deltaSlower
	}
}

func renderLabelCell(rs rowCellStyles, r diffRowView, width int, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}

	var b strings.Builder

	flagStr := ""
	flagW := 0
	if r.flagsText != "" && width >= 12 {
		maxFlagW := width / 3
		if maxFlagW < 6 {
			maxFlagW = 6
		}
		cand := ic.Truncate(r.flagsText, maxFlagW)
		cw := lipgloss.Width(cand)
		if cw+1 < width {
			flagStr = cand
			flagW = cw + 1
		}
	}

	mainBudget := width - flagW
	usedMain := 0

	if r.treePrefix != "" && mainBudget > 0 {
		maxTree := mainBudget - 4
		if maxTree < 0 {
			maxTree = mainBudget
		}
		pref := r.treePrefix
		if lipgloss.Width(pref) > maxTree {
			pref = ic.Truncate(pref, maxTree)
		}
		pw := lipgloss.Width(pref)
		if pw > 0 {
			b.WriteString(rs.tree.Render(pref))
			usedMain += pw
		}
	}

	if r.service != "" && usedMain < mainBudget {
		svcBudget := mainBudget - usedMain
		if r.label != "" && svcBudget > 10 {
			capW := 14
			if svcBudget/2 < capW {
				capW = svcBudget / 2
			}
			if capW < 6 {
				capW = 6
			}
			svcBudget = capW
		}
		svcShown := ic.Truncate(r.service, svcBudget)
		sw := lipgloss.Width(svcShown)
		if sw > 0 {
			b.WriteString(rs.serviceStyle(r.service).Render(svcShown))
			usedMain += sw
			if r.label != "" && usedMain < mainBudget {
				b.WriteString(rs.gap.Render(" "))
				usedMain++
			}
		}
	}

	if r.label != "" && usedMain < mainBudget {
		lblShown := ic.Truncate(r.label, mainBudget-usedMain)
		lw := lipgloss.Width(lblShown)
		if lw > 0 {
			b.WriteString(rs.label.Render(lblShown))
			usedMain += lw
		}
	}

	if usedMain < mainBudget {
		b.WriteString(rs.gap.Render(strings.Repeat(" ", mainBudget-usedMain)))
	}

	if flagStr != "" {
		b.WriteString(rs.gap.Render(" "))
		flagStyle := rs.flagAnomaly
		switch r.row.ErrorChange {
		case trace.ErrorAdded:
			flagStyle = rs.flagErrAdd
		case trace.ErrorResolved:
			flagStyle = rs.flagErrRes
		case trace.ErrorBoth:
			flagStyle = rs.flagErrBoth
		}
		b.WriteString(flagStyle.Render(flagStr))
	}

	return b.String()
}

func (m Model) renderDetailSectionRule(width int) string {
	if width <= 0 {
		return ""
	}
	title := "Selected Diff"
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		r := m.rows[m.cursor].row
		if r.Kind == trace.DiffMatched {
			title = fmt.Sprintf("Selected Diff [inspect:%s]", m.side.String())
		} else if r.Kind == trace.DiffOnlyA {
			title = "Selected Diff [only A]"
		} else {
			title = "Selected Diff [only B]"
		}
	}

	legend := "+ only B  - only A  ~ changed  = same"
	legendW := lipgloss.Width(legend)
	titleW := lipgloss.Width(title)
	if titleW+4+legendW <= width {
		ruleArea := width - legendW - 1
		return overlays.RenderSectionRule(m.theme, title, ruleArea) +
			m.styles.Surface.Render(" ") +
			m.styles.Legend.Render(legend)
	}
	return overlays.RenderSectionRule(m.theme, title, width)
}

func (m Model) renderDetailLine(width int) string {
	if width <= 0 {
		return ""
	}
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return m.styles.Blank.Render(strings.Repeat(" ", width))
	}
	rv := m.rows[m.cursor]
	ic := m.theme.Icons
	sep := ic.Sep
	if sep == "" {
		sep = " | "
	}

	var parts []string
	switch rv.row.Kind {
	case trace.DiffOnlyA:
		parts = append(parts, rv.detailA)
	case trace.DiffOnlyB:
		parts = append(parts, rv.detailB)
	default:
		parts = append(parts, rv.detailA, rv.detailB)
		if rv.row.HasDelta {
			parts = append(parts, "delta:"+rv.deltaText)
		}
	}
	if rv.flagsText != "" {
		parts = append(parts, rv.flagsText)
	}

	prefix := " "
	if width < 12 {
		prefix = ""
	}
	text := prefix + strings.Join(parts, sep)
	st := m.styles.DetailVal
	switch {
	case rv.row.ErrorChange == trace.ErrorAdded || rv.row.ErrorChange == trace.ErrorBoth:
		st = m.styles.DetailErr
	case rv.row.ErrorChange == trace.ErrorResolved:
		st = m.styles.DetailGood
	case rv.row.HasDelta && rv.row.Delta > 0:
		st = m.styles.DetailWarn
	case rv.row.HasDelta && rv.row.Delta < 0:
		st = m.styles.DetailGood
	}
	return st.Render(padRightWithIcons(text, width, ic))
}

func padRightWithIcons(s string, width int, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}
	trimmed := ic.Truncate(s, width)
	w := lipgloss.Width(trimmed)
	if w >= width {
		return trimmed
	}
	return trimmed + strings.Repeat(" ", width-w)
}

func padLeftWithIcons(s string, width int, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}
	trimmed := ic.Truncate(s, width)
	w := lipgloss.Width(trimmed)
	if w >= width {
		return trimmed
	}
	return strings.Repeat(" ", width-w) + trimmed
}
