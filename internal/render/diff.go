package render

import (
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

const diffSevereDeltaThreshold = 500 * time.Millisecond

// DiffJSON is the strict --json schema for `tracepipe diff <base> <target>`
// defined in docs/spec.md.
type DiffJSON struct {
	BaseTraceID   string         `json:"base_trace_id"`
	TargetTraceID string         `json:"target_trace_id"`
	BaseTotalMS   int64          `json:"base_total_ms"`
	TargetTotalMS int64          `json:"target_total_ms"`
	DeltaMS       int64          `json:"delta_ms"`
	Ratio         float64        `json:"ratio"`
	Spans         []DiffSpanJSON `json:"spans"`
}

// DiffSpanJSON is a single aligned span entry within DiffJSON.
type DiffSpanJSON struct {
	Service   string `json:"service"`
	Operation string `json:"operation"`
	BaseMS    int64  `json:"base_ms"`
	TargetMS  int64  `json:"target_ms"`
	DeltaMS   int64  `json:"delta_ms"`
	Status    string `json:"status"`
}

// BuildDiffJSON converts a *trace.TraceDiff into the exact JSON output payload
// specified by docs/spec.md, sanitizing all untrusted strings and ensuring
// Spans encodes as [] rather than null.
func BuildDiffJSON(d *trace.TraceDiff) DiffJSON {
	out := DiffJSON{
		Spans: make([]DiffSpanJSON, 0),
	}
	if d == nil {
		return out
	}

	out.BaseTraceID = SanitizeInline(d.IDA)
	out.TargetTraceID = SanitizeInline(d.IDB)
	if d.HasTotalDurationA {
		out.BaseTotalMS = durationToMS(d.TotalDurationA)
	}
	if d.HasTotalDurationB {
		out.TargetTotalMS = durationToMS(d.TotalDurationB)
	}
	if d.HasTotalDelta {
		out.DeltaMS = durationToMS(d.TotalDelta)
	} else if d.HasTotalDurationA || d.HasTotalDurationB {
		out.DeltaMS = out.TargetTotalMS - out.BaseTotalMS
	}
	out.Ratio = diffTotalRatio(d)

	out.Spans = make([]DiffSpanJSON, 0, len(d.Rows))
	for _, r := range d.Rows {
		baseMS, targetMS, deltaMS := diffRowMillis(r)
		out.Spans = append(out.Spans, DiffSpanJSON{
			Service:   SanitizeInline(r.Service),
			Operation: diffRowOperation(r),
			BaseMS:    baseMS,
			TargetMS:  targetMS,
			DeltaMS:   deltaMS,
			Status:    diffRowStatusJSON(r),
		})
	}
	return out
}

// RenderDiff writes a static rendering of d to w according to opts (TTY
// styled, plain zero-ANSI, strict JSON, or GitHub-flavored Markdown).
func RenderDiff(w io.Writer, d *trace.TraceDiff, opts Options) error {
	if w == nil {
		return ErrNilWriter
	}
	switch opts.EffectiveFormat() {
	case FormatJSON:
		return WriteJSON(w, BuildDiffJSON(d))
	case FormatMarkdown:
		_, err := io.WriteString(w, renderDiffMarkdown(d, opts))
		return err
	default:
		_, err := io.WriteString(w, renderDiffTerminal(d, opts))
		return err
	}
}

func diffTotalRatio(d *trace.TraceDiff) float64 {
	if d == nil || !d.HasTotalDurationA || !d.HasTotalDurationB || d.TotalDurationA <= 0 {
		return 0
	}
	raw := float64(d.TotalDurationB) / float64(d.TotalDurationA)
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 0
	}
	return math.Round(raw*10) / 10
}

func diffRowOperation(r trace.DiffRow) string {
	switch r.Kind {
	case trace.DiffOnlyA:
		return SanitizeInline(r.LabelA)
	case trace.DiffOnlyB:
		return SanitizeInline(r.LabelB)
	default:
		if r.LabelB != "" {
			return SanitizeInline(r.LabelB)
		}
		return SanitizeInline(r.LabelA)
	}
}

func diffRowMillis(r trace.DiffRow) (baseMS, targetMS, deltaMS int64) {
	if r.HasDurationA {
		baseMS = durationToMS(r.DurationA)
	}
	if r.HasDurationB {
		targetMS = durationToMS(r.DurationB)
	}
	switch {
	case r.HasDelta:
		deltaMS = durationToMS(r.Delta)
	case r.Kind == trace.DiffOnlyA && r.HasDurationA:
		deltaMS = -baseMS
	case r.Kind == trace.DiffOnlyB && r.HasDurationB:
		deltaMS = targetMS
	}
	return baseMS, targetMS, deltaMS
}

// diffRowStatusJSON returns a stable machine-readable status identifier
// aligned with docs/spec.md ("new_error", etc.).
func diffRowStatusJSON(r trace.DiffRow) string {
	switch r.ErrorChange {
	case trace.ErrorAdded:
		return "new_error"
	case trace.ErrorResolved:
		return "resolved_error"
	case trace.ErrorBoth:
		return "error"
	}
	switch r.Kind {
	case trace.DiffOnlyA:
		return "removed"
	case trace.DiffOnlyB:
		return "added"
	}
	if r.HasDelta {
		if r.Delta > 0 {
			return "slower"
		}
		if r.Delta < 0 {
			return "faster"
		}
	}
	if r.Changed() {
		return "changed"
	}
	return "same"
}

func diffRowStatusLabel(r trace.DiffRow) string {
	switch r.ErrorChange {
	case trace.ErrorAdded:
		if r.Kind == trace.DiffOnlyB {
			return "NEW ERR (+)"
		}
		return "NEW ERR"
	case trace.ErrorResolved:
		if r.Kind == trace.DiffOnlyA {
			return "FIXED (-)"
		}
		return "FIXED ERR"
	case trace.ErrorBoth:
		return "BOTH ERR"
	}
	switch r.Kind {
	case trace.DiffOnlyA:
		return "REMOVED"
	case trace.DiffOnlyB:
		return "ADDED"
	}
	if r.HasDelta {
		if r.Delta > 0 {
			return "SLOWER"
		}
		if r.Delta < 0 {
			return "FASTER"
		}
	}
	if r.Changed() {
		return "CHANGED"
	}
	return "OK"
}

func diffDurationCell(span *trace.Span, hasDur bool, dur time.Duration) string {
	if span == nil {
		return "--"
	}
	if hasDur {
		return formatDuration(dur)
	}
	if span.HasTiming {
		return "point"
	}
	return "--"
}

func diffDeltaCell(r trace.DiffRow) string {
	switch {
	case r.HasDelta:
		return formatSignedDuration(r.Delta)
	case r.Kind == trace.DiffOnlyA && r.HasDurationA:
		return formatSignedDuration(-r.DurationA)
	case r.Kind == trace.DiffOnlyB && r.HasDurationB:
		return formatSignedDuration(r.DurationB)
	default:
		return "--"
	}
}

func formatDiffTraceSummary(dur time.Duration, hasDur bool, errCount int) (durText, statusText string) {
	if hasDur {
		durText = formatDuration(dur)
	} else {
		durText = "--"
	}
	if errCount > 0 {
		statusText = fmt.Sprintf("%d ERR", errCount)
	} else {
		statusText = "OK"
	}
	return durText, statusText
}

func formatDiffDeltaBracket(d *trace.TraceDiff, sep string) string {
	if d == nil {
		return "[no timing]"
	}
	if d.HasTotalDelta {
		deltaStr := formatSignedDuration(d.TotalDelta)
		switch {
		case d.TotalDelta > 0:
			if ratio := diffTotalRatio(d); ratio > 0 {
				return fmt.Sprintf("[%s%s%.1fx slower]", deltaStr, sep, ratio)
			}
			return fmt.Sprintf("[%s slower]", deltaStr)
		case d.TotalDelta < 0:
			if d.TotalDurationB > 0 {
				faster := math.Round((float64(d.TotalDurationA)/float64(d.TotalDurationB))*10) / 10
				if faster > 0 {
					return fmt.Sprintf("[%s%s%.1fx faster]", deltaStr, sep, faster)
				}
			}
			return fmt.Sprintf("[%s faster]", deltaStr)
		default:
			return fmt.Sprintf("[0ms%ssame]", sep)
		}
	}
	if d.ErrorDelta > 0 {
		return fmt.Sprintf("[+%d err]", d.ErrorDelta)
	}
	if d.ErrorDelta < 0 {
		return fmt.Sprintf("[%d err]", d.ErrorDelta)
	}
	return "[no timing]"
}

func formatShortDiffID(id string, ic theme.Icons) string {
	clean := SanitizeInline(id)
	if clean == "" {
		return "#unknown"
	}
	return ic.FormatTraceID(clean, theme.ShortTraceBadgeWidth)
}

func renderDiffMarkdown(d *trace.TraceDiff, opts Options) string {
	if d == nil {
		return "### Diff (no traces)\n"
	}

	th := theme.NoColor().WithASCII(opts.ASCII)
	ic := th.Icons
	sep := " · "
	if opts.ASCII {
		sep = " | "
	}

	idA := formatShortDiffID(d.IDA, ic)
	idB := formatShortDiffID(d.IDB, ic)
	durA, statusA := formatDiffTraceSummary(d.TotalDurationA, d.HasTotalDurationA, d.ErrorCountA)
	durB, statusB := formatDiffTraceSummary(d.TotalDurationB, d.HasTotalDurationB, d.ErrorCountB)
	bracket := formatDiffDeltaBracket(d, sep)

	var b strings.Builder
	fmt.Fprintf(&b, "### Diff %s (%s, %s) -> %s (%s, %s) %s\n\n",
		SanitizeInline(idA), durA, statusA,
		SanitizeInline(idB), durB, statusB,
		bracket,
	)

	type sortableRow struct {
		row     trace.DiffRow
		deltaMS int64
		hasSort bool
	}
	items := make([]sortableRow, len(d.Rows))
	for i, r := range d.Rows {
		_, _, dms := diffRowMillis(r)
		hasSort := r.HasDelta ||
			(r.Kind == trace.DiffOnlyA && r.HasDurationA) ||
			(r.Kind == trace.DiffOnlyB && r.HasDurationB)
		items[i] = sortableRow{row: r, deltaMS: dms, hasSort: hasSort}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].hasSort != items[j].hasSort {
			return items[i].hasSort
		}
		return items[i].deltaMS > items[j].deltaMS
	})

	b.WriteString("| Service | Operation | Base | Target | Delta | Status |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, it := range items {
		r := it.row
		svc := SanitizeMarkdownCell(r.Service)
		if svc == "" {
			svc = "-"
		}
		op := SanitizeMarkdownCell(diffRowOperation(r))
		if op == "" {
			op = "-"
		}
		baseCell := diffDurationCell(r.SpanA, r.HasDurationA, r.DurationA)
		targetCell := diffDurationCell(r.SpanB, r.HasDurationB, r.DurationB)
		deltaCell := diffDeltaCell(r)
		statusCell := SanitizeMarkdownCell(diffRowStatusLabel(r))
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
			svc, op, baseCell, targetCell, deltaCell, statusCell)
	}

	return SanitizeText(b.String())
}

type diffTermStyles struct {
	plain       bool
	theme       theme.Theme
	badge       lipgloss.Style
	idA         lipgloss.Style
	idB         lipgloss.Style
	meta        lipgloss.Style
	arrow       lipgloss.Style
	ok          lipgloss.Style
	err         lipgloss.Style
	warn        lipgloss.Style
	muted       lipgloss.Style
	header      lipgloss.Style
	rule        lipgloss.Style
	op          lipgloss.Style
	dur         lipgloss.Style
	deltaSevere lipgloss.Style
	deltaSlower lipgloss.Style
	deltaFaster lipgloss.Style
	deltaSame   lipgloss.Style
	statusNew   lipgloss.Style
	statusRem   lipgloss.Style
}

func makeDiffTermStyles(th theme.Theme, idA, idB string) diffTermStyles {
	plain := lipgloss.NewStyle()
	if th.IsNoColor() {
		return diffTermStyles{
			plain:       true,
			theme:       th,
			badge:       plain,
			idA:         plain,
			idB:         plain,
			meta:        plain,
			arrow:       plain,
			ok:          plain,
			err:         plain,
			warn:        plain,
			muted:       plain,
			header:      plain,
			rule:        plain,
			op:          plain,
			dur:         plain,
			deltaSevere: plain,
			deltaSlower: plain,
			deltaFaster: plain,
			deltaSame:   plain,
			statusNew:   plain,
			statusRem:   plain,
		}
	}
	p := th.Palette
	colorA := th.TraceColor(idA)
	if colorA == nil {
		colorA = p.Info
	}
	colorB := th.TraceColor(idB)
	if colorB == nil {
		colorB = p.Accent
	}
	return diffTermStyles{
		plain:       false,
		theme:       th,
		badge:       lipgloss.NewStyle().Bold(true).Foreground(p.Primary),
		idA:         lipgloss.NewStyle().Bold(true).Foreground(colorA),
		idB:         lipgloss.NewStyle().Bold(true).Foreground(colorB),
		meta:        lipgloss.NewStyle().Foreground(p.FgSubtle),
		arrow:       lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		ok:          lipgloss.NewStyle().Bold(true).Foreground(p.Success),
		err:         lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		warn:        lipgloss.NewStyle().Bold(true).Foreground(p.Warning),
		muted:       lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		header:      lipgloss.NewStyle().Bold(true).Foreground(p.FgMoreSubtle),
		rule:        lipgloss.NewStyle().Foreground(p.Separator),
		op:          lipgloss.NewStyle().Foreground(p.FgBase),
		dur:         lipgloss.NewStyle().Foreground(p.FgSubtle),
		deltaSevere: lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		deltaSlower: lipgloss.NewStyle().Foreground(p.Warning),
		deltaFaster: lipgloss.NewStyle().Foreground(p.Success),
		deltaSame:   lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		statusNew:   lipgloss.NewStyle().Foreground(p.Info),
		statusRem:   lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
	}
}

func (s diffTermStyles) serviceStyle(service string) lipgloss.Style {
	if s.plain || service == "" {
		return lipgloss.NewStyle()
	}
	if c := s.theme.ServiceColor(service); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.op
}

type diffRowStrings struct {
	row    trace.DiffRow
	svc    string
	op     string
	base   string
	target string
	delta  string
	status string
}

func renderDiffTerminal(d *trace.TraceDiff, opts Options) string {
	th := opts.ResolvedTheme()
	ic := th.Icons
	width := opts.Width
	if width <= 0 {
		width = defaultRenderWidth
	}

	if d == nil {
		return "No spans to compare.\n"
	}

	cleanA := SanitizeInline(d.IDA)
	cleanB := SanitizeInline(d.IDB)
	st := makeDiffTermStyles(th, cleanA, cleanB)

	sep := " · "
	if th.IsASCII() {
		sep = " | "
	}

	idA := formatShortDiffID(cleanA, ic)
	idB := formatShortDiffID(cleanB, ic)
	durA, statusA := formatDiffTraceSummary(d.TotalDurationA, d.HasTotalDurationA, d.ErrorCountA)
	durB, statusB := formatDiffTraceSummary(d.TotalDurationB, d.HasTotalDurationB, d.ErrorCountB)
	bracket := formatDiffDeltaBracket(d, sep)

	var b strings.Builder

	// 1. Header line:
	// DIFF  #f689…fa (57ms, OK)  ->  #76f3…b0 (803ms, 3 ERR)   [+746ms · 14.1x slower]
	b.WriteString(st.badge.Render("DIFF"))
	b.WriteString("  ")
	b.WriteString(st.idA.Render(idA))
	b.WriteByte(' ')
	b.WriteString(renderDiffSummaryParen(st, durA, statusA, d.ErrorCountA > 0))
	b.WriteString(st.arrow.Render("  ->  "))
	b.WriteString(st.idB.Render(idB))
	b.WriteByte(' ')
	b.WriteString(renderDiffSummaryParen(st, durB, statusB, d.ErrorCountB > 0))
	b.WriteString("   ")
	bracketStyle := st.meta
	switch {
	case d.HasTotalDelta && d.TotalDelta > diffSevereDeltaThreshold:
		bracketStyle = st.deltaSevere
	case d.HasTotalDelta && d.TotalDelta > 0:
		bracketStyle = st.warn
	case d.HasTotalDelta && d.TotalDelta < 0:
		bracketStyle = st.ok
	case d.ErrorDelta > 0:
		bracketStyle = st.err
	case d.ErrorDelta < 0:
		bracketStyle = st.ok
	}
	b.WriteString(bracketStyle.Render(bracket))
	b.WriteByte('\n')

	if len(d.Rows) == 0 {
		b.WriteString(st.muted.Render("No spans to compare."))
		b.WriteByte('\n')
		out := b.String()
		if st.plain {
			return SanitizeText(out)
		}
		return out
	}

	// 2. Prepare row strings and compute aligned column widths.
	rows := make([]diffRowStrings, len(d.Rows))
	svcW := len("SVC")
	opW := len("OPERATION")
	baseW := len("BASE")
	targetW := len("TARGET")
	deltaW := len("DELTA")
	statusW := len("STATUS")

	for i, r := range d.Rows {
		rs := diffRowStrings{
			row:    r,
			svc:    SanitizeInline(r.Service),
			op:     diffRowOperation(r),
			base:   diffDurationCell(r.SpanA, r.HasDurationA, r.DurationA),
			target: diffDurationCell(r.SpanB, r.HasDurationB, r.DurationB),
			delta:  diffDeltaCell(r),
			status: diffRowStatusLabel(r),
		}
		if rs.svc == "" {
			rs.svc = "-"
		}
		if rs.op == "" {
			rs.op = "-"
		}
		rows[i] = rs

		if w := lipgloss.Width(rs.svc); w > svcW {
			svcW = w
		}
		if w := lipgloss.Width(rs.op); w > opW {
			opW = w
		}
		if w := lipgloss.Width(rs.base); w > baseW {
			baseW = w
		}
		if w := lipgloss.Width(rs.target); w > targetW {
			targetW = w
		}
		if w := lipgloss.Width(rs.delta); w > deltaW {
			deltaW = w
		}
		if w := lipgloss.Width(rs.status); w > statusW {
			statusW = w
		}
	}

	const colGap = "  "
	const gapsW = 5 * len(colGap)
	totalW := svcW + opW + baseW + targetW + deltaW + statusW + gapsW
	if totalW > width {
		excess := totalW - width
		// Shrink OPERATION first, keeping at least 8 cells if possible.
		if opW > 8 {
			cut := min(excess, opW-8)
			opW -= cut
			excess -= cut
		}
		// Shrink SVC next, keeping at least 6 cells if possible.
		if excess > 0 && svcW > 6 {
			cut := min(excess, svcW-6)
			svcW -= cut
			excess -= cut
		}
		// Final squeeze for extreme tiny widths while keeping every column >= 1.
		if excess > 0 && opW > 1 {
			cut := min(excess, opW-1)
			opW -= cut
			excess -= cut
		}
		if excess > 0 && svcW > 1 {
			cut := min(excess, svcW-1)
			svcW -= cut
		}
	}

	// 3. Column header + rule.
	headerLine := strings.Join([]string{
		padRightIcons("SVC", svcW, ic),
		padRightIcons("OPERATION", opW, ic),
		padLeftIcons("BASE", baseW, ic),
		padLeftIcons("TARGET", targetW, ic),
		padLeftIcons("DELTA", deltaW, ic),
		padRightIcons("STATUS", statusW, ic),
	}, colGap)
	b.WriteString(st.header.Render(headerLine))
	b.WriteByte('\n')

	ruleW := svcW + opW + baseW + targetW + deltaW + statusW + gapsW
	if ruleW > width {
		ruleW = width
	}
	if ruleW < 1 {
		ruleW = 1
	}
	ruleGlyph := ic.HeaderRule
	if ruleGlyph == "" {
		ruleGlyph = "-"
	}
	b.WriteString(st.rule.Render(strings.Repeat(ruleGlyph, ruleW)))
	b.WriteByte('\n')

	// 4. Data rows.
	for _, rs := range rows {
		r := rs.row

		svcStyle := st.serviceStyle(r.Service)
		if r.Service == "" {
			svcStyle = st.muted
		}

		baseStyle := st.dur
		switch {
		case r.SpanA == nil || !r.HasDurationA:
			baseStyle = st.muted
		case r.ErrorA:
			baseStyle = st.err
		}

		targetStyle := st.dur
		switch {
		case r.SpanB == nil || !r.HasDurationB:
			targetStyle = st.muted
		case r.ErrorB:
			targetStyle = st.err
		}

		deltaStyle := diffDeltaCellStyle(st, r)
		statusStyle := diffStatusCellStyle(st, r)

		b.WriteString(svcStyle.Render(padRightIcons(rs.svc, svcW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.op.Render(padRightIcons(rs.op, opW, ic)))
		b.WriteString(colGap)
		b.WriteString(baseStyle.Render(padLeftIcons(rs.base, baseW, ic)))
		b.WriteString(colGap)
		b.WriteString(targetStyle.Render(padLeftIcons(rs.target, targetW, ic)))
		b.WriteString(colGap)
		b.WriteString(deltaStyle.Render(padLeftIcons(rs.delta, deltaW, ic)))
		b.WriteString(colGap)
		b.WriteString(statusStyle.Render(padRightIcons(rs.status, statusW, ic)))
		b.WriteByte('\n')
	}

	out := b.String()
	if st.plain {
		return SanitizeText(out)
	}
	return out
}

func renderDiffSummaryParen(st diffTermStyles, dur, status string, hasErr bool) string {
	statusStyle := st.ok
	if hasErr {
		statusStyle = st.err
	}
	return st.meta.Render("("+dur+", ") + statusStyle.Render(status) + st.meta.Render(")")
}

func diffDeltaCellStyle(st diffTermStyles, r trace.DiffRow) lipgloss.Style {
	switch {
	case r.HasDelta:
		if r.Delta > diffSevereDeltaThreshold {
			return st.deltaSevere
		}
		if r.Delta > 0 {
			return st.deltaSlower
		}
		if r.Delta < 0 {
			return st.deltaFaster
		}
		return st.deltaSame
	case r.Kind == trace.DiffOnlyB && r.HasDurationB:
		if r.DurationB > diffSevereDeltaThreshold {
			return st.deltaSevere
		}
		if r.DurationB > 0 {
			return st.deltaSlower
		}
		return st.deltaSame
	case r.Kind == trace.DiffOnlyA && r.HasDurationA:
		if r.DurationA > 0 {
			return st.deltaFaster
		}
		return st.deltaSame
	default:
		return st.deltaSame
	}
}

func diffStatusCellStyle(st diffTermStyles, r trace.DiffRow) lipgloss.Style {
	switch r.ErrorChange {
	case trace.ErrorAdded, trace.ErrorBoth:
		return st.err
	case trace.ErrorResolved:
		return st.ok
	}
	switch r.Kind {
	case trace.DiffOnlyB:
		return st.statusNew
	case trace.DiffOnlyA:
		return st.statusRem
	}
	if r.HasDelta {
		if r.Delta > diffSevereDeltaThreshold {
			return st.deltaSevere
		}
		if r.Delta > 0 {
			return st.deltaSlower
		}
		if r.Delta < 0 {
			return st.deltaFaster
		}
	}
	return st.muted
}
