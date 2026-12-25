// Package waterfall implements TracePipe's span waterfall view component with
// missing-field fallbacks. It consumes a pre-built *trace.Trace from
// internal/trace and never recomputes tree, timing, or critical-path domain
// logic during rendering.
package waterfall

import (
	"fmt"
	"strings"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

// FallbackMode classifies the waterfall presentation tier derived from a
// *trace.Trace's structural diagnostics:
//
//	ModeFull           -> full nested span waterfall with duration bars
//	ModeNestedTimeline -> nested span tree with point markers (durations missing)
//	ModeFlatDuration   -> flat duration bars (hierarchy / span IDs missing)
//	ModeEventTimeline  -> flat event timeline with point markers (hierarchy & durations missing)
//	ModeArrivalList    -> arrival-order entry list (timestamps missing)
//	ModeEmpty          -> trace has no live spans
type FallbackMode uint8

const (
	ModeEmpty FallbackMode = iota
	ModeFull
	ModeNestedTimeline
	ModeFlatDuration
	ModeEventTimeline
	ModeArrivalList
)

// String returns a human-readable identifier for m.
func (m FallbackMode) String() string {
	switch m {
	case ModeFull:
		return "full"
	case ModeNestedTimeline:
		return "nested-timeline"
	case ModeFlatDuration:
		return "flat-duration"
	case ModeEventTimeline:
		return "event-timeline"
	case ModeArrivalList:
		return "arrival-list"
	default:
		return "empty"
	}
}

type spanRow struct {
	span       *trace.Span
	treePrefix string
	service    string
	label      string
	durText    string
	offsetText string
	flagsText  string
	detailText string
}

type bannerLine struct {
	text string
	warn bool
}

// Model is a standalone, virtualized waterfall view component.
//
// All tree prefixes, sanitized labels, fallback diagnostics, and detail lines
// are precomputed in SetTrace / SetTraceWithAnchor so View() is deterministic
// and performs no tree reconstruction or domain computation.
type Model struct {
	tr          *trace.Trace
	mode        FallbackMode
	rows        []spanRow
	banners     []bannerLine
	width       int
	height      int
	cursor      int
	offset      int
	selectedSeq uint64
	theme       theme.Theme
	styles      *Styles
	emptyText   string
}

// New creates a waterfall Model using the default light or dark theme.
func New(isDark bool) Model {
	return NewWithTheme(theme.Default(isDark))
}

// NewWithTheme creates a waterfall Model styled with t.
func NewWithTheme(t theme.Theme) Model {
	st := StylesFromTheme(t)
	return Model{
		theme:     t,
		styles:    &st,
		emptyText: "No spans to display.",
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

// SetDark switches the component's default light or dark theme.
func (m *Model) SetDark(isDark bool) {
	m.SetTheme(theme.Default(isDark).WithASCII(m.theme.IsASCII()))
}

// SetTheme updates cached theme styles and rebuilds precomputed icon text if
// ASCII mode changed.
func (m *Model) SetTheme(t theme.Theme) {
	asciiChanged := m.theme.IsASCII() != t.IsASCII()
	m.theme = t
	st := StylesFromTheme(t)
	m.styles = &st
	if asciiChanged && m.tr != nil && len(m.tr.Spans) > 0 {
		m.banners = buildDiagnosticBanners(m.tr, m.mode, m.theme.Icons)
		m.rows = buildSpanRows(m.tr, m.theme.Icons)
	}
}

// SetEmptyText sets the fallback text shown when the trace has zero spans.
func (m *Model) SetEmptyText(text string) {
	m.emptyText = text
}

// SetTrace installs a pre-built *trace.Trace, preserving the currently selected
// entry by Seq when still present (otherwise clamping cleanly).
func (m *Model) SetTrace(tr *trace.Trace) {
	m.applyTrace(tr, m.selectedSeq, false)
}

// SetTraceWithAnchor installs a pre-built *trace.Trace and anchors selection on
// anchorSeq if found, or on the first span (index 0) when anchorSeq is 0 or
// absent from tr.
func (m *Model) SetTraceWithAnchor(tr *trace.Trace, anchorSeq uint64) {
	m.applyTrace(tr, anchorSeq, true)
}

// Clear resets the waterfall to an empty state.
func (m *Model) Clear() {
	m.tr = nil
	m.mode = ModeEmpty
	m.rows = nil
	m.banners = nil
	m.cursor = 0
	m.offset = 0
	m.selectedSeq = 0
}

func (m *Model) applyTrace(tr *trace.Trace, targetSeq uint64, resetIfMissing bool) {
	m.tr = tr
	if tr == nil || len(tr.Spans) == 0 {
		m.mode = ModeEmpty
		m.rows = nil
		m.banners = nil
		m.cursor = 0
		m.offset = 0
		m.selectedSeq = 0
		return
	}

	m.mode = classifyFallbackMode(tr)
	m.banners = buildDiagnosticBanners(tr, m.mode, m.theme.Icons)
	m.rows = buildSpanRows(tr, m.theme.Icons)

	matched := -1
	if targetSeq != 0 {
		for i, r := range m.rows {
			if r.span.Entry.Seq == targetSeq {
				matched = i
				break
			}
		}
	}

	switch {
	case matched >= 0:
		rel := m.cursor - m.offset
		m.cursor = matched
		if resetIfMissing {
			// Center anchored span when trace overflows the viewport, or start at 0 when it fits.
			bh := m.BodyHeight()
			if bh > 0 && len(m.rows) > bh {
				m.offset = matched - bh/2
			} else {
				m.offset = 0
			}
		} else {
			m.offset = matched - rel
		}
	case resetIfMissing:
		m.cursor = 0
		m.offset = 0
	}

	m.clampViewport()
	if m.cursor >= 0 && m.cursor < len(m.rows) {
		m.selectedSeq = m.rows[m.cursor].span.Entry.Seq
	} else {
		m.selectedSeq = 0
	}
}

func classifyFallbackMode(tr *trace.Trace) FallbackMode {
	if tr == nil || len(tr.Spans) == 0 {
		return ModeEmpty
	}
	if !tr.HasTimeline {
		return ModeArrivalList
	}
	if tr.HasDurations {
		if tr.HasParentLinks {
			return ModeFull
		}
		if len(tr.Spans) == 1 && tr.HasSpanIDs {
			return ModeFull
		}
		return ModeFlatDuration
	}
	if tr.HasParentLinks {
		return ModeNestedTimeline
	}
	return ModeEventTimeline
}

func buildDiagnosticBanners(tr *trace.Trace, mode FallbackMode, ic theme.Icons) []bannerLine {
	if tr == nil || len(tr.Spans) == 0 {
		return nil
	}

	dash := ic.EmDash
	if dash == "" {
		dash = "-"
	}

	var out []bannerLine
	if tr.Slow {
		durText := FormatDuration(tr.Duration)
		if effDur, ok := tr.EffectiveDuration(); ok {
			durText = FormatDuration(effDur)
		}
		p95Text := FormatDuration(tr.SlowP95)
		slowText := fmt.Sprintf("[SLOW] %s exceeds rolling p95 %s", durText, p95Text)
		if tr.SlowSampleCount > 0 {
			slowText = fmt.Sprintf("[SLOW] %s exceeds rolling p95 %s (%d traces)", durText, p95Text, tr.SlowSampleCount)
		}
		out = append(out, bannerLine{
			text: slowText,
			warn: true,
		})
	}
	switch mode {
	case ModeArrivalList:
		missing := []string{"timestamps (time, ts, timestamp, @timestamp, datetime, start_time, start)"}
		if !tr.HasSpanIDs && !tr.HasParentLinks {
			missing = append(missing, "span_id/spanId & parent_span_id/parentSpanId")
		}
		if !tr.HasDurations {
			missing = append(missing, "duration_ms/latency_ms/elapsed_ms/duration")
		}
		out = append(out, bannerLine{
			text: "Arrival-order list: missing " + strings.Join(missing, "; "),
			warn: true,
		})

	case ModeEventTimeline:
		if !tr.HasSpanIDs {
			out = append(out, bannerLine{
				text: "Flat event timeline: no span_id/spanId, parent_span_id/parentSpanId, or duration fields (duration_ms, latency_ms, elapsed_ms, duration) " + dash + " point markers only",
				warn: true,
			})
		} else if len(tr.Spans) > 1 {
			out = append(out, bannerLine{
				text: "Flat event timeline: no parent_span_id/parentSpanId links or duration fields (duration_ms, latency_ms, elapsed_ms, duration) " + dash + " point markers only",
				warn: true,
			})
		} else {
			out = append(out, bannerLine{
				text: "Event timeline: no duration fields (duration_ms, latency_ms, elapsed_ms, duration, elapsed, latency) " + dash + " point markers only",
				warn: true,
			})
		}

	case ModeNestedTimeline:
		out = append(out, bannerLine{
			text: "Nested point timeline: no duration fields (duration_ms, latency_ms, elapsed_ms, duration, elapsed, latency) " + dash + " critical path unavailable",
			warn: true,
		})

	case ModeFlatDuration:
		switch {
		case !tr.HasSpanIDs:
			out = append(out, bannerLine{
				text: "Flat duration bars: no span_id/spanId or parent_span_id/parentSpanId fields for nesting",
				warn: true,
			})
		case tr.OrphanCount > 0:
			out = append(out, bannerLine{
				text: "Flat duration bars: parent_span_id/parentSpanId targets missing " + dash + " spans promoted to roots",
				warn: true,
			})
		default:
			out = append(out, bannerLine{
				text: "Flat duration bars: no parent_span_id/parentSpanId links found for nesting",
				warn: true,
			})
		}
	}

	if anomaly := formatAnomalySummary(tr, ic); anomaly != "" {
		out = append(out, bannerLine{
			text: "Notes: " + anomaly,
			warn: false,
		})
	}

	return out
}

func formatAnomalySummary(tr *trace.Trace, ic theme.Icons) string {
	if tr == nil {
		return ""
	}
	var parts []string
	if tr.OrphanCount > 0 {
		if tr.OrphanCount == 1 {
			parts = append(parts, "1 orphan promoted to root")
		} else {
			parts = append(parts, fmt.Sprintf("%d orphans promoted to roots", tr.OrphanCount))
		}
	}
	if tr.DuplicateIDCount > 0 {
		if tr.DuplicateIDCount == 1 {
			parts = append(parts, "1 duplicate span_id")
		} else {
			parts = append(parts, fmt.Sprintf("%d duplicate span_ids", tr.DuplicateIDCount))
		}
	}
	if tr.CycleBreakCount > 0 {
		if tr.CycleBreakCount == 1 {
			parts = append(parts, "1 cycle broken")
		} else {
			parts = append(parts, fmt.Sprintf("%d cycles broken", tr.CycleBreakCount))
		}
	}
	sep := ic.Sep
	if sep == "" {
		sep = " | "
	}
	return strings.Join(parts, sep)
}

func buildSpanRows(tr *trace.Trace, ic theme.Icons) []spanRow {
	prefixes := computeTreePrefixes(tr, ic)
	rows := make([]spanRow, len(tr.Spans))
	for i, sp := range tr.Spans {
		svc := sanitizeSingleLine(sp.Entry.Entry.Service)
		label := formatSpanLabel(sp)

		var durText string
		switch {
		case !sp.IsPoint:
			durText = FormatDuration(sp.Duration)
		case sp.HasTiming:
			durText = "point"
		default:
			durText = "--"
		}

		offsetText := "--"
		if sp.HasTiming && tr.HasTimeline {
			offsetText = FormatOffset(sp.Offset)
		}

		flagsText := formatSpanFlags(sp)
		detailText := formatSpanDetail(sp, tr.HasTimeline, svc, durText, offsetText, ic)

		rows[i] = spanRow{
			span:       sp,
			treePrefix: prefixes[i],
			service:    svc,
			label:      label,
			durText:    durText,
			offsetText: offsetText,
			flagsText:  flagsText,
			detailText: detailText,
		}
	}
	return rows
}

func computeTreePrefixes(tr *trace.Trace, ic theme.Icons) []string {
	n := len(tr.Spans)
	prefixes := make([]string, n)
	if n == 0 || !tr.HasParentLinks {
		return prefixes
	}

	isLastChild := make(map[*trace.Span]bool, n)
	for _, sp := range tr.Spans {
		if len(sp.Children) > 0 {
			isLastChild[sp.Children[len(sp.Children)-1]] = true
		}
	}

	// Because tr.Spans is in pre-order, maintain active ancestor continuation
	// flags by depth in O(N) total work.
	var hasMoreAtDepth []bool
	var b strings.Builder
	for i, sp := range tr.Spans {
		if sp.Depth <= 0 {
			hasMoreAtDepth = hasMoreAtDepth[:0]
			prefixes[i] = ""
			continue
		}
		if len(hasMoreAtDepth) < sp.Depth {
			grown := make([]bool, sp.Depth)
			copy(grown, hasMoreAtDepth)
			hasMoreAtDepth = grown
		} else {
			hasMoreAtDepth = hasMoreAtDepth[:sp.Depth]
		}
		last := isLastChild[sp]
		hasMoreAtDepth[sp.Depth-1] = !last

		b.Reset()
		for d := 0; d < sp.Depth-1; d++ {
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

func formatSpanLabel(sp *trace.Span) string {
	e := sp.Entry.Entry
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
	} else if sp.SpanID != "" {
		msg = sanitizeSingleLine(sp.SpanID)
	}
	if e.Truncated {
		if msg == "" {
			return "[trunc]"
		}
		return msg + " [trunc]"
	}
	return msg
}

func formatSpanFlags(sp *trace.Span) string {
	var parts []string
	var sym strings.Builder
	if sp.IsError {
		sym.WriteByte('!')
	}
	if sp.Critical {
		sym.WriteByte('*')
	}
	if sym.Len() > 0 {
		parts = append(parts, sym.String())
	}
	if sp.Orphan {
		parts = append(parts, "[orphan]")
	}
	if sp.DuplicateID {
		parts = append(parts, "[dup]")
	}
	if sp.CycleBroken {
		parts = append(parts, "[cycle]")
	}
	return strings.Join(parts, " ")
}

func formatSpanDetail(sp *trace.Span, hasTimeline bool, svc, durText, offsetText string, ic theme.Icons) string {
	var parts []string
	if svc != "" {
		parts = append(parts, svc)
	}
	if sp.SpanID != "" {
		parts = append(parts, "span:"+sanitizeSingleLine(sp.SpanID))
	}
	if sp.ParentSpanID != "" {
		parts = append(parts, "parent:"+sanitizeSingleLine(sp.ParentSpanID))
	}
	if !sp.IsPoint {
		parts = append(parts, "dur:"+durText)
		if sp.HasTiming {
			parts = append(parts, "self:"+FormatDuration(sp.SelfTime))
		}
	} else if sp.HasTiming {
		parts = append(parts, "point")
	}
	if hasTimeline && sp.HasTiming {
		parts = append(parts, "offset:"+offsetText)
	}
	if sp.Critical {
		parts = append(parts, "[CRIT~]")
	}
	if sp.IsError {
		parts = append(parts, "[ERR]")
	}
	if sp.Orphan {
		parts = append(parts, "[ORPHAN]")
	}
	if sp.DuplicateID {
		parts = append(parts, "[DUP]")
	}
	if sp.CycleBroken {
		parts = append(parts, "[CYCLE]")
	}
	if len(parts) == 0 {
		return "(no span metadata)"
	}
	sep := ic.Sep
	if sep == "" {
		sep = " | "
	}
	return strings.Join(parts, sep)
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

// Width returns the viewport width in cells.
func (m Model) Width() int { return m.width }

// Height returns the viewport height in lines.
func (m Model) Height() int { return m.height }

// Trace returns the currently installed *trace.Trace (may be nil).
func (m Model) Trace() *trace.Trace { return m.tr }

// FallbackMode returns the active presentation mode derived from Trace diagnostics.
func (m Model) FallbackMode() FallbackMode { return m.mode }

// SpanCount returns the total number of spans loaded into the waterfall.
func (m Model) SpanCount() int { return len(m.rows) }

// Cursor returns the 0-based index of the selected span.
func (m Model) Cursor() int { return m.cursor }

// Offset returns the 0-based index of the top visible span row.
func (m Model) Offset() int { return m.offset }

// SelectedSeq returns the Seq of the currently selected span, or 0 if none.
func (m Model) SelectedSeq() uint64 { return m.selectedSeq }

// SelectedSpan returns the currently selected *trace.Span if present.
func (m Model) SelectedSpan() (*trace.Span, bool) {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil, false
	}
	return m.rows[m.cursor].span, true
}

// SelectedEntry returns the StoredEntry backing the currently selected span.
func (m Model) SelectedEntry() (store.StoredEntry, bool) {
	sp, ok := m.SelectedSpan()
	if !ok {
		return store.StoredEntry{}, false
	}
	return sp.Entry, true
}

// BodyHeight returns the number of visible span rows in the current layout.
func (m Model) BodyHeight() int {
	return m.computeLayout().bodyH
}

// BannerLines returns the plain text diagnostic/missing-field banner lines.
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
