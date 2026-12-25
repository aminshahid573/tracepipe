// Package diff implements TracePipe's aligned two-trace diff view component.
// It consumes a pre-built *trace.TraceDiff from internal/trace and never
// recomputes tree alignment or domain logic during rendering.
package diff

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

// Side identifies which side of a matched diff row is targeted for inspection
// or line copying.
type Side uint8

const (
	// SideB targets Trace B (the comparison trace) by default.
	SideB Side = iota
	// SideA targets Trace A (the baseline trace).
	SideA
)

// String returns "A" or "B".
func (s Side) String() string {
	if s == SideA {
		return "A"
	}
	return "B"
}

type diffRowView struct {
	row        trace.DiffRow
	statusText string
	treePrefix string
	service    string
	label      string
	durAText   string
	durBText   string
	deltaText  string
	flagsText  string
	detailA    string
	detailB    string
}

type bannerLine struct {
	text string
	warn bool
}

// Model is a standalone, virtualized two-trace diff view component.
//
// All tree prefixes, sanitized labels, duration/delta text, diagnostic
// banners, and detail lines are precomputed in SetDiff so View() is
// deterministic and performs no alignment or domain computation.
type Model struct {
	diff      *trace.TraceDiff
	rows      []diffRowView
	banners   []bannerLine
	width     int
	height    int
	cursor    int
	offset    int
	selectedA uint64
	selectedB uint64
	side      Side
	theme     theme.Theme
	styles    *Styles
	emptyText string
}

// New creates a diff Model using the default light or dark theme.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a diff Model styled with t.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		theme:     t,
		styles:    &st,
		side:      SideB,
		emptyText: "No spans to compare.",
	}
}

// SetSize updates the component's viewport dimensions in terminal cells.
func (m *Model) SetSize(width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	m.width = width
	m.height = height
	m.clampViewport()
}

// SetTheme updates cached theme styles and rebuilds precomputed icon strings
// if ASCII mode changed.
func (m *Model) SetTheme(t theme.Theme) {
	asciiChanged := m.theme.IsASCII() != t.IsASCII()
	m.theme = t
	st := StylesFromTheme(t)
	m.styles = &st
	if asciiChanged && m.diff != nil {
		m.banners = buildDiagnosticBanners(m.diff, m.theme.Icons)
		m.rows = buildDiffRows(m.diff, m.theme.Icons)
	}
}

// SetEmptyText sets the fallback text shown when the diff has zero rows.
func (m *Model) SetEmptyText(text string) {
	m.emptyText = text
}

// SetDiff installs a pre-built *trace.TraceDiff, preserving the currently
// selected row by SpanB/SpanA Seq when still present.
func (m *Model) SetDiff(d *trace.TraceDiff) {
	m.applyDiff(d, false)
}

// ResetDiff installs a pre-built *trace.TraceDiff and resets selection to row 0.
func (m *Model) ResetDiff(d *trace.TraceDiff) {
	m.side = SideB
	m.applyDiff(d, true)
}

// Clear resets the diff component to an empty state.
func (m *Model) Clear() {
	m.diff = nil
	m.rows = nil
	m.banners = nil
	m.cursor = 0
	m.offset = 0
	m.selectedA = 0
	m.selectedB = 0
	m.side = SideB
}

func (m *Model) applyDiff(d *trace.TraceDiff, resetPos bool) {
	m.diff = d
	if d == nil {
		m.rows = nil
		m.banners = nil
		m.cursor = 0
		m.offset = 0
		m.selectedA = 0
		m.selectedB = 0
		return
	}

	m.banners = buildDiagnosticBanners(d, m.theme.Icons)
	m.rows = buildDiffRows(d, m.theme.Icons)

	if len(m.rows) == 0 {
		m.cursor = 0
		m.offset = 0
		m.selectedA = 0
		m.selectedB = 0
		return
	}

	if resetPos {
		m.cursor = 0
		m.offset = 0
	} else if m.selectedA != 0 || m.selectedB != 0 {
		matched := findRowBySeqs(m.rows, m.selectedA, m.selectedB)
		if matched >= 0 {
			rel := m.cursor - m.offset
			m.cursor = matched
			m.offset = matched - rel
		}
	}

	m.clampViewport()
	m.syncSelectedSeqs()
}

func findRowBySeqs(rows []diffRowView, seqA, seqB uint64) int {
	// Prefer exact pair match first.
	if seqA != 0 && seqB != 0 {
		for i := range rows {
			r := rows[i].row
			if r.SpanA != nil && r.SpanB != nil && r.SpanA.Entry.Seq == seqA && r.SpanB.Entry.Seq == seqB {
				return i
			}
		}
	}
	if seqB != 0 {
		for i := range rows {
			if rows[i].row.SpanB != nil && rows[i].row.SpanB.Entry.Seq == seqB {
				return i
			}
		}
	}
	if seqA != 0 {
		for i := range rows {
			if rows[i].row.SpanA != nil && rows[i].row.SpanA.Entry.Seq == seqA {
				return i
			}
		}
	}
	return -1
}

func buildDiagnosticBanners(d *trace.TraceDiff, ic theme.Icons) []bannerLine {
	if d == nil {
		return nil
	}
	dash := ic.EmDash
	if dash == "" {
		dash = "-"
	}
	sep := ic.Sep
	if sep == "" {
		sep = " | "
	}

	idA := formatBannerTraceID(d.IDA, ic)
	idB := formatBannerTraceID(d.IDB, ic)

	var out []bannerLine
	switch {
	case d.MissingA && d.MissingB:
		out = append(out, bannerLine{
			text: fmt.Sprintf("Traces A (%s) and B (%s) evicted or absent from buffer", idA, idB),
			warn: true,
		})
	case d.MissingA:
		out = append(out, bannerLine{
			text: fmt.Sprintf("Trace A (%s) evicted or absent from buffer %s showing Trace B only", idA, dash),
			warn: true,
		})
	case d.MissingB:
		out = append(out, bannerLine{
			text: fmt.Sprintf("Trace B (%s) evicted or absent from buffer %s showing Trace A only", idB, dash),
			warn: true,
		})
	}

	if d.SameTrace {
		out = append(out, bannerLine{
			text: fmt.Sprintf("Comparing trace %s with itself", idA),
			warn: false,
		})
	}

	var slowParts []string
	var p95 time.Duration
	if d.TraceA != nil && d.TraceA.Slow {
		dur, _ := d.TraceA.EffectiveDuration()
		slowParts = append(slowParts, "A:"+FormatDuration(dur))
		p95 = d.TraceA.SlowP95
	}
	if d.TraceB != nil && d.TraceB.Slow {
		dur, _ := d.TraceB.EffectiveDuration()
		slowParts = append(slowParts, "B:"+FormatDuration(dur))
		if p95 == 0 {
			p95 = d.TraceB.SlowP95
		}
	}
	if len(slowParts) > 0 {
		out = append(out, bannerLine{
			text: fmt.Sprintf("[SLOW] %s (>p95:%s)", strings.Join(slowParts, sep), FormatDuration(p95)),
			warn: true,
		})
	}

	var anomalies []string
	if note := formatTraceAnomalies("A", d.TraceA, sep); note != "" {
		anomalies = append(anomalies, note)
	}
	if note := formatTraceAnomalies("B", d.TraceB, sep); note != "" {
		anomalies = append(anomalies, note)
	}
	if len(anomalies) > 0 {
		out = append(out, bannerLine{
			text: "Notes: " + strings.Join(anomalies, sep),
			warn: false,
		})
	}

	return out
}

func formatBannerTraceID(id string, ic theme.Icons) string {
	clean := sanitizeSingleLine(id)
	if clean == "" {
		return "unknown"
	}
	return ic.FormatTraceID(clean, theme.MaxCompactTraceBadgeWidth)
}

func formatTraceAnomalies(label string, tr *trace.Trace, sep string) string {
	if tr == nil {
		return ""
	}
	var parts []string
	if tr.CycleBreakCount > 0 {
		if tr.CycleBreakCount == 1 {
			parts = append(parts, "1 cycle broken")
		} else {
			parts = append(parts, fmt.Sprintf("%d cycles broken", tr.CycleBreakCount))
		}
	}
	if tr.OrphanCount > 0 {
		if tr.OrphanCount == 1 {
			parts = append(parts, "1 orphan")
		} else {
			parts = append(parts, fmt.Sprintf("%d orphans", tr.OrphanCount))
		}
	}
	if tr.DuplicateIDCount > 0 {
		if tr.DuplicateIDCount == 1 {
			parts = append(parts, "1 duplicate span_id")
		} else {
			parts = append(parts, fmt.Sprintf("%d duplicate span_ids", tr.DuplicateIDCount))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return label + ": " + strings.Join(parts, sep)
}

func buildDiffRows(d *trace.TraceDiff, ic theme.Icons) []diffRowView {
	if d == nil || len(d.Rows) == 0 {
		return nil
	}
	prefixes := computeDiffTreePrefixes(d.Rows, d.HasParentLinks, ic)
	out := make([]diffRowView, len(d.Rows))
	for i, r := range d.Rows {
		svc := sanitizeSingleLine(r.Service)
		lblA := sanitizeSingleLine(r.LabelA)
		lblB := sanitizeSingleLine(r.LabelB)

		label := formatDiffLabel(r, lblA, lblB, ic)
		statusText := formatStatusChar(r)
		durA := formatSpanSideDur(r.SpanA, r.HasDurationA, r.DurationA)
		durB := formatSpanSideDur(r.SpanB, r.HasDurationB, r.DurationB)
		deltaText := formatRowDelta(r)
		flagsText := formatRowFlags(r)

		out[i] = diffRowView{
			row:        r,
			statusText: statusText,
			treePrefix: prefixes[i],
			service:    svc,
			label:      label,
			durAText:   durA,
			durBText:   durB,
			deltaText:  deltaText,
			flagsText:  flagsText,
			detailA:    formatSideDetail("A", r.SpanA, durA, lblA),
			detailB:    formatSideDetail("B", r.SpanB, durB, lblB),
		}
	}
	return out
}

// computeDiffTreePrefixes computes pre-order tree prefixes in O(N) directly
// from each DiffRow's Depth.
func computeDiffTreePrefixes(rows []trace.DiffRow, hasParentLinks bool, ic theme.Icons) []string {
	n := len(rows)
	prefixes := make([]string, n)
	if n == 0 || !hasParentLinks {
		return prefixes
	}

	// Row i is the last sibling at its depth iff the next row with depth <=
	// rows[i].Depth either does not exist or has strictly smaller depth.
	isLast := make([]bool, n)
	type idxDepth struct {
		idx   int
		depth int
	}
	// Track the last seen row at each active depth using a monotonic stack.
	stack := make([]idxDepth, 0, 16)
	for i := range rows {
		d := rows[i].Depth
		for len(stack) > 0 && stack[len(stack)-1].depth > d {
			isLast[stack[len(stack)-1].idx] = true
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 && stack[len(stack)-1].depth == d {
			stack[len(stack)-1].idx = i
		} else {
			stack = append(stack, idxDepth{idx: i, depth: d})
		}
	}
	for _, item := range stack {
		isLast[item.idx] = true
	}

	var hasMoreAtDepth []bool
	var b strings.Builder
	for i, r := range rows {
		if r.Depth <= 0 {
			hasMoreAtDepth = hasMoreAtDepth[:0]
			prefixes[i] = ""
			continue
		}
		if len(hasMoreAtDepth) < r.Depth {
			grown := make([]bool, r.Depth)
			copy(grown, hasMoreAtDepth)
			hasMoreAtDepth = grown
		} else {
			hasMoreAtDepth = hasMoreAtDepth[:r.Depth]
		}
		last := isLast[i]
		hasMoreAtDepth[r.Depth-1] = !last

		b.Reset()
		for d := 0; d < r.Depth-1; d++ {
			if hasMoreAtDepth[d] {
				b.WriteString(ic.TreeVert)
			} else {
				b.WriteString("   ")
			}
		}
		if last {
			b.WriteString(ic.TreeLast)
		} else {
			b.WriteString(ic.TreeBranch)
		}
		prefixes[i] = b.String()
	}
	return prefixes
}

func formatStatusChar(r trace.DiffRow) string {
	switch r.Kind {
	case trace.DiffOnlyA:
		return "-"
	case trace.DiffOnlyB:
		return "+"
	default:
		if r.Changed() {
			return "~"
		}
		return "="
	}
}

func formatDiffLabel(r trace.DiffRow, lblA, lblB string, ic theme.Icons) string {
	switch r.Kind {
	case trace.DiffOnlyA:
		return lblA
	case trace.DiffOnlyB:
		return lblB
	default:
		if lblA == lblB || lblA == "" {
			return lblB
		}
		if lblB == "" {
			return lblA
		}
		arrow := ic.Arrow
		if arrow == "" {
			arrow = "->"
		}
		return lblA + " " + arrow + " " + lblB
	}
}

func formatSpanSideDur(sp *trace.Span, hasDur bool, dur time.Duration) string {
	if sp == nil {
		return "--"
	}
	if hasDur {
		return FormatDuration(dur)
	}
	if sp.HasTiming {
		return "point"
	}
	return "--"
}

func formatRowDelta(r trace.DiffRow) string {
	switch r.Kind {
	case trace.DiffOnlyA:
		return "only A"
	case trace.DiffOnlyB:
		return "only B"
	default:
		if !r.HasDelta {
			return "--"
		}
		return FormatSignedDuration(r.Delta)
	}
}

func formatRowFlags(r trace.DiffRow) string {
	var parts []string
	switch r.ErrorChange {
	case trace.ErrorAdded:
		parts = append(parts, "[ERR+]")
	case trace.ErrorResolved:
		parts = append(parts, "[ERR-]")
	case trace.ErrorBoth:
		parts = append(parts, "[ERR]")
	}
	hasCycle := (r.SpanA != nil && r.SpanA.CycleBroken) || (r.SpanB != nil && r.SpanB.CycleBroken)
	hasOrphan := (r.SpanA != nil && r.SpanA.Orphan) || (r.SpanB != nil && r.SpanB.Orphan)
	hasDup := (r.SpanA != nil && r.SpanA.DuplicateID) || (r.SpanB != nil && r.SpanB.DuplicateID)
	if hasCycle {
		parts = append(parts, "[cycle]")
	}
	if hasOrphan {
		parts = append(parts, "[orphan]")
	}
	if hasDup {
		parts = append(parts, "[dup]")
	}
	return strings.Join(parts, " ")
}

func formatSideDetail(side string, sp *trace.Span, durText, lbl string) string {
	if sp == nil {
		return side + ": --"
	}
	lvl := sp.Entry.Entry.Level.Short()
	if lbl != "" {
		return fmt.Sprintf("%s: %s %s %s", side, durText, lvl, lbl)
	}
	return fmt.Sprintf("%s: %s %s", side, durText, lvl)
}

func sanitizeSingleLine(s string) string {
	if s == "" {
		return ""
	}
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

// FormatDuration formats a duration compactly for diff columns.
func FormatDuration(d time.Duration) string {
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

// FormatSignedDuration formats a duration delta with an explicit leading '+'
// for positive regressions, '-' for speedups, and "0ms" for zero.
func FormatSignedDuration(d time.Duration) string {
	if d == 0 {
		return "0ms"
	}
	if d > 0 {
		return "+" + FormatDuration(d)
	}
	return FormatDuration(d)
}

// Width returns the viewport width in cells.
func (m Model) Width() int { return m.width }

// Height returns the viewport height in lines.
func (m Model) Height() int { return m.height }

// Diff returns the currently installed *trace.TraceDiff (may be nil).
func (m Model) Diff() *trace.TraceDiff { return m.diff }

// RowCount returns the total number of aligned diff rows.
func (m Model) RowCount() int { return len(m.rows) }

// Cursor returns the 0-based index of the selected diff row.
func (m Model) Cursor() int { return m.cursor }

// Offset returns the 0-based index of the top visible diff row.
func (m Model) Offset() int { return m.offset }

// InspectSide returns the preferred side (SideA or SideB) when inspecting or
// copying a matched diff row.
func (m Model) InspectSide() Side { return m.side }

// ToggleSide flips the active inspect side between SideA and SideB.
func (m *Model) ToggleSide() Side {
	if m.side == SideA {
		m.side = SideB
	} else {
		m.side = SideA
	}
	return m.side
}

// SelectedRow returns the currently selected trace.DiffRow if present.
func (m Model) SelectedRow() (trace.DiffRow, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return trace.DiffRow{}, false
	}
	return m.rows[m.cursor].row, true
}

// SelectedEntry returns the StoredEntry and resolved Side for the currently
// selected diff row (respecting InspectSide on matched rows, and falling back
// to the sole present span on OnlyA / OnlyB rows).
func (m Model) SelectedEntry() (store.StoredEntry, Side, bool) {
	r, ok := m.SelectedRow()
	if !ok {
		return store.StoredEntry{}, SideB, false
	}
	switch r.Kind {
	case trace.DiffOnlyA:
		if r.SpanA != nil {
			return r.SpanA.Entry, SideA, true
		}
	case trace.DiffOnlyB:
		if r.SpanB != nil {
			return r.SpanB.Entry, SideB, true
		}
	default:
		if m.side == SideA && r.SpanA != nil {
			return r.SpanA.Entry, SideA, true
		}
		if r.SpanB != nil {
			return r.SpanB.Entry, SideB, true
		}
		if r.SpanA != nil {
			return r.SpanA.Entry, SideA, true
		}
	}
	return store.StoredEntry{}, SideB, false
}

// BodyHeight returns the number of visible diff rows in the current layout.
func (m Model) BodyHeight() int {
	return m.computeLayout().bodyH
}

// BannerLines returns the plain text diagnostic/missing-trace banner lines.
func (m Model) BannerLines() []string {
	if len(m.banners) == 0 {
		return nil
	}
	out := make([]string, len(m.banners))
	for i, b := range m.banners {
		out[i] = b.text
	}
	return out
}
