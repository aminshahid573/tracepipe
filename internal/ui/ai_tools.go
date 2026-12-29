package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/components/diff"
	"github.com/aminshahid573/tracepipe/internal/ui/components/waterfall"
)

// aiToolRunner implements ai.ToolContext and ai.ActionHandler against an
// immutable snapshot captured when an AI turn begins. It only reads from the
// thread-safe *store.Store and never mutates ui.Model directly; UI changes are
// emitted as validated ai.Action values and applied on the Bubble Tea loop via
// AIActionMsg.
type aiToolRunner struct {
	store             *store.Store
	paused            bool
	pausedAtSeq       uint64
	loc               *time.Location
	activeTraceID     string
	heatmapMode       string
	heatmapResolution string
	selectedBucket    *HeatmapBucket
	burstResolution   store.HeatmapResolution
	emitAction        func(ai.Action) bool
}

func (m Model) newAIToolRunner(emit func(ai.Action) bool) *aiToolRunner {
	loc := m.TimeZone().Location()
	if loc == nil {
		loc = time.Local
	}
	var activeTraceID string
	if m.trace != nil {
		activeTraceID = m.trace.id
	}
	bucket := m.SelectedBucket()
	burstRes := m.heatmapResolution()
	if bucket == nil && m.ai.pinned && m.ai.pinnedBurst != nil {
		bucket = cloneHeatmapBucket(m.ai.pinnedBurst)
		if m.ai.pinnedBurstRes != "" {
			burstRes = m.ai.pinnedBurstRes
		}
	}
	return &aiToolRunner{
		store:             m.store,
		paused:            m.paused,
		pausedAtSeq:       m.pausedAtSeq,
		loc:               loc,
		activeTraceID:     activeTraceID,
		heatmapMode:       m.HeatmapMode(),
		heatmapResolution: m.HeatmapResolution(),
		selectedBucket:    bucket,
		burstResolution:   burstRes,
		emitAction:        emit,
	}
}

func cloneHeatmapBucket(b *HeatmapBucket) *HeatmapBucket {
	if b == nil {
		return nil
	}
	cp := &HeatmapBucket{
		Start:           b.Start,
		End:             b.End,
		CountsByLevel:   make(map[string]int, len(b.CountsByLevel)),
		CountsByService: make(map[string]int, len(b.CountsByService)),
	}
	for k, v := range b.CountsByLevel {
		cp.CountsByLevel[k] = v
	}
	for k, v := range b.CountsByService {
		cp.CountsByService[k] = v
	}
	if len(b.SampleTraceIDs) > 0 {
		cp.SampleTraceIDs = make([]string, len(b.SampleTraceIDs))
		copy(cp.SampleTraceIDs, b.SampleTraceIDs)
	}
	return cp
}

// --- ai.ToolContext implementation (7 read-only domain analysis tools) ---

func (r *aiToolRunner) Waterfall(ctx context.Context, traceID string) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	resolved, err := resolveStoreTraceID(r.store, traceID)
	if err != nil {
		return ai.ToolOutput{}, err
	}
	raw := r.boundEntries(r.store.TraceEntries(resolved))
	if len(raw) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("trace %q has no visible entries", resolved)
	}

	sorted := sortTraceEntriesChronologically(raw)
	tr := trace.Build(resolved, sorted)
	tr.ApplySlow(r.store.SlowStats())

	var b strings.Builder
	fmt.Fprintf(&b, "trace_id=%s spans=%d errors=%d services=%d", tr.ID, tr.SpanCount(), tr.ErrorCount, tr.ServiceCount)
	if dur, ok := tr.EffectiveDuration(); ok {
		fmt.Fprintf(&b, " duration=%s", waterfall.FormatDuration(dur))
	} else if tr.HasTimeline {
		fmt.Fprintf(&b, " duration=%s", waterfall.FormatDuration(tr.Duration))
	}
	if tr.Slow {
		fmt.Fprintf(&b, " [SLOW >p95:%s]", waterfall.FormatDuration(tr.SlowP95))
	}
	if len(tr.CriticalPath) > 0 {
		fmt.Fprintf(&b, " critical_path=%d", len(tr.CriticalPath))
	}
	b.WriteByte('\n')

	if !tr.HasTimeline {
		b.WriteString("note: missing timestamps (arrival-order list)\n")
	} else if !tr.HasDurations {
		b.WriteString("note: missing duration fields (point markers only)\n")
	} else if !tr.HasParentLinks && len(tr.Spans) > 1 {
		b.WriteString("note: missing parent_span_id links (flat duration bars)\n")
	}

	for _, sp := range tr.Spans {
		if err := ctx.Err(); err != nil {
			return ai.ToolOutput{}, err
		}
		e := sp.Entry.Entry
		indent := strings.Repeat("  ", min(sp.Depth, 8))
		fmt.Fprintf(&b, "%s- service=%s", indent, fallbackDash(sanitizeInline(e.Service)))
		if sp.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", sanitizeInline(sp.SpanID))
		}
		if sp.ParentSpanID != "" {
			fmt.Fprintf(&b, " parent_span_id=%s", sanitizeInline(sp.ParentSpanID))
		}
		if lvl := e.Level.Short(); lvl != "" {
			fmt.Fprintf(&b, " level=%s", lvl)
		}
		if tr.HasTimeline && sp.HasTiming {
			fmt.Fprintf(&b, " offset=%s", waterfall.FormatOffset(sp.Offset))
		}
		if !sp.IsPoint {
			fmt.Fprintf(&b, " duration=%s", waterfall.FormatDuration(sp.Duration))
			if sp.HasTiming && sp.SelfTime != sp.Duration {
				fmt.Fprintf(&b, " self=%s", waterfall.FormatDuration(sp.SelfTime))
			}
		} else {
			b.WriteString(" duration=point")
		}
		if sp.IsError {
			b.WriteString(" [ERR]")
		}
		if sp.Critical {
			b.WriteString(" [CRIT]")
		}
		if msg := compactEntryMessage(e); msg != "" {
			fmt.Fprintf(&b, " msg=%q", msg)
		}
		b.WriteByte('\n')
	}

	meta := pluralCount(tr.SpanCount(), "span", "spans")
	if tr.ErrorCount > 0 {
		meta = fmt.Sprintf("%s · %d err", meta, tr.ErrorCount)
	}
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

func (r *aiToolRunner) Trace(ctx context.Context, traceID string) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	resolved, err := resolveStoreTraceID(r.store, traceID)
	if err != nil {
		return ai.ToolOutput{}, err
	}
	raw := r.boundEntries(r.store.TraceEntries(resolved))
	if len(raw) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("trace %q has no visible entries", resolved)
	}

	sorted := sortTraceEntriesChronologically(raw)
	svcCnt, errCnt, hasSpan, spanDur := computeTraceSummary(sorted)

	var b strings.Builder
	fmt.Fprintf(&b, "trace_id=%s entries=%d errors=%d services=%d", resolved, len(sorted), errCnt, svcCnt)
	if hasSpan {
		fmt.Fprintf(&b, " duration=%s", formatTraceSpan(spanDur))
	}
	b.WriteByte('\n')

	var prevTime time.Time
	hasPrev := false
	for _, se := range sorted {
		if err := ctx.Err(); err != nil {
			return ai.ToolOutput{}, err
		}
		e := se.Entry
		var deltaStr string
		if hasPrev && e.HasTime {
			d := e.Time.Sub(prevTime)
			if d < 0 {
				d = 0
			}
			deltaStr = "+" + formatTraceSpan(d)
		}
		prevTime = e.Time
		hasPrev = e.HasTime

		writeCompactLogLine(&b, se, r.loc, deltaStr, false)
	}

	meta := pluralCount(len(sorted), "log", "logs")
	if errCnt > 0 {
		meta = fmt.Sprintf("%s · %d err", meta, errCnt)
	}
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

func (r *aiToolRunner) Grep(ctx context.Context, pattern string, regex bool, limit int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, fmt.Errorf("no log store available")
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
	scanEnd := st.NewestSeq
	if r.paused {
		if r.pausedAtSeq == 0 {
			scanEnd = 0
		} else if r.pausedAtSeq < scanEnd {
			scanEnd = r.pausedAtSeq
		}
	}

	var matched []store.StoredEntry
	totalMatches := 0
	if scanEnd > 0 && st.LiveEntries > 0 && st.OldestSeq <= scanEnd {
		var afterSeq uint64
		for afterSeq < scanEnd {
			if err := ctx.Err(); err != nil {
				return ai.ToolOutput{}, err
			}
			chunk, _ := r.store.Since(afterSeq, filterScanChunkSize)
			if len(chunk) == 0 {
				break
			}
			stop := false
			for i := range chunk {
				se := chunk[i]
				if se.Seq > scanEnd {
					stop = true
					break
				}
				if search.MatchEntry(se.Entry) {
					totalMatches++
					if len(matched) < limit {
						matched = append(matched, se)
					}
				}
				afterSeq = se.Seq
			}
			if stop {
				break
			}
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "grep pattern=%q regex=%t matches=%d shown=%d\n", sanitizeInline(pattern), regex, totalMatches, len(matched))
	for _, se := range matched {
		writeCompactLogLine(&b, se, r.loc, "", true)
	}
	if totalMatches > len(matched) {
		fmt.Fprintf(&b, "... %d additional matches omitted (limit=%d)\n", totalMatches-len(matched), limit)
	}

	meta := pluralCount(totalMatches, "match", "matches")
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

func (r *aiToolRunner) Errors(ctx context.Context, service string, since string, group bool, limit int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, fmt.Errorf("no log store available")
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
			parts[i] = fmt.Sprintf("%s=%d", sanitizeInline(sv.Name), sv.Count)
		}
		fmt.Fprintf(&b, "by_service: %s\n", strings.Join(parts, " "))
	}

	if report.Grouped {
		for _, g := range report.Groups {
			fmt.Fprintf(&b, "- count=%d service=%s", g.Count, fallbackDash(sanitizeInline(g.Service)))
			if g.HasMaxDelta {
				fmt.Fprintf(&b, " max_delta=%s", formatTraceSpan(g.MaxDelta))
			}
			if g.SampleTraceID != "" {
				fmt.Fprintf(&b, " trace_id=%s", sanitizeInline(g.SampleTraceID))
			}
			fmt.Fprintf(&b, " pattern=%q\n", sanitizeInline(g.Pattern))
		}
	} else {
		for _, ee := range report.Entries {
			deltaStr := ""
			if ee.HasDelta {
				deltaStr = "+" + formatTraceSpan(ee.Delta)
			}
			writeCompactLogLine(&b, ee.Stored, r.loc, deltaStr, true)
		}
	}

	meta := pluralCount(report.TotalErrors, "error", "errors")
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

func (r *aiToolRunner) Stats(ctx context.Context, topSlowest int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, fmt.Errorf("no log store available")
	}
	stats := trace.ComputeStats(r.store, topSlowest)

	var b strings.Builder
	fmt.Fprintf(&b, "total_entries=%d total_traces=%d error_count=%d error_rate=%.1f%% window_seconds=%d\n",
		stats.TotalEntries, stats.TotalTraces, stats.ErrorCount, stats.ErrorRatePct, stats.WindowSeconds)
	if r.heatmapMode != "" {
		fmt.Fprintf(&b, "heatmap_mode=%s heatmap_resolution=%s\n", r.heatmapMode, r.heatmapResolution)
	}
	if r.selectedBucket != nil {
		fmt.Fprintf(&b, "selected_bucket=%s..%s sample_traces=%s\n",
			r.selectedBucket.Start.In(r.loc).Format(time.RFC3339),
			r.selectedBucket.End.In(r.loc).Format(time.RFC3339),
			strings.Join(r.selectedBucket.SampleTraceIDs, ","))
	}

	if len(stats.Services) > 0 {
		b.WriteString("services:\n")
		for _, sv := range stats.Services {
			fmt.Fprintf(&b, "- service=%s entries=%d errors=%d error_rate=%.1f%%",
				sanitizeInline(sv.Name), sv.Entries, sv.Errors, sv.ErrorRatePct)
			if sv.HasDurations {
				fmt.Fprintf(&b, " p50=%s p95=%s max=%s",
					waterfall.FormatDuration(sv.P50),
					waterfall.FormatDuration(sv.P95),
					waterfall.FormatDuration(sv.Max))
			}
			b.WriteByte('\n')
		}
	}

	if len(stats.SlowestTraces) > 0 {
		b.WriteString("slowest_traces:\n")
		for _, tr := range stats.SlowestTraces {
			fmt.Fprintf(&b, "- trace_id=%s spans=%d errors=%d",
				sanitizeInline(tr.TraceID), tr.Spans, tr.Errors)
			if tr.HasDuration {
				fmt.Fprintf(&b, " duration=%s", waterfall.FormatDuration(tr.Total))
			}
			if tr.RootMessage != "" {
				fmt.Fprintf(&b, " root=%q", sanitizeInline(tr.RootMessage))
			}
			b.WriteByte('\n')
		}
	}

	meta := fmt.Sprintf("%d logs · %d traces", stats.TotalEntries, stats.TotalTraces)
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

func (r *aiToolRunner) Diff(ctx context.Context, baseID, targetID string) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	resolvedA, err := resolveStoreTraceID(r.store, baseID)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("base_id: %w", err)
	}
	resolvedB, err := resolveStoreTraceID(r.store, targetID)
	if err != nil {
		return ai.ToolOutput{}, fmt.Errorf("target_id: %w", err)
	}

	rawA := r.boundEntries(r.store.TraceEntries(resolvedA))
	rawB := r.boundEntries(r.store.TraceEntries(resolvedB))
	if len(rawA) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("base trace %q has no visible entries", resolvedA)
	}
	if len(rawB) == 0 {
		return ai.ToolOutput{}, fmt.Errorf("target trace %q has no visible entries", resolvedB)
	}

	slowStats := r.store.SlowStats()
	trA := trace.Build(resolvedA, sortTraceEntriesChronologically(rawA))
	trA.ApplySlow(slowStats)
	trB := trace.Build(resolvedB, sortTraceEntriesChronologically(rawB))
	trB.ApplySlow(slowStats)

	d := trace.DiffWithIDs(resolvedA, trA, resolvedB, trB)

	var b strings.Builder
	fmt.Fprintf(&b, "base_trace_id=%s target_trace_id=%s spans=%d->%d errors=%d->%d",
		d.IDA, d.IDB, d.SpanCountA, d.SpanCountB, d.ErrorCountA, d.ErrorCountB)
	if d.HasTotalDurationA {
		fmt.Fprintf(&b, " base_duration=%s", waterfall.FormatDuration(d.TotalDurationA))
	}
	if d.HasTotalDurationB {
		fmt.Fprintf(&b, " target_duration=%s", waterfall.FormatDuration(d.TotalDurationB))
	}
	if d.HasTotalDelta {
		fmt.Fprintf(&b, " delta=%s", diff.FormatSignedDuration(d.TotalDelta))
	}
	b.WriteByte('\n')

	for _, row := range d.Rows {
		indent := strings.Repeat("  ", min(row.Depth, 8))
		fmt.Fprintf(&b, "%s- [%s] service=%s", indent, row.Kind.String(), fallbackDash(sanitizeInline(row.Service)))
		if row.SpanB != nil && row.SpanB.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", sanitizeInline(row.SpanB.SpanID))
		} else if row.SpanA != nil && row.SpanA.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", sanitizeInline(row.SpanA.SpanID))
		}
		if row.SpanA != nil && row.SpanB != nil && row.SpanA.SpanID != "" && row.SpanB.SpanID != "" && row.SpanA.SpanID != row.SpanB.SpanID {
			fmt.Fprintf(&b, " base_span_id=%s", sanitizeInline(row.SpanA.SpanID))
		}
		if row.HasDurationA {
			fmt.Fprintf(&b, " base_dur=%s", waterfall.FormatDuration(row.DurationA))
		}
		if row.HasDurationB {
			fmt.Fprintf(&b, " target_dur=%s", waterfall.FormatDuration(row.DurationB))
		}
		if row.HasDelta {
			fmt.Fprintf(&b, " delta=%s", diff.FormatSignedDuration(row.Delta))
		}
		if row.ErrorChange != trace.ErrorNone {
			fmt.Fprintf(&b, " err=%s", row.ErrorChange.String())
		}
		lbl := row.LabelB
		if lbl == "" {
			lbl = row.LabelA
		}
		if lbl != "" {
			fmt.Fprintf(&b, " msg=%q", sanitizeInline(lbl))
		}
		b.WriteByte('\n')
	}

	meta := fmt.Sprintf("%d vs %d spans", d.SpanCountA, d.SpanCountB)
	if d.HasTotalDelta {
		meta = fmt.Sprintf("%s · %s", diff.FormatSignedDuration(d.TotalDelta), meta)
	}
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

func (r *aiToolRunner) Burst(ctx context.Context, startStr, endStr string, limit int) (ai.ToolOutput, error) {
	if err := ctx.Err(); err != nil {
		return ai.ToolOutput{}, err
	}
	if r.store == nil {
		return ai.ToolOutput{}, fmt.Errorf("no log store available")
	}
	if limit <= 0 {
		limit = ai.DefaultBurstLimit
	}
	if limit > ai.MaxBurstLimit {
		limit = ai.MaxBurstLimit
	}

	var (
		winStart time.Time
		winEnd   time.Time
		useRes   store.HeatmapResolution
		explicit bool
	)
	if startStr != "" || endStr != "" {
		if startStr == "" || endStr == "" {
			return ai.ToolOutput{}, fmt.Errorf("burst requires both start and end timestamps")
		}
		var err error
		winStart, err = parseJumpTimestamp(startStr, r.store, r.loc)
		if err != nil {
			return ai.ToolOutput{}, fmt.Errorf("start: %w", err)
		}
		winEnd, err = parseJumpTimestamp(endStr, r.store, r.loc)
		if err != nil {
			return ai.ToolOutput{}, fmt.Errorf("end: %w", err)
		}
		explicit = true
	} else if r.selectedBucket != nil {
		winStart = r.selectedBucket.Start
		winEnd = r.selectedBucket.End
		useRes = r.burstResolution.Normalize()
	} else {
		return ai.ToolOutput{}, fmt.Errorf("no heatmap burst bucket selected; provide start and end timestamps or select a heatmap bucket")
	}

	if !winEnd.After(winStart) {
		return ai.ToolOutput{}, fmt.Errorf("burst end timestamp must be after start timestamp")
	}

	matchEntry := func(se store.StoredEntry) bool {
		if !explicit {
			return store.EntryInHeatmapBucket(se, useRes, winStart, winEnd)
		}
		ts := se.ReceivedAt
		if se.Entry.HasTime {
			ts = se.Entry.Time
		}
		if ts.IsZero() {
			return false
		}
		return !ts.Before(winStart) && ts.Before(winEnd)
	}

	st := r.store.Stats()
	scanEnd := st.NewestSeq
	if r.paused {
		if r.pausedAtSeq == 0 {
			scanEnd = 0
		} else if r.pausedAtSeq < scanEnd {
			scanEnd = r.pausedAtSeq
		}
	}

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

	if scanEnd > 0 && st.LiveEntries > 0 && st.OldestSeq <= scanEnd {
		var afterSeq uint64
		for afterSeq < scanEnd {
			if err := ctx.Err(); err != nil {
				return ai.ToolOutput{}, err
			}
			chunk, _ := r.store.Since(afterSeq, filterScanChunkSize)
			if len(chunk) == 0 {
				break
			}
			stop := false
			for i := range chunk {
				se := chunk[i]
				if se.Seq > scanEnd {
					stop = true
					break
				}
				if matchEntry(se) {
					totalEntries++
					if lvl := se.Entry.Level.String(); lvl != "" {
						countsByLevel[lvl]++
					}
					if se.Entry.Service != "" {
						countsByService[se.Entry.Service]++
					}
					if se.Entry.TraceID != "" && len(sampleTraces) < MaxHeatmapSampleTraceIDs {
						if _, ok := seenTraces[se.Entry.TraceID]; !ok {
							seenTraces[se.Entry.TraceID] = struct{}{}
							sampleTraces = append(sampleTraces, se.Entry.TraceID)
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
				afterSeq = se.Seq
			}
			if stop {
				break
			}
		}
	}

	// Prioritize ERROR and WARN entries so concurrent failures are always shown.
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
			parts[i] = fmt.Sprintf("%s=%d", sanitizeInline(k), countsByService[k])
		}
		fmt.Fprintf(&b, "services: %s\n", strings.Join(parts, " "))
	}
	if len(sampleTraces) > 0 {
		fmt.Fprintf(&b, "sample_traces: %s\n", strings.Join(sampleTraces, ", "))
	}
	for _, se := range shown {
		writeCompactLogLine(&b, se, r.loc, "", true)
	}
	if totalEntries > len(shown) {
		fmt.Fprintf(&b, "... %d additional burst entries omitted (limit=%d)\n", totalEntries-len(shown), limit)
	}

	meta := pluralCount(totalEntries, "entry", "entries")
	if errCnt := countsByLevel[parser.LevelError.String()]; errCnt > 0 {
		meta = fmt.Sprintf("%s · %d err", meta, errCnt)
	}
	return ai.ToolOutput{Text: b.String(), Meta: meta}, nil
}

// --- ai.ActionHandler implementation (8 whitelisted UI action tools) ---

func (r *aiToolRunner) HandleAction(ctx context.Context, action ai.Action) (ai.ActionResult, error) {
	if err := ctx.Err(); err != nil {
		return ai.ActionResult{}, err
	}
	if err := ai.ValidateAction(action); err != nil {
		return ai.ActionResult{}, err
	}

	resolved := action
	var msg, meta string

	switch action.Kind {
	case ai.ActionOpenWaterfall:
		id, err := resolveStoreTraceID(r.store, action.TraceID)
		if err != nil {
			return ai.ActionResult{}, err
		}
		if len(r.boundEntries(r.store.TraceEntries(id))) == 0 {
			return ai.ActionResult{}, fmt.Errorf("trace %q has no visible entries", id)
		}
		resolved.TraceID = id
		msg = fmt.Sprintf("Opened waterfall view for trace_id=%s", id)
		meta = "waterfall"

	case ai.ActionOpenTrace:
		id, err := resolveStoreTraceID(r.store, action.TraceID)
		if err != nil {
			return ai.ActionResult{}, err
		}
		if len(r.boundEntries(r.store.TraceEntries(id))) == 0 {
			return ai.ActionResult{}, fmt.Errorf("trace %q has no visible entries", id)
		}
		resolved.TraceID = id
		msg = fmt.Sprintf("Opened trace view for trace_id=%s", id)
		meta = "trace"

	case ai.ActionDiffTraces:
		idA, err := resolveStoreTraceID(r.store, action.BaseID)
		if err != nil {
			return ai.ActionResult{}, fmt.Errorf("base_id: %w", err)
		}
		idB, err := resolveStoreTraceID(r.store, action.TargetID)
		if err != nil {
			return ai.ActionResult{}, fmt.Errorf("target_id: %w", err)
		}
		resolved.BaseID = idA
		resolved.TargetID = idB
		msg = fmt.Sprintf("Opened diff view comparing base_trace_id=%s vs target_trace_id=%s", idA, idB)
		meta = "diff"

	case ai.ActionApplyFilter:
		expr, err := filter.ParseExpression(action.Expression)
		if err != nil {
			return ai.ActionResult{}, fmt.Errorf("invalid filter expression: %w", err)
		}
		if !expr.Active() {
			return ai.ActionResult{}, fmt.Errorf("apply_filter requires a non-empty filter expression")
		}
		resolved.Expression = expr.Raw()
		msg = fmt.Sprintf("Applied filter expression: %s", resolved.Expression)
		meta = "filter"

	case ai.ActionClearFilters:
		msg = "Cleared active filters"
		meta = "cleared"

	case ai.ActionJumpToSpan:
		entry, err := findSpanEntryInStore(r.store, action.SpanID, r.activeTraceID, r.paused, r.pausedAtSeq)
		if err != nil {
			return ai.ActionResult{}, err
		}
		resolved.SpanID = entry.Entry.SpanID
		msg = fmt.Sprintf("Jumped to span_id=%s (service=%s trace_id=%s)", entry.Entry.SpanID, fallbackDash(entry.Entry.Service), fallbackDash(entry.Entry.TraceID))
		meta = "span"

	case ai.ActionJumpToTime:
		target, err := parseJumpTimestamp(action.Timestamp, r.store, r.loc)
		if err != nil {
			return ai.ActionResult{}, err
		}
		resolved.Timestamp = target.UTC().Format(time.RFC3339Nano)
		msg = fmt.Sprintf("Jumped to timestamp %s", target.In(r.loc).Format("15:04:05"))
		meta = "time"

	case ai.ActionOpenHeatmap:
		mode := strings.ToLower(strings.TrimSpace(action.HeatmapMode))
		if mode == "" {
			mode = r.heatmapMode
			if mode == "" {
				mode = string(store.HeatmapModeSeverity)
			}
		}
		if mode != string(store.HeatmapModeSeverity) && mode != string(store.HeatmapModeService) {
			return ai.ActionResult{}, fmt.Errorf("invalid heatmap mode %q: expected severity or service", mode)
		}
		resolved.HeatmapMode = mode
		msg = fmt.Sprintf("Opened heatmap in %s mode", mode)
		if r.selectedBucket != nil {
			msg += fmt.Sprintf(" (selected bucket %s..%s)",
				r.selectedBucket.Start.In(r.loc).Format("15:04:05"),
				r.selectedBucket.End.In(r.loc).Format("15:04:05"))
		}
		meta = mode

	case ai.ActionReturnToMain:
		msg = "Returned to main log table"
		meta = "main"
	}

	if r.emitAction != nil {
		if !r.emitAction(resolved) {
			return ai.ActionResult{}, ctx.Err()
		}
	}
	return ai.ActionResult{
		Message: msg,
		Meta:    meta,
	}, nil
}

// --- Shared read-only query & formatting helpers ---

func (r *aiToolRunner) boundEntries(entries []store.StoredEntry) []store.StoredEntry {
	if !r.paused {
		return entries
	}
	if r.pausedAtSeq == 0 {
		return nil
	}
	end := sort.Search(len(entries), func(i int) bool {
		return entries[i].Seq > r.pausedAtSeq
	})
	return entries[:end]
}

func resolveStoreTraceID(st *store.Store, raw string) (string, error) {
	if st == nil {
		return "", fmt.Errorf("no log store available")
	}
	q := strings.TrimPrefix(strings.TrimSpace(ingest.StripControl(raw)), "#")
	if q == "" {
		return "", fmt.Errorf("trace_id must not be empty")
	}
	matched, ambiguous := st.ResolveTraceID(q)
	if matched != "" {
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

func findSpanEntryInStore(
	st *store.Store,
	rawSpanID string,
	preferredTraceID string,
	paused bool,
	pausedAtSeq uint64,
) (store.StoredEntry, error) {
	if st == nil {
		return store.StoredEntry{}, fmt.Errorf("no log store available")
	}
	q := strings.TrimSpace(ingest.StripControl(rawSpanID))
	if q == "" {
		return store.StoredEntry{}, fmt.Errorf("span_id must not be empty")
	}

	inBound := func(seq uint64) bool {
		if !paused {
			return true
		}
		return pausedAtSeq > 0 && seq <= pausedAtSeq
	}

	// Prefer an exact match inside the active trace when available.
	if preferredTraceID != "" {
		for _, se := range st.TraceEntries(preferredTraceID) {
			if inBound(se.Seq) && se.Entry.SpanID == q {
				return se, nil
			}
		}
	}

	stats := st.Stats()
	if stats.LiveEntries == 0 || (paused && pausedAtSeq == 0) {
		return store.StoredEntry{}, fmt.Errorf("span %q not found in buffer", q)
	}
	scanEnd := stats.NewestSeq
	if paused && pausedAtSeq < scanEnd {
		scanEnd = pausedAtSeq
	}

	var (
		prefixMatch store.StoredEntry
		prefixIDs   = make(map[string]struct{})
		afterSeq    uint64
	)
	for afterSeq < scanEnd {
		chunk, _ := st.Since(afterSeq, filterScanChunkSize)
		if len(chunk) == 0 {
			break
		}
		stop := false
		for i := range chunk {
			se := chunk[i]
			if se.Seq > scanEnd {
				stop = true
				break
			}
			sid := se.Entry.SpanID
			if sid == q {
				return se, nil
			}
			if sid != "" && strings.HasPrefix(sid, q) {
				if _, seen := prefixIDs[sid]; !seen {
					prefixIDs[sid] = struct{}{}
					if len(prefixIDs) == 1 {
						prefixMatch = se
					}
				}
			}
			afterSeq = se.Seq
		}
		if stop {
			break
		}
	}

	if len(prefixIDs) == 1 {
		return prefixMatch, nil
	}
	if len(prefixIDs) > 1 {
		ids := make([]string, 0, len(prefixIDs))
		for id := range prefixIDs {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		if len(ids) > 5 {
			ids = ids[:5]
		}
		return store.StoredEntry{}, fmt.Errorf("ambiguous span_id %q matches %d spans (%s)", q, len(prefixIDs), strings.Join(ids, ", "))
	}
	return store.StoredEntry{}, fmt.Errorf("span %q not found in buffer", q)
}

func parseJumpTimestamp(raw string, st *store.Store, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	q := strings.TrimSpace(ingest.StripControl(raw))
	if q == "" {
		return time.Time{}, fmt.Errorf("timestamp must not be empty")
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

	// Time-of-day shorthand anchored to the newest timestamped entry's date.
	for _, layout := range []string{"15:04:05.999999999", "15:04:05", "15:04"} {
		if tod, err := time.ParseInLocation(layout, q, loc); err == nil {
			anchor := anchorDateForStore(st, loc)
			return time.Date(
				anchor.Year(), anchor.Month(), anchor.Day(),
				tod.Hour(), tod.Minute(), tod.Second(), tod.Nanosecond(),
				loc,
			), nil
		}
	}

	return time.Time{}, fmt.Errorf("invalid timestamp %q: expected RFC3339, YYYY-MM-DD HH:MM:SS, or HH:MM:SS", q)
}

func anchorDateForStore(st *store.Store, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	if st != nil {
		n := st.Len()
		for i := n - 1; i >= 0; i-- {
			if se, ok := st.At(i); ok && se.Entry.HasTime {
				return se.Entry.Time.In(loc)
			}
		}
		return st.Now().In(loc)
	}
	return time.Now().In(loc)
}

func writeCompactLogLine(b *strings.Builder, se store.StoredEntry, loc *time.Location, delta string, includeTrace bool) {
	e := se.Entry
	fmt.Fprintf(b, "- seq=%d", se.Seq)
	if e.HasTime {
		if loc == nil {
			loc = time.UTC
		}
		fmt.Fprintf(b, " time=%s", e.Time.In(loc).Format("15:04:05.000"))
	}
	if delta != "" {
		fmt.Fprintf(b, " delta=%s", delta)
	}
	if e.Service != "" {
		fmt.Fprintf(b, " service=%s", sanitizeInline(e.Service))
	}
	if lvl := e.Level.Short(); lvl != "" {
		fmt.Fprintf(b, " level=%s", lvl)
	}
	if includeTrace && e.TraceID != "" {
		fmt.Fprintf(b, " trace_id=%s", sanitizeInline(e.TraceID))
	}
	if e.SpanID != "" {
		fmt.Fprintf(b, " span_id=%s", sanitizeInline(e.SpanID))
	}
	if e.HasDuration {
		fmt.Fprintf(b, " duration=%s", waterfall.FormatDuration(e.Duration))
	}
	if msg := compactEntryMessage(e); msg != "" {
		fmt.Fprintf(b, " msg=%q", msg)
	}
	b.WriteByte('\n')
}

func compactEntryMessage(e parser.Entry) string {
	if msg := strings.TrimSpace(e.Message); msg != "" {
		return sanitizeInline(msg)
	}
	if e.Raw != "" {
		first := e.Raw
		if idx := strings.IndexByte(first, '\n'); idx >= 0 {
			first = first[:idx]
		}
		return sanitizeInline(strings.TrimSpace(strings.TrimSuffix(first, "\r")))
	}
	return ""
}

// formatCompactToolArgs turns a JSON tool-call argument payload into a short,
// readable summary for compact tool pills (e.g. `76f3cc95` instead of
// `{"trace_id":"76f3cc95"}`).
func formatCompactToolArgs(toolName, rawJSON string) string {
	trimmed := strings.TrimSpace(ingest.StripControl(rawJSON))
	if trimmed == "" || trimmed == "{}" {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil || len(m) == 0 {
		return sanitizeInline(trimmed)
	}
	strVal := func(k string) string {
		v, ok := m[k]
		if !ok || v == nil {
			return ""
		}
		return sanitizeInline(fmt.Sprint(v))
	}
	switch toolName {
	case ai.ToolWaterfall, ai.ToolTrace, ai.ToolOpenWaterfall, ai.ToolOpenTrace:
		if id := strVal("trace_id"); id != "" {
			return id
		}
	case ai.ToolDiff, ai.ToolDiffTraces:
		a, b := strVal("base_id"), strVal("target_id")
		if a != "" && b != "" {
			return a + " vs " + b
		}
	case ai.ToolBurst:
		s, e := strVal("start"), strVal("end")
		if s != "" && e != "" {
			return s + ".." + e
		}
		return "selected"
	case ai.ToolGrep:
		if p := strVal("pattern"); p != "" {
			return p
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
			parts = append(parts, "grouped")
		}
		return strings.Join(parts, " ")
	case ai.ToolApplyFilter:
		if expr := strVal("expression"); expr != "" {
			return expr
		}
	case ai.ToolJumpToSpan:
		if sid := strVal("span_id"); sid != "" {
			return sid
		}
	case ai.ToolJumpToTime:
		if ts := strVal("timestamp"); ts != "" {
			return ts
		}
	case ai.ToolOpenHeatmap:
		if mode := strVal("mode"); mode != "" {
			return mode
		}
	}

	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if s := strVal(k); s != "" && s != "false" && s != "0" {
			parts = append(parts, fmt.Sprintf("%s=%s", k, s))
		}
	}
	return strings.Join(parts, " ")
}

func fallbackDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func pluralCount(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}
