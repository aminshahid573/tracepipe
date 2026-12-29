package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/components/table"
	"github.com/aminshahid573/tracepipe/internal/ui/components/waterfall"
)

// traceViewSnapshot captures the pre-trace filter and scroll state so pressing
// esc to exit trace view restores the exact previous view.
type traceViewSnapshot struct {
	search             filter.Search
	expr               filter.Expression
	levels             filter.LevelFilter
	services           filter.ServiceFilter
	preErrorsLevels    filter.LevelFilter
	hasPreErrorsLevels bool
	preFilterScroll    *scrollSnapshot
	scroll             scrollSnapshot
	seqs               []uint64
	upToSeq            uint64
	hasCachedSeqs      bool
	pending            bool
}

// traceState holds cached data for an active trace pivot view. All sorting,
// inner filtering, and summary calculations run in Update() so View() remains
// deterministic and free of heavy computation.
type traceState struct {
	id                  string
	saved               traceViewSnapshot
	entries             []store.StoredEntry // chronological live (and <= pausedAtSeq when paused) entries
	filtered            []store.StoredEntry // inner-filtered view of entries (or == entries when no inner filter)
	serviceCnt          int
	errorCnt            int
	hasSpan             bool
	spanDur             time.Duration
	slow                bool
	slowDur             time.Duration
	slowP95             time.Duration
	slowSamples         int
	waterfall           bool
	enteredViaWaterfall bool
	tree                *trace.Trace
}

// TraceActive reports whether a trace pivot view (table or waterfall) is currently active.
func (m Model) TraceActive() bool {
	return m.trace != nil && m.context == nil
}

// WaterfallActive reports whether the span waterfall view is currently active.
func (m Model) WaterfallActive() bool {
	return m.trace != nil && m.trace.waterfall && m.context == nil
}

// Waterfall returns a value copy of the waterfall component model.
func (m Model) Waterfall() waterfall.Model {
	return m.waterfall
}

// ActiveTrace returns the cached *trace.Trace for the active waterfall view, or
// nil when waterfall is not active.
func (m Model) ActiveTrace() *trace.Trace {
	if m.trace == nil {
		return nil
	}
	return m.trace.tree
}

// TraceID returns the active isolated correlation ID, or "" when not in trace view.
func (m Model) TraceID() string {
	if m.trace == nil {
		return ""
	}
	return m.trace.id
}

// TraceSlow reports whether the active trace or waterfall is currently flagged
// SLOW (duration strictly above rolling p95 after >= 20 completed traces).
func (m Model) TraceSlow() bool {
	return m.trace != nil && m.context == nil && m.trace.slow
}

// TraceSlowP95 returns the cached rolling p95 threshold for the active trace
// view (0 when inactive or not yet ready).
func (m Model) TraceSlowP95() time.Duration {
	if m.trace == nil || m.context != nil {
		return 0
	}
	return m.trace.slowP95
}

// TraceEntries returns a defensive copy of the chronologically sorted live
// entries currently cached for the active trace, or nil when not in trace view.
func (m Model) TraceEntries() []store.StoredEntry {
	if m.trace == nil || len(m.trace.entries) == 0 {
		return nil
	}
	out := make([]store.StoredEntry, len(m.trace.entries))
	copy(out, m.trace.entries)
	return out
}

// Notice returns the current transient footer notice, if any.
func (m Model) Notice() string {
	return m.notice
}

func (m Model) traceActive() bool {
	return m.trace != nil && m.context == nil
}

func (m Model) waterfallActive() bool {
	return m.trace != nil && m.trace.waterfall && m.context == nil
}

func (m *Model) pivotToSelectedTrace() tea.Cmd {
	entry, ok := m.table.SelectedEntry()
	if !ok || entry.Entry.TraceID == "" {
		m.notice = "No correlation ID on selected line"
		return nil
	}
	if m.traceActive() && m.trace.id == entry.Entry.TraceID {
		return nil
	}
	m.enterTrace(entry, false)
	return m.startHeatmapScan()
}

func (m *Model) openWaterfall() {
	if m.waterfallActive() {
		return
	}

	// Already in trace view: switch to waterfall anchored on the selected span's
	// Seq, or the first span when no entry is selected.
	if m.traceActive() {
		var anchorSeq uint64
		if entry, ok := m.table.SelectedEntry(); ok {
			anchorSeq = entry.Seq
		}
		m.searchOpen = false
		m.searchInput.Blur()
		m.searchErr = ""
		m.editCancel = nil
		m.exprOpen = false
		m.exprInput.Blur()
		m.exprErr = ""
		m.exprCancel = nil
		m.servicePickerOpen = false
		m.servicePicker.Close()

		m.trace.waterfall = true
		m.invalidateHeatmap()
		m.resizeTable()
		tr := trace.Build(m.trace.id, m.trace.entries)
		if m.store != nil {
			tr.ApplySlow(m.store.SlowStats())
		}
		m.trace.tree = tr
		m.trace.slow = tr.Slow
		m.trace.slowP95 = tr.SlowP95
		m.trace.slowSamples = tr.SlowSampleCount
		m.trace.slowDur, _ = tr.EffectiveDuration()
		m.waterfall.SetTraceWithAnchor(m.trace.tree, anchorSeq)
		m.updateWaterfallEmptyText()
		if m.aiSidebarOpen {
			m.syncAIContext()
		}
		return
	}

	// Entering waterfall directly from the main log stream.
	entry, ok := m.table.SelectedEntry()
	if !ok || entry.Entry.TraceID == "" {
		m.notice = "No correlation ID on selected line"
		return
	}
	m.enterTrace(entry, true)
}

func (m *Model) enterTrace(entry store.StoredEntry, asWaterfall bool) {
	var savedPreFilterScroll *scrollSnapshot
	if m.preFilterScroll != nil {
		copied := *m.preFilterScroll
		savedPreFilterScroll = &copied
	}

	snap := traceViewSnapshot{
		search:             m.filter.search,
		expr:               m.filter.expr,
		levels:             m.filter.levels,
		services:           m.filter.services,
		preErrorsLevels:    m.preErrorsLevels,
		hasPreErrorsLevels: m.hasPreErrorsLevels,
		preFilterScroll:    savedPreFilterScroll,
		scroll:             m.captureScroll(),
		seqs:               m.filter.seqs,
		upToSeq:            m.filter.upToSeq,
		hasCachedSeqs:      m.filter.hasCachedSeqs,
		pending:            m.filter.pending,
	}

	// Clear active search, expression, level, and service filters so
	// trace/waterfall view reveals the full request across all services and
	// severity levels.
	m.searchOpen = false
	m.searchInput.Blur()
	m.searchErr = ""
	m.searchRegex = false
	m.searchInput.SetValue("")
	m.editCancel = nil
	m.exprOpen = false
	m.exprInput.Blur()
	m.exprErr = ""
	m.exprInput.SetValue("")
	m.exprCancel = nil
	m.servicePickerOpen = false
	m.servicePicker.Close()
	m.filter.search = filter.Search{}
	m.filter.expr = filter.Expression{}
	m.filter.levels = filter.AllLevels()
	m.filter.services = filter.AllServices()
	m.preErrorsLevels = filter.AllLevels()
	m.hasPreErrorsLevels = false
	m.preFilterScroll = nil
	m.resetFilterCache()
	m.applySearchInputStyles()
	m.applyExprInputStyles()

	m.trace = &traceState{
		id:                  entry.Entry.TraceID,
		saved:               snap,
		waterfall:           asWaterfall,
		enteredViaWaterfall: asWaterfall,
	}
	m.clearHeatmapSelection(false)
	if asWaterfall {
		m.invalidateHeatmap()
	}
	m.resizeTable()

	// Anchor selection on the pivoted entry, centered vertically when the trace
	// overflows the viewport and showing the whole trace from row 0 when it fits.
	m.table.RestorePosition(false, entry.Seq, m.table.BodyHeight()/2, 0)
	m.syncFromStore()
	if asWaterfall {
		m.waterfall.SetTraceWithAnchor(m.trace.tree, entry.Seq)
		m.updateWaterfallEmptyText()
	} else {
		m.updateEmptyText()
	}
}

func (m *Model) exitWaterfallToTrace() tea.Cmd {
	if !m.waterfallActive() {
		return nil
	}
	anchorSeq := m.waterfall.SelectedSeq()
	m.trace.waterfall = false
	m.trace.enteredViaWaterfall = false
	m.trace.tree = nil
	m.waterfall.Clear()
	m.resizeTable()
	if anchorSeq != 0 {
		m.table.RestorePosition(false, anchorSeq, m.table.BodyHeight()/2, 0)
	}
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

func (m *Model) exitTraceView() tea.Cmd {
	if m.trace == nil {
		return nil
	}
	saved := m.trace.saved
	m.waterfall.Clear()
	m.trace = nil
	m.clearHeatmapSelection(false)
	m.clearNotice()

	m.searchOpen = false
	m.searchInput.Blur()
	m.searchErr = ""
	m.editCancel = nil
	m.exprOpen = false
	m.exprInput.Blur()
	m.exprErr = ""
	m.exprCancel = nil
	m.servicePickerOpen = false
	m.servicePicker.Close()

	m.filter.search = saved.search
	m.filter.expr = saved.expr
	m.filter.levels = saved.levels
	m.filter.services = saved.services
	m.preErrorsLevels = saved.preErrorsLevels
	m.hasPreErrorsLevels = saved.hasPreErrorsLevels
	m.preFilterScroll = saved.preFilterScroll

	m.searchRegex = saved.search.Regex()
	m.searchInput.SetValue(saved.search.Query())
	m.exprInput.SetValue(saved.expr.Raw())
	m.applySearchInputStyles()
	m.applyExprInputStyles()
	m.resizeTable()

	m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)

	if !m.filterActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}

	// Reuse the saved filter cache when it was complete and already covers the
	// paused upper bound (or we are live and can catch up incrementally).
	canReuseCache := saved.hasCachedSeqs && !saved.pending &&
		(!m.paused || saved.upToSeq >= m.pausedAtSeq)
	if canReuseCache {
		m.filter.gen++
		m.filter.pending = false
		m.filter.hasCachedSeqs = true
		m.filter.seqs = saved.seqs
		m.filter.upToSeq = saved.upToSeq
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}

	m.resetFilterCache()
	return batchCmds(m.startFilterScan(), m.startHeatmapScan())
}

func (m *Model) syncTraceStore() bool {
	if m.store == nil || m.trace == nil {
		return false
	}
	prev := m.stats
	st, rawEntries := m.store.SnapshotTrace(m.trace.id)
	m.stats = st
	m.updatePausedCounter(st)

	if m.paused {
		if m.pausedAtSeq == 0 {
			rawEntries = nil
		} else {
			// SnapshotTrace returns entries in strictly ascending Seq order.
			end := sort.Search(len(rawEntries), func(i int) bool {
				return rawEntries[i].Seq > m.pausedAtSeq
			})
			rawEntries = rawEntries[:end]
		}
	}

	sorted := sortTraceEntriesChronologically(rawEntries)
	m.trace.entries = sorted
	m.trace.serviceCnt, m.trace.errorCnt, m.trace.hasSpan, m.trace.spanDur = computeTraceSummary(sorted)
	slowStats := m.store.SlowStats()

	if m.filterActive() {
		matcher := m.activeFilterMatcher()
		filtered := make([]store.StoredEntry, 0, len(sorted))
		for i := range sorted {
			if matcher.MatchEntry(sorted[i].Entry) {
				filtered = append(filtered, sorted[i])
			}
		}
		m.trace.filtered = filtered
	} else {
		m.trace.filtered = sorted
	}

	if m.trace.waterfall {
		tr := trace.Build(m.trace.id, sorted)
		tr.ApplySlow(slowStats)
		m.trace.tree = tr
		m.trace.slow = tr.Slow
		m.trace.slowP95 = tr.SlowP95
		m.trace.slowSamples = tr.SlowSampleCount
		m.trace.slowDur, _ = tr.EffectiveDuration()
		m.waterfall.SetTrace(m.trace.tree)
		m.updateWaterfallEmptyText()
		return st != prev
	}

	dur, hasDur := store.TraceDuration(sorted)
	m.trace.slow = hasDur && slowStats.IsSlow(dur)
	m.trace.slowDur = dur
	m.trace.slowP95 = slowStats.P95
	m.trace.slowSamples = slowStats.CompletedTraces

	totalRows := len(m.trace.filtered)
	anchorIdx := resolveTraceAnchor(m.table, m.trace.filtered)
	fetchStart, windowStart, end := m.table.FetchFilteredBounds(totalRows, anchorIdx)
	var fetched []store.StoredEntry
	if fetchStart < end {
		fetched = m.trace.filtered[fetchStart:end]
	}
	m.table.ApplyFilteredSnapshot(totalRows, anchorIdx, fetchStart, windowStart, fetched)
	if m.servicePickerOpen {
		m.refreshServicePickerOptions()
	}
	m.updateEmptyText()
	return st != prev
}

func (m *Model) updateWaterfallEmptyText() {
	if !m.waterfallActive() {
		return
	}
	if m.paused {
		if m.pausedAtSeq > 0 && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
			m.waterfall.SetEmptyText("Pre-pause entries evicted from buffer. Press space to resume or esc to go back.")
			return
		}
		if len(m.trace.entries) == 0 {
			m.waterfall.SetEmptyText(fmt.Sprintf("No paused entries for trace #%s. Press space to resume or esc to go back.", sanitizeInline(m.trace.id)))
			return
		}
	} else if len(m.trace.entries) == 0 {
		m.waterfall.SetEmptyText(fmt.Sprintf("Trace #%s has no live entries in buffer. Press esc to go back.", sanitizeInline(m.trace.id)))
		return
	}
	m.waterfall.SetEmptyText("No spans to display.")
}

// sortTraceEntriesChronologically orders a trace's entries (given in arrival /
// ascending Seq order) chronologically by UTC timestamp:
//   - Timestamped entries sort ascending by Entry.Time.Compare (UTC instant),
//     breaking ties deterministically by Seq ascending (arrival order).
//   - Untimestamped entries (HasTime == false) inherit the sort key of the
//     immediately preceding arrival-order entry and therefore stay immediately
//     after it (matching ingest.FileMerger).
//   - Leading untimestamped entries (before any timestamped entry in arrival
//     order) sort before timestamped entries in Seq ascending order.
//   - When rendered by the table, untimestamped rows and any row immediately
//     following an untimestamped row display a blank DELTA cell.
func sortTraceEntriesChronologically(entries []store.StoredEntry) []store.StoredEntry {
	if len(entries) <= 1 {
		return entries
	}

	type keyedEntry struct {
		entry      store.StoredEntry
		hasKeyTime bool
		keyTime    time.Time
	}

	keyed := make([]keyedEntry, len(entries))
	var lastHasTime bool
	var lastTime time.Time
	for i, e := range entries {
		if e.Entry.HasTime {
			lastHasTime = true
			lastTime = e.Entry.Time
		}
		keyed[i] = keyedEntry{
			entry:      e,
			hasKeyTime: lastHasTime,
			keyTime:    lastTime,
		}
	}

	sort.Slice(keyed, func(i, j int) bool {
		a, b := keyed[i], keyed[j]
		if a.hasKeyTime != b.hasKeyTime {
			return !a.hasKeyTime
		}
		if a.hasKeyTime {
			if cmp := a.keyTime.Compare(b.keyTime); cmp != 0 {
				return cmp < 0
			}
		}
		return a.entry.Seq < b.entry.Seq
	})

	out := make([]store.StoredEntry, len(keyed))
	for i := range keyed {
		out[i] = keyed[i].entry
	}
	return out
}

func computeTraceSummary(entries []store.StoredEntry) (serviceCnt, errorCnt int, hasSpan bool, spanDur time.Duration) {
	if len(entries) == 0 {
		return 0, 0, false, 0
	}
	var services map[string]struct{}
	var minTime, maxTime time.Time
	timeCount := 0
	for i := range entries {
		e := entries[i].Entry
		if e.Service != "" {
			if services == nil {
				services = make(map[string]struct{}, 4)
			}
			services[e.Service] = struct{}{}
		}
		if e.Level == parser.LevelError {
			errorCnt++
		}
		if e.HasTime {
			if timeCount == 0 {
				minTime = e.Time
				maxTime = e.Time
			} else {
				if e.Time.Before(minTime) {
					minTime = e.Time
				}
				if e.Time.After(maxTime) {
					maxTime = e.Time
				}
			}
			timeCount++
		}
	}
	serviceCnt = len(services)
	if timeCount >= 2 {
		hasSpan = true
		spanDur = maxTime.Sub(minTime)
		if spanDur < 0 {
			spanDur = 0
		}
	}
	return serviceCnt, errorCnt, hasSpan, spanDur
}

func resolveTraceAnchor(tbl table.Model, entries []store.StoredEntry) int {
	if tbl.Follow() || len(entries) == 0 {
		return -1
	}
	selSeq := tbl.SelectedSeq()
	if selSeq == 0 {
		return -1
	}
	for i := range entries {
		if entries[i].Seq == selSeq {
			return i
		}
	}
	return -1
}

func formatTraceSpan(d time.Duration) string {
	if d <= 0 {
		return "0ms"
	}
	switch {
	case d < time.Microsecond:
		return "<1us"
	case d < time.Millisecond:
		return fmt.Sprintf("%dus", d/time.Microsecond)
	case d < 10*time.Millisecond:
		tenths := (d + 50*time.Microsecond) / (100 * time.Microsecond)
		if tenths >= 100 {
			return "10ms"
		}
		if tenths%10 == 0 {
			return fmt.Sprintf("%dms", tenths/10)
		}
		return fmt.Sprintf("%d.%dms", tenths/10, tenths%10)
	case d < time.Second:
		ms := (d + 500*time.Microsecond) / time.Millisecond
		if ms >= 1000 {
			return "1.0s"
		}
		return fmt.Sprintf("%dms", ms)
	case d < time.Minute:
		tenths := (d + 50*time.Millisecond) / (100 * time.Millisecond)
		if tenths >= 600 {
			return "1m00s"
		}
		return fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
	case d < time.Hour:
		mins := d / time.Minute
		secs := (d % time.Minute) / time.Second
		return fmt.Sprintf("%dm%02ds", mins, secs)
	default:
		hrs := d / time.Hour
		mins := (d % time.Hour) / time.Minute
		return fmt.Sprintf("%dh%02dm", hrs, mins)
	}
}

func (m Model) renderTraceBar(width int) string {
	if width <= 0 || m.trace == nil {
		return ""
	}
	ts := m.theme.Trace
	barStyle := ts.Bar
	space := barStyle.Render(" ")

	insetW := 1
	if width < 12 {
		insetW = 0
	}
	innerW := width - 2*insetW
	if innerW < 0 {
		innerW = 0
	}

	badgeLabel := " TRACE "
	shortBadge := "TRACE"
	if m.trace.waterfall {
		badgeLabel = " WATERFALL "
		shortBadge = "WF"
	}
	if width < 24 {
		badgeLabel = shortBadge
	}
	badge := ts.Badge.Render(badgeLabel)
	badgeW := lipgloss.Width(badge)
	if badgeW > innerW {
		badge = ts.Badge.Render(truncateInlineWithIcons(shortBadge, innerW, m.theme.Icons))
		badgeW = lipgloss.Width(badge)
	}

	slowBadge := ""
	slowBadgeW := 0
	if m.trace.slow {
		slowLabel := " SLOW "
		if m.theme.IsNoColor() || m.theme.IsASCII() {
			slowLabel = "[SLOW]"
		}
		if width < 24 {
			slowLabel = "SLOW"
		}
		if rem := innerW - badgeW - 1; rem >= lipgloss.Width(slowLabel) {
			slowBadge = ts.SlowBadge.Render(slowLabel)
			slowBadgeW = lipgloss.Width(slowBadge)
		} else if rem >= len("SLOW") {
			slowBadge = ts.SlowBadge.Render("SLOW")
			slowBadgeW = lipgloss.Width(slowBadge)
		}
	}

	// Build right-side summary tokens in priority order.
	type metricToken struct {
		text  string
		style lipgloss.Style
	}
	tokens := make([]metricToken, 0, 6)
	if m.trace.waterfall {
		tr := m.trace.tree
		spanCnt := tr.SpanCount()
		spanText := fmt.Sprintf("%d spans", spanCnt)
		if spanCnt == 1 {
			spanText = "1 span"
		}
		tokens = append(tokens, metricToken{text: spanText, style: ts.Metric})
		if tr != nil && tr.ErrorCount > 0 {
			tokens = append(tokens, metricToken{
				text:  fmt.Sprintf("%d err", tr.ErrorCount),
				style: ts.Error,
			})
		}
		if tr != nil && tr.ServiceCount > 0 {
			svcText := fmt.Sprintf("%d svcs", tr.ServiceCount)
			if tr.ServiceCount == 1 {
				svcText = "1 svc"
			}
			tokens = append(tokens, metricToken{text: svcText, style: ts.Metric})
		}
		if tr != nil && tr.HasTimeline {
			tokens = append(tokens, metricToken{
				text:  waterfall.FormatDuration(tr.Duration),
				style: ts.Metric,
			})
		}
		if m.trace.slow {
			tokens = append(tokens, metricToken{
				text:  ">p95:" + waterfall.FormatDuration(m.trace.slowP95),
				style: ts.Slow,
			})
		}
		if tr != nil && len(tr.CriticalPath) > 0 {
			tokens = append(tokens, metricToken{
				text:  fmt.Sprintf("crit~:%d", len(tr.CriticalPath)),
				style: ts.Muted,
			})
		}
	} else {
		total := len(m.trace.entries)
		shown := len(m.trace.filtered)
		var eventText string
		if m.filterActive() {
			eventText = fmt.Sprintf("%d/%d events", shown, total)
		} else if total == 1 {
			eventText = "1 event"
		} else {
			eventText = fmt.Sprintf("%d events", total)
		}
		tokens = append(tokens, metricToken{text: eventText, style: ts.Metric})
		if m.trace.errorCnt > 0 {
			tokens = append(tokens, metricToken{
				text:  fmt.Sprintf("%d err", m.trace.errorCnt),
				style: ts.Error,
			})
		}
		if m.trace.serviceCnt > 0 {
			svcText := fmt.Sprintf("%d svcs", m.trace.serviceCnt)
			if m.trace.serviceCnt == 1 {
				svcText = "1 svc"
			}
			tokens = append(tokens, metricToken{text: svcText, style: ts.Metric})
		}
		if m.trace.hasSpan {
			tokens = append(tokens, metricToken{
				text:  formatTraceSpan(m.trace.spanDur),
				style: ts.Metric,
			})
		}
		if m.trace.slow {
			tokens = append(tokens, metricToken{
				text:  ">p95:" + formatTraceSpan(m.trace.slowP95),
				style: ts.Slow,
			})
		}
	}

	cleanID := sanitizeInline(m.trace.id)
	idFull := "#" + cleanID
	idFullW := lipgloss.Width(idFull)

	leftPrefixW := badgeW
	if slowBadgeW > 0 {
		leftPrefixW += 1 + slowBadgeW
	}

	// Reserve space for badge(s) + at least a readable ID prefix before packing right metrics.
	minIDBudget := 10
	if idFullW < minIDBudget {
		minIDBudget = idFullW
	}
	availForRight := innerW - leftPrefixW - 1 - minIDBudget - 2
	if availForRight < 0 {
		availForRight = 0
	}

	sepText := m.theme.Icons.Sep
	if sepText == "" {
		sepText = " | "
	}
	sep := ts.Sep.Render(sepText)
	sepW := lipgloss.Width(sepText)
	var rightBuf strings.Builder
	rightW := 0
	rightCount := 0
	for _, tok := range tokens {
		tw := lipgloss.Width(tok.text)
		needed := tw
		if rightCount > 0 {
			needed += sepW
		}
		if rightW+needed > availForRight {
			continue
		}
		if rightCount > 0 {
			rightBuf.WriteString(sep)
			rightW += sepW
		}
		rightBuf.WriteString(tok.style.Render(tok.text))
		rightW += tw
		rightCount++
	}
	rightStr := rightBuf.String()

	// Allocate remaining left width to the correlation ID badge (plus plain full ID when room permits).
	idBudget := innerW - leftPrefixW - rightW
	if rightW > 0 {
		idBudget -= 2 // gap before right metrics + space after badge(s)
	} else {
		idBudget -= 1 // space after badge(s)
	}
	if idBudget < 0 {
		idBudget = 0
	}

	var leftBuf strings.Builder
	leftBuf.WriteString(badge)
	leftW := badgeW
	if slowBadgeW > 0 {
		leftBuf.WriteString(space)
		leftBuf.WriteString(slowBadge)
		leftW += 1 + slowBadgeW
	}
	if idBudget > 0 && cleanID != "" {
		idShown, idW := renderInlineTraceBadge(m.theme, cleanID, idBudget)
		if idW > 0 && leftW+1+idW <= innerW-rightW {
			leftBuf.WriteString(space)
			leftBuf.WriteString(idShown)
			leftW += 1 + idW
		}
	}
	leftStr := leftBuf.String()

	gapW := innerW - leftW - rightW
	if gapW < 0 {
		gapW = 0
	}
	midStr := ""
	if gapW > 0 {
		midStr = barStyle.Render(strings.Repeat(" ", gapW))
	}

	insetStr := ""
	if insetW > 0 {
		insetStr = space
	}
	line := insetStr + leftStr + midStr + rightStr + insetStr
	w := lipgloss.Width(line)
	if w > width {
		line = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(line)
		w = lipgloss.Width(line)
	}
	if w < width {
		line += barStyle.Render(strings.Repeat(" ", width-w))
	}
	return line
}

// renderInlineTraceBadge renders a single full expanded "#<trace-id>" in the
// trace/waterfall/context bar styled with the deterministic trace foreground
// color on the bar background (no wide BgLessVisible fill). When the full ID
// does not fit within budget, it degrades to plain grapheme-safe truncation.
func renderInlineTraceBadge(th theme.Theme, cleanID string, budget int) (string, int) {
	if cleanID == "" || budget <= 0 {
		return "", 0
	}
	ts := th.Trace
	ic := th.Icons
	idFull := "#" + cleanID
	idFullW := lipgloss.Width(idFull)
	if idFullW <= budget {
		return ts.IDStyle(cleanID).Render(idFull), idFullW
	}
	trunc := ic.Truncate(idFull, budget)
	return ts.ID.Render(trunc), lipgloss.Width(trunc)
}
