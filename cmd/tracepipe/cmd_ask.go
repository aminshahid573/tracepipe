package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

const (
	askScanChunkSize        = 4096
	askMaxOverviewEntries   = 60
	askMaxTraceContextLines = 80
	askSpinnerInterval      = 100 * time.Millisecond
)

var reTraceCandidateToken = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_-]{5,63}`)

type askFlags struct {
	traceID string
	redact  bool
}

func newAskCommand(deps runtimeDeps, state *rootState, customThemes []theme.Theme) *cobra.Command {
	var fl askFlags

	cmd := &cobra.Command{
		Use:           "ask <question> [file...]",
		Short:         "Ask the AI assistant to diagnose logs or traces",
		Args:          cobra.ArbitraryArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, posArgs []string) error {
			if state.cfg.ShowHelp {
				writeUsageWithOpts(deps.stdout, deps.stdoutOpts(state.cfg))
				return nil
			}
			if fl.redact && (state.cfg.JSON || state.cfg.Markdown) {
				return usageError(errors.New("--redact cannot be combined with --json or --md"))
			}
			if flagChanged(cmd, "trace") && strings.TrimSpace(fl.traceID) == "" {
				return usageError(errors.New("--trace cannot be empty"))
			}
			if len(posArgs) < 1 {
				return usageError(errors.New("ask requires a question argument"))
			}
			question := strings.TrimSpace(posArgs[0])
			if question == "" {
				return usageError(errors.New("question cannot be empty"))
			}

			files, err := resolveInputFiles(state.flagFiles, posArgs[1:])
			if err != nil {
				return usageError(err)
			}
			st, err := loadHeadlessStore(cmd.Context(), state.cfg, files, deps)
			if err != nil {
				return err
			}

			var anchoredTraceID string
			if strings.TrimSpace(fl.traceID) != "" {
				anchoredTraceID, err = resolveTraceFromStore(st, fl.traceID)
				if err != nil {
					return err
				}
			}

			opts := deps.renderOpts(state.cfg, customThemes)
			loc := opts.Location
			if loc == nil {
				loc = time.Local
			}

			ctxSource, ctxText := buildAskContext(st, anchoredTraceID, loc)

			// --redact dry-run: strictly never construct ai.Client or initialize fantasy.
			if fl.redact {
				pc := ai.PrepareContext(ai.ContextInput{
					Source: ctxSource,
					Text:   ctxText,
					Budget: ai.DefaultContextBudgetBytes,
					Redact: true,
				})
				byCat := make(map[string]int, len(pc.Redaction.ByCategory))
				for cat, n := range pc.Redaction.ByCategory {
					byCat[string(cat)] = n
				}
				redReport := render.AskRedactReport{
					Source:          ctxSource,
					OriginalBytes:   pc.OriginalBytes,
					IncludedBytes:   pc.IncludedBytes,
					EstimatedTokens: pc.EstimatedTokens,
					Truncated:       pc.Truncated,
					OmittedBytes:    pc.OmittedBytes,
					OmittedLines:    pc.OmittedLines,
					RedactedTotal:   pc.Redaction.Total,
					ByCategory:      byCat,
					FramedText:      pc.FramedText,
				}
				if err := render.RenderAskRedacted(deps.stdout, redReport, opts); err != nil {
					return runtimeError(err)
				}
				return nil
			}

			getenv := deps.aiGetenv
			if getenv == nil {
				getenv = os.Getenv
			}
			aiCfg := loadAskAIConfig(deps)

			var client *ai.Client
			if deps.aiClientFactory != nil {
				client = deps.aiClientFactory(aiCfg, getenv)
			} else {
				client = ai.NewClient(aiCfg, ai.WithGetenv(getenv))
			}

			runner := newAskToolRunner(st, loc)
			reg := ai.NewStrictToolRegistry()
			if err := ai.RegisterReadOnlyTools(reg, runner, ai.WithToolRedactFunc(func() bool {
				return client.Metadata().Redacted
			})); err != nil {
				return runtimeError(err)
			}

			progress := newAskProgress(deps, state.cfg, customThemes, fl.redact)
			if progress != nil {
				progress.Start()
				defer progress.Stop()
			}

			var (
				toolsMu   sync.Mutex
				toolsUsed []string
			)
			res, err := client.Stream(cmd.Context(), ai.StreamRequest{
				Prompt: question,
				Context: &ai.ContextInput{
					Source: ctxSource,
					Text:   ctxText,
				},
				SystemPrompt: ai.HeadlessSystemPrompt(),
				Tools:        reg.Tools(),
			}, ai.StreamCallbacks{
				OnToolCall: func(call fantasy.ToolCallContent) error {
					label := formatAskToolUsed(call.ToolName, call.Input)
					if label != "" {
						toolsMu.Lock()
						toolsUsed = append(toolsUsed, label)
						toolsMu.Unlock()
					}
					if progress != nil {
						progress.OnToolCall(call.ToolCallID, call.ToolName, label)
					}
					return nil
				},
				OnToolResult: func(result fantasy.ToolResultContent) error {
					if progress != nil {
						_, failed := result.Result.(fantasy.ToolResultOutputContentError)
						progress.OnToolResult(result.ToolCallID, result.ToolName, failed)
					}
					return nil
				},
			})
			if err != nil {
				if progress != nil {
					if ai.IsCanceled(err) {
						progress.Cancel()
					} else {
						progress.Stop()
					}
				}
				msg := ai.Redact(render.SanitizeInline(err.Error()))
				if msg == "" {
					msg = "AI request failed"
				}
				return runtimeError(errors.New(msg))
			}

			// Stop and join the spinner goroutine and clear the in-place
			// spinner line strictly before writing the final answer to stdout.
			if progress != nil {
				progress.Stop()
			}

			meta := client.Metadata()
			var answer string
			if res != nil {
				answer = res.Text
				if res.Metadata.Provider != "" {
					meta = res.Metadata
				}
			}

			cited := collectAskCitedTraces(st, anchoredTraceID, runner.citedTraces(), answer)

			report := render.AskReport{
				Question:       question,
				Provider:       string(meta.Provider),
				Model:          meta.Model,
				Locality:       string(meta.Locality),
				Redacted:       meta.Redacted,
				ToolsUsed:      toolsUsed,
				CitedTraces:    cited,
				AnswerMarkdown: answer,
			}
			if err := render.RenderAsk(deps.stdout, report, opts); err != nil {
				return runtimeError(err)
			}
			return nil
		},
	}

	lf := cmd.Flags()
	lf.StringVar(&fl.traceID, "trace", "", "anchor diagnosis context to a trace ID (exact or unambiguous prefix)")
	lf.BoolVar(&fl.redact, "redact", false, "print redacted context without calling an AI provider")

	return cmd
}

func loadAskAIConfig(deps runtimeDeps) ai.Config {
	if deps.configPath == nil {
		return ai.Config{}
	}
	p, err := deps.configPath()
	if err != nil || strings.TrimSpace(p) == "" {
		return ai.Config{}
	}
	userCfg := config.Load(p)
	n := userCfg.AI.Normalize()
	if n.IsEmpty() {
		return ai.Config{}
	}
	cfg := ai.Config{
		Provider:  ai.ProviderID(n.Provider),
		Model:     n.Model,
		APIKeyEnv: n.APIKeyEnv,
		BaseURL:   n.BaseURL,
	}
	if n.RedactSet {
		v := n.Redact
		cfg.Redact = &v
	}
	return cfg
}

func buildAskContext(st *store.Store, anchoredTraceID string, loc *time.Location) (source, text string) {
	if st == nil {
		return "stream", ""
	}
	if loc == nil {
		loc = time.Local
	}

	if anchoredTraceID != "" {
		entries := sortEntriesChronologically(st.TraceEntries(anchoredTraceID))
		tr := trace.Build(anchoredTraceID, entries)
		tr.ApplySlow(st.SlowStats())

		var b strings.Builder
		writeTraceWaterfallSummary(&b, tr)
		b.WriteString("\nChronological entries:\n")
		limit := min(len(entries), askMaxTraceContextLines)
		for i := 0; i < limit; i++ {
			writeAskLogLine(&b, entries[i], loc, "", false)
		}
		if len(entries) > limit {
			fmt.Fprintf(&b, "... %d additional entries omitted\n", len(entries)-limit)
		}
		return "trace:" + anchoredTraceID, b.String()
	}

	stats := trace.ComputeStats(st, 5)
	errReport := trace.AnalyzeErrors(st, trace.ErrorQuery{Group: true, Limit: 20})

	var b strings.Builder
	fmt.Fprintf(&b, "Stream overview: entries=%d traces=%d errors=%d error_rate=%.1f%% window_seconds=%d\n",
		stats.TotalEntries, stats.TotalTraces, stats.ErrorCount, stats.ErrorRatePct, stats.WindowSeconds)
	if len(stats.Services) > 0 {
		b.WriteString("Services:\n")
		for _, sv := range stats.Services {
			fmt.Fprintf(&b, "- service=%s entries=%d errors=%d error_rate=%.1f%%",
				render.SanitizeInline(sv.Name), sv.Entries, sv.Errors, sv.ErrorRatePct)
			if sv.HasDurations {
				fmt.Fprintf(&b, " p50=%s p95=%s max=%s", formatAskDuration(sv.P50), formatAskDuration(sv.P95), formatAskDuration(sv.Max))
			}
			b.WriteByte('\n')
		}
	}
	if len(stats.SlowestTraces) > 0 {
		b.WriteString("Slowest traces:\n")
		for _, tr := range stats.SlowestTraces {
			fmt.Fprintf(&b, "- trace_id=%s spans=%d errors=%d",
				render.SanitizeInline(tr.TraceID), tr.Spans, tr.Errors)
			if tr.HasDuration {
				fmt.Fprintf(&b, " duration=%s", formatAskDuration(tr.Total))
			}
			if tr.RootMessage != "" {
				fmt.Fprintf(&b, " root=%q", render.SanitizeInline(tr.RootMessage))
			}
			b.WriteByte('\n')
		}
	}
	if errReport.TotalErrors > 0 {
		b.WriteString("Error groups:\n")
		for _, g := range errReport.Groups {
			fmt.Fprintf(&b, "- count=%d service=%s", g.Count, askFallbackDash(render.SanitizeInline(g.Service)))
			if g.SampleTraceID != "" {
				fmt.Fprintf(&b, " trace_id=%s", render.SanitizeInline(g.SampleTraceID))
			}
			fmt.Fprintf(&b, " pattern=%q\n", render.SanitizeInline(g.Pattern))
		}
	}

	// Include up to askMaxOverviewEntries recent entries (favoring errors, plus tail entries).
	n := st.Len()
	if n > 0 {
		b.WriteString("Recent entries:\n")
		start := 0
		if n > askMaxOverviewEntries {
			start = n - askMaxOverviewEntries
		}
		for i := start; i < n; i++ {
			if se, ok := st.At(i); ok {
				writeAskLogLine(&b, se, loc, "", true)
			}
		}
	}
	return "stream", b.String()
}

// askToolRunner implements ai.ToolContext strictly over read-only domain
// packages (store, trace, filter) for headless `tracepipe ask`.
type askToolRunner struct {
	store *store.Store
	loc   *time.Location

	mu    sync.Mutex
	cited []string
}

func newAskToolRunner(st *store.Store, loc *time.Location) *askToolRunner {
	if loc == nil {
		loc = time.Local
	}
	return &askToolRunner{
		store: st,
		loc:   loc,
	}
}

func (r *askToolRunner) recordCited(traceID string) {
	if traceID == "" {
		return
	}
	r.mu.Lock()
	r.cited = append(r.cited, traceID)
	r.mu.Unlock()
}

func (r *askToolRunner) citedTraces() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.cited))
	copy(out, r.cited)
	return out
}

func (r *askToolRunner) resolveTraceID(raw string) (string, error) {
	if r.store == nil {
		return "", errors.New("no log store available")
	}
	q := strings.TrimPrefix(strings.TrimSpace(ingest.StripControl(raw)), "#")
	if q == "" {
		return "", errors.New("trace_id must not be empty")
	}
	matched, ambiguous := r.store.ResolveTraceID(q)
	if matched != "" {
		r.recordCited(matched)
		return matched, nil
	}
	if len(ambiguous) > 0 {
		shown := ambiguous
		if len(shown) > 5 {
			shown = shown[:5]
		}
		return "", fmt.Errorf("ambiguous trace_id %q matches %d traces (%s)", q, len(ambiguous), strings.Join(shown, ", "))
	}
	return "", fmt.Errorf("trace %q not found in buffer", q)
}

func (r *askToolRunner) Waterfall(ctx context.Context, traceID string) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	resolved, err := r.resolveTraceID(traceID)
	if err != nil {
		return ai.ToolOutput{}, err
	}
	raw := r.store.TraceEntries(resolved)
	if len(raw) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("trace %q has no entries", resolved)
	}
	sorted := sortEntriesChronologically(raw)
	tr := trace.Build(resolved, sorted)
	tr.ApplySlow(r.store.SlowStats())

	var b strings.Builder
	writeTraceWaterfallSummary(&b, tr)
	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d spans", tr.SpanCount()),
	}, nil
}

func (r *askToolRunner) Trace(ctx context.Context, traceID string) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	resolved, err := r.resolveTraceID(traceID)
	if err != nil {
		return ai.ToolOutput{}, err
	}
	raw := r.store.TraceEntries(resolved)
	if len(raw) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("trace %q has no entries", resolved)
	}
	sorted := sortEntriesChronologically(raw)

	var b strings.Builder
	fmt.Fprintf(&b, "trace_id=%s entries=%d\n", resolved, len(sorted))
	var prevTime time.Time
	hasPrev := false
	for _, se := range sorted {
		if err := ctx.Err(); err != nil {
			return ai.ToolOutput{}, err
		}
		var deltaStr string
		if hasPrev && se.Entry.HasTime {
			d := se.Entry.Time.Sub(prevTime)
			if d < 0 {
				d = 0
			}
			deltaStr = "+" + formatAskDuration(d)
		}
		prevTime = se.Entry.Time
		hasPrev = se.Entry.HasTime
		writeAskLogLine(&b, se, r.loc, deltaStr, false)
	}
	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d logs", len(sorted)),
	}, nil
}

func (r *askToolRunner) Grep(ctx context.Context, pattern string, regex bool, limit int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, errors.New("no log store available")
	}
	search, err := filter.CompileSearch(pattern, regex)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("invalid grep pattern: %w", err)
	}
	if limit <= 0 {
		limit = ai.DefaultGrepLimit
	}
	if limit > ai.MaxGrepLimit {
		limit = ai.MaxGrepLimit
	}

	st := r.store.Stats()
	var matched []store.StoredEntry
	totalMatches := 0
	if st.LiveEntries > 0 {
		var afterSeq uint64
		for afterSeq < st.NewestSeq {
			if err := ctx.Err(); err != nil {
				return ai.ToolOutput{}, err
			}
			chunk, _ := r.store.Since(afterSeq, askScanChunkSize)
			if len(chunk) == 0 {
				break
			}
			for i := range chunk {
				se := chunk[i]
				if search.MatchEntry(se.Entry) {
					totalMatches++
					if len(matched) < limit {
						matched = append(matched, se)
					}
				}
				afterSeq = se.Seq
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "grep pattern=%q regex=%t matches=%d shown=%d\n", render.SanitizeInline(pattern), regex, totalMatches, len(matched))
	for _, se := range matched {
		writeAskLogLine(&b, se, r.loc, "", true)
	}
	if totalMatches > len(matched) {
		fmt.Fprintf(&b, "... %d additional matches omitted (limit=%d)\n", totalMatches-len(matched), limit)
	}
	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d matches", totalMatches),
	}, nil
}

func (r *askToolRunner) Errors(ctx context.Context, service string, since string, group bool, limit int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, errors.New("no log store available")
	}
	q := trace.ErrorQuery{
		Group: group,
		Limit: limit,
	}
	if service != "" {
		q.Services = filter.NewServiceFilter(service)
	}
	if since != "" {
		d, err := time.ParseDuration(since)
		if err != nil || d <= 0 {
			return ai.ToolOutput{}, fmt.Errorf("invalid since duration %q", since)
		}
		q.Since = d
	}

	report := trace.AnalyzeErrors(r.store, q)
	var b strings.Builder
	fmt.Fprintf(&b, "total_errors=%d affected_traces=%d grouped=%t\n", report.TotalErrors, report.AffectedTraces, report.Grouped)
	if len(report.ByService) > 0 {
		parts := make([]string, len(report.ByService))
		for i, sv := range report.ByService {
			parts[i] = fmt.Sprintf("%s=%d", render.SanitizeInline(sv.Name), sv.Count)
		}
		fmt.Fprintf(&b, "by_service: %s\n", strings.Join(parts, " "))
	}
	if report.Grouped {
		for _, g := range report.Groups {
			fmt.Fprintf(&b, "- count=%d service=%s", g.Count, askFallbackDash(render.SanitizeInline(g.Service)))
			if g.HasMaxDelta {
				fmt.Fprintf(&b, " max_delta=%s", formatAskDuration(g.MaxDelta))
			}
			if g.SampleTraceID != "" {
				fmt.Fprintf(&b, " trace_id=%s", render.SanitizeInline(g.SampleTraceID))
			}
			fmt.Fprintf(&b, " pattern=%q\n", render.SanitizeInline(g.Pattern))
		}
	} else {
		for _, ee := range report.Entries {
			deltaStr := ""
			if ee.HasDelta {
				deltaStr = "+" + formatAskDuration(ee.Delta)
			}
			writeAskLogLine(&b, ee.Stored, r.loc, deltaStr, true)
		}
	}
	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d errors", report.TotalErrors),
	}, nil
}

func (r *askToolRunner) Stats(ctx context.Context, topSlowest int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, errors.New("no log store available")
	}
	stats := trace.ComputeStats(r.store, topSlowest)
	var b strings.Builder
	fmt.Fprintf(&b, "total_entries=%d total_traces=%d error_count=%d error_rate=%.1f%% window_seconds=%d\n",
		stats.TotalEntries, stats.TotalTraces, stats.ErrorCount, stats.ErrorRatePct, stats.WindowSeconds)
	if len(stats.Services) > 0 {
		b.WriteString("services:\n")
		for _, sv := range stats.Services {
			fmt.Fprintf(&b, "- service=%s entries=%d errors=%d error_rate=%.1f%%",
				render.SanitizeInline(sv.Name), sv.Entries, sv.Errors, sv.ErrorRatePct)
			if sv.HasDurations {
				fmt.Fprintf(&b, " p50=%s p95=%s max=%s", formatAskDuration(sv.P50), formatAskDuration(sv.P95), formatAskDuration(sv.Max))
			}
			b.WriteByte('\n')
		}
	}
	if len(stats.SlowestTraces) > 0 {
		b.WriteString("slowest_traces:\n")
		for _, tr := range stats.SlowestTraces {
			fmt.Fprintf(&b, "- trace_id=%s spans=%d errors=%d",
				render.SanitizeInline(tr.TraceID), tr.Spans, tr.Errors)
			if tr.HasDuration {
				fmt.Fprintf(&b, " duration=%s", formatAskDuration(tr.Total))
			}
			if tr.RootMessage != "" {
				fmt.Fprintf(&b, " root=%q", render.SanitizeInline(tr.RootMessage))
			}
			b.WriteByte('\n')
		}
	}
	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d logs · %d traces", stats.TotalEntries, stats.TotalTraces),
	}, nil
}

func (r *askToolRunner) Diff(ctx context.Context, baseID, targetID string) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	resolvedA, err := r.resolveTraceID(baseID)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("base_id: %w", err)
	}
	resolvedB, err := r.resolveTraceID(targetID)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("target_id: %w", err)
	}
	rawA := r.store.TraceEntries(resolvedA)
	rawB := r.store.TraceEntries(resolvedB)
	if len(rawA) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("base trace %q has no entries", resolvedA)
	}
	if len(rawB) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("target trace %q has no entries", resolvedB)
	}

	slowStats := r.store.SlowStats()
	trA := trace.Build(resolvedA, sortEntriesChronologically(rawA))
	trA.ApplySlow(slowStats)
	trB := trace.Build(resolvedB, sortEntriesChronologically(rawB))
	trB.ApplySlow(slowStats)
	d := trace.DiffWithIDs(resolvedA, trA, resolvedB, trB)

	var b strings.Builder
	fmt.Fprintf(&b, "base_trace_id=%s target_trace_id=%s spans=%d->%d errors=%d->%d",
		d.IDA, d.IDB, d.SpanCountA, d.SpanCountB, d.ErrorCountA, d.ErrorCountB)
	if d.HasTotalDurationA {
		fmt.Fprintf(&b, " base_duration=%s", formatAskDuration(d.TotalDurationA))
	}
	if d.HasTotalDurationB {
		fmt.Fprintf(&b, " target_duration=%s", formatAskDuration(d.TotalDurationB))
	}
	if d.HasTotalDelta {
		fmt.Fprintf(&b, " delta=%s", formatAskSignedDuration(d.TotalDelta))
	}
	b.WriteByte('\n')

	for _, row := range d.Rows {
		indent := strings.Repeat("  ", min(row.Depth, 8))
		fmt.Fprintf(&b, "%s- [%s] service=%s", indent, row.Kind.String(), askFallbackDash(render.SanitizeInline(row.Service)))
		if row.SpanB != nil && row.SpanB.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", render.SanitizeInline(row.SpanB.SpanID))
		} else if row.SpanA != nil && row.SpanA.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", render.SanitizeInline(row.SpanA.SpanID))
		}
		if row.HasDurationA {
			fmt.Fprintf(&b, " base_dur=%s", formatAskDuration(row.DurationA))
		}
		if row.HasDurationB {
			fmt.Fprintf(&b, " target_dur=%s", formatAskDuration(row.DurationB))
		}
		if row.HasDelta {
			fmt.Fprintf(&b, " delta=%s", formatAskSignedDuration(row.Delta))
		}
		if row.ErrorChange != trace.ErrorNone {
			fmt.Fprintf(&b, " err=%s", row.ErrorChange.String())
		}
		lbl := row.LabelB
		if lbl == "" {
			lbl = row.LabelA
		}
		if lbl != "" {
			fmt.Fprintf(&b, " msg=%q", render.SanitizeInline(lbl))
		}
		b.WriteByte('\n')
	}

	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d vs %d spans", d.SpanCountA, d.SpanCountB),
	}, nil
}

func (r *askToolRunner) Burst(ctx context.Context, startStr, endStr string, limit int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, errors.New("no log store available")
	}
	if startStr == "" || endStr == "" {
		return ai.ToolOutput{}, errors.New("burst requires both start and end timestamps in headless mode")
	}
	if limit <= 0 {
		limit = ai.DefaultBurstLimit
	}
	if limit > ai.MaxBurstLimit {
		limit = ai.MaxBurstLimit
	}

	winStart, err := parseAskTimestamp(startStr, r.store, r.loc)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("start: %w", err)
	}
	winEnd, err := parseAskTimestamp(endStr, r.store, r.loc)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("end: %w", err)
	}
	if !winEnd.After(winStart) {
		return ai.ToolOutput{}, errors.New("burst end timestamp must be after start timestamp")
	}

	st := r.store.Stats()
	countsByLevel := make(map[string]int)
	countsByService := make(map[string]int)
	seenTraces := make(map[string]struct{})
	var (
		sampleTraces []string
		errEntries   []store.StoredEntry
		warnEntries  []store.StoredEntry
		otherEntries []store.StoredEntry
		totalEntries int
	)

	if st.LiveEntries > 0 {
		var afterSeq uint64
		for afterSeq < st.NewestSeq {
			if err := ctx.Err(); err != nil {
				return ai.ToolOutput{}, err
			}
			chunk, _ := r.store.Since(afterSeq, askScanChunkSize)
			if len(chunk) == 0 {
				break
			}
			for i := range chunk {
				se := chunk[i]
				afterSeq = se.Seq
				ts := se.ReceivedAt
				if se.Entry.HasTime {
					ts = se.Entry.Time
				}
				if ts.IsZero() || ts.Before(winStart) || !ts.Before(winEnd) {
					continue
				}
				totalEntries++
				if lvl := se.Entry.Level.String(); lvl != "" {
					countsByLevel[lvl]++
				}
				if se.Entry.Service != "" {
					countsByService[se.Entry.Service]++
				}
				if se.Entry.TraceID != "" && len(sampleTraces) < 10 {
					if _, ok := seenTraces[se.Entry.TraceID]; !ok {
						seenTraces[se.Entry.TraceID] = struct{}{}
						sampleTraces = append(sampleTraces, se.Entry.TraceID)
						r.recordCited(se.Entry.TraceID)
					}
				}
				switch se.Entry.Level {
				case parser.LevelError:
					if len(errEntries) < limit {
						errEntries = append(errEntries, se)
					}
				case parser.LevelWarn:
					if len(warnEntries) < limit {
						warnEntries = append(warnEntries, se)
					}
				default:
					if len(otherEntries) < limit {
						otherEntries = append(otherEntries, se)
					}
				}
			}
		}
	}

	shown := make([]store.StoredEntry, 0, min(limit, totalEntries))
	for _, se := range errEntries {
		if len(shown) >= limit {
			break
		}
		shown = append(shown, se)
	}
	for _, se := range warnEntries {
		if len(shown) >= limit {
			break
		}
		shown = append(shown, se)
	}
	for _, se := range otherEntries {
		if len(shown) >= limit {
			break
		}
		shown = append(shown, se)
	}
	sort.SliceStable(shown, func(i, j int) bool {
		return shown[i].Seq < shown[j].Seq
	})

	var b strings.Builder
	fmt.Fprintf(&b, "burst_window=%s..%s total_entries=%d shown=%d\n",
		winStart.UTC().Format(time.RFC3339), winEnd.UTC().Format(time.RFC3339), totalEntries, len(shown))
	if len(countsByLevel) > 0 {
		keys := make([]string, 0, len(countsByLevel))
		for k := range countsByLevel {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s=%d", k, countsByLevel[k])
		}
		fmt.Fprintf(&b, "levels: %s\n", strings.Join(parts, " "))
	}
	if len(countsByService) > 0 {
		keys := make([]string, 0, len(countsByService))
		for k := range countsByService {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s=%d", render.SanitizeInline(k), countsByService[k])
		}
		fmt.Fprintf(&b, "services: %s\n", strings.Join(parts, " "))
	}
	if len(sampleTraces) > 0 {
		fmt.Fprintf(&b, "sample_traces: %s\n", strings.Join(sampleTraces, ", "))
	}
	for _, se := range shown {
		writeAskLogLine(&b, se, r.loc, "", true)
	}
	if totalEntries > len(shown) {
		fmt.Fprintf(&b, "... %d additional burst entries omitted (limit=%d)\n", totalEntries-len(shown), limit)
	}

	return ai.ToolOutput{
		Text: b.String(),
		Meta: fmt.Sprintf("%d entries", totalEntries),
	}, nil
}

func parseAskTimestamp(raw string, st *store.Store, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	q := strings.TrimSpace(ingest.StripControl(raw))
	if q == "" {
		return time.Time{}, errors.New("timestamp must not be empty")
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
	} {
		if t, err := time.Parse(layout, q); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
	} {
		if t, err := time.ParseInLocation(layout, q, loc); err == nil {
			return t, nil
		}
	}
	for _, layout := range []string{"15:04:05.999999999", "15:04:05", "15:04"} {
		if tod, err := time.ParseInLocation(layout, q, loc); err == nil {
			anchor := time.Now().In(loc)
			if st != nil {
				for i := st.Len() - 1; i >= 0; i-- {
					if se, ok := st.At(i); ok && se.Entry.HasTime {
						anchor = se.Entry.Time.In(loc)
						break
					}
				}
			}
			return time.Date(
				anchor.Year(), anchor.Month(), anchor.Day(),
				tod.Hour(), tod.Minute(), tod.Second(), tod.Nanosecond(),
				loc,
			), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid timestamp %q: expected RFC3339, YYYY-MM-DD HH:MM:SS, or HH:MM:SS", q)
}

func writeTraceWaterfallSummary(b *strings.Builder, tr *trace.Trace) {
	fmt.Fprintf(b, "trace_id=%s spans=%d errors=%d services=%d", tr.ID, tr.SpanCount(), tr.ErrorCount, tr.ServiceCount)
	if dur, ok := tr.EffectiveDuration(); ok {
		fmt.Fprintf(b, " duration=%s", formatAskDuration(dur))
	} else if tr.HasTimeline {
		fmt.Fprintf(b, " duration=%s", formatAskDuration(tr.Duration))
	}
	if tr.Slow {
		fmt.Fprintf(b, " [SLOW >p95:%s]", formatAskDuration(tr.SlowP95))
	}
	if len(tr.CriticalPath) > 0 {
		fmt.Fprintf(b, " critical_path=%d", len(tr.CriticalPath))
	}
	b.WriteByte('\n')

	for _, sp := range tr.Spans {
		e := sp.Entry.Entry
		indent := strings.Repeat("  ", min(sp.Depth, 8))
		fmt.Fprintf(b, "%s- service=%s", indent, askFallbackDash(render.SanitizeInline(e.Service)))
		if sp.SpanID != "" {
			fmt.Fprintf(b, " span_id=%s", render.SanitizeInline(sp.SpanID))
		}
		if sp.ParentSpanID != "" {
			fmt.Fprintf(b, " parent_span_id=%s", render.SanitizeInline(sp.ParentSpanID))
		}
		if lvl := e.Level.Short(); lvl != "" {
			fmt.Fprintf(b, " level=%s", lvl)
		}
		if tr.HasTimeline && sp.HasTiming {
			fmt.Fprintf(b, " offset=+%s", formatAskDuration(sp.Offset))
		}
		if !sp.IsPoint {
			fmt.Fprintf(b, " duration=%s", formatAskDuration(sp.Duration))
		} else {
			b.WriteString(" duration=point")
		}
		if sp.IsError {
			b.WriteString(" [ERR]")
		}
		if sp.Critical {
			b.WriteString(" [CRIT]")
		}
		if msg := askCompactMessage(e); msg != "" {
			fmt.Fprintf(b, " msg=%q", msg)
		}
		b.WriteByte('\n')
	}
}

func writeAskLogLine(b *strings.Builder, se store.StoredEntry, loc *time.Location, delta string, includeTrace bool) {
	e := se.Entry
	fmt.Fprintf(b, "- seq=%d", se.Seq)
	if e.HasTime {
		fmt.Fprintf(b, " time=%s", e.Time.In(loc).Format("15:04:05.000"))
	}
	if delta != "" {
		fmt.Fprintf(b, " delta=%s", delta)
	}
	if e.Service != "" {
		fmt.Fprintf(b, " service=%s", render.SanitizeInline(e.Service))
	}
	if lvl := e.Level.Short(); lvl != "" {
		fmt.Fprintf(b, " level=%s", lvl)
	}
	if includeTrace && e.TraceID != "" {
		fmt.Fprintf(b, " trace_id=%s", render.SanitizeInline(e.TraceID))
	}
	if e.SpanID != "" {
		fmt.Fprintf(b, " span_id=%s", render.SanitizeInline(e.SpanID))
	}
	if e.HasDuration {
		fmt.Fprintf(b, " duration=%s", formatAskDuration(e.Duration))
	}
	if msg := askCompactMessage(e); msg != "" {
		fmt.Fprintf(b, " msg=%q", msg)
	}
	b.WriteByte('\n')
}

func askCompactMessage(e parser.Entry) string {
	if msg := strings.TrimSpace(e.Message); msg != "" {
		return render.SanitizeInline(msg)
	}
	if e.Raw != "" {
		first := e.Raw
		if idx := strings.IndexByte(first, '\n'); idx >= 0 {
			first = first[:idx]
		}
		return render.SanitizeInline(strings.TrimSpace(strings.TrimSuffix(first, "\r")))
	}
	return ""
}

func sortEntriesChronologically(entries []store.StoredEntry) []store.StoredEntry {
	out := make([]store.StoredEntry, len(entries))
	copy(out, entries)
	sort.SliceStable(out, func(i, j int) bool {
		ei, ej := out[i].Entry, out[j].Entry
		if ei.HasTime && ej.HasTime && !ei.Time.Equal(ej.Time) {
			return ei.Time.Before(ej.Time)
		}
		return out[i].Seq < out[j].Seq
	})
	return out
}

func formatAskToolUsed(toolName, rawJSON string) string {
	name := render.SanitizeInline(strings.TrimSpace(toolName))
	if name == "" {
		return ""
	}
	trimmed := strings.TrimSpace(ingest.StripControl(rawJSON))
	if trimmed == "" || trimmed == "{}" {
		return name
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil || len(m) == 0 {
		return fmt.Sprintf("%s(%s)", name, render.SanitizeInline(trimmed))
	}
	strVal := func(k string) string {
		v, ok := m[k]
		if !ok || v == nil {
			return ""
		}
		return render.SanitizeInline(fmt.Sprint(v))
	}
	var arg string
	switch name {
	case ai.ToolWaterfall, ai.ToolTrace:
		arg = strVal("trace_id")
	case ai.ToolGrep:
		arg = strVal("pattern")
	case ai.ToolDiff:
		a, b := strVal("base_id"), strVal("target_id")
		if a != "" && b != "" {
			arg = a + ", " + b
		}
	case ai.ToolBurst:
		s, e := strVal("start"), strVal("end")
		if s != "" && e != "" {
			arg = s + ".." + e
		}
	case ai.ToolErrors:
		var parts []string
		if svc := strVal("service"); svc != "" {
			parts = append(parts, "svc:"+svc)
		}
		if since := strVal("since"); since != "" {
			parts = append(parts, "since:"+since)
		}
		if g, ok := m["group"].(bool); ok && g {
			parts = append(parts, "group")
		}
		arg = strings.Join(parts, " ")
	case ai.ToolStats:
		if top := strVal("top_slowest"); top != "" && top != "0" {
			arg = top
		}
	default:
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			if s := strVal(k); s != "" && s != "false" && s != "0" {
				parts = append(parts, fmt.Sprintf("%s=%s", k, s))
			}
		}
		arg = strings.Join(parts, " ")
	}
	if arg == "" {
		return name
	}
	return fmt.Sprintf("%s(%s)", name, arg)
}

func collectAskCitedTraces(st *store.Store, anchored string, toolTraces []string, answer string) []string {
	out := make([]string, 0)
	seen := make(map[string]struct{})
	add := func(id string) {
		clean := render.SanitizeInline(id)
		if clean == "" {
			return
		}
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}

	if anchored != "" {
		add(anchored)
	}
	for _, id := range toolTraces {
		add(id)
	}
	if st != nil && answer != "" {
		for _, tok := range reTraceCandidateToken.FindAllString(answer, -1) {
			if matched, _ := st.ResolveTraceID(tok); matched != "" {
				add(matched)
			}
		}
	}
	return out
}

func formatAskDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	default:
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
}

func formatAskSignedDuration(d time.Duration) string {
	if d < 0 {
		return "-" + formatAskDuration(-d)
	}
	return "+" + formatAskDuration(d)
}

func askFallbackDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

var (
	askSpinnerFramesUnicode = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧"}
	askSpinnerFramesASCII   = []string{"-", "\\", "|", "/"}
)

const askClearLineSeq = "\r\x1b[2K"

// askProgress renders compact, transient progress indicators to stderr during
// headless `tracepipe ask` execution when stderr is a color-enabled TTY and no
// machine-readable or silent flag (--json, --md, --redact, --no-color,
// NO_COLOR, --theme no-color) is active.
type askProgress struct {
	mu             sync.Mutex
	w              io.Writer
	width          int
	th             theme.Theme
	ascii          bool
	frames         []string
	frameIdx       int
	activeStatus   string
	spinnerVisible bool
	toolLabels     map[string]string
	tickInterval   time.Duration

	spinStyle   lipgloss.Style
	statusStyle lipgloss.Style
	okStyle     lipgloss.Style
	errStyle    lipgloss.Style
	toolStyle   lipgloss.Style
	cancelStyle lipgloss.Style

	started bool
	stopped bool
	stopCh  chan struct{}
	doneCh  chan struct{}
}

func newAskProgress(deps runtimeDeps, cfg cliConfig, customThemes []theme.Theme, redact bool) *askProgress {
	if deps.stderr == nil || deps.stderrIsTerminal == nil || !deps.stderrIsTerminal() {
		return nil
	}
	if cfg.NoColor || theme.EnvNoColor() || cfg.JSON || cfg.Markdown || redact {
		return nil
	}

	var th theme.Theme
	switch {
	case cfg.Theme != nil:
		th = *cfg.Theme
	default:
		th = theme.Default(true)
		if deps.configPath != nil {
			if p, err := deps.configPath(); err == nil {
				userCfg := config.Load(p)
				if userCfg.Theme != "" {
					if resolved, err := theme.ByNameWithCustom(userCfg.Theme, customThemes); err == nil {
						th = resolved
					}
				}
			}
		}
	}
	if th.IsNoColor() {
		return nil
	}
	th = th.WithASCII(cfg.ASCII)

	width := 0
	if deps.stderrWidth != nil {
		width = deps.stderrWidth()
	}

	frames := askSpinnerFramesUnicode
	if th.IsASCII() {
		frames = askSpinnerFramesASCII
	}

	p := th.Palette
	ellip := th.Icons.Ellipsis
	if ellip == "" {
		ellip = "..."
	}

	return &askProgress{
		w:            deps.stderr,
		width:        width,
		th:           th,
		ascii:        th.IsASCII(),
		frames:       frames,
		activeStatus: "thinking" + ellip,
		toolLabels:   make(map[string]string),
		tickInterval: askSpinnerInterval,
		spinStyle:    lipgloss.NewStyle().Bold(true).Foreground(p.Primary),
		statusStyle:  lipgloss.NewStyle().Foreground(p.FgSubtle),
		okStyle:      lipgloss.NewStyle().Bold(true).Foreground(p.Success),
		errStyle:     lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		toolStyle:    lipgloss.NewStyle().Foreground(p.FgSubtle),
		cancelStyle:  lipgloss.NewStyle().Foreground(p.Warning),
		stopCh:       make(chan struct{}),
		doneCh:       make(chan struct{}),
	}
}

func (p *askProgress) Start() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.started || p.stopped {
		p.mu.Unlock()
		return
	}
	p.started = true
	p.drawSpinnerLocked()
	p.mu.Unlock()

	go func() {
		defer close(p.doneCh)
		ticker := time.NewTicker(p.tickInterval)
		defer ticker.Stop()
		for {
			select {
			case <-p.stopCh:
				return
			case <-ticker.C:
				p.mu.Lock()
				if p.stopped {
					p.mu.Unlock()
					return
				}
				p.frameIdx = (p.frameIdx + 1) % len(p.frames)
				p.drawSpinnerLocked()
				p.mu.Unlock()
			}
		}
	}()
}

func (p *askProgress) OnToolCall(id, name, label string) {
	if p == nil {
		return
	}
	display := p.compactToolLabel(name, label)
	ellip := p.th.Icons.Ellipsis
	if ellip == "" {
		ellip = "..."
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}
	if id != "" {
		p.toolLabels[id] = display
	}
	p.activeStatus = display + ellip
	p.drawSpinnerLocked()
}

func (p *askProgress) OnToolResult(id, name string, failed bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return
	}

	label := p.toolLabels[id]
	if label == "" {
		label = p.compactToolLabel(name, render.SanitizeInline(name))
	}
	delete(p.toolLabels, id)

	p.clearSpinnerLocked()

	glyph := "✓"
	glyphStyle := p.okStyle
	if p.ascii {
		glyph = "+"
	}
	if failed {
		glyph = "✗"
		glyphStyle = p.errStyle
		if p.ascii {
			glyph = "!"
		}
	}

	text := label
	if p.width > 4 {
		text = p.th.Icons.Truncate(text, p.width-2)
	}
	_, _ = io.WriteString(p.w, glyphStyle.Render(glyph)+" "+p.toolStyle.Render(text)+"\n")

	ellip := p.th.Icons.Ellipsis
	if ellip == "" {
		ellip = "..."
	}
	p.activeStatus = "thinking" + ellip
	p.drawSpinnerLocked()
}

func (p *askProgress) stopAndJoin() {
	p.mu.Lock()
	if p.stopped {
		p.mu.Unlock()
		return
	}
	p.stopped = true
	wasStarted := p.started
	close(p.stopCh)
	p.mu.Unlock()

	if wasStarted {
		<-p.doneCh
	}
}

// Stop stops and joins the spinner goroutine and clears the in-place spinner
// line from stderr before stdout output or error messages are written.
func (p *askProgress) Stop() {
	if p == nil {
		return
	}
	p.stopAndJoin()
	p.mu.Lock()
	p.clearSpinnerLocked()
	p.mu.Unlock()
}

// Cancel stops and joins the spinner goroutine, clears the in-place spinner
// line, and writes a compact cancellation notice to stderr.
func (p *askProgress) Cancel() {
	if p == nil {
		return
	}
	p.stopAndJoin()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clearSpinnerLocked()
	ellip := p.th.Icons.Ellipsis
	if ellip == "" {
		ellip = "..."
	}
	_, _ = io.WriteString(p.w, p.cancelStyle.Render(ellip+" cancelled")+"\n")
}

func (p *askProgress) drawSpinnerLocked() {
	frame := p.frames[p.frameIdx%len(p.frames)]
	status := render.SanitizeInline(p.activeStatus)
	if p.width > 4 {
		status = p.th.Icons.Truncate(status, p.width-2)
	}
	_, _ = io.WriteString(p.w, askClearLineSeq+p.spinStyle.Render(frame)+" "+p.statusStyle.Render(status))
	p.spinnerVisible = true
}

func (p *askProgress) clearSpinnerLocked() {
	if !p.spinnerVisible {
		return
	}
	_, _ = io.WriteString(p.w, askClearLineSeq)
	p.spinnerVisible = false
}

func (p *askProgress) compactToolLabel(name, label string) string {
	clean := render.SanitizeInline(strings.TrimSpace(label))
	if clean == "" {
		clean = render.SanitizeInline(strings.TrimSpace(name))
	}
	if clean == "" {
		return "tool"
	}
	// Compact long parenthesized arguments (such as 32-char trace IDs) to keep
	// tool progress lines crisp on narrow terminals.
	if open := strings.IndexByte(clean, '('); open > 0 && strings.HasSuffix(clean, ")") {
		fn := clean[:open]
		arg := clean[open+1 : len(clean)-1]
		if len(arg) > 16 {
			arg = p.th.Icons.Truncate(arg, 16)
		}
		clean = fn + "(" + arg + ")"
	}
	return clean
}
