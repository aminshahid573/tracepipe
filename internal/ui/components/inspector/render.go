package inspector

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

type tokenKind uint8

const (
	tokPlain tokenKind = iota
	tokMetaLabel
	tokMetaValue
	tokMetaSubtle
	tokWarning
	tokJSONKey
	tokJSONString
	tokJSONNumber
	tokJSONBool
	tokJSONNull
	tokJSONPunct
	tokStackHeader
	tokStackFrame
	tokNotice
)

type styledToken struct {
	kind  tokenKind
	text  string
	style *lipgloss.Style
}

// Render draws the floating inspector modal using precomputed formatted lines
// (in ModeFormatted) or only the visible horizontal slice of sanitized raw
// lines (in ModeRaw). It performs no JSON traversal or full-entry wrapping.
func (m Model) Render() (content string, x, y int) {
	if !m.hasEntry || m.termW <= 0 || m.termH <= 0 {
		return "", 0, 0
	}

	lay := m.activeLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0
	}

	total := m.TotalLines()
	offset := m.offset
	if maxOff := m.maxOffset(); offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	end := offset + lay.BodyH
	if end > total {
		end = total
	}

	var visible []string
	var titleInfo string
	var hints []overlays.Hint

	if m.mode == ModeRaw {
		hOff := m.hOffset
		if maxH := m.maxHorizOffset(); hOff > maxH {
			hOff = maxH
		}
		if hOff < 0 {
			hOff = 0
		}

		visible = make([]string, 0, max(0, end-offset))
		for i := offset; i < end; i++ {
			visible = append(visible, m.renderRawVisibleLine(i, hOff, lay.BodyW))
		}

		titleInfo = m.rawTitleInfo(offset, end, total, hOff, lay.BodyW)
		toggleDesc := "json"
		if !m.entry.Entry.HasStructuredFields() {
			toggleDesc = "details"
		}
		hints = []overlays.Hint{
			{Key: "h/l", Desc: "horiz"},
			{Key: "0/$", Desc: "start/end"},
			{Key: "j/k", Desc: "scroll"},
			{Key: "r", Desc: toggleDesc},
			{Key: "y", Desc: "copy"},
			{Key: "esc", Desc: "close"},
		}
	} else {
		if offset < end {
			visible = m.formattedLines[offset:end]
		}
		titleInfo = m.formattedTitleInfo(offset, end, total)
		if total > lay.BodyH {
			hints = []overlays.Hint{
				{Key: "j/k", Desc: "scroll"},
				{Key: "g/G", Desc: "top/bottom"},
				{Key: "r", Desc: "raw"},
				{Key: "y", Desc: "copy"},
				{Key: "esc", Desc: "close"},
				{Key: "?", Desc: "help"},
			}
		} else {
			hints = []overlays.Hint{
				{Key: "r", Desc: "raw"},
				{Key: "y", Desc: "copy"},
				{Key: "esc", Desc: "close"},
				{Key: "?", Desc: "help"},
			}
		}
	}

	content, x, y, _ = overlays.RenderDialog(m.theme, lay, overlays.DialogSpec{
		Title:        "Inspector",
		TitleInfo:    titleInfo,
		BodyLines:    visible,
		ScrollTotal:  total,
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     maxModalWidth,
	})
	return content, x, y
}

// PlainText returns an unstyled summary for zero-size fallback views.
func (m Model) PlainText() string {
	if !m.hasEntry {
		return "Inspector\n\nNo entry selected.\n\nesc close"
	}
	e := m.entry.Entry
	var b strings.Builder
	modeTag := "JSON"
	if m.mode == ModeRaw {
		modeTag = "RAW"
	} else if !e.HasStructuredFields() {
		modeTag = "DETAILS"
	}
	fmt.Fprintf(&b, "Inspector [%s]\n", modeTag)
	if m.mode == ModeRaw {
		b.WriteByte('\n')
		for i, line := range m.rawLines {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(line)
		}
		b.WriteString("\n\nr json" + m.theme.Icons.Sep + "y copy" + m.theme.Icons.Sep + "esc close")
		return b.String()
	}

	fmt.Fprintf(&b, "Time: %s\n", formatOriginalTime(e, m.theme.Icons.Arrow))
	if lvl := e.Level.String(); lvl != "" {
		fmt.Fprintf(&b, "Level: %s\n", lvl)
	}
	if e.Service != "" {
		fmt.Fprintf(&b, "Service: %s\n", sanitizeSingleLine(e.Service))
	}
	if e.TraceID != "" {
		cleanTrace := sanitizeSingleLine(e.TraceID)
		idFull := "#" + cleanTrace
		if lipgloss.Width(idFull) <= theme.MaxCompactTraceBadgeWidth {
			fmt.Fprintf(&b, "Trace: %s\n", idFull)
		} else if shortBadge, ok := m.theme.Icons.FormatTraceBadge(cleanTrace, theme.ShortTraceBadgeWidth); ok {
			arrow := m.theme.Icons.Arrow
			if arrow == "" {
				arrow = "->"
			}
			fmt.Fprintf(&b, "Trace: %s %s %s\n", shortBadge, arrow, cleanTrace)
		} else {
			fmt.Fprintf(&b, "Trace: %s\n", cleanTrace)
		}
	}
	if e.HasStructuredFields() {
		b.WriteString("\nJSON\n")
		tokenLines, trunc := formatJSONTokenLines(e.Fields, maxJSONLogicalLines)
		for _, tl := range tokenLines {
			for _, tok := range tl {
				b.WriteString(tok.text)
			}
			b.WriteByte('\n')
		}
		if trunc {
			b.WriteString("... (JSON truncated; press r for raw view)\n")
		}
	} else if e.Message != "" {
		b.WriteString("\nMessage\n")
		b.WriteString(sanitizeMultiline(e.Message))
		b.WriteByte('\n')
	}
	if e.Stack != "" {
		b.WriteString("\nStack Trace\n")
		b.WriteString(sanitizeMultiline(e.Stack))
		b.WriteByte('\n')
	}
	b.WriteString("\nr raw" + m.theme.Icons.Sep + "y copy" + m.theme.Icons.Sep + "esc close")
	return b.String()
}

func (m Model) formattedTitleInfo(offset, end, total int) string {
	tag := "JSON"
	if !m.entry.Entry.HasStructuredFields() {
		tag = "DETAILS"
	}
	if total > m.formattedLayout.BodyH && end > offset {
		return fmt.Sprintf("[%s] %d-%d/%d", tag, offset+1, end, total)
	}
	return fmt.Sprintf("[%s]", tag)
}

func (m Model) rawTitleInfo(offset, end, total, hOff, bodyW int) string {
	var parts []string
	parts = append(parts, "[RAW]")
	if total > m.rawLayout.BodyH && end > offset {
		parts = append(parts, fmt.Sprintf("%d-%d/%d", offset+1, end, total))
	}
	if m.rawMaxWidth > bodyW && bodyW > 0 {
		colEnd := hOff + bodyW
		if colEnd > m.rawMaxWidth {
			colEnd = m.rawMaxWidth
		}
		parts = append(parts, fmt.Sprintf("col %d-%d/%d", hOff+1, colEnd, m.rawMaxWidth))
	}
	return strings.Join(parts, " ")
}

func (m *Model) prepareRawLines() {
	raw := sanitizeMultiline(m.entry.Entry.Raw)
	raw = expandTabs(raw, rawTabWidth)
	if raw == "" {
		raw = "(empty raw line)"
	}
	parts := strings.Split(raw, "\n")
	widths := make([]int, len(parts))
	asciiFlags := make([]bool, len(parts))
	maxW := 0
	for i, line := range parts {
		if isPrintableASCII(line) {
			asciiFlags[i] = true
			widths[i] = len(line)
		} else {
			widths[i] = lipgloss.Width(line)
		}
		if widths[i] > maxW {
			maxW = widths[i]
		}
	}
	m.rawLines = parts
	m.rawWidths = widths
	m.rawASCII = asciiFlags
	m.rawMaxWidth = maxW
}

func (m *Model) rebuildRawLayout() {
	if !m.hasEntry || m.termW <= 0 || m.termH <= 0 {
		m.rawLayout = overlays.DialogLayout{}
		return
	}
	m.rawLayout = overlays.ComputeDialogLayout(m.termW, m.termH, maxModalWidth, 0, len(m.rawLines), false, true)
	m.clampOffsets()
}

func (m *Model) rebuildFormattedCache() {
	if !m.hasEntry || m.termW <= 0 || m.termH <= 0 {
		m.formattedLayout = overlays.DialogLayout{}
		m.formattedLines = nil
		m.formattedTruncated = false
		return
	}

	probe := overlays.ComputeDialogLayout(m.termW, m.termH, maxModalWidth, 0, 1, false, true)
	if probe.ContentW <= 0 {
		m.formattedLayout = probe
		m.formattedLines = nil
		m.formattedTruncated = false
		return
	}

	lines, trunc := m.buildFormattedLines(probe.ContentW)
	lay := overlays.ComputeDialogLayout(m.termW, m.termH, maxModalWidth, 0, len(lines), false, true)
	if lay.BodyW != probe.ContentW && lay.BodyW > 0 {
		lines, trunc = m.buildFormattedLines(lay.BodyW)
		lay = overlays.ComputeDialogLayout(m.termW, m.termH, maxModalWidth, 0, len(lines), false, true)
	}

	m.formattedLayout = lay
	m.formattedLines = lines
	m.formattedTruncated = trunc
	m.clampOffsets()
}

func (m Model) buildFormattedLines(width int) ([]string, bool) {
	if width <= 0 {
		return nil, false
	}

	e := m.entry.Entry
	blank := m.styles.Surface.Render(strings.Repeat(" ", width))
	lines := make([]string, 0, 32)
	truncated := false

	appendWrapped := func(tokens []styledToken) bool {
		if len(lines) >= maxFormattedLines {
			truncated = true
			return false
		}
		if m.wrapTokenLine(tokens, width, maxFormattedLines, &lines) {
			truncated = true
			return false
		}
		return true
	}

	appendBlank := func() {
		if len(lines) < maxFormattedLines {
			lines = append(lines, blank)
		}
	}

	appendSection := func(title string) {
		if len(lines) < maxFormattedLines {
			lines = append(lines, overlays.RenderSectionRule(m.theme, title, width))
		}
	}

	// 1. Metadata summary (always includes original timestamp value & zone).
	appendWrapped([]styledToken{
		{kind: tokMetaLabel, text: "Time:     "},
		{kind: tokMetaValue, text: formatOriginalTime(e, m.theme.Icons.Arrow)},
	})

	lvlLabel := e.Level.String()
	if lvlLabel == "" {
		lvlLabel = "UNKNOWN"
	}
	lvlStyle := m.styles.LevelStyle(e.Level)
	metaTokens := []styledToken{
		{kind: tokMetaLabel, text: "Level:    "},
		{text: lvlLabel, style: &lvlStyle},
	}
	if e.Service != "" {
		cleanSvc := sanitizeSingleLine(e.Service)
		svcStyle := m.styles.ServiceStyle(cleanSvc)
		metaTokens = append(metaTokens,
			styledToken{kind: tokMetaLabel, text: "   Service: "},
			styledToken{text: cleanSvc, style: &svcStyle},
		)
	}
	if e.Truncated {
		metaTokens = append(metaTokens,
			styledToken{kind: tokPlain, text: "   "},
			styledToken{kind: tokWarning, text: "[truncated]"},
		)
	}
	appendWrapped(metaTokens)

	if e.TraceID != "" {
		cleanTrace := sanitizeSingleLine(e.TraceID)
		idFull := "#" + cleanTrace
		const traceLabel = "Trace:    "
		labelW := lipgloss.Width(traceLabel)
		if lipgloss.Width(idFull) <= theme.MaxCompactTraceBadgeWidth {
			if width >= labelW+lipgloss.Width(idFull) {
				traceStyle := m.styles.TraceStyle(cleanTrace)
				appendWrapped([]styledToken{
					{kind: tokMetaLabel, text: traceLabel},
					{text: idFull, style: &traceStyle},
				})
			} else {
				appendWrapped([]styledToken{
					{kind: tokMetaLabel, text: traceLabel},
					{kind: tokMetaValue, text: idFull},
				})
			}
		} else {
			shortBadge, isShortBadge := m.theme.Icons.FormatTraceBadge(cleanTrace, theme.ShortTraceBadgeWidth)
			if isShortBadge && width >= labelW+lipgloss.Width(shortBadge) {
				arrow := m.theme.Icons.Arrow
				if arrow == "" {
					arrow = "->"
				}
				traceStyle := m.styles.TraceStyle(cleanTrace)
				appendWrapped([]styledToken{
					{kind: tokMetaLabel, text: traceLabel},
					{text: shortBadge, style: &traceStyle},
					{kind: tokMetaLabel, text: " " + arrow + " "},
					{kind: tokMetaValue, text: cleanTrace},
				})
			} else {
				appendWrapped([]styledToken{
					{kind: tokMetaLabel, text: traceLabel},
					{kind: tokMetaValue, text: cleanTrace},
				})
			}
		}
	}
	if e.SpanID != "" || e.ParentSpanID != "" {
		spanTokens := []styledToken{}
		if e.SpanID != "" {
			spanTokens = append(spanTokens,
				styledToken{kind: tokMetaLabel, text: "Span:     "},
				styledToken{kind: tokMetaValue, text: sanitizeSingleLine(e.SpanID)},
			)
		}
		if e.ParentSpanID != "" {
			if len(spanTokens) > 0 {
				spanTokens = append(spanTokens, styledToken{kind: tokMetaLabel, text: "   Parent: "})
			} else {
				spanTokens = append(spanTokens, styledToken{kind: tokMetaLabel, text: "Parent:   "})
			}
			spanTokens = append(spanTokens, styledToken{kind: tokMetaValue, text: sanitizeSingleLine(e.ParentSpanID)})
		}
		appendWrapped(spanTokens)
	}
	if e.HasDuration || e.HasStartTime {
		durTokens := []styledToken{}
		if e.HasDuration {
			durTokens = append(durTokens,
				styledToken{kind: tokMetaLabel, text: "Duration: "},
				styledToken{kind: tokMetaValue, text: e.Duration.String()},
			)
		}
		if e.HasStartTime {
			if len(durTokens) > 0 {
				durTokens = append(durTokens, styledToken{kind: tokMetaLabel, text: "   Start: "})
			} else {
				durTokens = append(durTokens, styledToken{kind: tokMetaLabel, text: "Start:    "})
			}
			durTokens = append(durTokens, styledToken{kind: tokMetaValue, text: formatTimestampWithZone(e.StartTime)})
		}
		appendWrapped(durTokens)
	}
	if e.Source != "" || e.LineNum > 0 {
		var locParts []string
		if e.Source != "" {
			locParts = append(locParts, sanitizeSingleLine(e.Source))
		}
		if e.LineNum > 0 {
			if e.Source != "" {
				locParts[0] = fmt.Sprintf("%s:%d", locParts[0], e.LineNum)
			} else {
				locParts = append(locParts, fmt.Sprintf("line %d", e.LineNum))
			}
		}
		if e.LineCount > 1 {
			locParts = append(locParts, fmt.Sprintf("(%d lines)", e.LineCount))
		}
		appendWrapped([]styledToken{
			{kind: tokMetaLabel, text: "Source:   "},
			{kind: tokMetaSubtle, text: strings.Join(locParts, " ")},
		})
	}

	// 2. Highlighted JSON (for JSON and logfmt) or non-JSON message.
	appendBlank()
	if e.HasStructuredFields() {
		appendSection("JSON")
		jsonTokenLines, jsonTrunc := formatJSONTokenLines(e.Fields, maxJSONLogicalLines)
		for _, tl := range jsonTokenLines {
			if !appendWrapped(tl) {
				break
			}
		}
		if jsonTrunc {
			truncated = true
		}
	} else {
		appendSection("Message (non-JSON)")
		msg := sanitizeMultiline(e.Message)
		if msg == "" {
			appendWrapped([]styledToken{{kind: tokNotice, text: "(empty message; press r for raw view)"}})
		} else {
			for _, line := range strings.Split(expandTabs(msg, rawTabWidth), "\n") {
				if !appendWrapped([]styledToken{{kind: tokMetaValue, text: line}}) {
					break
				}
			}
		}
	}

	// 3. Stack trace (when present).
	if e.Stack != "" && len(lines) < maxFormattedLines {
		appendBlank()
		appendSection("Stack Trace")
		stackClean := expandTabs(sanitizeMultiline(e.Stack), rawTabWidth)
		stackLines := strings.Split(stackClean, "\n")
		for i, line := range stackLines {
			kind := tokStackFrame
			if i == 0 {
				kind = tokStackHeader
			}
			if !appendWrapped([]styledToken{{kind: kind, text: line}}) {
				break
			}
		}
	}

	if truncated {
		notice := fmt.Sprintf("... (output truncated at %d lines; press r for raw view)", maxFormattedLines)
		if len(lines) >= maxFormattedLines {
			lines = lines[:maxFormattedLines-1]
		}
		m.wrapTokenLine([]styledToken{{kind: tokNotice, text: notice}}, width, maxFormattedLines, &lines)
	}

	return lines, truncated
}

func (m Model) styleForToken(tok styledToken) lipgloss.Style {
	if tok.style != nil {
		return *tok.style
	}
	switch tok.kind {
	case tokMetaLabel:
		return m.styles.MetaLabel
	case tokMetaValue:
		return m.styles.MetaValue
	case tokMetaSubtle:
		return m.styles.MetaSubtle
	case tokWarning:
		return m.styles.WarningBadge
	case tokJSONKey:
		return m.styles.JSONKey
	case tokJSONString:
		return m.styles.JSONString
	case tokJSONNumber:
		return m.styles.JSONNumber
	case tokJSONBool:
		return m.styles.JSONBool
	case tokJSONNull:
		return m.styles.JSONNull
	case tokJSONPunct:
		return m.styles.JSONPunct
	case tokStackHeader:
		return m.styles.StackHeader
	case tokStackFrame:
		return m.styles.StackFrame
	case tokNotice:
		return m.styles.Notice
	default:
		return m.styles.Surface
	}
}

// wrapTokenLine wraps a logical line of plain styledTokens to width terminal
// cells BEFORE applying syntax styles, ensuring ANSI escape sequences are
// never split and plain text is preserved across wrapped rows.
func (m Model) wrapTokenLine(tokens []styledToken, width, maxLines int, out *[]string) (truncated bool) {
	if width <= 0 {
		return false
	}
	if len(*out) >= maxLines {
		return true
	}
	if len(tokens) == 0 {
		*out = append(*out, m.styles.Surface.Render(strings.Repeat(" ", width)))
		return false
	}

	var cur strings.Builder
	col := 0

	flush := func() bool {
		if col < width {
			cur.WriteString(m.styles.Surface.Render(strings.Repeat(" ", width-col)))
		}
		*out = append(*out, cur.String())
		cur.Reset()
		col = 0
		return len(*out) >= maxLines
	}

	wroteAny := false
	for _, tok := range tokens {
		rem := tok.text
		if rem == "" {
			continue
		}
		st := m.styleForToken(tok)
		for rem != "" {
			avail := width - col
			if avail <= 0 {
				if flush() {
					return true
				}
				avail = width
			}

			chunk, rest, chunkW := takePrefixWidth(rem, avail)
			if chunk == "" {
				if col > 0 {
					// Wide grapheme doesn't fit in remaining cells; move to next line.
					if flush() {
						return true
					}
					continue
				}
				// Terminal width is narrower than a single wide grapheme (width == 1).
				// Advance past one cluster and emit a 1-cell fallback marker so wrapping always terminates.
				_, nextRem, _ := takeNextCluster(rem)
				if len(nextRem) == len(rem) {
					_, rSize := utf8.DecodeRuneInString(rem)
					if rSize <= 0 {
						rSize = 1
					}
					nextRem = rem[rSize:]
				}
				rem = nextRem
				ellip := m.theme.Icons.SingleEllip
				if ellip == "" {
					ellip = "."
				}
				cur.WriteString(st.Render(ellip))
				col++
				wroteAny = true
				continue
			}

			cur.WriteString(st.Render(chunk))
			col += chunkW
			wroteAny = true
			rem = rest
		}
	}

	if !wroteAny || col > 0 {
		if len(*out) >= maxLines {
			return true
		}
		flush()
	}
	return false
}

// renderRawVisibleLine renders the visible horizontal slice [hOff, hOff+width)
// of m.rawLines[idx] padded to width with explicit theme backgrounds.
func (m Model) renderRawVisibleLine(idx, hOff, width int) string {
	if width <= 0 {
		return ""
	}
	if idx < 0 || idx >= len(m.rawLines) {
		return m.styles.Surface.Render(strings.Repeat(" ", width))
	}
	line := m.rawLines[idx]
	lineW := m.rawWidths[idx]
	if hOff >= lineW {
		return m.styles.Surface.Render(strings.Repeat(" ", width))
	}

	var slice string
	var sliceW int
	if m.rawASCII[idx] {
		end := hOff + width
		if end > len(line) {
			end = len(line)
		}
		slice = line[hOff:end]
		sliceW = len(slice)
	} else {
		slice, sliceW = sliceVisibleWidth(line, hOff, width)
	}

	var b strings.Builder
	if slice != "" {
		b.WriteString(m.styles.RawText.Render(slice))
	}
	if sliceW < width {
		b.WriteString(m.styles.Surface.Render(strings.Repeat(" ", width-sliceW)))
	}
	return b.String()
}

// takePrefixWidth returns the longest prefix of plain text s whose terminal
// display width does not exceed maxW, along with the remaining suffix and the
// prefix's display width. Pure ASCII runs take an O(1) byte-slice fast path.
func takePrefixWidth(s string, maxW int) (prefix, rest string, width int) {
	if s == "" || maxW <= 0 {
		return "", s, 0
	}

	// Fast path: scan leading printable ASCII bytes (each has display width 1).
	asciiEnd := 0
	limit := len(s)
	if limit > maxW {
		limit = maxW
	}
	for asciiEnd < limit && s[asciiEnd] >= 0x20 && s[asciiEnd] < 0x7f {
		asciiEnd++
	}
	if asciiEnd == len(s) {
		return s, "", asciiEnd
	}
	if asciiEnd == maxW {
		// Check whether the immediately following rune is a non-spacing combining
		// mark (which belongs to the preceding ASCII base rune).
		if s[asciiEnd] < 0x80 {
			return s[:asciiEnd], s[asciiEnd:], asciiEnd
		}
	}

	// Bound the slice passed to lipgloss so a non-ASCII rune near the start of
	// a huge (80 KB..1 MiB) string never causes O(N^2) scanning during wrapping.
	sample := s
	if bound := maxW*8 + 256; len(sample) > bound {
		cut := bound
		for cut < len(sample) && !utf8.RuneStart(sample[cut]) {
			cut++
		}
		// Advance to an ASCII-to-ASCII boundary if one is nearby so we never
		// bisect a ZWJ or combining sequence at the sample boundary.
		for cut < len(sample) && cut < bound+64 {
			if sample[cut] >= 0x20 && sample[cut] < 0x7f && cut > 0 && sample[cut-1] < 0x80 {
				break
			}
			cut++
		}
		sample = sample[:cut]
	}

	// Grapheme-safe path via lipgloss v2 width truncation.
	if w := lipgloss.Width(sample); w <= maxW && len(sample) == len(s) {
		return s, "", w
	}
	prefix = lipgloss.NewStyle().MaxWidth(maxW).TabWidth(1).Render(sample)
	if prefix == "" {
		return "", s, 0
	}
	if strings.HasPrefix(s, prefix) {
		return prefix, s[len(prefix):], lipgloss.Width(prefix)
	}
	// Defensive fallback if lipgloss normalized anything.
	w := lipgloss.Width(prefix)
	return prefix, "", w
}

// sliceVisibleWidth extracts the horizontal window [hOff, hOff+width) from a
// sanitized non-ASCII string without splitting grapheme clusters. If a wide
// 2-cell grapheme straddles hOff, the straddling column is filled with a space
// so column alignment stays exact.
func sliceVisibleWidth(s string, hOff, width int) (string, int) {
	if s == "" || width <= 0 {
		return "", 0
	}
	rest := s
	leadPad := 0
	if hOff > 0 {
		skipped, rem, skippedW := takePrefixWidth(s, hOff)
		_ = skipped
		if rem == "" {
			return "", 0
		}
		if skippedW < hOff {
			// The next grapheme straddles hOff; skip it and fill the visible
			// portion of that cluster with spaces.
			gap := hOff - skippedW
			_, nextRem, nextW := takeNextCluster(rem)
			rest = nextRem
			visibleTail := nextW - gap
			if visibleTail > 0 {
				if visibleTail > width {
					visibleTail = width
				}
				leadPad = visibleTail
			}
		} else {
			rest = rem
		}
	}

	remWidth := width - leadPad
	if remWidth <= 0 || rest == "" {
		if leadPad > 0 {
			return strings.Repeat(" ", leadPad), leadPad
		}
		return "", 0
	}

	visible, _, visW := takePrefixWidth(rest, remWidth)
	if leadPad > 0 {
		return strings.Repeat(" ", leadPad) + visible, leadPad + visW
	}
	return visible, visW
}

// takeNextCluster splits off the leading grapheme cluster from s.
func takeNextCluster(s string) (cluster, rest string, width int) {
	if s == "" {
		return "", "", 0
	}
	for maxW := 1; maxW <= 4; maxW++ {
		c, rem, w := takePrefixWidth(s, maxW)
		if c != "" {
			return c, rem, w
		}
	}
	_, rSize := utf8.DecodeRuneInString(s)
	if rSize <= 0 {
		rSize = 1
	}
	return s[:rSize], s[rSize:], lipgloss.Width(s[:rSize])
}

// formatJSONTokenLines formats fields into pretty-printed, deterministic
// sorted-key JSON represented as logical lines of plain styledTokens.
func formatJSONTokenLines(fields map[string]any, maxLines int) (lines [][]styledToken, truncated bool) {
	if maxLines <= 0 {
		return nil, true
	}
	if len(fields) == 0 {
		return [][]styledToken{{{kind: tokJSONPunct, text: "{}"}}}, false
	}

	b := jsonTokenBuilder{maxLines: maxLines}
	b.writeObject(fields, 0, "")
	return b.lines, b.truncated
}

type jsonTokenBuilder struct {
	lines     [][]styledToken
	maxLines  int
	truncated bool
}

func (b *jsonTokenBuilder) emit(tokens ...styledToken) bool {
	if len(b.lines) >= b.maxLines {
		b.truncated = true
		return false
	}
	b.lines = append(b.lines, tokens)
	return true
}

func (b *jsonTokenBuilder) writeObject(m map[string]any, depth int, trailingComma string) bool {
	if len(m) == 0 {
		return b.emit(
			styledToken{kind: tokPlain, text: strings.Repeat("  ", depth)},
			styledToken{kind: tokJSONPunct, text: "{}" + trailingComma},
		)
	}
	if !b.emit(
		styledToken{kind: tokPlain, text: strings.Repeat("  ", depth)},
		styledToken{kind: tokJSONPunct, text: "{"},
	) {
		return false
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	childIndent := strings.Repeat("  ", depth+1)
	for i, k := range keys {
		comma := ","
		if i == len(keys)-1 {
			comma = ""
		}
		keyLit := encodeJSONString(ingest.StripControl(k))
		if !b.writeKeyValue(childIndent, keyLit, m[k], depth+1, comma) {
			return false
		}
	}

	return b.emit(
		styledToken{kind: tokPlain, text: strings.Repeat("  ", depth)},
		styledToken{kind: tokJSONPunct, text: "}" + trailingComma},
	)
}

func (b *jsonTokenBuilder) writeKeyValue(indent, keyLit string, val any, depth int, comma string) bool {
	switch v := val.(type) {
	case map[string]any:
		if len(v) == 0 {
			return b.emit(
				styledToken{kind: tokPlain, text: indent},
				styledToken{kind: tokJSONKey, text: keyLit},
				styledToken{kind: tokJSONPunct, text: ": {}" + comma},
			)
		}
		if !b.emit(
			styledToken{kind: tokPlain, text: indent},
			styledToken{kind: tokJSONKey, text: keyLit},
			styledToken{kind: tokJSONPunct, text: ": {"},
		) {
			return false
		}
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		nestedIndent := strings.Repeat("  ", depth+1)
		for i, k := range keys {
			c := ","
			if i == len(keys)-1 {
				c = ""
			}
			if !b.writeKeyValue(nestedIndent, encodeJSONString(ingest.StripControl(k)), v[k], depth+1, c) {
				return false
			}
		}
		return b.emit(
			styledToken{kind: tokPlain, text: indent},
			styledToken{kind: tokJSONPunct, text: "}" + comma},
		)

	case []any:
		if len(v) == 0 {
			return b.emit(
				styledToken{kind: tokPlain, text: indent},
				styledToken{kind: tokJSONKey, text: keyLit},
				styledToken{kind: tokJSONPunct, text: ": []" + comma},
			)
		}
		if !b.emit(
			styledToken{kind: tokPlain, text: indent},
			styledToken{kind: tokJSONKey, text: keyLit},
			styledToken{kind: tokJSONPunct, text: ": ["},
		) {
			return false
		}
		for i, elem := range v {
			c := ","
			if i == len(v)-1 {
				c = ""
			}
			if !b.writeArrayElem(elem, depth+1, c) {
				return false
			}
		}
		return b.emit(
			styledToken{kind: tokPlain, text: indent},
			styledToken{kind: tokJSONPunct, text: "]" + comma},
		)

	default:
		tok := scalarToken(v)
		row := []styledToken{
			{kind: tokPlain, text: indent},
			{kind: tokJSONKey, text: keyLit},
			{kind: tokJSONPunct, text: ": "},
			tok,
		}
		if comma != "" {
			row = append(row, styledToken{kind: tokJSONPunct, text: comma})
		}
		return b.emit(row...)
	}
}

func (b *jsonTokenBuilder) writeArrayElem(val any, depth int, comma string) bool {
	indent := strings.Repeat("  ", depth)
	switch v := val.(type) {
	case map[string]any:
		return b.writeObject(v, depth, comma)
	case []any:
		if len(v) == 0 {
			return b.emit(
				styledToken{kind: tokPlain, text: indent},
				styledToken{kind: tokJSONPunct, text: "[]" + comma},
			)
		}
		if !b.emit(
			styledToken{kind: tokPlain, text: indent},
			styledToken{kind: tokJSONPunct, text: "["},
		) {
			return false
		}
		for i, elem := range v {
			c := ","
			if i == len(v)-1 {
				c = ""
			}
			if !b.writeArrayElem(elem, depth+1, c) {
				return false
			}
		}
		return b.emit(
			styledToken{kind: tokPlain, text: indent},
			styledToken{kind: tokJSONPunct, text: "]" + comma},
		)
	default:
		tok := scalarToken(v)
		row := []styledToken{
			{kind: tokPlain, text: indent},
			tok,
		}
		if comma != "" {
			row = append(row, styledToken{kind: tokJSONPunct, text: comma})
		}
		return b.emit(row...)
	}
}

func scalarToken(v any) styledToken {
	switch val := v.(type) {
	case nil:
		return styledToken{kind: tokJSONNull, text: "null"}
	case bool:
		if val {
			return styledToken{kind: tokJSONBool, text: "true"}
		}
		return styledToken{kind: tokJSONBool, text: "false"}
	case json.Number:
		return styledToken{kind: tokJSONNumber, text: ingest.StripControl(val.String())}
	case string:
		return styledToken{kind: tokJSONString, text: encodeJSONString(ingest.StripControl(val))}
	case int:
		return styledToken{kind: tokJSONNumber, text: strconv.Itoa(val)}
	case int64:
		return styledToken{kind: tokJSONNumber, text: strconv.FormatInt(val, 10)}
	case uint64:
		return styledToken{kind: tokJSONNumber, text: strconv.FormatUint(val, 10)}
	case float64:
		return styledToken{kind: tokJSONNumber, text: strconv.FormatFloat(val, 'f', -1, 64)}
	case float32:
		return styledToken{kind: tokJSONNumber, text: strconv.FormatFloat(float64(val), 'f', -1, 32)}
	default:
		return styledToken{kind: tokJSONString, text: encodeJSONString(ingest.StripControl(fmt.Sprint(val)))}
	}
}

// encodeJSONString formats s as a JSON string literal without HTML-escaping
// '<', '>', or '&', and escaping quotes, backslashes, and control bytes.
func encodeJSONString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// formatOriginalTime returns the entry's original timestamp value and zone:
//   - Numeric JSON timestamp: raw numeric value + interpreted UTC + field name.
//   - String JSON timestamp: original string value + zone/offset.
//   - Prefix fallback (HasTime without a JSON time field): timestamp + zone + k8s prefix label.
//   - Missing timestamp: "(none)".
func formatOriginalTime(e parser.Entry, arrow string) string {
	if !e.HasTime {
		return "(none)"
	}
	if arrow == "" {
		arrow = "->"
	}
	zone := formatZone(e.Time)
	if key, raw, isNumeric, ok := e.RawTimeField(); ok {
		cleanKey := sanitizeSingleLine(key)
		cleanRaw := sanitizeSingleLine(raw)
		if isNumeric {
			return fmt.Sprintf("%s %s %s (%s, %s)", cleanRaw, arrow, e.Time.UTC().Format(time.RFC3339Nano), zone, cleanKey)
		}
		return fmt.Sprintf("%s (%s)", cleanRaw, zone)
	}
	return fmt.Sprintf("%s (%s, k8s prefix)", e.Time.Format(time.RFC3339Nano), zone)
}

func formatTimestampWithZone(t time.Time) string {
	return fmt.Sprintf("%s (%s)", t.Format(time.RFC3339Nano), formatZone(t))
}

func formatZone(t time.Time) string {
	name, offset := t.Zone()
	if offset == 0 && (name == "UTC" || name == "") {
		return "UTC"
	}
	sign := "+"
	absOff := offset
	if absOff < 0 {
		sign = "-"
		absOff = -absOff
	}
	hours := absOff / 3600
	mins := (absOff % 3600) / 60
	secs := absOff % 60
	var offStr string
	if secs != 0 {
		offStr = fmt.Sprintf("%s%02d:%02d:%02d", sign, hours, mins, secs)
	} else {
		offStr = fmt.Sprintf("%s%02d:%02d", sign, hours, mins)
	}
	compactOff := strings.ReplaceAll(offStr, ":", "")
	if name != "" && name != offStr && name != compactOff {
		return fmt.Sprintf("%s %s", name, offStr)
	}
	return offStr
}

func sanitizeSingleLine(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

func sanitizeMultiline(s string) string {
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	return ingest.StripControl(normalized)
}

func expandTabs(s string, tabW int) string {
	if tabW <= 0 || !strings.ContainsRune(s, '\t') {
		return s
	}
	return strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabW))
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] >= 0x7f {
			return false
		}
	}
	return true
}
