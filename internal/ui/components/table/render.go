package table

import (
	"fmt"
	"image/color"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

const (
	timeColWidth  = 12 // "15:04:05.000"
	levelColWidth = 3  // "DBG", "INF", "WRN", "ERR", "---"
	deltaColWidth = 7  // "999.9ms" / "12m05s"
	markerWidth   = 2  // "> " or "  "

	deltaFastThreshold = 50 * time.Millisecond
	deltaSlowThreshold = 500 * time.Millisecond
)

type colLayout struct {
	showMarker bool
	timeW      int
	svcW       int
	lvlW       int
	traceW     int
	deltaW     int
	msgW       int
}

func computeColumns(width int) colLayout {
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

	cols := computeColumns(m.width)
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
		lines = append(lines, m.styles.Empty.Render(padRight(empty, m.width)))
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
		stripeKey := row.Seq
		if stripeKey == 0 {
			stripeKey = uint64(logicalIdx)
		}
		zebra := !selected && (stripeKey%2 == 1)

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
	st := lipgloss.NewStyle()
	if m.styles.NormalBG != nil {
		st = st.Background(m.styles.NormalBG)
	}
	return st.Render(strings.Repeat(" ", m.width))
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
			b.WriteString(padLeft(label, w))
		} else {
			b.WriteString(padRight(label, w))
		}
		needGap = true
	}

	writeCol("TIME", cols.timeW, false)
	writeCol("SVC", cols.svcW, false)
	writeCol("LVL", cols.lvlW, false)
	writeCol("TRACE", cols.traceW, false)
	writeCol("DELTA", cols.deltaW, true)
	writeCol("MESSAGE", cols.msgW, false)

	return m.styles.Header.Render(padRight(b.String(), m.width))
}

func (m Model) renderRow(
	cols colLayout,
	row store.StoredEntry,
	selected bool,
	zebra bool,
	delta time.Duration,
	hasDelta bool,
) string {
	var bg color.Color
	switch {
	case selected:
		bg = m.styles.SelectedBG
	case zebra:
		bg = m.styles.ZebraBG
	default:
		bg = m.styles.NormalBG
	}

	withRowStyle := func(st lipgloss.Style) lipgloss.Style {
		if bg != nil {
			st = st.Background(bg)
		}
		if selected && m.styles.SelectedFG != nil {
			st = st.Foreground(m.styles.SelectedFG)
		}
		return st
	}
	gapStyle := withRowStyle(m.styles.Row)

	var b strings.Builder
	if cols.showMarker {
		if selected {
			b.WriteString(withRowStyle(m.styles.Marker).Render("> "))
		} else {
			b.WriteString(gapStyle.Render("  "))
		}
	}

	needGap := false
	writeCell := func(text string, w int, rightAlign bool, st lipgloss.Style) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteString(gapStyle.Render(" "))
		}
		var fitted string
		if rightAlign {
			fitted = padLeft(text, w)
		} else {
			fitted = padRight(text, w)
		}
		b.WriteString(withRowStyle(st).Render(fitted))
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
		writeCell(timeStr, cols.timeW, false, m.styles.Time)
	}

	// SVC (stable per-service color).
	if cols.svcW > 0 {
		svc := sanitizeSingleLine(e.Service)
		writeCell(svc, cols.svcW, false, m.styles.ServiceStyle(svc))
	}

	// LVL (3-char label + semantic color).
	if cols.lvlW > 0 {
		writeCell(e.Level.Short(), cols.lvlW, false, m.styles.LevelStyle(e.Level))
	}

	// TRACE (shortened like #a94f…c2).
	if cols.traceW > 0 {
		traceStr := formatTraceID(e.TraceID, cols.traceW)
		writeCell(traceStr, cols.traceW, false, m.styles.Trace)
	}

	// DELTA (difference from previous displayed row; blank when either time is missing).
	if cols.deltaW > 0 {
		deltaStr := ""
		deltaStyle := m.styles.Row
		if hasDelta {
			deltaStr = formatDelta(delta)
			deltaStyle = m.deltaStyle(delta)
		}
		writeCell(deltaStr, cols.deltaW, true, deltaStyle)
	}

	// MESSAGE (sanitized single-line message or first line of Raw, with [trunc] marker).
	if cols.msgW > 0 {
		msg := formatEntryMessage(e)
		writeCell(msg, cols.msgW, false, m.styles.Message)
	}

	rowStr := b.String()
	if w := lipgloss.Width(rowStr); w < m.width {
		rowStr += gapStyle.Render(strings.Repeat(" ", m.width-w))
	}
	return rowStr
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

// formatTraceID formats id with a leading '#' and middle-truncates long IDs
// like "#a94f…c2" to fit within width terminal cells.
func formatTraceID(id string, width int) string {
	clean := sanitizeSingleLine(id)
	if clean == "" || width <= 0 {
		return ""
	}
	prefixed := "#" + clean
	if lipgloss.Width(prefixed) <= width {
		return prefixed
	}
	if width <= 4 {
		return truncateWidth(prefixed, width)
	}

	runes := []rune(clean)
	// Middle-truncate ASCII/standard trace IDs as #<head>…<tail> (tail = 2 runes).
	if len(runes) >= 6 {
		tail := string(runes[len(runes)-2:])
		tailW := lipgloss.Width(tail)
		budget := width - 2 - tailW // '#' (1) + '…' (1) + tail
		if budget >= 1 {
			var head strings.Builder
			headW := 0
			for _, r := range runes[:len(runes)-2] {
				rw := runeDisplayWidth(r)
				if headW+rw > budget {
					break
				}
				head.WriteRune(r)
				headW += rw
			}
			if head.Len() > 0 {
				candidate := "#" + head.String() + "…" + tail
				if lipgloss.Width(candidate) <= width {
					return candidate
				}
			}
		}
	}

	return truncateWidth(prefixed, width)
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

func runeDisplayWidth(r rune) int {
	if r >= 0x20 && r <= 0x7e {
		return 1
	}
	return lipgloss.Width(string(r))
}

func truncateWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}

	var b strings.Builder
	w := 0
	limit := maxW - 1 // leave 1 cell for "…"
	for _, r := range s {
		rw := runeDisplayWidth(r)
		if w+rw > limit {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

func padRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	trimmed := truncateWidth(s, width)
	w := lipgloss.Width(trimmed)
	if w >= width {
		return trimmed
	}
	return trimmed + strings.Repeat(" ", width-w)
}

func padLeft(s string, width int) string {
	if width <= 0 {
		return ""
	}
	trimmed := truncateWidth(s, width)
	w := lipgloss.Width(trimmed)
	if w >= width {
		return trimmed
	}
	return strings.Repeat(" ", width-w) + trimmed
}
