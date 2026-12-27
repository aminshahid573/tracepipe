package trace

import (
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

// DefaultSlowestTracesLimit is the default number of slowest traces reported
// by ComputeStats.
const DefaultSlowestTracesLimit = 3

// ErrorQuery configures how AnalyzeErrors selects and shapes ERROR entries.
type ErrorQuery struct {
	// Services optionally restricts matched ERROR entries to exact service names.
	Services filter.ServiceFilter
	// Since, when > 0, restricts matched ERROR entries to those whose timestamp
	// is within Since of the newest timestamped entry in the store.
	Since time.Duration
	// Group toggles grouped-report mode (deduplicating by service + message
	// pattern and omitting individual entries from the report).
	Group bool
	// Limit, when > 0, caps the returned rows (Entries when !Group; Groups when
	// Group is true) while summary counts remain across all matched errors.
	Limit int
}

// ErrorEntry pairs a matched ERROR StoredEntry with its inter-entry timestamp
// delta relative to the previous matching error row.
type ErrorEntry struct {
	Stored   store.StoredEntry
	Delta    time.Duration
	HasDelta bool
}

// ErrorGroup summarizes deduplicated ERROR entries sharing a (service, pattern)
// template.
type ErrorGroup struct {
	Pattern       string
	Count         int
	Service       string
	SampleTraceID string
	MaxDelta      time.Duration
	HasMaxDelta   bool
}

// ServiceErrorCount is a single per-service error tally in ErrorReport.
type ServiceErrorCount struct {
	Name  string
	Count int
}

// ErrorReport holds the aggregated error analysis over a Store.
type ErrorReport struct {
	TotalErrors    int
	AffectedTraces int
	ByService      []ServiceErrorCount
	Groups         []ErrorGroup
	Entries        []ErrorEntry
	Grouped        bool
	Limit          int
}

// ServiceMetrics holds entry, error, and latency percentile metrics for one
// service in StreamStats.
type ServiceMetrics struct {
	Name         string
	Entries      int
	Errors       int
	ErrorRatePct float64
	HasDurations bool
	P50          time.Duration
	P95          time.Duration
	Max          time.Duration
}

// SlowTraceSummary describes a trace ranked among the slowest in StreamStats.
type SlowTraceSummary struct {
	TraceID     string
	Total       time.Duration
	HasDuration bool
	Spans       int
	Errors      int
	RootMessage string
}

// StreamStats holds overall stream, per-service, and slowest-trace metrics
// computed over a Store.
type StreamStats struct {
	Window        time.Duration
	WindowSeconds int64
	TotalEntries  int
	TotalTraces   int
	ErrorCount    int
	ErrorRatePct  float64
	Services      []ServiceMetrics
	SlowestTraces []SlowTraceSummary
}

// AnalyzeErrors extracts and aggregates ERROR entries from st according to q.
// Inter-entry deltas are computed from the previous matching error row's
// timestamp (matching the TUI table and `filter --min-delta` semantics), and
// that delta drives both ErrorEntry.Delta and ErrorGroup.MaxDelta.
func AnalyzeErrors(st *store.Store, q ErrorQuery) ErrorReport {
	report := ErrorReport{
		Grouped: q.Group,
		Limit:   q.Limit,
	}
	if st == nil {
		return report
	}

	var cutoff time.Time
	hasCutoff := false
	if q.Since > 0 {
		newest, ok := newestStoreTimestamp(st)
		if !ok {
			return report
		}
		cutoff = newest.Add(-q.Since)
		hasCutoff = true
	}

	errEntries := st.ErrorEntries()
	if len(errEntries) == 0 {
		return report
	}

	type groupKey struct {
		service string
		pattern string
	}

	matched := make([]ErrorEntry, 0, len(errEntries))
	seenTraces := make(map[string]struct{})
	svcCounts := make(map[string]int)
	groupMap := make(map[groupKey]*ErrorGroup)

	var prevTime time.Time
	hasPrevTime := false

	for _, se := range errEntries {
		e := se.Entry
		if q.Services.Active() && !q.Services.MatchEntry(e) {
			continue
		}
		if hasCutoff && (!e.HasTime || e.Time.Before(cutoff)) {
			continue
		}

		var delta time.Duration
		hasDelta := false
		if hasPrevTime && e.HasTime {
			delta = e.Time.Sub(prevTime)
			hasDelta = true
		}
		prevTime = e.Time
		hasPrevTime = e.HasTime

		matched = append(matched, ErrorEntry{
			Stored:   se,
			Delta:    delta,
			HasDelta: hasDelta,
		})

		if e.TraceID != "" {
			seenTraces[e.TraceID] = struct{}{}
		}
		if e.Service != "" {
			svcCounts[e.Service]++
		}

		pattern := NormalizeErrorPattern(entrySummaryMessage(e))
		key := groupKey{service: e.Service, pattern: pattern}
		g, ok := groupMap[key]
		if !ok {
			g = &ErrorGroup{
				Pattern:       pattern,
				Service:       e.Service,
				SampleTraceID: e.TraceID,
			}
			groupMap[key] = g
		}
		g.Count++
		if hasDelta {
			if !g.HasMaxDelta || delta > g.MaxDelta {
				g.MaxDelta = delta
				g.HasMaxDelta = true
				if e.TraceID != "" {
					g.SampleTraceID = e.TraceID
				}
			}
		}
		if g.SampleTraceID == "" && e.TraceID != "" {
			g.SampleTraceID = e.TraceID
		}
	}

	report.TotalErrors = len(matched)
	report.AffectedTraces = len(seenTraces)

	if len(svcCounts) > 0 {
		bySvc := make([]ServiceErrorCount, 0, len(svcCounts))
		for name, count := range svcCounts {
			bySvc = append(bySvc, ServiceErrorCount{Name: name, Count: count})
		}
		sort.Slice(bySvc, func(i, j int) bool {
			if bySvc[i].Count != bySvc[j].Count {
				return bySvc[i].Count > bySvc[j].Count
			}
			return bySvc[i].Name < bySvc[j].Name
		})
		report.ByService = bySvc
	}

	if len(groupMap) > 0 {
		groups := make([]ErrorGroup, 0, len(groupMap))
		for _, g := range groupMap {
			groups = append(groups, *g)
		}
		sort.Slice(groups, func(i, j int) bool {
			if groups[i].Count != groups[j].Count {
				return groups[i].Count > groups[j].Count
			}
			if groups[i].HasMaxDelta != groups[j].HasMaxDelta {
				return groups[i].HasMaxDelta
			}
			if groups[i].MaxDelta != groups[j].MaxDelta {
				return groups[i].MaxDelta > groups[j].MaxDelta
			}
			if groups[i].Service != groups[j].Service {
				return groups[i].Service < groups[j].Service
			}
			return groups[i].Pattern < groups[j].Pattern
		})
		if q.Group && q.Limit > 0 && len(groups) > q.Limit {
			groups = groups[:q.Limit]
		}
		report.Groups = groups
	}

	if !q.Group {
		if q.Limit > 0 && len(matched) > q.Limit {
			matched = matched[:q.Limit]
		}
		report.Entries = matched
	}

	return report
}

// ComputeStats summarizes all live entries in st, reusing store indices,
// store.PercentileDuration, and trace.Build / EffectiveDuration.
func ComputeStats(st *store.Store, topSlowest int) StreamStats {
	if st == nil {
		return StreamStats{}
	}
	if topSlowest <= 0 {
		topSlowest = DefaultSlowestTracesLimit
	}

	stStats := st.Stats()
	errCount := st.ErrorCount()
	svcSummaries := st.Services()

	out := StreamStats{
		TotalEntries: stStats.LiveEntries,
		TotalTraces:  stStats.ActiveTraces,
		ErrorCount:   errCount,
	}
	if out.TotalEntries > 0 {
		out.ErrorRatePct = roundTenths(float64(errCount) * 100 / float64(out.TotalEntries))
	}

	var minTime, maxTime time.Time
	hasTime := false
	svcDurs := make(map[string][]time.Duration, len(svcSummaries))

	live := st.Slice(0, stStats.LiveEntries)
	for i := range live {
		e := live[i].Entry
		if e.HasTime {
			if !hasTime {
				minTime = e.Time
				maxTime = e.Time
				hasTime = true
			} else {
				if e.Time.Before(minTime) {
					minTime = e.Time
				}
				if e.Time.After(maxTime) {
					maxTime = e.Time
				}
			}
		}
		if e.Service != "" && e.HasDuration {
			d := e.Duration
			if d < 0 {
				d = 0
			}
			svcDurs[e.Service] = append(svcDurs[e.Service], d)
		}
	}

	if hasTime && maxTime.After(minTime) {
		out.Window = maxTime.Sub(minTime)
		out.WindowSeconds = int64(math.Round(out.Window.Seconds()))
	}

	if len(svcSummaries) > 0 {
		svcs := make([]ServiceMetrics, 0, len(svcSummaries))
		for _, sv := range svcSummaries {
			m := ServiceMetrics{
				Name:    sv.Name,
				Entries: sv.Count,
				Errors:  sv.ErrorCount,
			}
			if sv.Count > 0 {
				m.ErrorRatePct = roundTenths(float64(sv.ErrorCount) * 100 / float64(sv.Count))
			}
			if durs := svcDurs[sv.Name]; len(durs) > 0 {
				slices.Sort(durs)
				m.HasDurations = true
				m.P50 = store.PercentileDuration(durs, 50)
				m.P95 = store.PercentileDuration(durs, 95)
				m.Max = durs[len(durs)-1]
			}
			svcs = append(svcs, m)
		}
		sort.Slice(svcs, func(i, j int) bool {
			if svcs[i].Errors != svcs[j].Errors {
				return svcs[i].Errors > svcs[j].Errors
			}
			if svcs[i].Entries != svcs[j].Entries {
				return svcs[i].Entries > svcs[j].Entries
			}
			return svcs[i].Name < svcs[j].Name
		})
		out.Services = svcs
	}

	traceIDs := st.TraceIDs()
	if len(traceIDs) > 0 {
		traces := make([]SlowTraceSummary, 0, len(traceIDs))
		for _, id := range traceIDs {
			entries := st.TraceEntries(id)
			if len(entries) == 0 {
				continue
			}
			tr := Build(id, entries)
			dur, hasDur := tr.EffectiveDuration()
			if !hasDur && tr.HasTimeline {
				dur = tr.Duration
				hasDur = true
			}
			traces = append(traces, SlowTraceSummary{
				TraceID:     id,
				Total:       dur,
				HasDuration: hasDur,
				Spans:       tr.SpanCount(),
				Errors:      tr.ErrorCount,
				RootMessage: traceRootMessage(tr),
			})
		}
		sort.Slice(traces, func(i, j int) bool {
			if traces[i].HasDuration != traces[j].HasDuration {
				return traces[i].HasDuration
			}
			if traces[i].Total != traces[j].Total {
				return traces[i].Total > traces[j].Total
			}
			if traces[i].Errors != traces[j].Errors {
				return traces[i].Errors > traces[j].Errors
			}
			if traces[i].Spans != traces[j].Spans {
				return traces[i].Spans > traces[j].Spans
			}
			return traces[i].TraceID < traces[j].TraceID
		})
		if len(traces) > topSlowest {
			traces = traces[:topSlowest]
		}
		out.SlowestTraces = traces
	}

	return out
}

func newestStoreTimestamp(st *store.Store) (time.Time, bool) {
	live := st.Slice(0, st.Len())
	var newest time.Time
	found := false
	for i := range live {
		if !live[i].Entry.HasTime {
			continue
		}
		if !found || live[i].Entry.Time.After(newest) {
			newest = live[i].Entry.Time
			found = true
		}
	}
	return newest, found
}

func traceRootMessage(tr *Trace) string {
	if tr == nil {
		return ""
	}
	if len(tr.Roots) > 0 {
		if msg := entrySummaryMessage(tr.Roots[0].Entry.Entry); msg != "" {
			return msg
		}
	}
	for _, sp := range tr.Spans {
		if msg := entrySummaryMessage(sp.Entry.Entry); msg != "" {
			return msg
		}
	}
	return ""
}

func entrySummaryMessage(e parser.Entry) string {
	if s := strings.TrimSpace(e.Message); s != "" {
		return collapseInlineWhitespace(s)
	}
	if e.Raw != "" {
		first := e.Raw
		if idx := strings.IndexByte(first, '\n'); idx >= 0 {
			first = first[:idx]
		}
		first = strings.TrimSpace(strings.TrimSuffix(first, "\r"))
		if first != "" {
			return collapseInlineWhitespace(first)
		}
	}
	return ""
}

func collapseInlineWhitespace(s string) string {
	if !strings.ContainsAny(s, "\r\n\t") {
		return s
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
}

func roundTenths(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10) / 10
}

var (
	reUUID      = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reTimestamp = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b`)
	reIPv4      = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	reHexPrefix = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`)
	reLongHex   = regexp.MustCompile(`(?i)\b[0-9a-f]{8,}\b`)
	reDuration  = regexp.MustCompile(`\b\d+(?:\.\d+)?(?:ns|us|µs|ms|s)\b`)
	reNumber    = regexp.MustCompile(`\b\d+(?:\.\d+)?\b`)
)

// NormalizeErrorPattern replaces high-cardinality dynamic literals (UUIDs,
// timestamps, IPv4 addresses, hex IDs, durations, and standalone numbers) with
// stable placeholders while preserving static text and version paths like /v1/.
func NormalizeErrorPattern(msg string) string {
	s := strings.TrimSpace(collapseInlineWhitespace(msg))
	if s == "" {
		return "(no message)"
	}
	s = reUUID.ReplaceAllString(s, "<uuid>")
	s = reTimestamp.ReplaceAllString(s, "<time>")
	s = reIPv4.ReplaceAllString(s, "<ip>")
	s = reHexPrefix.ReplaceAllString(s, "<hex>")
	s = reLongHex.ReplaceAllStringFunc(s, func(tok string) string {
		// Require at least one decimal digit so normal English words like
		// "deadlock" or "feedback" are preserved verbatim.
		if strings.ContainsAny(tok, "0123456789") {
			return "<hex>"
		}
		return tok
	})
	s = reDuration.ReplaceAllString(s, "<dur>")
	s = reNumber.ReplaceAllString(s, "<num>")
	return s
}
