package waterfall

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	markerWidth = 2 // "> " or "  "
	durColW     = 7 // "999.9ms"
	offsetColW  = 8 // "+999.9ms"

	barGlyphNormal = "━"
	barGlyphCrit   = "█"
	barGlyphErr    = "▓"
	pointGlyph     = "◆"
	trackGlyph     = " "
	trackTickGlyph = "·"
)

// RowLayout describes the exact vertical row indices of each section within the
// waterfall viewport (all 0-based relative to the top of the component).
type RowLayout struct {
	BannerCount   int
	RulerRow      int // -1 when hidden
	BodyStartRow  int
	BodyHeight    int
	ShowScrollbar bool
	ShowDetail    bool
	DetailRow     int // -1 when hidden
}

type internalLayout struct {
	bannerCount   int
	rulerY        int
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
		RulerRow:      l.rulerY,
		BodyStartRow:  l.bodyStartY,
		BodyHeight:    l.bodyH,
		ShowScrollbar: l.showScrollbar,
		ShowDetail:    l.showDetail,
		DetailRow:     l.detailY,
	}
}

func (m Model) computeLayout() internalLayout {
	if m.width <= 0 || m.height <= 0 {
		return internalLayout{rulerY: -1, detailY: -1}
	}

	if len(m.rows) == 0 {
		return internalLayout{
			rulerY:     0,
			bodyStartY: 1,
			bodyH:      max(0, m.height-1),
			detailY:    -1,
		}
	}

	rem := m.height
	// Reserve 1 line for the header/ruler row.
	rulerH := 1
	rem -= rulerH

	// Allocate diagnostic/missing-field banners while keeping at least 1 body row.
	bannerCount := 0
	for i := 0; i < len(m.banners) && rem > 1; i++ {
		bannerCount++
		rem--
	}

	// Reserve 2 lines at the bottom for the selected-span detail strip (section
	// rule + detail metadata) when there is room for at least 3 body rows.
	showDetail := false
	if rem >= 5 {
		showDetail = true
		rem -= 2
	}

	bodyH := rem
	if bodyH < 0 {
		bodyH = 0
	}

	rulerY := bannerCount
	bodyStartY := rulerY + 1
	detailY := -1
	if showDetail {
		detailY = bodyStartY + bodyH
	}

	showScrollbar := len(m.rows) > bodyH && bodyH > 0 && m.width >= 10

	return internalLayout{
		bannerCount:   bannerCount,
		rulerY:        rulerY,
		bodyStartY:    bodyStartY,
		bodyH:         bodyH,
		showScrollbar: showScrollbar,
		showDetail:    showDetail,
		detailY:       detailY,
	}
}

type colLayout struct {
	showMarker bool
	labelW     int
	barW       int
	durW       int
	offsetW    int
}

func computeColumns(width int, hasTimeline bool) colLayout {
	if width <= 0 {
		return colLayout{}
	}
	if width < 6 {
		return colLayout{labelW: width}
	}

	c := colLayout{
		showMarker: true,
	}
	rem := width - markerWidth

	// Arrival-order fallback (no timeline): dedicate width to label + optional duration.
	if !hasTimeline {
		if width >= 26 {
			c.durW = durColW
			rem -= durColW + 1
		}
		if rem < 0 {
			rem = 0
		}
		c.labelW = rem
		return c
	}

	// Timeline modes: marker | label | bar | dur | offset.
	if width >= 24 {
		c.durW = durColW
		rem -= durColW + 1
	}
	if width >= 62 {
		c.offsetW = offsetColW
		rem -= offsetColW + 1
	}

	if width >= 38 && rem >= 22 {
		// Reserve 1 cell gap between label and bar.
		avail := rem - 1
		barW := (avail * 44) / 100
		if barW < 10 {
			barW = 10
		}
		if barW > 76 {
			barW = 76
		}
		labelW := avail - barW
		if labelW < 12 {
			labelW = 12
			barW = avail - labelW
		}
		if barW >= 8 {
			c.barW = barW
			c.labelW = labelW
		} else {
			c.labelW = rem
		}
	} else {
		if rem < 0 {
			rem = 0
		}
		c.labelW = rem
	}

	return c
}

// View renders the waterfall view strictly from cached state.
func (m Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return m.PlainText()
	}

	lay := m.computeLayout()
	rowW := m.width
	if lay.showScrollbar {
		rowW = m.width - 1
	}

	hasTimeline := m.tr != nil && m.tr.HasTimeline
	cols := computeColumns(rowW, hasTimeline)

	lines := make([]string, 0, m.height)
	blankFull := m.styles.Blank.Render(strings.Repeat(" ", m.width))

	// 1. Optional diagnostic / missing-field banners.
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

	// 2. Column header + time ruler row.
	if lay.rulerY >= 0 {
		lines = append(lines, m.renderRulerRow(cols, rowW, lay.showScrollbar, hasTimeline))
	}

	// 3. Body rows (or empty state).
	if len(m.rows) == 0 {
		if lay.bodyH > 0 {
			empty := m.emptyText
			if empty == "" {
				empty = "No spans to display."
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
		spanIdx := m.offset + i
		var rowStr string
		if spanIdx >= 0 && spanIdx < len(m.rows) {
			selected := spanIdx == m.cursor
			zebra := !selected && (i%2 == 1)
			rowStr = m.renderSpanRow(cols, rowW, m.rows[spanIdx], selected, zebra, hasTimeline)
		} else {
			rowStr = blankRow
		}
		if lay.showScrollbar && i < len(sbCols) {
			rowStr += sbCols[i]
		}
		lines = append(lines, rowStr)
	}

	// 4. Optional selected-span detail strip (reusing overlays.RenderSectionRule).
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
	if m.tr == nil || len(m.rows) == 0 {
		if m.emptyText != "" {
			return m.emptyText
		}
		return "No spans to display."
	}

	var b strings.Builder
	if m.tr.Slow {
		fmt.Fprintf(&b, "Waterfall #%s (%d spans, mode:%s, [SLOW] >p95:%s)\n", sanitizeSingleLine(m.tr.ID), len(m.rows), m.mode.String(), FormatDuration(m.tr.SlowP95))
	} else {
		fmt.Fprintf(&b, "Waterfall #%s (%d spans, mode:%s)\n", sanitizeSingleLine(m.tr.ID), len(m.rows), m.mode.String())
	}
	for _, bn := range m.banners {
		b.WriteString(bn.text)
		b.WriteByte('\n')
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
		fmt.Fprintf(&b, "%s%s%s  %s  %s", mark, r.treePrefix, name, r.durText, r.offsetText)
		if r.flagsText != "" {
			b.WriteByte(' ')
			b.WriteString(r.flagsText)
		}
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func (m Model) renderRulerRow(cols colLayout, rowW int, hasScrollbar bool, hasTimeline bool) string {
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

	labelHdr := "SPAN"
	if m.mode == ModeArrivalList {
		labelHdr = "EVENT (arrival order)"
	} else if m.mode == ModeEventTimeline {
		labelHdr = "EVENT"
	}
	writeCol(labelHdr, cols.labelW, false)

	if cols.barW > 0 {
		var traceDur time.Duration
		if m.tr != nil {
			traceDur = m.tr.Duration
		}
		ruler := FormatTimeRuler(traceDur, hasTimeline, cols.barW)
		writeCol(ruler, cols.barW, false)
	}

	writeCol("DUR", cols.durW, true)
	writeCol("OFFSET", cols.offsetW, true)

	totalW := rowW
	if hasScrollbar {
		totalW++
	}
	return m.styles.Header.Render(padRightWithIcons(b.String(), totalW, m.theme.Icons))
}

func (m Model) renderSpanRow(
	cols colLayout,
	rowW int,
	r spanRow,
	selected bool,
	zebra bool,
	hasTimeline bool,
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

	// 1. Tree prefix + service + operation label + non-color status flags.
	if cols.labelW > 0 {
		writeGap()
		b.WriteString(renderLabelCell(rs, r, cols.labelW, m.theme.Icons))
	}

	// 2. Proportional timeline bar or point marker.
	if cols.barW > 0 {
		writeGap()
		b.WriteString(m.renderBarCell(rs, r, cols.barW, hasTimeline))
	}

	// 3. Duration column (right-aligned).
	if cols.durW > 0 {
		writeGap()
		durStyle := rs.dur
		if r.span.IsError {
			durStyle = rs.durErr
		} else if r.span.Critical {
			durStyle = rs.durCrit
		}
		b.WriteString(durStyle.Render(padLeftWithIcons(r.durText, cols.durW, m.theme.Icons)))
	}

	// 4. Start offset column (right-aligned).
	if cols.offsetW > 0 {
		writeGap()
		b.WriteString(rs.offset.Render(padLeftWithIcons(r.offsetText, cols.offsetW, m.theme.Icons)))
	}

	rowStr := b.String()
	if w := lipgloss.Width(rowStr); w < rowW {
		rowStr += rs.gap.Render(strings.Repeat(" ", rowW-w))
	}
	return rowStr
}

func renderLabelCell(rs rowCellStyles, r spanRow, width int, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}

	rem := width
	var b strings.Builder

	// Reserve trailing space for concise flags ("!", "*", "!*", "[orphan]", etc.)
	// when width allows so non-color status cues stay visible.
	flagStr := ""
	flagW := 0
	if r.flagsText != "" && width >= 10 {
		maxFlagW := width / 3
		if maxFlagW < 2 {
			maxFlagW = 2
		}
		cand := ic.Truncate(r.flagsText, maxFlagW)
		cw := lipgloss.Width(cand)
		if cw+1 < width {
			flagStr = cand
			flagW = cw + 1 // leading space + flag
		}
	}

	mainBudget := rem - flagW
	usedMain := 0

	// Tree connector prefix (shrink gracefully if deep nesting exceeds budget).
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

	// Service name with deterministic per-service color.
	if r.service != "" && usedMain < mainBudget {
		svcBudget := mainBudget - usedMain
		if r.label != "" && svcBudget > 10 {
			// Cap service badge so operation/message retains readable room.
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

	// Span operation / log message.
	if r.label != "" && usedMain < mainBudget {
		lblShown := ic.Truncate(r.label, mainBudget-usedMain)
		lw := lipgloss.Width(lblShown)
		if lw > 0 {
			b.WriteString(rs.label.Render(lblShown))
			usedMain += lw
		}
	}

	// Pad between main label and trailing flags.
	if usedMain < mainBudget {
		b.WriteString(rs.gap.Render(strings.Repeat(" ", mainBudget-usedMain)))
	}

	if flagStr != "" {
		b.WriteString(rs.gap.Render(" "))
		flagStyle := rs.flagAnomaly
		switch {
		case r.span.IsError:
			flagStyle = rs.flagErr
		case r.span.Critical:
			flagStyle = rs.flagCrit
		}
		b.WriteString(flagStyle.Render(flagStr))
	}

	return b.String()
}

func (m Model) renderBarCell(rs rowCellStyles, r spanRow, barW int, hasTimeline bool) string {
	if barW <= 0 {
		return ""
	}
	ic := m.theme.Icons
	if !hasTimeline || !r.span.HasTiming {
		return rs.track.Render(padRightWithIcons("--", barW, ic))
	}

	geom := ComputeBar(m.tr.Duration, r.span.Offset, r.span.Duration, r.span.HasTiming, r.span.IsPoint, barW)
	if !geom.Visible {
		return rs.track.Render(strings.Repeat(" ", barW))
	}

	// Determine midpoint guide column when bar is wide enough to aid visual alignment.
	midCol := -1
	if barW >= 16 && m.tr.Duration > 0 {
		midCol = barW / 2
	}

	tickGlyph := ic.TrackTick
	if tickGlyph == "" {
		tickGlyph = trackTickGlyph
	}

	renderTrackSpan := func(from, to int) string {
		if from >= to {
			return ""
		}
		if midCol < from || midCol >= to {
			return rs.track.Render(strings.Repeat(trackGlyph, to-from))
		}
		var tb strings.Builder
		if midCol > from {
			tb.WriteString(rs.track.Render(strings.Repeat(trackGlyph, midCol-from)))
		}
		tb.WriteString(rs.trackTick.Render(tickGlyph))
		if to > midCol+1 {
			tb.WriteString(rs.track.Render(strings.Repeat(trackGlyph, to-midCol-1)))
		}
		return tb.String()
	}

	var b strings.Builder
	b.WriteString(renderTrackSpan(0, geom.StartCol))

	if geom.IsPoint {
		st := rs.point
		if r.span.IsError {
			st = rs.pointErr
		}
		ptGlyph := ic.Point
		if ptGlyph == "" {
			ptGlyph = pointGlyph
		}
		b.WriteString(st.Render(ptGlyph))
	} else {
		barLen := geom.EndCol - geom.StartCol
		var glyph string
		var st lipgloss.Style
		switch {
		case r.span.Critical && r.span.IsError:
			glyph = ic.BarCrit
			st = rs.barCritErr
		case r.span.Critical:
			glyph = ic.BarCrit
			st = rs.barCrit
		case r.span.IsError:
			glyph = ic.BarErr
			st = rs.barErr
		default:
			glyph = ic.BarNormal
			st = rs.serviceStyle(r.service)
		}
		b.WriteString(st.Render(strings.Repeat(glyph, barLen)))
	}

	b.WriteString(renderTrackSpan(geom.EndCol, barW))
	return b.String()
}

func (m Model) renderDetailSectionRule(width int) string {
	if width <= 0 {
		return ""
	}
	title := "Selected Span"
	if m.mode == ModeFull || m.mode == ModeFlatDuration {
		ic := m.theme.Icons
		legend := fmt.Sprintf("%s crit~  %s err  %s span  %s point", ic.BarCrit, ic.BarErr, ic.BarNormal, ic.Point)
		legendW := lipgloss.Width(legend)
		titleW := lipgloss.Width(title)
		if titleW+4+legendW <= width {
			ruleArea := width - legendW - 1
			return overlays.RenderSectionRule(m.theme, title, ruleArea) +
				m.styles.Surface.Render(" ") +
				m.styles.Legend.Render(legend)
		}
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
	r := m.rows[m.cursor]
	prefix := " "
	if width < 12 {
		prefix = ""
	}
	text := prefix + r.detailText
	st := m.styles.DetailVal
	switch {
	case r.span.IsError:
		st = m.styles.DetailErr
	case r.span.Critical:
		st = m.styles.DetailCrit
	}
	return st.Render(padRightWithIcons(text, width, m.theme.Icons))
}

func truncateWidth(s string, maxW int) string {
	return theme.UnicodeIcons().Truncate(s, maxW)
}

func padRight(s string, width int) string {
	return padRightWithIcons(s, width, theme.UnicodeIcons())
}

func padLeft(s string, width int) string {
	return padLeftWithIcons(s, width, theme.UnicodeIcons())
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
