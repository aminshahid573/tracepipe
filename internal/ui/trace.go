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
	"github.com/aminshahid573/tracepipe/internal/ui/components/table"
)

// traceViewSnapshot captures the pre-trace filter and scroll state so pressing
// esc to exit trace view restores the exact previous view.
type traceViewSnapshot struct {
	search             filter.Search
	levels             filter.LevelFilter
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
	id         string
	saved      traceViewSnapshot
	entries    []store.StoredEntry // chronological live (and <= pausedAtSeq when paused) entries
	filtered   []store.StoredEntry // inner-filtered view of entries (or == entries when no inner filter)
	serviceCnt int
	errorCnt   int
	hasSpan    bool
	spanDur    time.Duration
}

// TraceActive reports whether a trace pivot view is currently active.
func (m Model) TraceActive() bool {
	return m.trace != nil
}

// TraceID returns the active isolated correlation ID, or "" when not in trace view.
func (m Model) TraceID() string {
	if m.trace == nil {
		return ""
	}
	return m.trace.id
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
	return m.trace != nil
}

func (m *Model) pivotToSelectedTrace() {
	entry, ok := m.table.SelectedEntry()
	if !ok || entry.Entry.TraceID == "" {
		m.notice = "No correlation ID on selected line"
		return
	}
	if m.traceActive() && m.trace.id == entry.Entry.TraceID {
		return
	}

	var savedPreFilterScroll *scrollSnapshot
	if m.preFilterScroll != nil {
		copied := *m.preFilterScroll
		savedPreFilterScroll = &copied
	}

	snap := traceViewSnapshot{
		search:             m.filter.search,
		levels:             m.filter.levels,
		preErrorsLevels:    m.preErrorsLevels,
		hasPreErrorsLevels: m.hasPreErrorsLevels,
		preFilterScroll:    savedPreFilterScroll,
		scroll:             m.captureScroll(),
		seqs:               m.filter.seqs,
		upToSeq:            m.filter.upToSeq,
		hasCachedSeqs:      m.filter.hasCachedSeqs,
		pending:            m.filter.pending,
	}

	// Clear active search and level filters so trace view reveals the full
	// request across all services and severity levels.
	m.searchOpen = false
	m.searchInput.Blur()
	m.searchErr = ""
	m.searchRegex = false
	m.searchInput.SetValue("")
	m.editCancel = nil
	m.filter.search = filter.Search{}
	m.filter.levels = filter.AllLevels()
	m.preErrorsLevels = filter.AllLevels()
	m.hasPreErrorsLevels = false
	m.preFilterScroll = nil
	m.resetFilterCache()
	m.applySearchInputStyles()

	m.trace = &traceState{
		id:    entry.Entry.TraceID,
		saved: snap,
	}
	m.resizeTable()

	// Anchor selection on the pivoted entry, centered vertically when the trace
	// overflows the viewport and showing the whole trace from row 0 when it fits.
	m.table.RestorePosition(false, entry.Seq, m.table.BodyHeight()/2, 0)
	m.syncFromStore()
	m.updateEmptyText()
}

func (m *Model) exitTraceView() tea.Cmd {
	if m.trace == nil {
		return nil
	}
	saved := m.trace.saved
	m.trace = nil
	m.notice = ""

	m.searchOpen = false
	m.searchInput.Blur()
	m.searchErr = ""
	m.editCancel = nil

	m.filter.search = saved.search
	m.filter.levels = saved.levels
	m.preErrorsLevels = saved.preErrorsLevels
	m.hasPreErrorsLevels = saved.hasPreErrorsLevels
	m.preFilterScroll = saved.preFilterScroll

	m.searchRegex = saved.search.Regex()
	m.searchInput.SetValue(saved.search.Query())
	m.applySearchInputStyles()
	m.resizeTable()

	m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)

	if !m.filterActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return nil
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
		return nil
	}

	m.resetFilterCache()
	return m.startFilterScan()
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

	totalRows := len(m.trace.filtered)
	anchorIdx := resolveTraceAnchor(m.table, m.trace.filtered)
	fetchStart, windowStart, end := m.table.FetchFilteredBounds(totalRows, anchorIdx)
	var fetched []store.StoredEntry
	if fetchStart < end {
		fetched = m.trace.filtered[fetchStart:end]
	}
	m.table.ApplyFilteredSnapshot(totalRows, anchorIdx, fetchStart, windowStart, fetched)
	m.updateEmptyText()
	return st != prev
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
	if width < 24 {
		badgeLabel = "TRACE"
	}
	badge := ts.Badge.Render(badgeLabel)
	badgeW := lipgloss.Width(badge)
	if badgeW > innerW {
		badge = ts.Badge.Render(truncateInline("TRACE", innerW))
		badgeW = lipgloss.Width(badge)
	}

	// Build right-side summary tokens in priority order.
	type metricToken struct {
		text  string
		style lipgloss.Style
	}
	tokens := make([]metricToken, 0, 5)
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

	idFull := "#" + sanitizeInline(m.trace.id)
	idFullW := lipgloss.Width(idFull)

	// Reserve space for badge + at least a readable ID prefix before packing right metrics.
	minIDBudget := 10
	if idFullW < minIDBudget {
		minIDBudget = idFullW
	}
	availForRight := innerW - badgeW - 1 - minIDBudget - 2
	if availForRight < 0 {
		availForRight = 0
	}

	sep := ts.Sep.Render(" • ")
	const sepW = 3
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

	// Allocate remaining left width to the correlation ID.
	idBudget := innerW - badgeW - rightW
	if rightW > 0 {
		idBudget -= 2 // gap before right metrics + space after badge
	} else {
		idBudget -= 1 // space after badge
	}
	if idBudget < 0 {
		idBudget = 0
	}

	var leftBuf strings.Builder
	leftBuf.WriteString(badge)
	leftW := badgeW
	if idBudget > 0 && idFull != "#" {
		idShown := truncateInline(idFull, idBudget)
		idW := lipgloss.Width(idShown)
		if leftW+1+idW <= innerW-rightW {
			leftBuf.WriteString(space)
			leftBuf.WriteString(ts.ID.Render(idShown))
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
