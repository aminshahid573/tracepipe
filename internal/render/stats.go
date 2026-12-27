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

// StatsJSON is the strict --json schema for `tracepipe stats` defined in
// docs/spec.md.
type StatsJSON struct {
	WindowSeconds int64                `json:"window_seconds"`
	TotalEntries  int                  `json:"total_entries"`
	TotalTraces   int                  `json:"total_traces"`
	ErrorCount    int                  `json:"error_count"`
	ErrorRatePct  float64              `json:"error_rate_pct"`
	Services      []StatsServiceJSON   `json:"services"`
	SlowestTraces []StatsSlowTraceJSON `json:"slowest_traces"`
}

// StatsServiceJSON is a per-service metrics entry within StatsJSON.
type StatsServiceJSON struct {
	Name    string `json:"name"`
	Entries int    `json:"entries"`
	Errors  int    `json:"errors"`
	P50MS   int64  `json:"p50_ms"`
	P95MS   int64  `json:"p95_ms"`
	MaxMS   int64  `json:"max_ms"`
}

// StatsSlowTraceJSON is a slowest-trace entry within StatsJSON.
type StatsSlowTraceJSON struct {
	TraceID     string `json:"trace_id"`
	TotalMS     int64  `json:"total_ms"`
	Spans       int    `json:"spans"`
	Errors      int    `json:"errors"`
	RootMessage string `json:"root_message"`
}

// BuildStatsJSON converts a trace.StreamStats into the exact JSON output
// payload specified by docs/spec.md, sanitizing all untrusted strings and
// ensuring slice fields encode as [] rather than null.
func BuildStatsJSON(stats trace.StreamStats) StatsJSON {
	out := StatsJSON{
		WindowSeconds: stats.WindowSeconds,
		TotalEntries:  stats.TotalEntries,
		TotalTraces:   stats.TotalTraces,
		ErrorCount:    stats.ErrorCount,
		ErrorRatePct:  stats.ErrorRatePct,
		Services:      make([]StatsServiceJSON, 0, len(stats.Services)),
		SlowestTraces: make([]StatsSlowTraceJSON, 0, len(stats.SlowestTraces)),
	}

	for _, sv := range stats.Services {
		item := StatsServiceJSON{
			Name:    SanitizeInline(sv.Name),
			Entries: sv.Entries,
			Errors:  sv.Errors,
		}
		if sv.HasDurations {
			item.P50MS = durationToMS(sv.P50)
			item.P95MS = durationToMS(sv.P95)
			item.MaxMS = durationToMS(sv.Max)
		}
		out.Services = append(out.Services, item)
	}

	for _, tr := range stats.SlowestTraces {
		var totalMS int64
		if tr.HasDuration {
			totalMS = durationToMS(tr.Total)
		}
		out.SlowestTraces = append(out.SlowestTraces, StatsSlowTraceJSON{
			TraceID:     SanitizeInline(tr.TraceID),
			TotalMS:     totalMS,
			Spans:       tr.Spans,
			Errors:      tr.Errors,
			RootMessage: SanitizeInline(tr.RootMessage),
		})
	}

	return out
}

// RenderStats writes stats to w according to opts (TTY styled, plain
// zero-ANSI, strict JSON, or GitHub-flavored Markdown).
func RenderStats(w io.Writer, stats trace.StreamStats, opts Options) error {
	if w == nil {
		return ErrNilWriter
	}
	switch opts.EffectiveFormat() {
	case FormatJSON:
		return WriteJSON(w, BuildStatsJSON(stats))
	case FormatMarkdown:
		_, err := io.WriteString(w, renderStatsMarkdown(stats, opts))
		return err
	default:
		_, err := io.WriteString(w, renderStatsTerminal(stats, opts))
		return err
	}
}

func formatStatsWindow(windowSeconds int64, window time.Duration) string {
	if windowSeconds <= 90 {
		if windowSeconds < 0 {
			windowSeconds = 0
		}
		return fmt.Sprintf("%ds", windowSeconds)
	}
	return formatDuration(window)
}

func renderStatsMarkdown(stats trace.StreamStats, opts Options) string {
	th := theme.NoColor().WithASCII(opts.ASCII)
	ic := th.Icons
	sep := " · "
	if opts.ASCII {
		sep = " | "
	}

	var b strings.Builder
	b.WriteString("### Stats\n\n")
	fmt.Fprintf(&b, "entries: %d%straces: %d%serrors: %d (%.1f%%)%swindow: %s\n\n",
		stats.TotalEntries, sep,
		stats.TotalTraces, sep,
		stats.ErrorCount, stats.ErrorRatePct, sep,
		formatStatsWindow(stats.WindowSeconds, stats.Window),
	)

	b.WriteString("| Service | Entries | Errors | Err% | P50 | P95 | Max |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
	for _, sv := range stats.Services {
		name := SanitizeMarkdownCell(sv.Name)
		if name == "" {
			name = "-"
		}
		p50, p95, maxD := "--", "--", "--"
		if sv.HasDurations {
			p50 = formatDuration(sv.P50)
			p95 = formatDuration(sv.P95)
			maxD = formatDuration(sv.Max)
		}
		fmt.Fprintf(&b, "| %s | %d | %d | %.1f%% | %s | %s | %s |\n",
			name, sv.Entries, sv.Errors, sv.ErrorRatePct, p50, p95, maxD)
	}

	b.WriteString("\n### Slowest Traces\n\n")
	b.WriteString("| Trace | Total | Spans | Errors | Root Message |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, tr := range stats.SlowestTraces {
		traceCell := "-"
		if cleanID := SanitizeInline(tr.TraceID); cleanID != "" {
			traceCell = SanitizeMarkdownCell(ic.FormatTraceID(cleanID, 10))
		}
		totalCell := "--"
		if tr.HasDuration {
			totalCell = formatDuration(tr.Total)
		}
		msgCell := SanitizeMarkdownCell(tr.RootMessage)
		if msgCell == "" {
			msgCell = "-"
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %s |\n",
			traceCell, totalCell, tr.Spans, tr.Errors, msgCell)
	}

	return SanitizeText(b.String())
}

type statsTermStyles struct {
	plain       bool
	theme       theme.Theme
	label       lipgloss.Style
	value       lipgloss.Style
	sep         lipgloss.Style
	err         lipgloss.Style
	warn        lipgloss.Style
	ok          lipgloss.Style
	muted       lipgloss.Style
	header      lipgloss.Style
	rule        lipgloss.Style
	dur         lipgloss.Style
	trace       lipgloss.Style
	deltaFast   lipgloss.Style
	deltaMedium lipgloss.Style
	deltaSlow   lipgloss.Style
}

func makeStatsTermStyles(th theme.Theme) statsTermStyles {
	plain := lipgloss.NewStyle()
	if th.IsNoColor() {
		return statsTermStyles{
			plain:       true,
			theme:       th,
			label:       plain,
			value:       plain,
			sep:         plain,
			err:         plain,
			warn:        plain,
			ok:          plain,
			muted:       plain,
			header:      plain,
			rule:        plain,
			dur:         plain,
			trace:       plain,
			deltaFast:   plain,
			deltaMedium: plain,
			deltaSlow:   plain,
		}
	}
	p := th.Palette
	return statsTermStyles{
		plain:       false,
		theme:       th,
		label:       lipgloss.NewStyle().Foreground(p.FgSubtle),
		value:       lipgloss.NewStyle().Bold(true).Foreground(p.FgBase),
		sep:         lipgloss.NewStyle().Foreground(p.Separator),
		err:         lipgloss.NewStyle().Bold(true).Foreground(p.Error),
		warn:        lipgloss.NewStyle().Foreground(p.Warning),
		ok:          lipgloss.NewStyle().Foreground(p.Success),
		muted:       lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		header:      lipgloss.NewStyle().Bold(true).Foreground(p.FgMoreSubtle),
		rule:        lipgloss.NewStyle().Foreground(p.Separator),
		dur:         lipgloss.NewStyle().Foreground(p.FgSubtle),
		trace:       lipgloss.NewStyle().Foreground(p.Accent),
		deltaFast:   lipgloss.NewStyle().Foreground(p.Success),
		deltaMedium: lipgloss.NewStyle().Foreground(p.Warning),
		deltaSlow:   lipgloss.NewStyle().Bold(true).Foreground(p.Error),
	}
}

func (s statsTermStyles) serviceStyle(svc string) lipgloss.Style {
	if s.plain || svc == "" {
		return s.muted
	}
	if c := s.theme.ServiceColor(svc); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.value
}

func (s statsTermStyles) traceStyle(id string) lipgloss.Style {
	if s.plain || id == "" {
		return s.muted
	}
	if c := s.theme.TraceColor(id); c != nil {
		return lipgloss.NewStyle().Foreground(c)
	}
	return s.trace
}

func (s statsTermStyles) durationStyle(d time.Duration) lipgloss.Style {
	switch {
	case d < filterDeltaFastThreshold:
		return s.deltaFast
	case d <= filterDeltaSlowThreshold:
		return s.deltaMedium
	default:
		return s.deltaSlow
	}
}

func renderStatsTerminal(stats trace.StreamStats, opts Options) string {
	th := opts.ResolvedTheme()
	ic := th.Icons
	st := makeStatsTermStyles(th)
	sep := " · "
	if th.IsASCII() {
		sep = " | "
	}

	var b strings.Builder

	// Header: "entries: 206 · traces: 33 · errors: 18 (8.7%) · window: 60s"
	b.WriteString(st.label.Render("entries: "))
	b.WriteString(st.value.Render(strconv.Itoa(stats.TotalEntries)))
	b.WriteString(st.sep.Render(sep))
	b.WriteString(st.label.Render("traces: "))
	b.WriteString(st.value.Render(strconv.Itoa(stats.TotalTraces)))
	b.WriteString(st.sep.Render(sep))
	b.WriteString(st.label.Render("errors: "))
	errText := fmt.Sprintf("%d (%.1f%%)", stats.ErrorCount, stats.ErrorRatePct)
	if stats.ErrorCount > 0 {
		b.WriteString(st.err.Render(errText))
	} else {
		b.WriteString(st.value.Render(errText))
	}
	b.WriteString(st.sep.Render(sep))
	b.WriteString(st.label.Render("window: "))
	b.WriteString(st.value.Render(formatStatsWindow(stats.WindowSeconds, stats.Window)))
	b.WriteByte('\n')

	if len(stats.Services) > 0 {
		b.WriteByte('\n')
		renderStatsServicesTable(&b, st, stats.Services, opts, ic)
	}

	if len(stats.SlowestTraces) > 0 {
		b.WriteByte('\n')
		renderStatsSlowestTable(&b, st, stats.SlowestTraces, opts, ic)
	}

	out := b.String()
	if st.plain {
		return SanitizeText(out)
	}
	return out
}

func renderStatsServicesTable(
	b *strings.Builder,
	st statsTermStyles,
	services []trace.ServiceMetrics,
	opts Options,
	ic theme.Icons,
) {
	type rowData struct {
		svc     trace.ServiceMetrics
		name    string
		entries string
		errs    string
		errPct  string
		p50     string
		p95     string
		maxD    string
	}

	rows := make([]rowData, len(services))
	svcW := len("SVC")
	entW := len("ENTRIES")
	errW := len("ERR")
	pctW := len("ERR%")
	p50W := len("P50")
	p95W := len("P95")
	maxW := len("MAX")

	for i, sv := range services {
		name := SanitizeInline(sv.Name)
		if name == "" {
			name = "-"
		}
		p50, p95, maxD := "--", "--", "--"
		if sv.HasDurations {
			p50 = formatDuration(sv.P50)
			p95 = formatDuration(sv.P95)
			maxD = formatDuration(sv.Max)
		}
		r := rowData{
			svc:     sv,
			name:    name,
			entries: strconv.Itoa(sv.Entries),
			errs:    strconv.Itoa(sv.Errors),
			errPct:  fmt.Sprintf("%.1f%%", sv.ErrorRatePct),
			p50:     p50,
			p95:     p95,
			maxD:    maxD,
		}
		rows[i] = r

		svcW = max(svcW, lipgloss.Width(r.name))
		entW = max(entW, lipgloss.Width(r.entries))
		errW = max(errW, lipgloss.Width(r.errs))
		pctW = max(pctW, lipgloss.Width(r.errPct))
		p50W = max(p50W, lipgloss.Width(r.p50))
		p95W = max(p95W, lipgloss.Width(r.p95))
		maxW = max(maxW, lipgloss.Width(r.maxD))
	}

	const colGap = "  "
	const gapsW = 6 * len(colGap)
	if opts.IsTTY {
		width := opts.Width
		if width <= 0 {
			width = defaultRenderWidth
		}
		total := svcW + entW + errW + pctW + p50W + p95W + maxW + gapsW
		if total > width && svcW > 8 {
			svcW = max(8, svcW-(total-width))
		}
	}

	headerLine := strings.Join([]string{
		padRightIcons("SVC", svcW, ic),
		padLeftIcons("ENTRIES", entW, ic),
		padLeftIcons("ERR", errW, ic),
		padLeftIcons("ERR%", pctW, ic),
		padLeftIcons("P50", p50W, ic),
		padLeftIcons("P95", p95W, ic),
		padLeftIcons("MAX", maxW, ic),
	}, colGap)
	b.WriteString(st.header.Render(headerLine))
	b.WriteByte('\n')

	ruleW := svcW + entW + errW + pctW + p50W + p95W + maxW + gapsW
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
		errSt := st.muted
		pctSt := st.muted
		if r.svc.Errors > 0 {
			errSt = st.err
			pctSt = st.err
		}
		p50St, p95St, maxSt := st.muted, st.muted, st.muted
		if r.svc.HasDurations {
			p50St = st.dur
			p95St = st.durationStyle(r.svc.P95)
			maxSt = st.durationStyle(r.svc.Max)
		}

		b.WriteString(st.serviceStyle(r.svc.Name).Render(padRightIcons(r.name, svcW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.value.Render(padLeftIcons(r.entries, entW, ic)))
		b.WriteString(colGap)
		b.WriteString(errSt.Render(padLeftIcons(r.errs, errW, ic)))
		b.WriteString(colGap)
		b.WriteString(pctSt.Render(padLeftIcons(r.errPct, pctW, ic)))
		b.WriteString(colGap)
		b.WriteString(p50St.Render(padLeftIcons(r.p50, p50W, ic)))
		b.WriteString(colGap)
		b.WriteString(p95St.Render(padLeftIcons(r.p95, p95W, ic)))
		b.WriteString(colGap)
		b.WriteString(maxSt.Render(padLeftIcons(r.maxD, maxW, ic)))
		b.WriteByte('\n')
	}
}

func renderStatsSlowestTable(
	b *strings.Builder,
	st statsTermStyles,
	traces []trace.SlowTraceSummary,
	opts Options,
	ic theme.Icons,
) {
	type rowData struct {
		tr       trace.SlowTraceSummary
		traceID  string
		traceStr string
		totalStr string
		spansStr string
		errStr   string
		msgStr   string
	}

	rows := make([]rowData, len(traces))
	traceW := len("TRACE")
	totalW := len("TOTAL")
	spansW := len("SPANS")
	errW := len("ERR")
	msgW := len("ROOT MESSAGE")

	for i, tr := range traces {
		cleanID := SanitizeInline(tr.TraceID)
		traceStr := "-"
		if cleanID != "" {
			traceStr = ic.FormatTraceID(cleanID, 10)
		}
		totalStr := "--"
		if tr.HasDuration {
			totalStr = formatDuration(tr.Total)
		}
		msgStr := SanitizeInline(tr.RootMessage)
		if msgStr == "" {
			msgStr = "-"
		}
		r := rowData{
			tr:       tr,
			traceID:  cleanID,
			traceStr: traceStr,
			totalStr: totalStr,
			spansStr: strconv.Itoa(tr.Spans),
			errStr:   strconv.Itoa(tr.Errors),
			msgStr:   msgStr,
		}
		rows[i] = r

		traceW = max(traceW, lipgloss.Width(r.traceStr))
		totalW = max(totalW, lipgloss.Width(r.totalStr))
		spansW = max(spansW, lipgloss.Width(r.spansStr))
		errW = max(errW, lipgloss.Width(r.errStr))
		msgW = max(msgW, lipgloss.Width(r.msgStr))
	}

	const colGap = "  "
	const gapsW = 4 * len(colGap)
	clipMsg := false
	if opts.IsTTY {
		width := opts.Width
		if width <= 0 {
			width = defaultRenderWidth
		}
		fixed := traceW + totalW + spansW + errW + gapsW
		if fixed+msgW > width {
			clipMsg = true
			avail := width - fixed
			if avail < 4 {
				avail = 4
			}
			msgW = avail
		}
	}

	headerLine := strings.Join([]string{
		padRightIcons("TRACE", traceW, ic),
		padLeftIcons("TOTAL", totalW, ic),
		padLeftIcons("SPANS", spansW, ic),
		padLeftIcons("ERR", errW, ic),
		"ROOT MESSAGE",
	}, colGap)
	b.WriteString(st.header.Render(headerLine))
	b.WriteByte('\n')

	ruleW := traceW + totalW + spansW + errW + msgW + gapsW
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
		totSt := st.muted
		if r.tr.HasDuration {
			totSt = st.durationStyle(r.tr.Total)
		}
		errSt := st.muted
		if r.tr.Errors > 0 {
			errSt = st.err
		}

		b.WriteString(st.traceStyle(r.traceID).Render(padRightIcons(r.traceStr, traceW, ic)))
		b.WriteString(colGap)
		b.WriteString(totSt.Render(padLeftIcons(r.totalStr, totalW, ic)))
		b.WriteString(colGap)
		b.WriteString(st.dur.Render(padLeftIcons(r.spansStr, spansW, ic)))
		b.WriteString(colGap)
		b.WriteString(errSt.Render(padLeftIcons(r.errStr, errW, ic)))
		b.WriteString(colGap)
		msgOut := r.msgStr
		if clipMsg {
			msgOut = ic.Truncate(msgOut, msgW)
		}
		b.WriteString(st.label.Render(msgOut))
		b.WriteByte('\n')
	}
}
