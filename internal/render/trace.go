package render

import (
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

const (
	defaultRenderWidth = 100
	traceDurColW       = 7 // "999.9ms"
	traceOffsetColW    = 8 // "+999.9ms"
)

// TraceJSON is the strict --json schema for `tracepipe trace <id>` defined in
// docs/spec.md.
type TraceJSON struct {
	TraceID           string          `json:"trace_id"`
	TotalMS           int64           `json:"total_ms"`
	SpanCount         int             `json:"span_count"`
	ErrorCount        int             `json:"error_count"`
	CriticalPathCount int             `json:"critical_path_count"`
	Services          []string        `json:"services"`
	Spans             []TraceSpanJSON `json:"spans"`
}

// TraceSpanJSON is a single span element within TraceJSON.
type TraceSpanJSON struct {
	SpanID     string `json:"span_id"`
	ParentID   string `json:"parent_id"`
	Service    string `json:"service"`
	Level      string `json:"level"`
	Message    string `json:"message"`
	OffsetMS   int64  `json:"offset_ms"`
	DurationMS int64  `json:"duration_ms"`
	IsPoint    bool   `json:"is_point"`
	IsError    bool   `json:"is_error"`
	IsCritical bool   `json:"is_critical"`
}

// BuildTraceJSON converts a reconstructed *trace.Trace into the exact JSON
// output payload specified by docs/spec.md, sanitizing all untrusted strings
// and ensuring slice fields encode as [] rather than null.
func BuildTraceJSON(tr *trace.Trace) TraceJSON {
	out := TraceJSON{
		Services: make([]string, 0),
		Spans:    make([]TraceSpanJSON, 0),
	}
	if tr == nil {
		return out
	}

	out.TraceID = SanitizeInline(tr.ID)
	if totalDur, ok := traceTotalDuration(tr); ok {
		out.TotalMS = durationToMS(totalDur)
	}
	out.SpanCount = len(tr.Spans)
	out.ErrorCount = tr.ErrorCount
	out.CriticalPathCount = len(tr.CriticalPath)

	seenSvc := make(map[string]struct{}, tr.ServiceCount)
	out.Spans = make([]TraceSpanJSON, 0, len(tr.Spans))
	for _, sp := range tr.Spans {
		svc := SanitizeInline(sp.Entry.Entry.Service)
		if svc != "" {
			if _, ok := seenSvc[svc]; !ok {
				seenSvc[svc] = struct{}{}
				out.Services = append(out.Services, svc)
			}
		}

		var offsetMS int64
		if tr.HasTimeline && sp.HasTiming {
			offsetMS = durationToMS(sp.Offset)
		}
		var durMS int64
		if !sp.IsPoint {
			durMS = durationToMS(sp.Duration)
		}

		out.Spans = append(out.Spans, TraceSpanJSON{
			SpanID:     SanitizeInline(sp.SpanID),
			ParentID:   SanitizeInline(sp.ParentSpanID),
			Service:    svc,
			Level:      sp.Entry.Entry.Level.Short(),
			Message:    SanitizeInline(sp.Entry.Entry.Message),
			OffsetMS:   offsetMS,
			DurationMS: durMS,
			IsPoint:    sp.IsPoint,
			IsError:    sp.IsError,
			IsCritical: sp.Critical,
		})
	}
	return out
}

// RenderTrace writes a static rendering of tr to w according to opts (TTY
// styled, plain zero-ANSI, strict JSON, or GitHub-flavored Markdown).
func RenderTrace(w io.Writer, tr *trace.Trace, opts Options) error {
	if w == nil {
		return ErrNilWriter
	}
	switch opts.EffectiveFormat() {
	case FormatJSON:
		return WriteJSON(w, BuildTraceJSON(tr))
	case FormatMarkdown:
		_, err := io.WriteString(w, renderTraceMarkdown(tr, opts))
		return err
	default:
		_, err := io.WriteString(w, renderTraceTerminal(tr, opts))
		return err
	}
}

type traceFallbackMode uint8

const (
	traceModeEmpty traceFallbackMode = iota
	traceModeFull
	traceModeNestedTimeline
	traceModeFlatDuration
	traceModeEventTimeline
	traceModeArrivalList
)

func classifyTraceMode(tr *trace.Trace) traceFallbackMode {
	if tr == nil || len(tr.Spans) == 0 {
		return traceModeEmpty
	}
	if !tr.HasTimeline {
		return traceModeArrivalList
	}
	if tr.HasDurations {
		if tr.HasParentLinks {
			return traceModeFull
		}
		if len(tr.Spans) == 1 && tr.HasSpanIDs {
			return traceModeFull
		}
		return traceModeFlatDuration
	}
	if tr.HasParentLinks {
		return traceModeNestedTimeline
	}
	return traceModeEventTimeline
}

type traceNote struct {
	text string
	warn bool
}

func buildTraceNotes(tr *trace.Trace, mode traceFallbackMode, ic theme.Icons) []traceNote {
	if tr == nil || len(tr.Spans) == 0 {
		return nil
	}

	dash := ic.EmDash
	if dash == "" {
		dash = "-"
	}

	var notes []traceNote
	if tr.Slow {
		durText := formatDuration(tr.Duration)
		if effDur, ok := tr.EffectiveDuration(); ok {
			durText = formatDuration(effDur)
		}
		p95Text := formatDuration(tr.SlowP95)
		slowText := fmt.Sprintf("[SLOW] %s exceeds rolling p95 %s", durText, p95Text)
		if tr.SlowSampleCount > 0 {
			slowText = fmt.Sprintf("[SLOW] %s exceeds rolling p95 %s (%d traces)", durText, p95Text, tr.SlowSampleCount)
		}
		notes = append(notes, traceNote{text: slowText, warn: true})
	}

	switch mode {
	case traceModeArrivalList:
		missing := []string{"timestamps (time, ts, timestamp, @timestamp, datetime, start_time, start)"}
		if !tr.HasSpanIDs && !tr.HasParentLinks {
			missing = append(missing, "span_id/spanId & parent_span_id/parentSpanId")
		}
		if !tr.HasDurations {
			missing = append(missing, "duration_ms/latency_ms/elapsed_ms/duration")
		}
		notes = append(notes, traceNote{
			text: "Arrival-order list: missing " + strings.Join(missing, "; "),
			warn: true,
		})

	case traceModeEventTimeline:
		if !tr.HasSpanIDs {
			notes = append(notes, traceNote{
				text: "Flat event timeline: no span_id/spanId, parent_span_id/parentSpanId, or duration fields (duration_ms, latency_ms, elapsed_ms, duration) " + dash + " point markers only",
				warn: true,
			})
		} else if len(tr.Spans) > 1 {
			notes = append(notes, traceNote{
				text: "Flat event timeline: no parent_span_id/parentSpanId links or duration fields (duration_ms, latency_ms, elapsed_ms, duration) " + dash + " point markers only",
				warn: true,
			})
		} else {
			notes = append(notes, traceNote{
				text: "Event timeline: no duration fields (duration_ms, latency_ms, elapsed_ms, duration, elapsed, latency) " + dash + " point markers only",
				warn: true,
			})
		}

	case traceModeNestedTimeline:
		notes = append(notes, traceNote{
			text: "Nested point timeline: no duration fields (duration_ms, latency_ms, elapsed_ms, duration, elapsed, latency) " + dash + " critical path unavailable",
			warn: true,
		})

	case traceModeFlatDuration:
		switch {
		case !tr.HasSpanIDs:
			notes = append(notes, traceNote{
				text: "Flat duration bars: no span_id/spanId or parent_span_id/parentSpanId fields for nesting",
				warn: true,
			})
		case tr.OrphanCount > 0:
			notes = append(notes, traceNote{
				text: "Flat duration bars: parent_span_id/parentSpanId targets missing " + dash + " spans promoted to roots",
				warn: true,
			})
		default:
			notes = append(notes, traceNote{
				text: "Flat duration bars: no parent_span_id/parentSpanId links found for nesting",
				warn: true,
			})
		}
	}

	if anomaly := formatTraceAnomalies(tr, ic); anomaly != "" {
		notes = append(notes, traceNote{text: "Notes: " + anomaly, warn: false})
	}
	return notes
}

func formatTraceAnomalies(tr *trace.Trace, ic theme.Icons) string {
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

func renderTraceMarkdown(tr *trace.Trace, opts Options) string {
	out, _, _ := FormatTraceMarkdownBounded(tr, opts.ASCII, 0)
	return out
}

// FormatTraceMarkdownBounded renders tr as a GitHub-flavored Markdown trace
// report (heading, optional fallback notes, and span table) using
// SanitizeMarkdownCell and control-sequence stripping. When maxBytes > 0, the
// output is capped at maxBytes on whole table-row boundaries.
//
// It returns the rendered Markdown (trailing newline included when non-empty),
// the number of span rows included, and whether any span rows were omitted to
// stay within maxBytes. If maxBytes > 0 and not even the header plus the first
// span row fits, it returns ("", 0, true).
func FormatTraceMarkdownBounded(tr *trace.Trace, ascii bool, maxBytes int) (out string, copied int, truncated bool) {
	if tr == nil || len(tr.Spans) == 0 {
		empty := "### Trace (0 spans)\n"
		if maxBytes > 0 && len(empty) > maxBytes {
			return "", 0, true
		}
		return empty, 0, false
	}

	th := theme.NoColor().WithASCII(ascii)
	ic := th.Icons

	idPrefix := shortTracePrefix(SanitizeInline(tr.ID))
	if idPrefix == "" {
		idPrefix = "unknown"
	}
	durStr := "0ms"
	if totalDur, ok := traceTotalDuration(tr); ok {
		durStr = formatDuration(totalDur)
	}
	errLabel := fmt.Sprintf("%d errors", tr.ErrorCount)
	if tr.ErrorCount == 1 {
		errLabel = "1 error"
	}

	var hdr strings.Builder
	fmt.Fprintf(&hdr, "### Trace #%s (%s · %s)\n\n", SanitizeInline(idPrefix), durStr, errLabel)

	mode := classifyTraceMode(tr)
	notes := buildTraceNotes(tr, mode, ic)
	for _, n := range notes {
		fmt.Fprintf(&hdr, "> %s\n", SanitizeInline(n.text))
	}
	if len(notes) > 0 {
		hdr.WriteByte('\n')
	}

	hdr.WriteString("| Span | Service | Level | Offset | Duration | Critical |\n")
	hdr.WriteString("| --- | --- | --- | --- | --- | --- |\n")

	headerStr := SanitizeText(hdr.String())
	if maxBytes > 0 && len(headerStr) > maxBytes {
		return "", 0, true
	}

	var b strings.Builder
	b.WriteString(headerStr)

	prefixes := computeTraceTreePrefixes(tr, ic)
	for i, sp := range tr.Spans {
		spanCell := SanitizeMarkdownCell(prefixes[i] + spanDisplayLabel(sp))
		if spanCell == "" {
			spanCell = "-"
		}
		svcCell := SanitizeMarkdownCell(sp.Entry.Entry.Service)
		if svcCell == "" {
			svcCell = "-"
		}
		lvlCell := SanitizeMarkdownCell(sp.Entry.Entry.Level.Short())
		offsetCell := "--"
		if tr.HasTimeline && sp.HasTiming {
			offsetCell = formatOffset(sp.Offset)
		}
		durCell := spanDurationText(sp)
		critCell := "no"
		if sp.Critical {
			critCell = "yes"
		}
		row := SanitizeText(fmt.Sprintf("| %s | %s | %s | %s | %s | %s |\n",
			spanCell, svcCell, lvlCell, offsetCell, durCell, critCell))
		if maxBytes > 0 && b.Len()+len(row) > maxBytes {
			truncated = true
			break
		}
		b.WriteString(row)
		copied++
	}

	if copied == 0 && truncated {
		return "", 0, true
	}
	return b.String(), copied, truncated
}

type traceColLayout struct {
	labelW  int
	barW    int
	durW    int
	offsetW int
}

func computeTraceColumns(width int, hasTimeline bool) traceColLayout {
	if width <= 0 {
		width = defaultRenderWidth
	}
	if width < 12 {
		return traceColLayout{labelW: width}
	}

	c := traceColLayout{}
	rem := width

	if !hasTimeline {
		if width >= 24 {
			c.durW = traceDurColW
			rem -= traceDurColW + 1
		}
		if rem < 1 {
			rem = 1
		}
		c.labelW = rem
		return c
	}

	if width >= 24 {
		c.durW = traceDurColW
		rem -= traceDurColW + 1
	}
	if width >= 58 {
		c.offsetW = traceOffsetColW
		rem -= traceOffsetColW + 1
	}

	if width >= 36 && rem >= 22 {
		avail := rem - 1
		barW := (avail * 42) / 100
		if barW < 10 {
			barW = 10
		}
		if barW > 64 {
			barW = 64
		}
		labelW := avail - barW
		if labelW < 12 {
			labelW = 12
			barW = avail - labelW
		}
		if barW >= 8 {
			c.barW = barW
			c.labelW = labelW
			return c
		}
	}

	if rem < 1 {
		rem = 1
	}
	c.labelW = rem
	return c
}

type traceTermStyles struct {
	plain     bool
	theme     theme.Theme
	wordmark  string
	badge     lipgloss.Style
	traceID   lipgloss.Style
	meta      lipgloss.Style
	sep       lipgloss.Style
	errText   lipgloss.Style
	critText  lipgloss.Style
	warnNote  lipgloss.Style
	infoNote  lipgloss.Style
	header    lipgloss.Style
	rule      lipgloss.Style
	tree      lipgloss.Style
	label     lipgloss.Style
	dur       lipgloss.Style
	durErr    lipgloss.Style
	durCrit   lipgloss.Style
	offset    lipgloss.Style
	trackTick lipgloss.Style
	barCrit   lipgloss.Style
	barErr    lipgloss.Style
	point     lipgloss.Style
	pointErr  lipgloss.Style
	flagErr   lipgloss.Style
	flagCrit  lipgloss.Style
	flagOther lipgloss.Style
	legend    lipgloss.Style
}

func makeTraceTermStyles(th theme.Theme, traceID string) traceTermStyles {
	plain := lipgloss.NewStyle()
	if th.IsNoColor() {
		return traceTermStyles{
			plain:     true,
			theme:     th,
			wordmark:  "tracepipe",
			badge:     plain,
			traceID:   plain,
			meta:      plain,
			sep:       plain,
			errText:   plain,
			critText:  plain,
			warnNote:  plain,
			infoNote:  plain,
			header:    plain,
			rule:      plain,
			tree:      plain,
			label:     plain,
			dur:       plain,
			durErr:    plain,
			durCrit:   plain,
			offset:    plain,
			trackTick: plain,
			barCrit:   plain,
			barErr:    plain,
			point:     plain,
			pointErr:  plain,
			flagErr:   plain,
			flagCrit:  plain,
			flagOther: plain,
			legend:    plain,
		}
	}
	p := th.Palette
	idColor := th.TraceColor(traceID)
	if idColor == nil {
		idColor = p.Accent
	}
	return traceTermStyles{
		plain:     false,
		theme:     th,
		wordmark:  th.RenderBoldGradientText("tracepipe", p.Primary, p.Secondary, nil),
		badge:     lipgloss.NewStyle().Bold(true).Foreground(p.Primary),
		traceID:   lipgloss.NewStyle().Bold(true).Foreground(idColor),
		meta:      lipgloss.NewStyle().Foreground(p.FgSubtle),
		sep:       lipgloss.NewStyle().Foreground(p.Separator),
		errText:   lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		critText:  lipgloss.NewStyle().Bold(true).Foreground(p.Warning),
		warnNote:  lipgloss.NewStyle().Foreground(p.Warning),
		infoNote:  lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		header:    lipgloss.NewStyle().Bold(true).Foreground(p.FgMoreSubtle),
		rule:      lipgloss.NewStyle().Foreground(p.Separator),
		tree:      lipgloss.NewStyle().Foreground(p.FgMostSubtle),
		label:     lipgloss.NewStyle().Foreground(p.FgBase),
		dur:       lipgloss.NewStyle().Foreground(p.FgSubtle),
		durErr:    lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		durCrit:   lipgloss.NewStyle().Bold(true).Foreground(p.Warning),
		offset:    lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		trackTick: lipgloss.NewStyle().Foreground(p.Separator),
		barCrit:   lipgloss.NewStyle().Foreground(p.Warning),
		barErr:    lipgloss.NewStyle().Foreground(p.Destructive),
		point:     lipgloss.NewStyle().Foreground(p.Accent),
		pointErr:  lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		flagErr:   lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		flagCrit:  lipgloss.NewStyle().Bold(true).Foreground(p.Warning),
		flagOther: lipgloss.NewStyle().Foreground(p.Info),
		legend:    lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
	}
}

func (s traceTermStyles) serviceStyle(service string) lipgloss.Style {
	if s.plain || service == "" {
		return lipgloss.NewStyle()
	}
	if c := s.theme.ServiceColor(service); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.label
}

func renderTraceTerminal(tr *trace.Trace, opts Options) string {
	th := opts.ResolvedTheme()
	ic := th.Icons
	width := opts.Width
	if width <= 0 {
		width = defaultRenderWidth
	}

	if tr == nil || len(tr.Spans) == 0 {
		return "No spans to display.\n"
	}

	cleanID := SanitizeInline(tr.ID)
	st := makeTraceTermStyles(th, cleanID)
	sep := " · "
	if th.IsASCII() {
		sep = " | "
	}

	var b strings.Builder

	// 1. Header line:
	// tracepipe WATERFALL #<id> · 7 spans · 3 err · 5 svcs · 803ms · crit~:6
	b.WriteString(st.wordmark)
	b.WriteByte(' ')
	b.WriteString(st.badge.Render("WATERFALL"))
	b.WriteByte(' ')
	b.WriteString(st.traceID.Render("#" + cleanID))

	writeSep := func() {
		b.WriteString(st.sep.Render(sep))
	}

	writeSep()
	b.WriteString(st.meta.Render(pluralize(len(tr.Spans), "span", "spans")))

	writeSep()
	errChunk := fmt.Sprintf("%d err", tr.ErrorCount)
	if tr.ErrorCount > 0 {
		b.WriteString(st.errText.Render(errChunk))
	} else {
		b.WriteString(st.meta.Render(errChunk))
	}

	writeSep()
	b.WriteString(st.meta.Render(pluralize(tr.ServiceCount, "svc", "svcs")))

	if totalDur, ok := traceTotalDuration(tr); ok {
		writeSep()
		b.WriteString(st.meta.Render(formatDuration(totalDur)))
	}

	if len(tr.CriticalPath) > 0 {
		writeSep()
		b.WriteString(st.critText.Render(fmt.Sprintf("crit~:%d", len(tr.CriticalPath))))
	}

	if tr.Slow {
		writeSep()
		b.WriteString(st.critText.Render("[SLOW]"))
	}
	b.WriteByte('\n')

	// 2. Fallback / anomaly explanation notes.
	mode := classifyTraceMode(tr)
	for _, note := range buildTraceNotes(tr, mode, ic) {
		noteStyle := st.infoNote
		if note.warn {
			noteStyle = st.warnNote
		}
		b.WriteString(noteStyle.Render(SanitizeInline(note.text)))
		b.WriteByte('\n')
	}

	// 3. Column header + time ruler.
	cols := computeTraceColumns(width, tr.HasTimeline)
	b.WriteString(renderTraceHeaderRow(st, cols, tr, mode, ic))
	b.WriteByte('\n')

	ruleGlyph := ic.HeaderRule
	if ruleGlyph == "" {
		ruleGlyph = "-"
	}
	b.WriteString(st.rule.Render(strings.Repeat(ruleGlyph, width)))
	b.WriteByte('\n')

	// 4. Span rows.
	prefixes := computeTraceTreePrefixes(tr, ic)
	for i, sp := range tr.Spans {
		b.WriteString(renderTraceSpanRow(st, cols, tr, sp, prefixes[i], ic))
		b.WriteByte('\n')
	}

	// 5. Right-aligned legend footer with leading horizontal rule when timeline bars are shown.
	if cols.barW > 0 {
		if line := renderTraceLegendLine(st, ic, width); line != "" {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}

	out := b.String()
	if st.plain {
		return SanitizeText(out)
	}
	return out
}

func renderTraceLegendLine(st traceTermStyles, ic theme.Icons, width int) string {
	if width <= 0 {
		return ""
	}
	plainLegend := fmt.Sprintf("%s crit~  %s err  %s span  %s point  ! error  * critical",
		ic.BarCrit, ic.BarErr, ic.BarNormal, ic.Point)
	legendW := lipgloss.Width(plainLegend)
	if legendW >= width {
		return st.legend.Render(ic.Truncate(plainLegend, width))
	}

	ruleGlyph := ic.HeaderRule
	if ruleGlyph == "" {
		ruleGlyph = "-"
	}
	glyphW := lipgloss.Width(ruleGlyph)
	if glyphW <= 0 {
		ruleGlyph = "-"
		glyphW = 1
	}

	padW := width - legendW
	ruleCount := padW / glyphW
	var b strings.Builder
	if ruleCount > 0 {
		b.WriteString(st.rule.Render(strings.Repeat(ruleGlyph, ruleCount)))
	}
	if rem := padW - ruleCount*glyphW; rem > 0 {
		b.WriteString(strings.Repeat(" ", rem))
	}

	b.WriteString(st.barCrit.Render(ic.BarCrit))
	b.WriteString(st.legend.Render(" crit~  "))
	b.WriteString(st.barErr.Render(ic.BarErr))
	b.WriteString(st.legend.Render(" err  "))
	b.WriteString(st.meta.Render(ic.BarNormal))
	b.WriteString(st.legend.Render(" span  "))
	b.WriteString(st.point.Render(ic.Point))
	b.WriteString(st.legend.Render(" point  "))
	b.WriteString(st.flagErr.Render("!"))
	b.WriteString(st.legend.Render(" error  "))
	b.WriteString(st.flagCrit.Render("*"))
	b.WriteString(st.legend.Render(" critical"))
	return b.String()
}

func renderTraceHeaderRow(
	st traceTermStyles,
	cols traceColLayout,
	tr *trace.Trace,
	mode traceFallbackMode,
	ic theme.Icons,
) string {
	var b strings.Builder
	needGap := false
	writeCol := func(text string, w int, rightAlign bool) {
		if w <= 0 {
			return
		}
		if needGap {
			b.WriteByte(' ')
		}
		if rightAlign {
			b.WriteString(padLeftIcons(text, w, ic))
		} else {
			b.WriteString(padRightIcons(text, w, ic))
		}
		needGap = true
	}

	labelHdr := "SPAN"
	if mode == traceModeArrivalList {
		labelHdr = "EVENT (arrival order)"
	} else if mode == traceModeEventTimeline {
		labelHdr = "EVENT"
	}
	writeCol(labelHdr, cols.labelW, false)

	if cols.barW > 0 {
		ruler := formatTimeRuler(tr.Duration, tr.HasTimeline, cols.barW, ic)
		writeCol(ruler, cols.barW, false)
	}
	writeCol("DUR", cols.durW, true)
	writeCol("OFFSET", cols.offsetW, true)

	return st.header.Render(b.String())
}

func renderTraceSpanRow(
	st traceTermStyles,
	cols traceColLayout,
	tr *trace.Trace,
	sp *trace.Span,
	treePrefix string,
	ic theme.Icons,
) string {
	var b strings.Builder
	needGap := false
	writeGap := func() {
		if needGap {
			b.WriteByte(' ')
		}
		needGap = true
	}

	svc := SanitizeInline(sp.Entry.Entry.Service)
	label := spanDisplayLabel(sp)
	flags := formatSpanFlags(sp)

	if cols.labelW > 0 {
		writeGap()
		b.WriteString(renderTraceLabelCell(st, treePrefix, svc, label, flags, sp, cols.labelW, ic))
	}

	if cols.barW > 0 {
		writeGap()
		b.WriteString(renderTraceBarCell(st, tr, sp, svc, cols.barW, ic))
	}

	if cols.durW > 0 {
		writeGap()
		durStyle := st.dur
		if sp.IsError {
			durStyle = st.durErr
		} else if sp.Critical {
			durStyle = st.durCrit
		}
		b.WriteString(durStyle.Render(padLeftIcons(spanDurationText(sp), cols.durW, ic)))
	}

	if cols.offsetW > 0 {
		writeGap()
		offText := "--"
		if tr.HasTimeline && sp.HasTiming {
			offText = formatOffset(sp.Offset)
		}
		b.WriteString(st.offset.Render(padLeftIcons(offText, cols.offsetW, ic)))
	}

	return b.String()
}

func renderTraceLabelCell(
	st traceTermStyles,
	treePrefix, service, label, flags string,
	sp *trace.Span,
	width int,
	ic theme.Icons,
) string {
	if width <= 0 {
		return ""
	}

	flagStr := ""
	flagW := 0
	if flags != "" && width >= 10 {
		maxFlagW := width / 3
		if maxFlagW < 2 {
			maxFlagW = 2
		}
		cand := ic.Truncate(flags, maxFlagW)
		cw := lipgloss.Width(cand)
		if cw+1 < width {
			flagStr = cand
			flagW = cw + 1
		}
	}

	mainBudget := width - flagW
	usedMain := 0
	var b strings.Builder

	if treePrefix != "" && mainBudget > 0 {
		maxTree := mainBudget - 4
		if maxTree < 0 {
			maxTree = mainBudget
		}
		pref := treePrefix
		if lipgloss.Width(pref) > maxTree {
			pref = ic.Truncate(pref, maxTree)
		}
		pw := lipgloss.Width(pref)
		if pw > 0 {
			b.WriteString(st.tree.Render(pref))
			usedMain += pw
		}
	}

	if service != "" && usedMain < mainBudget {
		svcBudget := mainBudget - usedMain
		if label != "" && svcBudget > 10 {
			capW := 14
			if svcBudget/2 < capW {
				capW = svcBudget / 2
			}
			if capW < 6 {
				capW = 6
			}
			svcBudget = capW
		}
		svcShown := ic.Truncate(service, svcBudget)
		sw := lipgloss.Width(svcShown)
		if sw > 0 {
			b.WriteString(st.serviceStyle(service).Render(svcShown))
			usedMain += sw
			if label != "" && usedMain < mainBudget {
				b.WriteByte(' ')
				usedMain++
			}
		}
	}

	if label != "" && usedMain < mainBudget {
		lblShown := ic.Truncate(label, mainBudget-usedMain)
		lw := lipgloss.Width(lblShown)
		if lw > 0 {
			b.WriteString(st.label.Render(lblShown))
			usedMain += lw
		}
	}

	if usedMain < mainBudget {
		b.WriteString(strings.Repeat(" ", mainBudget-usedMain))
	}

	if flagStr != "" {
		b.WriteByte(' ')
		flagStyle := st.flagOther
		switch {
		case sp.IsError:
			flagStyle = st.flagErr
		case sp.Critical:
			flagStyle = st.flagCrit
		}
		b.WriteString(flagStyle.Render(flagStr))
	}

	return b.String()
}

type barGeom struct {
	visible  bool
	isPoint  bool
	startCol int
	endCol   int
}

func computeBarGeom(
	traceDur time.Duration,
	offset time.Duration,
	dur time.Duration,
	hasTiming bool,
	isPoint bool,
	barWidth int,
) barGeom {
	if !hasTiming || barWidth <= 0 {
		return barGeom{}
	}
	if dur < 0 {
		dur = 0
	}
	point := isPoint || dur == 0
	if traceDur <= 0 {
		return barGeom{visible: true, isPoint: point, startCol: 0, endCol: 1}
	}

	startOff := offset
	endOff := offset + dur
	if startOff < 0 {
		startOff = 0
	}
	if endOff < startOff {
		endOff = startOff
	}
	if startOff > traceDur {
		startOff = traceDur
	}
	if endOff > traceDur {
		endOff = traceDur
	}

	totalF := float64(traceDur)
	widthF := float64(barWidth)

	startCol := int(math.Floor((float64(startOff) / totalF) * widthF))
	if startCol < 0 {
		startCol = 0
	}
	if startCol >= barWidth {
		startCol = barWidth - 1
	}

	if point {
		return barGeom{visible: true, isPoint: true, startCol: startCol, endCol: startCol + 1}
	}

	endCol := int(math.Ceil((float64(endOff) / totalF) * widthF))
	if endCol <= startCol {
		endCol = startCol + 1
	}
	if endCol > barWidth {
		endCol = barWidth
	}
	if startCol >= endCol {
		startCol = endCol - 1
	}
	return barGeom{visible: true, isPoint: false, startCol: startCol, endCol: endCol}
}

func renderTraceBarCell(
	st traceTermStyles,
	tr *trace.Trace,
	sp *trace.Span,
	service string,
	barW int,
	ic theme.Icons,
) string {
	if barW <= 0 {
		return ""
	}
	if !tr.HasTimeline || !sp.HasTiming {
		return st.trackTick.Render(padRightIcons("--", barW, ic))
	}

	geom := computeBarGeom(tr.Duration, sp.Offset, sp.Duration, sp.HasTiming, sp.IsPoint, barW)
	if !geom.visible {
		return strings.Repeat(" ", barW)
	}

	midCol := -1
	if barW >= 16 && tr.Duration > 0 {
		midCol = barW / 2
	}
	tickGlyph := ic.TrackTick
	if tickGlyph == "" {
		tickGlyph = "."
	}

	writeTrack := func(b *strings.Builder, from, to int) {
		if from >= to {
			return
		}
		if midCol < from || midCol >= to {
			b.WriteString(strings.Repeat(" ", to-from))
			return
		}
		if midCol > from {
			b.WriteString(strings.Repeat(" ", midCol-from))
		}
		b.WriteString(st.trackTick.Render(tickGlyph))
		if to > midCol+1 {
			b.WriteString(strings.Repeat(" ", to-midCol-1))
		}
	}

	var b strings.Builder
	writeTrack(&b, 0, geom.startCol)

	if geom.isPoint {
		ptStyle := st.point
		if sp.IsError {
			ptStyle = st.pointErr
		}
		ptGlyph := ic.Point
		if ptGlyph == "" {
			ptGlyph = "*"
		}
		b.WriteString(ptStyle.Render(ptGlyph))
	} else {
		barLen := geom.endCol - geom.startCol
		var glyph string
		var barStyle lipgloss.Style
		switch {
		case sp.Critical && sp.IsError:
			glyph = ic.BarCrit
			barStyle = st.barErr
		case sp.Critical:
			glyph = ic.BarCrit
			barStyle = st.barCrit
		case sp.IsError:
			glyph = ic.BarErr
			barStyle = st.barErr
		default:
			glyph = ic.BarNormal
			barStyle = st.serviceStyle(service)
		}
		if glyph == "" {
			glyph = "="
		}
		b.WriteString(barStyle.Render(strings.Repeat(glyph, barLen)))
	}

	writeTrack(&b, geom.endCol, barW)
	return b.String()
}

func computeTraceTreePrefixes(tr *trace.Trace, ic theme.Icons) []string {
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

func spanDisplayLabel(sp *trace.Span) string {
	e := sp.Entry.Entry
	var msg string
	if e.Message != "" {
		msg = SanitizeInline(e.Message)
	} else if e.Raw != "" {
		firstLine := e.Raw
		if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
			firstLine = firstLine[:idx]
		}
		firstLine = strings.TrimSuffix(firstLine, "\r")
		msg = SanitizeInline(firstLine)
	} else if sp.SpanID != "" {
		msg = SanitizeInline(sp.SpanID)
	}
	if e.Truncated {
		if msg == "" {
			return "[trunc]"
		}
		return msg + " [trunc]"
	}
	return msg
}

func spanDurationText(sp *trace.Span) string {
	switch {
	case !sp.IsPoint:
		return formatDuration(sp.Duration)
	case sp.HasTiming:
		return "point"
	default:
		return "--"
	}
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

func traceTotalDuration(tr *trace.Trace) (time.Duration, bool) {
	if tr == nil || len(tr.Spans) == 0 {
		return 0, false
	}
	if eff, ok := tr.EffectiveDuration(); ok {
		return eff, true
	}
	if tr.HasTimeline {
		return tr.Duration, true
	}
	return 0, false
}

func shortTracePrefix(cleanID string) string {
	runes := []rune(cleanID)
	if len(runes) <= 8 {
		return cleanID
	}
	return string(runes[:8])
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func durationToMS(d time.Duration) int64 {
	if d == 0 {
		return 0
	}
	return int64(math.Round(float64(d) / float64(time.Millisecond)))
}

func formatDuration(d time.Duration) string {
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

func formatOffset(d time.Duration) string {
	if d < 0 {
		return formatDuration(d)
	}
	return "+" + formatDuration(d)
}

func formatSignedDuration(d time.Duration) string {
	if d == 0 {
		return "0ms"
	}
	if d > 0 {
		return "+" + formatDuration(d)
	}
	return formatDuration(d)
}

func formatTimeRuler(traceDur time.Duration, hasTimeline bool, width int, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}
	if !hasTimeline {
		return padRightIcons("TIMELINE", width, ic)
	}
	if traceDur <= 0 {
		return padRightIcons("0ms", width, ic)
	}

	left := "0ms"
	right := formatDuration(traceDur)
	if len(left)+1+len(right) > width {
		return padRightIcons(right, width, ic)
	}

	buf := make([]byte, width)
	for i := range buf {
		buf[i] = ' '
	}
	copy(buf[0:], left)
	rightStart := width - len(right)
	copy(buf[rightStart:], right)

	if width >= 22 {
		mid := formatDuration(traceDur / 2)
		midStart := (width - len(mid)) / 2
		if midStart >= len(left)+2 && midStart+len(mid)+2 <= rightStart {
			copy(buf[midStart:], mid)
		}
	}
	return string(buf)
}

func padRightIcons(s string, width int, ic theme.Icons) string {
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

func padLeftIcons(s string, width int, ic theme.Icons) string {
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
