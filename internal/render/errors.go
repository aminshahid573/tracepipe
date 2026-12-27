package render

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

// ErrorsJSON is the strict --json schema for `tracepipe errors` defined in
// docs/spec.md.
type ErrorsJSON struct {
	TotalErrors    int              `json:"total_errors"`
	AffectedTraces int              `json:"affected_traces"`
	ByService      map[string]int   `json:"by_service"`
	Groups         []ErrorGroupJSON `json:"groups"`
	Entries        []ErrorEntryJSON `json:"entries"`
}

// ErrorGroupJSON is a single deduplicated error pattern in ErrorsJSON.
type ErrorGroupJSON struct {
	Pattern       string `json:"pattern"`
	Count         int    `json:"count"`
	Service       string `json:"service"`
	SampleTraceID string `json:"sample_trace_id"`
	MaxDeltaMS    int64  `json:"max_delta_ms"`
}

// ErrorEntryJSON is a single matched ERROR entry in ErrorsJSON.
type ErrorEntryJSON struct {
	Time    string `json:"time,omitempty"`
	Service string `json:"service"`
	TraceID string `json:"trace_id"`
	DeltaMS *int64 `json:"delta_ms,omitempty"`
	Message string `json:"message"`
	Stack   string `json:"stack,omitempty"`
}

// BuildErrorsJSON converts a trace.ErrorReport into the exact JSON output
// payload specified by docs/spec.md, sanitizing all untrusted strings and
// ensuring slice/map fields encode as []/{} rather than null.
func BuildErrorsJSON(report trace.ErrorReport) ErrorsJSON {
	out := ErrorsJSON{
		TotalErrors:    report.TotalErrors,
		AffectedTraces: report.AffectedTraces,
		ByService:      make(map[string]int, len(report.ByService)),
		Groups:         make([]ErrorGroupJSON, 0, len(report.Groups)),
		Entries:        make([]ErrorEntryJSON, 0, len(report.Entries)),
	}

	for _, sc := range report.ByService {
		name := SanitizeInline(sc.Name)
		if name != "" {
			out.ByService[name] = sc.Count
		}
	}

	for _, g := range report.Groups {
		var maxDeltaMS int64
		if g.HasMaxDelta {
			maxDeltaMS = durationToMS(g.MaxDelta)
		}
		out.Groups = append(out.Groups, ErrorGroupJSON{
			Pattern:       SanitizeInline(g.Pattern),
			Count:         g.Count,
			Service:       SanitizeInline(g.Service),
			SampleTraceID: SanitizeInline(g.SampleTraceID),
			MaxDeltaMS:    maxDeltaMS,
		})
	}

	for _, ee := range report.Entries {
		e := ee.Stored.Entry
		item := ErrorEntryJSON{
			Service: SanitizeInline(e.Service),
			TraceID: SanitizeInline(e.TraceID),
			Message: filterEntryMessage(e),
			Stack:   SanitizeText(e.Stack),
		}
		if e.HasTime {
			item.Time = e.Time.Format(time.RFC3339Nano)
		}
		if ee.HasDelta {
			ms := durationToMS(ee.Delta)
			item.DeltaMS = &ms
		}
		out.Entries = append(out.Entries, item)
	}

	return out
}

// RenderErrors writes report to w according to opts (TTY styled, plain
// zero-ANSI, strict JSON, or GitHub-flavored Markdown).
func RenderErrors(w io.Writer, report trace.ErrorReport, opts Options) error {
	if w == nil {
		return ErrNilWriter
	}
	switch opts.EffectiveFormat() {
	case FormatJSON:
		return WriteJSON(w, BuildErrorsJSON(report))
	case FormatMarkdown:
		_, err := io.WriteString(w, renderErrorsMarkdown(report, opts))
		return err
	default:
		_, err := io.WriteString(w, renderErrorsTerminal(report, opts))
		return err
	}
}

func renderErrorsMarkdown(report trace.ErrorReport, opts Options) string {
	th := theme.NoColor().WithASCII(opts.ASCII)
	ic := th.Icons

	var b strings.Builder
	b.WriteString("### Errors\n\n")
	fmt.Fprintf(&b, "- **Total errors:** %d\n", report.TotalErrors)
	fmt.Fprintf(&b, "- **Affected traces:** %d\n", report.AffectedTraces)
	if len(report.ByService) > 0 {
		parts := make([]string, 0, len(report.ByService))
		for _, sc := range report.ByService {
			parts = append(parts, fmt.Sprintf("%s: %d", SanitizeInline(sc.Name), sc.Count))
		}
		fmt.Fprintf(&b, "- **By service:** %s\n", strings.Join(parts, ", "))
	}

	groups := report.Groups
	if !report.Grouped && report.Limit > 0 && len(groups) > report.Limit {
		groups = groups[:report.Limit]
	}

	b.WriteString("\n| Count | Service | Sample Trace | Max Delta | Pattern |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, g := range groups {
		svc := SanitizeMarkdownCell(g.Service)
		if svc == "" {
			svc = "-"
		}
		sampleTrace := "-"
		if cleanID := SanitizeInline(g.SampleTraceID); cleanID != "" {
			sampleTrace = SanitizeMarkdownCell(ic.FormatTraceID(cleanID, 10))
		}
		maxDelta := "--"
		if g.HasMaxDelta {
			maxDelta = formatDuration(g.MaxDelta)
		}
		pattern := SanitizeMarkdownCell(g.Pattern)
		if pattern == "" {
			pattern = "-"
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n",
			g.Count, svc, sampleTrace, maxDelta, pattern)
	}

	return SanitizeText(b.String())
}

type errorsTermStyles struct {
	plain       bool
	theme       theme.Theme
	errCount    lipgloss.Style
	meta        lipgloss.Style
	muted       lipgloss.Style
	header      lipgloss.Style
	rule        lipgloss.Style
	time        lipgloss.Style
	trace       lipgloss.Style
	deltaFast   lipgloss.Style
	deltaMedium lipgloss.Style
	deltaSlow   lipgloss.Style
	deltaNeg    lipgloss.Style
	message     lipgloss.Style
}

func makeErrorsTermStyles(th theme.Theme) errorsTermStyles {
	plain := lipgloss.NewStyle()
	if th.IsNoColor() {
		return errorsTermStyles{
			plain:       true,
			theme:       th,
			errCount:    plain,
			meta:        plain,
			muted:       plain,
			header:      plain,
			rule:        plain,
			time:        plain,
			trace:       plain,
			deltaFast:   plain,
			deltaMedium: plain,
			deltaSlow:   plain,
			deltaNeg:    plain,
			message:     plain,
		}
	}
	p := th.Palette
	return errorsTermStyles{
		plain:       false,
		theme:       th,
		errCount:    lipgloss.NewStyle().Bold(true).Foreground(p.Error),
		meta:        lipgloss.NewStyle().Foreground(p.FgSubtle),
		muted:       lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		header:      lipgloss.NewStyle().Bold(true).Foreground(p.FgMoreSubtle),
		rule:        lipgloss.NewStyle().Foreground(p.Separator),
		time:        lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		trace:       lipgloss.NewStyle().Foreground(p.Accent),
		deltaFast:   lipgloss.NewStyle().Foreground(p.Success),
		deltaMedium: lipgloss.NewStyle().Foreground(p.Warning),
		deltaSlow:   lipgloss.NewStyle().Bold(true).Foreground(p.Error),
		deltaNeg:    lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		message:     lipgloss.NewStyle().Foreground(p.FgBase),
	}
}

func (s errorsTermStyles) serviceStyle(svc string) lipgloss.Style {
	if s.plain || svc == "" {
		return s.muted
	}
	if c := s.theme.ServiceColor(svc); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.message
}

func (s errorsTermStyles) traceStyle(id string) lipgloss.Style {
	if s.plain || id == "" {
		return s.muted
	}
	if c := s.theme.TraceColor(id); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.trace
}

func (s errorsTermStyles) deltaStyle(d time.Duration) lipgloss.Style {
	switch {
	case d < 0:
		return s.deltaNeg
	case d < filterDeltaFastThreshold:
		return s.deltaFast
	case d <= filterDeltaSlowThreshold:
		return s.deltaMedium
	default:
		return s.deltaSlow
	}
}

func renderErrorsTerminal(report trace.ErrorReport, opts Options) string {
	th := opts.ResolvedTheme()
	ic := th.Icons
	st := makeErrorsTermStyles(th)
	loc := opts.Location
	if loc == nil {
		loc = time.Local
	}

	var b strings.Builder

	// Header: "18 errors across 4 traces (postgres: 7, payment: 5, orders: 4, api-gateway: 2)"
	errChunk := pluralize(report.TotalErrors, "error", "errors")
	if report.TotalErrors > 0 {
		b.WriteString(st.errCount.Render(errChunk))
	} else {
		b.WriteString(st.meta.Render(errChunk))
	}
	b.WriteString(st.meta.Render(" across " + pluralize(report.AffectedTraces, "trace", "traces")))
	if len(report.ByService) > 0 {
		b.WriteString(st.meta.Render(" ("))
		for i, sc := range report.ByService {
			if i > 0 {
				b.WriteString(st.meta.Render(", "))
			}
			cleanSvc := SanitizeInline(sc.Name)
			b.WriteString(st.serviceStyle(sc.Name).Render(cleanSvc))
			b.WriteString(st.meta.Render(fmt.Sprintf(": %d", sc.Count)))
		}
		b.WriteString(st.meta.Render(")"))
	}
	b.WriteByte('\n')

	if report.TotalErrors == 0 {
		out := b.String()
		if st.plain {
			return SanitizeText(out)
		}
		return out
	}

	if report.Grouped {
		renderErrorsGroupedTable(&b, st, report.Groups, opts, ic)
	} else {
		renderErrorsEntryTable(&b, st, report.Entries, opts, loc, ic)
	}

	out := b.String()
	if st.plain {
		return SanitizeText(out)
	}
	return out
}

func renderErrorsEntryTable(
	b *strings.Builder,
	st errorsTermStyles,
	entries []trace.ErrorEntry,
	opts Options,
	loc *time.Location,
	ic theme.Icons,
) {
	if len(entries) == 0 {
		return
	}

	type rowData struct {
		entry    trace.ErrorEntry
		timeStr  string
		svcStr   string
		traceID  string
		traceStr string
		deltaStr string
		msgStr   string
	}

	rows := make([]rowData, len(entries))
	timeW := len("TIME")
	svcW := len("SVC")
	traceW := len("TRACE")
	deltaW := len("DELTA")
	msgW := len("MESSAGE")

	for i, ee := range entries {
		e := ee.Stored.Entry
		tStr := "--"
		if e.HasTime {
			tStr = e.Time.In(loc).Format("15:04:05.000")
		}
		svcStr := SanitizeInline(e.Service)
		if svcStr == "" {
			svcStr = "-"
		}
		cleanTrace := SanitizeInline(e.TraceID)
		traceStr := "-"
		if cleanTrace != "" {
			traceStr = ic.FormatTraceID(cleanTrace, 10)
		}
		deltaStr := "--"
		if ee.HasDelta {
			deltaStr = formatDuration(ee.Delta)
		}
		msgStr := filterEntryMessage(e)
		if msgStr == "" {
			msgStr = "-"
		}

		rows[i] = rowData{
			entry:    ee,
			timeStr:  tStr,
			svcStr:   svcStr,
			traceID:  cleanTrace,
			traceStr: traceStr,
			deltaStr: deltaStr,
			msgStr:   msgStr,
		}
		timeW = max(timeW, lipgloss.Width(tStr))
		svcW = max(svcW, lipgloss.Width(svcStr))
		traceW = max(traceW, lipgloss.Width(traceStr))
		deltaW = max(deltaW, lipgloss.Width(deltaStr))
		msgW = max(msgW, lipgloss.Width(msgStr))
	}

	const colGap = "  "
	const gapsW = 4 * len(colGap)
	clipMsg := false
	if opts.IsTTY {
		width := opts.Width
		if width <= 0 {
			width = defaultRenderWidth
		}
		fixed := timeW + svcW + traceW + deltaW + gapsW
		if fixed+msgW > width {
			clipMsg = true
			avail := width - fixed
			if avail < 12 {
				if svcW > 8 {
					cut := min(12-avail, svcW-8)
					svcW -= cut
					avail += cut
				}
			}
			if avail < 4 {
				avail = 4
			}
			msgW = avail
		}
	}

	headerLine := strings.Join([]string{
		padRightIcons("TIME", timeW, ic),
		padRightIcons("SVC", svcW, ic),
		padRightIcons("TRACE", traceW, ic),
		padLeftIcons("DELTA", deltaW, ic),
		"MESSAGE",
	}, colGap)
	b.WriteString(st.header.Render(headerLine))
	b.WriteByte('\n')

	ruleW := timeW + svcW + traceW + deltaW + msgW + gapsW
	if opts.IsTTY {
		w := opts.Width
		if w <= 0 {
			w = defaultRenderWidth
		}
		if ruleW > w {
			ruleW = w
		}
	}
	b.WriteString(st.rule.Render(strings.Repeat(headerRuleGlyph(ic), max(1, ruleW))))
	b.WriteByte('\n')

	for _, r := range rows {
		deltaSt := st.muted
		if r.entry.HasDelta {
			deltaSt = st.deltaStyle(r.entry.Delta)
		}
		b.WriteString(st.time.Render(padRightIcons(r.timeStr, timeW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.serviceStyle(r.entry.Stored.Entry.Service).Render(padRightIcons(r.svcStr, svcW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.traceStyle(r.traceID).Render(padRightIcons(r.traceStr, traceW, ic)))
		b.WriteString(colGap)
		b.WriteString(deltaSt.Render(padLeftIcons(r.deltaStr, deltaW, ic)))
		b.WriteString(colGap)
		msgOut := r.msgStr
		if clipMsg {
			msgOut = ic.Truncate(msgOut, msgW)
		}
		b.WriteString(st.message.Render(msgOut))
		b.WriteByte('\n')
	}
}

func renderErrorsGroupedTable(
	b *strings.Builder,
	st errorsTermStyles,
	groups []trace.ErrorGroup,
	opts Options,
	ic theme.Icons,
) {
	if len(groups) == 0 {
		return
	}

	type rowData struct {
		group    trace.ErrorGroup
		countStr string
		svcStr   string
		traceID  string
		traceStr string
		deltaStr string
		patStr   string
	}

	rows := make([]rowData, len(groups))
	countW := len("COUNT")
	svcW := len("SVC")
	traceW := len("SAMPLE TRACE")
	deltaW := len("MAX DELTA")
	patW := len("PATTERN")

	for i, g := range groups {
		countStr := strconv.Itoa(g.Count)
		svcStr := SanitizeInline(g.Service)
		if svcStr == "" {
			svcStr = "-"
		}
		cleanTrace := SanitizeInline(g.SampleTraceID)
		traceStr := "-"
		if cleanTrace != "" {
			traceStr = ic.FormatTraceID(cleanTrace, 10)
		}
		deltaStr := "--"
		if g.HasMaxDelta {
			deltaStr = formatDuration(g.MaxDelta)
		}
		patStr := SanitizeInline(g.Pattern)
		if patStr == "" {
			patStr = "-"
		}

		rows[i] = rowData{
			group:    g,
			countStr: countStr,
			svcStr:   svcStr,
			traceID:  cleanTrace,
			traceStr: traceStr,
			deltaStr: deltaStr,
			patStr:   patStr,
		}
		countW = max(countW, lipgloss.Width(countStr))
		svcW = max(svcW, lipgloss.Width(svcStr))
		traceW = max(traceW, lipgloss.Width(traceStr))
		deltaW = max(deltaW, lipgloss.Width(deltaStr))
		patW = max(patW, lipgloss.Width(patStr))
	}

	const colGap = "  "
	const gapsW = 4 * len(colGap)
	clipPat := false
	if opts.IsTTY {
		width := opts.Width
		if width <= 0 {
			width = defaultRenderWidth
		}
		fixed := countW + svcW + traceW + deltaW + gapsW
		if fixed+patW > width {
			clipPat = true
			avail := width - fixed
			if avail < 12 && svcW > 8 {
				cut := min(12-avail, svcW-8)
				svcW -= cut
				avail += cut
			}
			if avail < 4 {
				avail = 4
			}
			patW = avail
		}
	}

	headerLine := strings.Join([]string{
		padLeftIcons("COUNT", countW, ic),
		padRightIcons("SVC", svcW, ic),
		padRightIcons("SAMPLE TRACE", traceW, ic),
		padLeftIcons("MAX DELTA", deltaW, ic),
		"PATTERN",
	}, colGap)
	b.WriteString(st.header.Render(headerLine))
	b.WriteByte('\n')

	ruleW := countW + svcW + traceW + deltaW + patW + gapsW
	if opts.IsTTY {
		w := opts.Width
		if w <= 0 {
			w = defaultRenderWidth
		}
		if ruleW > w {
			ruleW = w
		}
	}
	b.WriteString(st.rule.Render(strings.Repeat(headerRuleGlyph(ic), max(1, ruleW))))
	b.WriteByte('\n')

	for _, r := range rows {
		deltaSt := st.muted
		if r.group.HasMaxDelta {
			deltaSt = st.deltaStyle(r.group.MaxDelta)
		}
		b.WriteString(st.errCount.Render(padLeftIcons(r.countStr, countW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.serviceStyle(r.group.Service).Render(padRightIcons(r.svcStr, svcW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.traceStyle(r.traceID).Render(padRightIcons(r.traceStr, traceW, ic)))
		b.WriteString(colGap)
		b.WriteString(deltaSt.Render(padLeftIcons(r.deltaStr, deltaW, ic)))
		b.WriteString(colGap)
		patOut := r.patStr
		if clipPat {
			patOut = ic.Truncate(patOut, patW)
		}
		b.WriteString(st.message.Render(patOut))
		b.WriteByte('\n')
	}
}

func headerRuleGlyph(ic theme.Icons) string {
	if ic.HeaderRule != "" {
		return ic.HeaderRule
	}
	return "-"
}
