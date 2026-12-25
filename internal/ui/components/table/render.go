package table

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	timeColWidth  = 12 // "15:04:05.000"
	levelColWidth = 3  // "DBG", "INF", "WRN", "ERR", "---"
	deltaColWidth = 7  // "999.9ms" / "12m05s"
	markerWidth   = 2  // "> " or "  "

	deltaFastThreshold = 50 * time.Millisecond
	deltaSlowThreshold = 500 * time.Millisecond

	pinnedMinTableWidth = 60
	pinnedMinColWidth   = 8
	pinnedNarrowPrefW   = 10
	pinnedMedPrefW      = 12
	pinnedWidePrefW     = 14
	minMsgWidthNarrow   = 12
	minMsgWidthWide     = 16
)

type colLayout struct {
	showMarker bool
	timeW      int
	svcW       int
	lvlW       int
	traceW     int
	deltaW     int
	pinnedW    []int
	msgW       int
}

func computeColumns(width int) colLayout {
	return computeColumnsWithPins(width, 0)
}

func computeColumnsWithPins(width, pinnedCount int) colLayout {
	if width <= 0 {
		return colLayout{}
	}
	if width < 4 {
		return colLayout{msgW: width}
	}

	c := colLayout{
		showMarker: true,
		timeW:      timeColWidth,
		svcW:       10,
		lvlW:       levelColWidth,
		traceW:     8,
		deltaW:     deltaColWidth,
	}

	// Expand SVC and TRACE modestly on wider terminals (e.g. 120..180 cols).
	if width >= 100 {
		extraSvc := (width - 80) / 10
		if extraSvc > 6 {
			extraSvc = 6
		}
		c.svcW += extraSvc
	}
	if width >= 140 {
		c.traceW = 10
	}

	// Progressively drop optional columns on narrow terminals so MESSAGE stays usable.
	if width < 58 {
		c.traceW = 0
	}
	if width < 48 {
		c.deltaW = 0
	}
	if width < 38 {
		c.svcW = 0
	}
	if width < 26 {
		c.timeW = 0
	}
	if width < 12 {
		c.lvlW = 0
	}

	used := 0
	if c.showMarker {
		used += markerWidth
	}
	for _, w := range []int{c.timeW, c.svcW, c.lvlW, c.traceW, c.deltaW} {
		if w > 0 {
			used += w + 1 // column + trailing gap before next column
		}
	}

	c.msgW = width - used
	if c.msgW < 0 {
		c.msgW = 0
	}

	// Allocate pinned columns before MESSAGE while preserving a minimum
	// readable MESSAGE width (at least 12 cells on 80-col terminals, 16 on
	// wider terminals). Excess pinned columns are hidden from right to left.
	if pinnedCount > 0 && width >= pinnedMinTableWidth {
		minMsgW := minMsgWidthNarrow
		prefW := pinnedNarrowPrefW
		if width >= 140 {
			minMsgW = minMsgWidthWide
			prefW = pinnedWidePrefW
		} else if width >= 100 {
			minMsgW = minMsgWidthWide
			prefW = pinnedMedPrefW
		}

		budget := c.msgW - minMsgW
		maxFit := budget / (pinnedMinColWidth + 1)
		if maxFit > 0 {
			count := pinnedCount
			if count > maxFit {
				count = maxFit
			}
			colW := budget/count - 1
			if colW > prefW {
				colW = prefW
			}
			if colW < pinnedMinColWidth {
				colW = pinnedMinColWidth
			}
			c.pinnedW = make([]int, count)
			for i := range count {
				c.pinnedW[i] = colW
			}
			c.msgW -= count * (colW + 1)
		}
	}
	return c
}

// View renders the header and visible body rows strictly from cached state.
func (m Model) View() string {
	if m.height <= 0 || m.width <= 0 {
		if m.totalRows == 0 && m.emptyText != "" {
			return m.styles.Empty.Render(m.emptyText)
		}
		return ""
	}

	cols := computeColumnsWithPins(m.width, len(m.pinnedFields))
	lines := make([]string, 0, m.height)
	lines = append(lines, m.renderHeader(cols))

	bodyH := m.BodyHeight()
	if bodyH == 0 {
		return lines[0]
	}

	blankLine := m.renderBlankLine()

	if m.totalRows == 0 || len(m.rows) == 0 {
		empty := m.emptyText
		if empty == "" {
			empty = "No log entries."
		}
		lines = append(lines, m.styles.Empty.Render(padRightWithIcons(empty, m.width, m.icons)))
		for i := 1; i < bodyH; i++ {
			lines = append(lines, blankLine)
		}
		return strings.Join(lines, "\n")
	}

	prevTime := m.prevTime
	hasPrevTime := m.hasPrevTime
	rendered := 0
	for i, row := range m.rows {
		if rendered >= bodyH {
			break
		}
		logicalIdx := m.windowStart + i
		selected := logicalIdx == m.cursor
		zebra := !selected && (i%2 == 1)

		var delta time.Duration
		hasDelta := false
		if hasPrevTime && row.Entry.HasTime {
			delta = row.Entry.Time.Sub(prevTime)
			hasDelta = true
		}

		lines = append(lines, m.renderRow(cols, row, selected, zebra, delta, hasDelta))
		prevTime = row.Entry.Time
		hasPrevTime = row.Entry.HasTime
		rendered++
	}

	for rendered < bodyH {
		lines = append(lines, blankLine)
		rendered++
	}

	return strings.Join(lines, "\n")
}

func (m Model) renderBlankLine() string {
	return m.styles.Blank.Render(strings.Repeat(" ", m.width))
}

func (m Model) renderHeader(cols colLayout) string {
	var b strings.Builder
	if cols.showMarker {
		b.WriteString("  ")
	}
	needGap := false
	writeCol := func(label string, w int, rightAlign bool) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteByte(' ')
		}
		if rightAlign {
			b.WriteString(padLeftWithIcons(label, w, m.icons))
		} else {
			b.WriteString(padRightWithIcons(label, w, m.icons))
		}
		needGap = true
	}

	writeCol("TIME", cols.timeW, false)
	writeCol("SVC", cols.svcW, false)
	writeCol("LVL", cols.lvlW, false)
	writeCol("TRACE", cols.traceW, false)
	writeCol("DELTA", cols.deltaW, true)
	for i, w := range cols.pinnedW {
		if i < len(m.pinnedFields) {
			writeCol(m.pinnedFields[i], w, false)
		}
	}
	writeCol("MESSAGE", cols.msgW, false)

	return m.styles.Header.Render(padRightWithIcons(b.String(), m.width, m.icons))
}

func (m Model) renderRow(
	cols colLayout,
	row store.StoredEntry,
	selected bool,
	zebra bool,
	delta time.Duration,
	hasDelta bool,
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
		isAnchor := m.anchorSeq != 0 && row.Seq == m.anchorSeq
		markTag := byte(0)
		if !isAnchor && row.Entry.TraceID != "" {
			if m.markTraceA != "" && row.Entry.TraceID == m.markTraceA {
				markTag = 'A'
			} else if m.markTraceB != "" && row.Entry.TraceID == m.markTraceB {
				markTag = 'B'
			}
		}
		switch {
		case selected && isAnchor:
			b.WriteString(rs.marker.Render(">*"))
		case isAnchor:
			b.WriteString(rs.marker.Render("* "))
		case selected && markTag != 0:
			b.WriteString(rs.marker.Render(">" + string(markTag)))
		case markTag != 0:
			b.WriteString(rs.marker.Render(" " + string(markTag)))
		case selected:
			b.WriteString(rs.marker.Render("> "))
		default:
			b.WriteString(rs.gap.Render("  "))
		}
	}

	needGap := false
	writeCell := func(text string, w int, rightAlign bool, st lipgloss.Style) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteString(rs.gap.Render(" "))
		}
		var fitted string
		if rightAlign {
			fitted = padLeftWithIcons(text, w, m.icons)
		} else {
			fitted = padRightWithIcons(text, w, m.icons)
		}
		b.WriteString(st.Render(fitted))
		needGap = true
	}

	e := row.Entry

	// TIME (local time; blank when HasTime is false).
	if cols.timeW > 0 {
		timeStr := ""
		if e.HasTime {
			loc := m.loc
			if loc == nil {
				loc = time.Local
			}
			timeStr = e.Time.In(loc).Format("15:04:05.000")
		}
		writeCell(timeStr, cols.timeW, false, rs.time)
	}

	// SVC (stable per-service color).
	if cols.svcW > 0 {
		svc := sanitizeSingleLine(e.Service)
		writeCell(svc, cols.svcW, false, rs.serviceStyle(svc))
	}

	// LVL (3-char label + semantic color).
	if cols.lvlW > 0 {
		writeCell(e.Level.Short(), cols.lvlW, false, rs.levelStyle(e.Level))
	}

	// TRACE (short colored badge like #a94f…c2 or #a94..c2 in ASCII mode;
	// degrades to plain grapheme-safe truncation when too narrow for a badge).
	if cols.traceW > 0 {
		if needGap {
			b.WriteString(rs.gap.Render(" "))
		}
		cleanTrace := sanitizeSingleLine(e.TraceID)
		traceStr, isBadge := m.icons.FormatTraceBadge(cleanTrace, cols.traceW)
		if traceStr == "" {
			b.WriteString(rs.gap.Render(strings.Repeat(" ", cols.traceW)))
		} else {
			st := rs.trace
			if isBadge {
				st = rs.traceStyle(cleanTrace)
			}
			b.WriteString(st.Render(traceStr))
			if pad := cols.traceW - lipgloss.Width(traceStr); pad > 0 {
				b.WriteString(rs.gap.Render(strings.Repeat(" ", pad)))
			}
		}
		needGap = true
	}

	// DELTA (difference from previous displayed row; blank when either time is missing).
	if cols.deltaW > 0 {
		deltaStr := ""
		deltaStyle := rs.gap
		if hasDelta {
			deltaStr = formatDelta(delta)
			deltaStyle = rowDeltaStyle(rs, delta)
		}
		writeCell(deltaStr, cols.deltaW, true, deltaStyle)
	}

	// Pinned JSON fields (resolved via parser.LookupField; blank when absent).
	for i, w := range cols.pinnedW {
		if i >= len(m.pinnedFields) {
			break
		}
		if val, ok := parser.LookupField(e.Fields, m.pinnedFields[i]); ok {
			writeCell(formatPinnedValue(val), w, false, rs.pinned)
		} else {
			writeCell("", w, false, rs.gap)
		}
	}

	// MESSAGE (sanitized single-line message or first line of Raw, with [trunc] marker).
	if cols.msgW > 0 {
		msg := formatEntryMessage(e)
		writeCell(msg, cols.msgW, false, rs.message)
	}

	rowStr := b.String()
	if w := lipgloss.Width(rowStr); w < m.width {
		rowStr += rs.gap.Render(strings.Repeat(" ", m.width-w))
	}
	return rowStr
}

func rowDeltaStyle(rs rowCellStyles, d time.Duration) lipgloss.Style {
	switch {
	case d < 0:
		return rs.deltaNeg
	case d < deltaFastThreshold:
		return rs.deltaFast
	case d <= deltaSlowThreshold:
		return rs.deltaMedium
	default:
		return rs.deltaSlow
	}
}

func (m Model) deltaStyle(d time.Duration) lipgloss.Style {
	switch {
	case d < 0:
		return m.styles.DeltaNeg
	case d < deltaFastThreshold:
		return m.styles.DeltaFast
	case d <= deltaSlowThreshold:
		return m.styles.DeltaMedium
	default:
		return m.styles.DeltaSlow
	}
}

// formatPinnedValue converts a decoded JSON field value into a compact,
// single-line, control-sequence-stripped string in O(1) work for containers.
func formatPinnedValue(v any) string {
	switch val := v.(type) {
	case nil:
		return "null"
	case string:
		return sanitizeSingleLine(val)
	case json.Number:
		return sanitizeSingleLine(val.String())
	case bool:
		if val {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case uint64:
		return strconv.FormatUint(val, 10)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case map[string]any:
		switch len(val) {
		case 0:
			return "{}"
		case 1:
			return "{1 key}"
		default:
			return fmt.Sprintf("{%d keys}", len(val))
		}
	case []any:
		switch len(val) {
		case 0:
			return "[]"
		case 1:
			return "[1 item]"
		default:
			return fmt.Sprintf("[%d items]", len(val))
		}
	default:
		return sanitizeSingleLine(fmt.Sprint(v))
	}
}

// formatEntryMessage returns a sanitized single-line summary for MESSAGE.
// When Message is empty, it falls back to only the first line of Raw,
// sanitized of control sequences.
func formatEntryMessage(e parser.Entry) string {
	var msg string
	if e.Message != "" {
		msg = sanitizeSingleLine(e.Message)
	} else if e.Raw != "" {
		firstLine := e.Raw
		if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
			firstLine = firstLine[:idx]
		}
		firstLine = strings.TrimSuffix(firstLine, "\r")
		msg = sanitizeSingleLine(firstLine)
	}

	if e.Truncated {
		if msg == "" {
			return "[trunc]"
		}
		return msg + " [trunc]"
	}
	return msg
}

// sanitizeSingleLine strips terminal control sequences and collapses CR/LF/TAB
// to single spaces so every table row stays strictly one terminal line high.
func sanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	var b strings.Builder
	b.Grow(len(clean))
	for i := 0; i < len(clean); i++ {
		switch clean[i] {
		case '\r', '\n', '\t':
			b.WriteByte(' ')
		default:
			b.WriteByte(clean[i])
		}
	}
	return b.String()
}

// formatTraceID formats id with a leading '#' and middle-truncates long ASCII
// IDs like "#a94f…c2" to fit within width terminal cells. Non-ASCII IDs fall
// back to grapheme-safe truncation so wide or multi-rune clusters are never
// split.
func formatTraceID(id string, width int) string {
	return formatTraceIDWithIcons(id, width, theme.UnicodeIcons())
}

func formatTraceIDWithIcons(id string, width int, ic theme.Icons) string {
	return ic.FormatTraceID(sanitizeSingleLine(id), width)
}

// formatDelta formats a duration between adjacent displayed rows compactly for
// the right-aligned DELTA column.
func formatDelta(d time.Duration) string {
	if d == 0 {
		return "0ms"
	}

	neg := false
	if d < 0 {
		neg = true
		if d == math.MinInt64 {
			d = math.MaxInt64
		} else {
			d = -d
		}
	}

	var out string
	switch {
	case d < time.Microsecond:
		out = "<1us"
	case d < time.Millisecond:
		out = fmt.Sprintf("%dus", d/time.Microsecond)
	case d < 10*time.Millisecond:
		tenths := (d + 50*time.Microsecond) / (100 * time.Microsecond)
		if tenths >= 100 {
			out = "10ms"
		} else if tenths%10 == 0 {
			out = fmt.Sprintf("%dms", tenths/10)
		} else {
			out = fmt.Sprintf("%d.%dms", tenths/10, tenths%10)
		}
	case d < time.Second:
		ms := (d + 500*time.Microsecond) / time.Millisecond
		if ms >= 1000 {
			out = "1.0s"
		} else {
			out = fmt.Sprintf("%dms", ms)
		}
	case d < time.Minute:
		tenths := (d + 50*time.Millisecond) / (100 * time.Millisecond)
		if tenths >= 600 {
			out = "1m00s"
		} else {
			out = fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
		}
	case d < time.Hour:
		mins := d / time.Minute
		secs := (d % time.Minute) / time.Second
		out = fmt.Sprintf("%dm%02ds", mins, secs)
	default:
		hrs := d / time.Hour
		mins := (d % time.Hour) / time.Minute
		out = fmt.Sprintf("%dh%02dm", hrs, mins)
	}

	if neg {
		return "-" + out
	}
	return out
}

// truncateWidth truncates sanitized single-line text s to at most maxW
// terminal cells at grapheme-cluster boundaries, appending "…" when truncated.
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
