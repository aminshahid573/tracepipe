package heatmap

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	minSummaryBodyWidth = 94 // 69 left + 3 divider + 22 summary (fits 100-col terminal)
	minSummaryLeftWidth = 69 // 60 buckets + 9 cols (8-char service label + 1-space gap)
	minSummaryPaneWidth = 22
	maxSummaryPaneWidth = 42
	dividerWidth        = 3 // " │ " or " | "
	maxBucketColW       = 4
)

var (
	zeroStyles   Styles
	defaultNames = [store.HeatmapSeverityRows]string{"ERR", "WRN", "INF", "DBG"}
)

func (m *Model) rebuild() {
	m.cacheValid = true
	m.gridStartX = 0
	m.gridBucketCols = 0
	m.gridW = 0
	m.gridStartY = 0
	m.gridEndY = 0
	m.showSummary = false
	m.summaryStartX = 0
	m.summaryEndX = 0
	m.explainHintY = -1

	if m.width <= 0 {
		m.rendered = ""
		m.plain = ""
		return
	}

	st := m.styles
	if st == nil {
		st = &zeroStyles
	}

	ic := m.theme.Icons
	if ic.HeatmapEmpty == "" {
		ic = theme.UnicodeIcons()
	}
	if ic.HeatmapCursor == "" {
		if m.theme.IsASCII() {
			ic.HeatmapCursor = "v"
		} else {
			ic.HeatmapCursor = "▼"
		}
	}

	lay := overlays.ComputeCardLayout(m.width, CardHeight)
	if lay.BodyW <= 0 || lay.BodyH <= 0 {
		m.rendered = ""
		m.plain = ""
		return
	}

	bodyW := lay.BodyW
	showSummary := !m.hideSummary && lay.Bordered && bodyW >= minSummaryBodyWidth
	summaryW := 0
	leftW := bodyW
	if showSummary {
		summaryW = (bodyW * 22) / 100
		if summaryW < minSummaryPaneWidth {
			summaryW = minSummaryPaneWidth
		}
		if summaryW > maxSummaryPaneWidth {
			summaryW = maxSummaryPaneWidth
		}
		// Keep at least 60 grid columns plus service label room on the left.
		if bodyW-dividerWidth-summaryW < minSummaryLeftWidth {
			summaryW = bodyW - dividerWidth - minSummaryLeftWidth
		}
		if summaryW < minSummaryPaneWidth {
			showSummary = false
			summaryW = 0
		} else {
			leftW = bodyW - dividerWidth - summaryW
		}
	}
	m.showSummary = showSummary

	mode := m.snapshot.EffectiveMode()
	res := m.snapshot.EffectiveResolution()

	labelGap := "  "
	if leftW < 16 {
		labelGap = " "
	}
	labelTextW := 3
	if mode == store.HeatmapModeService {
		switch {
		case leftW >= 133:
			labelTextW = 11
		case leftW >= 73:
			labelTextW = 11
		default:
			labelTextW = 8
			if leftW < 32 {
				labelTextW = 6
			}
			labelGap = " "
		}
	}
	labelW := labelTextW + len(labelGap)
	availGridW := leftW - labelW
	if availGridW < 0 {
		availGridW = 0
	}

	bucketCols := availGridW
	gridW := availGridW
	if availGridW >= store.HeatmapBuckets {
		bucketCols = store.HeatmapBuckets
		maxGridW := store.HeatmapBuckets * maxBucketColW
		if gridW > maxGridW {
			gridW = maxGridW
		}
	}

	borderLeft := 0
	if lay.Bordered {
		borderLeft = 1
	}
	m.gridStartX = borderLeft + lay.FramePadX + labelW
	m.gridBucketCols = bucketCols
	m.gridW = gridW
	m.gridStartY = borderLeft
	m.gridEndY = borderLeft + lay.BodyH - 1
	if showSummary {
		m.summaryStartX = borderLeft + lay.FramePadX + leftW + dividerWidth
		m.summaryEndX = m.summaryStartX + summaryW
		m.explainHintY = borderLeft + 3
	}

	activeCol := -1
	if m.selectedBucket >= 0 && m.selectedBucket < store.HeatmapBuckets && bucketCols > 0 {
		if bucketCols == store.HeatmapBuckets {
			activeCol = m.selectedBucket
		} else {
			activeCol = (m.selectedBucket * bucketCols) / store.HeatmapBuckets
			if activeCol >= bucketCols {
				activeCol = bucketCols - 1
			}
		}
	}

	var summaryLines [5]string
	var dividerStr string
	if showSummary {
		divGlyph := ic.ScrollTrack
		if divGlyph == "" {
			if m.theme.IsASCII() {
				divGlyph = "|"
			} else {
				divGlyph = "│"
			}
		}
		dividerStr = st.Surface.Render(" ") + st.Divider.Render(divGlyph) + st.Surface.Render(" ")
		summaryLines = m.renderBurstSummaryLines(summaryW, ic, st)
	}

	bodyLines := make([]string, 0, lay.BodyH)
	for rowIdx := 0; rowIdx < store.HeatmapSeverityRows && len(bodyLines) < lay.BodyH; rowIdx++ {
		var left string
		if mode == store.HeatmapModeService {
			left = m.renderServiceDataRow(rowIdx, labelTextW, labelGap, bucketCols, gridW, activeCol, ic, st)
		} else {
			left = renderDataRow(
				m.snapshot.Rows[rowIdx],
				defaultNames[rowIdx],
				labelTextW,
				labelGap,
				bucketCols,
				gridW,
				activeCol,
				ic,
				m.theme.IsASCII(),
				st.RowLabels[rowIdx],
				st.RowBuckets[rowIdx],
				st.RowBucketsActive[rowIdx],
				st.Empty,
				st.CursorHairline,
				st.Surface,
			)
		}
		if showSummary {
			left = padOrFitSurface(left, leftW, st.Surface)
			bodyLines = append(bodyLines, left+dividerStr+summaryLines[rowIdx])
		} else {
			bodyLines = append(bodyLines, left)
		}
	}

	pausedOnAxis := false
	if len(bodyLines) < lay.BodyH {
		var axisLeft string
		axisLeft, pausedOnAxis = renderTimeAxisRow(
			res,
			labelTextW,
			labelGap,
			gridW,
			leftW,
			m.paused && !showSummary,
			st,
		)
		if showSummary {
			axisLeft = padOrFitSurface(axisLeft, leftW, st.Surface)
			bodyLines = append(bodyLines, axisLeft+dividerStr+summaryLines[4])
		} else {
			bodyLines = append(bodyLines, axisLeft)
		}
	}

	content, _, _, _ := overlays.RenderDialog(m.theme, lay, overlays.DialogSpec{
		OmitTitle: true,
		BodyLines: bodyLines,
	})

	showTopPaused := m.paused && !showSummary && !pausedOnAxis
	if lay.Bordered && (activeCol >= 0 || showTopPaused) {
		lines := strings.Split(content, "\n")
		if len(lines) > 0 {
			targetX := -1
			if activeCol >= 0 {
				targetX = m.gridStartX + m.bucketOffset(activeCol)
			}
			lines[0] = m.renderTopBorder(lay.BoxW, targetX, showTopPaused, ic, st)
			content = strings.Join(lines, "\n")
		}
	}

	m.rendered = content
	m.plain = ingest.StripControl(content)
}

func (m Model) renderServiceDataRow(
	rowIdx int,
	labelTextW int,
	labelGap string,
	bucketCols int,
	gridW int,
	activeCol int,
	ic theme.Icons,
	st *Styles,
) string {
	if rowIdx >= m.snapshot.ServiceRowCount {
		if rowIdx == 0 && m.snapshot.ServiceRowCount == 0 {
			return renderEmptyServiceRow("no services", labelTextW, labelGap, bucketCols, gridW, activeCol, ic, m.theme.IsASCII(), st)
		}
		return renderBlankDataRow(labelTextW, labelGap, bucketCols, gridW, activeCol, ic, m.theme.IsASCII(), st)
	}
	row := m.snapshot.ServiceRows[rowIdx]
	svcName := row.Label
	return renderDataRow(
		row,
		"",
		labelTextW,
		labelGap,
		bucketCols,
		gridW,
		activeCol,
		ic,
		m.theme.IsASCII(),
		st.ServiceLabelStyle(svcName),
		st.ServiceBucketStyle(svcName),
		st.ServiceActiveStyle(svcName),
		st.Empty,
		st.CursorHairline,
		st.Surface,
	)
}

func renderEmptyServiceRow(
	msg string,
	labelTextW int,
	labelGap string,
	bucketCols int,
	gridW int,
	activeCol int,
	ic theme.Icons,
	ascii bool,
	st *Styles,
) string {
	clean := ic.Truncate(msg, labelTextW)
	if pad := labelTextW - lipgloss.Width(clean); pad > 0 {
		clean += strings.Repeat(" ", pad)
	}
	var b strings.Builder
	b.WriteString(st.Empty.Render(clean))
	if labelGap != "" {
		b.WriteString(st.Surface.Render(labelGap))
	}
	writeEmptyGrid(&b, bucketCols, gridW, activeCol, ic, ascii, st.Empty, st.CursorHairline)
	return b.String()
}

func renderBlankDataRow(
	labelTextW int,
	labelGap string,
	bucketCols int,
	gridW int,
	activeCol int,
	ic theme.Icons,
	ascii bool,
	st *Styles,
) string {
	var b strings.Builder
	b.WriteString(st.Surface.Render(strings.Repeat(" ", labelTextW+len(labelGap))))
	writeEmptyGrid(&b, bucketCols, gridW, activeCol, ic, ascii, st.Empty, st.CursorHairline)
	return b.String()
}

func writeEmptyGrid(
	b *strings.Builder,
	bucketCols int,
	gridW int,
	activeCol int,
	ic theme.Icons,
	ascii bool,
	emptyStyle, cursorStyle lipgloss.Style,
) {
	if bucketCols <= 0 || gridW <= 0 {
		return
	}
	hairline := hairlineGlyph(ic, ascii)
	var buf strings.Builder
	flushEmpty := func() {
		if buf.Len() == 0 {
			return
		}
		b.WriteString(emptyStyle.Render(buf.String()))
		buf.Reset()
	}
	for i := 0; i < bucketCols; i++ {
		w := bucketColWidth(i, bucketCols, gridW)
		if w <= 0 {
			continue
		}
		if i == activeCol {
			flushEmpty()
			if w > 1 {
				b.WriteString(cursorStyle.Render(hairline + strings.Repeat(" ", w-1)))
			} else {
				b.WriteString(cursorStyle.Render(hairline))
			}
			continue
		}
		buf.WriteString(strings.Repeat(ic.HeatmapEmpty, w))
	}
	flushEmpty()
}

func hairlineGlyph(ic theme.Icons, ascii bool) string {
	if ascii {
		return "|"
	}
	if ic.ScrollTrack != "" {
		return ic.ScrollTrack
	}
	return "│"
}

func renderDataRow(
	row store.HeatmapRow,
	fallbackLabel string,
	labelTextW int,
	labelGap string,
	bucketCols int,
	gridW int,
	activeCol int,
	ic theme.Icons,
	ascii bool,
	labelStyle, bucketStyle, activeBucketStyle, emptyStyle, cursorStyle, surfaceStyle lipgloss.Style,
) string {
	lbl := row.Label
	if lbl == "" {
		lbl = fallbackLabel
	}
	lbl = sanitizeSingleLine(lbl)
	lbl = ic.Truncate(lbl, labelTextW)
	if pad := labelTextW - lipgloss.Width(lbl); pad > 0 {
		lbl += strings.Repeat(" ", pad)
	}

	var b strings.Builder
	b.WriteString(labelStyle.Render(lbl))
	if labelGap != "" {
		b.WriteString(surfaceStyle.Render(labelGap))
	}
	if bucketCols <= 0 || gridW <= 0 {
		return b.String()
	}

	// Resolve intensities either directly for 60 buckets or via per-row Bin
	// when rendered in a narrow standalone container (< 60 columns).
	var intensities [store.HeatmapBuckets]uint8
	if bucketCols == store.HeatmapBuckets {
		for i := 0; i < store.HeatmapBuckets; i++ {
			intensities[i] = row.Intensity(i)
		}
	} else {
		bins := row.Bin(bucketCols)
		for i := range bins {
			intensities[i] = bins[i].Intensity
		}
	}

	type runKind uint8
	const (
		runNone runKind = iota
		runEmpty
		runFilled
		runActiveEmpty
		runActiveFilled
	)

	hairline := hairlineGlyph(ic, ascii)
	var curKind runKind
	var runBuf strings.Builder
	flushRun := func() {
		if runBuf.Len() == 0 {
			return
		}
		switch curKind {
		case runEmpty:
			b.WriteString(emptyStyle.Render(runBuf.String()))
		case runFilled:
			b.WriteString(bucketStyle.Render(runBuf.String()))
		case runActiveEmpty:
			b.WriteString(cursorStyle.Render(runBuf.String()))
		case runActiveFilled:
			b.WriteString(activeBucketStyle.Render(runBuf.String()))
		}
		runBuf.Reset()
	}

	for i := 0; i < bucketCols; i++ {
		w := bucketColWidth(i, bucketCols, gridW)
		if w <= 0 {
			continue
		}
		lvl := intensities[i]
		var kind runKind
		var cell string
		if lvl == 0 {
			if i == activeCol {
				kind = runActiveEmpty
				if w > 1 {
					cell = hairline + strings.Repeat(" ", w-1)
				} else {
					cell = hairline
				}
			} else {
				kind = runEmpty
				cell = strings.Repeat(ic.HeatmapEmpty, w)
			}
		} else {
			if i == activeCol {
				kind = runActiveFilled
			} else {
				kind = runFilled
			}
			idx := int(lvl) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(ic.HeatmapLevels) {
				idx = len(ic.HeatmapLevels) - 1
			}
			cell = strings.Repeat(ic.HeatmapLevels[idx], w)
		}
		if kind != curKind {
			flushRun()
			curKind = kind
		}
		runBuf.WriteString(cell)
	}
	flushRun()

	return b.String()
}

func renderTimeAxisRow(
	res store.HeatmapResolution,
	labelTextW int,
	labelGap string,
	gridW int,
	rowW int,
	showPaused bool,
	st *Styles,
) (string, bool) {
	tag := "60s"
	if res == store.HeatmapResolution60m {
		tag = "60m"
	}
	tagText := tag
	if pad := labelTextW - len(tagText); pad > 0 {
		tagText += strings.Repeat(" ", pad)
	}

	var b strings.Builder
	b.WriteString(st.WindowTag.Render(tagText))
	if labelGap != "" {
		b.WriteString(st.Surface.Render(labelGap))
	}
	if gridW > 0 {
		axis := formatTimeAxis(gridW, res)
		b.WriteString(st.Axis.Render(axis))
	}
	pausedPlaced := false
	if showPaused {
		used := lipgloss.Width(tagText) + len(labelGap) + gridW
		const pausedText = "PAUSED"
		if rem := rowW - used; rem >= len(pausedText)+2 {
			b.WriteString(st.Surface.Render(strings.Repeat(" ", rem-len(pausedText))))
			b.WriteString(st.PausedTag.Render(pausedText))
			pausedPlaced = true
		}
	}
	return b.String(), pausedPlaced
}

func (m Model) renderBurstSummaryLines(width int, ic theme.Icons, st *Styles) [5]string {
	var out [5]string
	if width <= 0 {
		return out
	}

	res := m.snapshot.EffectiveResolution()
	unit := "/s"
	if res == store.HeatmapResolution60m {
		unit = "/m"
	}

	sep := " · "
	dash := "—"
	if m.theme.IsASCII() {
		sep = " . "
		dash = "-"
	}

	// Line 0: PEAK N/s (or PEAK N/m)
	peakVal := fmt.Sprintf("%d%s", m.snapshot.MaxColTotal, unit)
	line0 := st.SummaryLabel.Render("PEAK ") + st.SummaryValue.Render(ic.Truncate(peakVal, max(0, width-5)))
	out[0] = padOrFitSurface(line0, width, st.Surface)

	// Line 1: BURST <service> (N)
	var line1 string
	if m.snapshot.BurstService != "" {
		svcClean := sanitizeSingleLine(m.snapshot.BurstService)
		countSuffix := fmt.Sprintf(" (%d)", m.snapshot.BurstServiceCount)
		prefixW := len("BURST ")
		suffixW := len(countSuffix)
		maxSvcW := width - prefixW - suffixW
		if maxSvcW < 1 {
			plain := ic.Truncate("BURST "+svcClean+countSuffix, width)
			line1 = st.SummaryLabel.Render(plain)
		} else {
			svcTrunc := ic.Truncate(svcClean, maxSvcW)
			line1 = st.SummaryLabel.Render("BURST ") +
				st.ServiceLabelStyle(m.snapshot.BurstService).Render(svcTrunc) +
				st.SummaryValue.Render(countSuffix)
		}
	} else {
		line1 = st.SummaryLabel.Render("BURST ") + st.SummaryHint.Render(dash)
	}
	out[1] = padOrFitSurface(line1, width, st.Surface)

	// Line 2: compact total / error tally
	var line2 string
	if m.snapshot.Total == 0 {
		line2 = st.SummaryHint.Render(ic.Truncate("no activity", width))
	} else {
		errTotal := m.snapshot.Rows[store.HeatmapRowError].Total
		totStr := fmt.Sprintf("%d logs", m.snapshot.Total)
		errStr := fmt.Sprintf("%d ERR", errTotal)
		if lipgloss.Width(totStr)+lipgloss.Width(sep)+lipgloss.Width(errStr) <= width {
			errStyle := st.SummaryHint
			if errTotal > 0 {
				errStyle = st.SummaryError
			}
			line2 = st.SummaryLabel.Render(totStr) + st.SummaryHint.Render(sep) + errStyle.Render(errStr)
		} else {
			line2 = st.SummaryLabel.Render(ic.Truncate(totStr, width))
		}
	}
	out[2] = padOrFitSurface(line2, width, st.Surface)

	// Line 3: interactive "explain burst" hint (click or press 'a' with a bucket selected).
	hintText := "a · explain burst"
	if m.theme.IsASCII() {
		hintText = "a: explain burst"
	}
	line3 := st.SummaryHint.Render(ic.Truncate(hintText, width))
	out[3] = padOrFitSurface(line3, width, st.Surface)

	// Line 4: mode + resolution tag (and PAUSED indicator when paused).
	modeTag := string(m.snapshot.EffectiveMode()) + sep + string(res)
	var line4 string
	if m.paused {
		const pausedText = "PAUSED"
		if lipgloss.Width(modeTag)+1+len(pausedText) <= width {
			gap := width - lipgloss.Width(modeTag) - len(pausedText)
			line4 = st.SummaryHint.Render(modeTag) +
				st.Surface.Render(strings.Repeat(" ", gap)) +
				st.PausedTag.Render(pausedText)
		} else {
			line4 = st.PausedTag.Render(ic.Truncate(pausedText, width))
		}
	} else {
		line4 = st.SummaryHint.Render(ic.Truncate(modeTag, width))
	}
	out[4] = padOrFitSurface(line4, width, st.Surface)

	return out
}

func (m Model) renderTopBorder(boxW int, targetX int, showPaused bool, ic theme.Icons, st *Styles) string {
	bdr := ic.Border
	if bdr.Top == "" {
		bdr = lipgloss.RoundedBorder()
	}
	innerW := boxW - 2
	if innerW <= 0 {
		return st.Border.Render(strings.Repeat(bdr.Top, max(0, boxW)))
	}

	type borderSeg struct {
		start int
		width int
		text  string
	}

	var segs []borderSeg
	if targetX >= 0 {
		tsText := "-"
		if start, _, ok := m.snapshot.BucketRange(m.selectedBucket); ok {
			loc := m.location()
			if m.snapshot.EffectiveResolution() == store.HeatmapResolution60m {
				tsText = start.In(loc).Format("15:04")
			} else {
				tsText = start.In(loc).Format("15:04:05")
			}
		}
		errCnt, warnCnt, _, _ := m.snapshot.BucketSeverityCounts(m.selectedBucket)

		sep := " · "
		if m.theme.IsASCII() {
			sep = " . "
		}
		arrow := ic.HeatmapCursor
		errPart := fmt.Sprintf("%d ERR", errCnt)
		warnPart := fmt.Sprintf("%d WRN", warnCnt)
		plainBadge := arrow + " " + tsText + sep + errPart + sep + warnPart

		var renderedBadge string
		var badgeW int
		paddedBadge := lipgloss.Width(plainBadge)+2 <= innerW
		if paddedBadge {
			errSt := st.CursorBadgeMuted
			if errCnt > 0 {
				errSt = st.CursorBadgeErr
			}
			warnSt := st.CursorBadgeMuted
			if warnCnt > 0 {
				warnSt = st.CursorBadgeWarn
			}
			renderedBadge = st.Surface.Render(" ") +
				st.CursorBadgeArrow.Render(arrow) +
				st.Surface.Render(" ") +
				st.CursorBadgeTime.Render(tsText) +
				st.CursorBadgeSep.Render(sep) +
				errSt.Render(errPart) +
				st.CursorBadgeSep.Render(sep) +
				warnSt.Render(warnPart) +
				st.Surface.Render(" ")
			badgeW = lipgloss.Width(plainBadge) + 2
		} else {
			trunc := ic.Truncate(plainBadge, innerW)
			renderedBadge = st.CursorBadgeTime.Render(trunc)
			badgeW = lipgloss.Width(trunc)
		}

		// Align arrow over targetX (border-relative). Left corner occupies x=0.
		innerStart := targetX - 2 // -1 for left corner, -1 for leading space before ▼
		if !paddedBadge {
			innerStart = targetX - 1
		}
		if innerStart < 0 {
			innerStart = 0
		}
		if innerStart+badgeW > innerW {
			innerStart = innerW - badgeW
		}
		if innerStart < 0 {
			innerStart = 0
		}
		segs = append(segs, borderSeg{start: innerStart, width: badgeW, text: renderedBadge})
	}

	if showPaused {
		const pausedWord = "PAUSED"
		pausedW := len(pausedWord) + 2
		if innerW >= pausedW {
			pausedSeg := st.Surface.Render(" ") + st.PausedTag.Render(pausedWord) + st.Surface.Render(" ")
			if len(segs) == 0 {
				rightPad := 0
				if innerW >= pausedW+1 {
					rightPad = 1
				}
				segs = append(segs, borderSeg{
					start: innerW - pausedW - rightPad,
					width: pausedW,
					text:  pausedSeg,
				})
			} else {
				badge := segs[0]
				rightStart := innerW - pausedW - 1
				if rightStart >= badge.start+badge.width+1 {
					segs = append(segs, borderSeg{start: rightStart, width: pausedW, text: pausedSeg})
				} else if badge.start >= pausedW+2 {
					segs = []borderSeg{
						{start: 1, width: pausedW, text: pausedSeg},
						badge,
					}
				}
			}
		}
	}

	var b strings.Builder
	b.WriteString(st.Border.Render(bdr.TopLeft))
	pos := 0
	for _, seg := range segs {
		if seg.start > pos {
			b.WriteString(st.Border.Render(strings.Repeat(bdr.Top, seg.start-pos)))
		}
		b.WriteString(seg.text)
		pos = seg.start + seg.width
	}
	if pos < innerW {
		b.WriteString(st.Border.Render(strings.Repeat(bdr.Top, innerW-pos)))
	}
	b.WriteString(st.Border.Render(bdr.TopRight))
	return b.String()
}

func padOrFitSurface(s string, width int, surface lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	w := lipgloss.Width(s)
	if w > width {
		s = lipgloss.NewStyle().MaxWidth(width).Render(s)
		w = lipgloss.Width(s)
	}
	if w < width {
		s += surface.Render(strings.Repeat(" ", width-w))
	}
	return s
}

func sanitizeSingleLine(s string) string {
	clean := ingest.StripControl(s)
	if strings.ContainsAny(clean, "\r\n\t") {
		clean = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
	}
	return strings.TrimSpace(clean)
}

// formatTimeAxis builds a fixed-width ASCII time axis string of length width
// placing muted tick labels (-60s..-15s, now or -60m..-15m, now) at their exact
// bucket positions without ever overlapping.
func formatTimeAxis(width int, res store.HeatmapResolution) string {
	if width <= 0 {
		return ""
	}
	buf := make([]byte, width)
	for i := range buf {
		buf[i] = ' '
	}

	canPlace := func(pos int, text string) bool {
		if pos < 0 || pos+len(text) > width {
			return false
		}
		// Require 1 blank cell of breathing room on both sides of any existing label.
		start := pos - 1
		if start < 0 {
			start = 0
		}
		end := pos + len(text) + 1
		if end > width {
			end = width
		}
		for i := start; i < end; i++ {
			if buf[i] != ' ' {
				return false
			}
		}
		return true
	}

	place := func(pos int, text string) {
		if !canPlace(pos, text) {
			return
		}
		copy(buf[pos:], text)
	}

	unit := "s"
	if res == store.HeatmapResolution60m {
		unit = "m"
	}

	// Highest priority: anchor the left (-60s/-60m) and right (now) boundaries first.
	place(0, "-60"+unit)
	place(width-len("now"), "now")

	// Place quarter ticks at exact 15s / 15m intervals when space permits.
	place((15*width)/store.HeatmapBuckets, "-45"+unit)
	place((30*width)/store.HeatmapBuckets, "-30"+unit)
	place((45*width)/store.HeatmapBuckets, "-15"+unit)

	return string(buf)
}
