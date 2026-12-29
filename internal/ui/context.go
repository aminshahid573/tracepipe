package ui

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

// ContextRadius is the default number of surrounding lines shown before and
// after the anchor entry in context view (5 lines each side, up to 11 lines
// total). Runtime context views use the model's configurable context radius.
const ContextRadius = config.DefaultContextRadius

// ContextScope describes how the active context window is scoped around its
// anchor entry.
type ContextScope uint8

const (
	// ContextScopeNone indicates context mode is inactive.
	ContextScopeNone ContextScope = iota
	// ContextScopeTrace scopes context to entries sharing the anchor's TraceID.
	ContextScopeTrace
	// ContextScopeService scopes context to entries sharing the anchor's Service.
	ContextScopeService
	// ContextScopeStream falls back to surrounding unfiltered stream entries
	// when the anchor has neither a TraceID nor a Service.
	ContextScopeStream
)

// String returns a concise human-readable scope name.
func (s ContextScope) String() string {
	switch s {
	case ContextScopeTrace:
		return "trace"
	case ContextScopeService:
		return "service"
	case ContextScopeStream:
		return "stream"
	default:
		return ""
	}
}

type contextState struct {
	anchorSeq     uint64
	scope         ContextScope
	scopeValue    string
	saved         traceViewSnapshot
	fromTrace     bool
	fromWaterfall bool
	entries       []store.StoredEntry
	anchorFound   bool
	errorCnt      int
}

// ContextActive reports whether the ±5 surrounding context view is active.
func (m Model) ContextActive() bool {
	return m.context != nil
}

// ContextScope returns the scope of the active context view, or
// ContextScopeNone when context view is inactive.
func (m Model) ContextScope() ContextScope {
	if m.context == nil {
		return ContextScopeNone
	}
	return m.context.scope
}

// ContextAnchorSeq returns the anchor sequence ID of the active context view,
// or 0 when context view is inactive.
func (m Model) ContextAnchorSeq() uint64 {
	if m.context == nil {
		return 0
	}
	return m.context.anchorSeq
}

// ContextEntries returns a defensive copy of the entries currently cached in
// the active context window, or nil when context view is inactive.
func (m Model) ContextEntries() []store.StoredEntry {
	if m.context == nil || len(m.context.entries) == 0 {
		return nil
	}
	out := make([]store.StoredEntry, len(m.context.entries))
	copy(out, m.context.entries)
	return out
}

func (m Model) contextActive() bool {
	return m.context != nil
}

func resolveContextScope(e parser.Entry) (ContextScope, string) {
	if e.TraceID != "" {
		return ContextScopeTrace, e.TraceID
	}
	if e.Service != "" {
		return ContextScopeService, e.Service
	}
	return ContextScopeStream, ""
}

func (m *Model) captureViewSnapshot() traceViewSnapshot {
	var savedPreFilterScroll *scrollSnapshot
	if m.preFilterScroll != nil {
		copied := *m.preFilterScroll
		savedPreFilterScroll = &copied
	}
	return traceViewSnapshot{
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
}

func (m *Model) clearActiveFiltersForMode() {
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
}

func (m *Model) openContext() tea.Cmd {
	entry, ok := m.table.SelectedEntry()
	if !ok {
		m.notice = "No entry selected"
		return nil
	}
	fromTrace := m.trace != nil && !m.trace.waterfall
	snap := m.captureViewSnapshot()
	m.clearActiveFiltersForMode()
	m.clearHeatmapSelection(false)

	scope, val := resolveContextScope(entry.Entry)
	if fromTrace && m.trace != nil {
		scope = ContextScopeTrace
		val = m.trace.id
	}

	m.context = &contextState{
		anchorSeq:  entry.Seq,
		scope:      scope,
		scopeValue: val,
		saved:      snap,
		fromTrace:  fromTrace,
	}
	m.table.SetAnchorSeq(entry.Seq)
	m.resizeTable()
	m.table.RestorePosition(false, entry.Seq, m.table.BodyHeight()/2, 0)
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

func (m *Model) openContextFromWaterfall() tea.Cmd {
	entry, ok := m.waterfall.SelectedEntry()
	if !ok {
		m.notice = "No entry selected"
		return nil
	}
	scope, val := resolveContextScope(entry.Entry)
	if m.trace != nil {
		scope = ContextScopeTrace
		val = m.trace.id
	}

	m.context = &contextState{
		anchorSeq:     entry.Seq,
		scope:         scope,
		scopeValue:    val,
		fromWaterfall: true,
	}
	m.table.SetAnchorSeq(entry.Seq)
	m.resizeTable()
	m.table.RestorePosition(false, entry.Seq, m.table.BodyHeight()/2, 0)
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

// recenterContext moves the active context window to entry while preserving
// the original saved restore snapshot so repeated c presses never nest.
func (m *Model) recenterContext(entry store.StoredEntry) tea.Cmd {
	if m.context == nil {
		return nil
	}
	scope, val := resolveContextScope(entry.Entry)
	if (m.context.fromTrace || m.context.fromWaterfall) && m.trace != nil {
		scope = ContextScopeTrace
		val = m.trace.id
	}
	m.context.anchorSeq = entry.Seq
	m.context.scope = scope
	m.context.scopeValue = val
	m.table.SetAnchorSeq(entry.Seq)
	m.table.RestorePosition(false, entry.Seq, m.table.BodyHeight()/2, 0)
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

func (m *Model) exitContextView() tea.Cmd {
	if m.context == nil {
		return nil
	}
	ctx := m.context
	m.context = nil
	m.clearNotice()
	m.table.SetAnchorSeq(0)

	if ctx.fromWaterfall && m.trace != nil {
		m.trace.waterfall = true
		m.invalidateHeatmap()
		m.resizeTable()
		m.syncFromStore()
		m.updateWaterfallEmptyText()
		return nil
	}

	saved := ctx.saved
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

	if ctx.fromTrace && m.trace != nil {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}

	if !m.filterActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}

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

func (m *Model) pivotFromContext(asWaterfall bool) tea.Cmd {
	if m.context == nil {
		return nil
	}
	entry, ok := m.table.SelectedEntry()
	if !ok || entry.Entry.TraceID == "" {
		m.notice = "No correlation ID on selected line"
		return nil
	}

	ctx := m.context
	m.context = nil
	m.table.SetAnchorSeq(0)

	var mainSaved traceViewSnapshot
	enteredViaWF := asWaterfall
	if m.trace != nil {
		mainSaved = m.trace.saved
		if entry.Entry.TraceID == m.trace.id {
			enteredViaWF = asWaterfall && m.trace.enteredViaWaterfall
		}
	} else {
		mainSaved = ctx.saved
	}

	m.clearActiveFiltersForMode()
	m.trace = &traceState{
		id:                  entry.Entry.TraceID,
		saved:               mainSaved,
		waterfall:           asWaterfall,
		enteredViaWaterfall: enteredViaWF,
	}
	if asWaterfall {
		m.invalidateHeatmap()
	}
	m.resizeTable()
	m.table.RestorePosition(false, entry.Seq, m.table.BodyHeight()/2, 0)
	m.syncFromStore()
	if asWaterfall {
		m.trace.tree = trace.Build(m.trace.id, m.trace.entries)
		m.waterfall.SetTraceWithAnchor(m.trace.tree, entry.Seq)
		m.updateWaterfallEmptyText()
		return nil
	}
	m.updateEmptyText()
	return m.startHeatmapScan()
}

func (m Model) updateContextKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Quit):
		return m.openQuitDialog()

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.ToggleAI):
		return m, m.openAIEntry()

	case key.Matches(msg, m.keys.Confirm):
		if entry, ok := m.table.SelectedEntry(); ok {
			m.inspectorOpen = true
			m.inspector.SetSize(m.width, m.height)
			m.inspector.SetEntry(entry)
		}
		return m, nil

	case key.Matches(msg, m.keys.Back):
		if !m.ai.streaming && m.hasAIUndo() {
			return m, m.undoLastAIAction()
		}
		cmd := m.exitContextView()
		return m, cmd

	case key.Matches(msg, m.keys.Context):
		if entry, ok := m.table.SelectedEntry(); ok {
			if entry.Seq == m.context.anchorSeq {
				cmd := m.exitContextView()
				return m, cmd
			}
			return m, m.recenterContext(entry)
		}
		cmd := m.exitContextView()
		return m, cmd

	case key.Matches(msg, m.keys.TracePivot):
		return m, m.pivotFromContext(false)

	case key.Matches(msg, m.keys.Waterfall):
		return m, m.pivotFromContext(true)

	case key.Matches(msg, m.keys.CopyLine):
		return m, m.copySelectedLine()

	case key.Matches(msg, m.keys.CopyTrace):
		return m, m.copySelectedTrace()

	case key.Matches(msg, m.keys.Export):
		return m, m.openExportDialog()

	case key.Matches(msg, m.keys.PinField):
		return m, m.openFieldPicker()

	case key.Matches(msg, m.keys.MarkTrace):
		return m, m.markSelectedTrace()

	case key.Matches(msg, m.keys.DiffTraces):
		return m, m.openDiff()

	case key.Matches(msg, m.keys.NextError):
		m.jumpError(true)
		return m, nil

	case key.Matches(msg, m.keys.PrevError):
		m.jumpError(false)
		return m, nil

	case key.Matches(msg, m.keys.Pause):
		return m, m.togglePause()
	}

	if m.handleNavKey(msg) {
		m.syncFromStore()
	}
	return m, nil
}

func (m *Model) syncContextStore() bool {
	if m.store == nil || m.context == nil {
		return false
	}
	prev := m.stats

	if m.paused && m.pausedAtSeq == 0 {
		st := m.store.Stats()
		m.stats = st
		m.updatePausedCounter(st)
		m.context.entries = nil
		m.context.anchorFound = false
		m.context.errorCnt = 0
		m.table.ApplyFilteredSnapshot(0, -1, 0, 0, nil)
		m.updateEmptyText()
		return st != prev
	}

	var maxSeq uint64
	if m.paused {
		maxSeq = m.pausedAtSeq
	}

	var st store.Stats
	var window []store.StoredEntry
	var found bool

	radius := m.ContextRadius()
	switch m.context.scope {
	case ContextScopeTrace:
		var rawEntries []store.StoredEntry
		st, rawEntries = m.store.SnapshotTrace(m.context.scopeValue)
		if m.paused {
			end := sort.Search(len(rawEntries), func(i int) bool {
				return rawEntries[i].Seq > maxSeq
			})
			rawEntries = rawEntries[:end]
		}
		sorted := sortTraceEntriesChronologically(rawEntries)
		window, found = sliceAroundSeq(sorted, m.context.anchorSeq, radius)

	case ContextScopeService:
		st, window, found = m.store.SnapshotContextByService(
			m.context.anchorSeq,
			m.context.scopeValue,
			radius,
			maxSeq,
		)

	case ContextScopeStream:
		st, window, found = m.store.SnapshotContextStream(
			m.context.anchorSeq,
			radius,
			maxSeq,
		)
	}

	m.stats = st
	m.updatePausedCounter(st)
	m.context.entries = window
	m.context.anchorFound = found

	errCnt := 0
	for i := range window {
		if window[i].Entry.Level == parser.LevelError {
			errCnt++
		}
	}
	m.context.errorCnt = errCnt

	totalRows := len(window)
	anchorIdx := resolveTraceAnchor(m.table, window)
	fetchStart, windowStart, end := m.table.FetchFilteredBounds(totalRows, anchorIdx)
	var fetched []store.StoredEntry
	if fetchStart < end {
		fetched = window[fetchStart:end]
	}
	m.table.ApplyFilteredSnapshot(totalRows, anchorIdx, fetchStart, windowStart, fetched)
	m.updateEmptyText()
	return st != prev
}

func sliceAroundSeq(entries []store.StoredEntry, anchorSeq uint64, radius int) ([]store.StoredEntry, bool) {
	if anchorSeq == 0 || len(entries) == 0 {
		return nil, false
	}
	idx := -1
	for i := range entries {
		if entries[i].Seq == anchorSeq {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, false
	}
	if radius < 0 {
		radius = 0
	}
	start := idx - radius
	if start < 0 {
		start = 0
	}
	end := idx + radius + 1
	if end > len(entries) {
		end = len(entries)
	}
	return entries[start:end], true
}

func (m Model) contextScopeLabel() string {
	if m.context == nil {
		return ""
	}
	switch m.context.scope {
	case ContextScopeTrace:
		return "trace #" + sanitizeInline(m.context.scopeValue)
	case ContextScopeService:
		return "svc:" + sanitizeInline(m.context.scopeValue)
	default:
		return "stream"
	}
}

func (m Model) renderContextBar(width int) string {
	if width <= 0 || m.context == nil {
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

	badgeLabel := " CONTEXT "
	shortBadge := "CTX"
	if width < 24 {
		badgeLabel = shortBadge
	}
	badge := ts.Badge.Render(badgeLabel)
	badgeW := lipgloss.Width(badge)
	if badgeW > innerW {
		badge = ts.Badge.Render(truncateInlineWithIcons(shortBadge, innerW, m.theme.Icons))
		badgeW = lipgloss.Width(badge)
	}

	type metricToken struct {
		text  string
		style lipgloss.Style
	}
	tokens := make([]metricToken, 0, 3)
	n := len(m.context.entries)
	lineText := fmt.Sprintf("%d lines", n)
	if n == 1 {
		lineText = "1 line"
	}
	tokens = append(tokens, metricToken{text: lineText, style: ts.Metric})
	tokens = append(tokens, metricToken{text: fmt.Sprintf("%s%d", m.theme.Icons.PlusMinus, m.ContextRadius()), style: ts.Muted})
	if m.context.errorCnt > 0 {
		tokens = append(tokens, metricToken{
			text:  fmt.Sprintf("%d err", m.context.errorCnt),
			style: ts.Error,
		})
	}

	scopeFull := m.contextScopeLabel()
	scopeFullW := lipgloss.Width(scopeFull)

	minScopeBudget := 6
	if scopeFullW < minScopeBudget {
		minScopeBudget = scopeFullW
	}
	availForRight := innerW - badgeW - 1 - minScopeBudget - 2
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

	scopeBudget := innerW - badgeW - rightW
	if rightW > 0 {
		scopeBudget -= 2
	} else {
		scopeBudget -= 1
	}
	if scopeBudget < 0 {
		scopeBudget = 0
	}

	var leftBuf strings.Builder
	leftBuf.WriteString(badge)
	leftW := badgeW
	if scopeBudget > 0 && scopeFull != "" {
		if m.context.scope == ContextScopeTrace {
			cleanID := sanitizeInline(m.context.scopeValue)
			const tracePrefix = "trace "
			const prefixW = len(tracePrefix)
			idFullW := lipgloss.Width("#" + cleanID)
			showPrefix := cleanID != "" && prefixW+idFullW <= scopeBudget
			var scopeRendered string
			var scopeW int
			if showPrefix {
				idStr, iw := renderInlineTraceBadge(m.theme, cleanID, scopeBudget-prefixW)
				if iw > 0 {
					scopeRendered = ts.Muted.Render(tracePrefix) + idStr
					scopeW = prefixW + iw
				}
			} else if cleanID != "" {
				scopeRendered, scopeW = renderInlineTraceBadge(m.theme, cleanID, scopeBudget)
			}
			if scopeW > 0 && leftW+1+scopeW <= innerW-rightW {
				leftBuf.WriteString(space)
				leftBuf.WriteString(scopeRendered)
				leftW += 1 + scopeW
			}
		} else {
			scopeShown := truncateInlineWithIcons(scopeFull, scopeBudget, m.theme.Icons)
			scopeW := lipgloss.Width(scopeShown)
			if leftW+1+scopeW <= innerW-rightW {
				leftBuf.WriteString(space)
				leftBuf.WriteString(ts.ID.Render(scopeShown))
				leftW += 1 + scopeW
			}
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

// jumpError jumps to the next (forward == true) or previous (forward == false)
// ERROR entry within the currently active view, wrapping around at the ends.
// Inside context view, jumping stays strictly within the ±5 context window.
func (m *Model) jumpError(forward bool) {
	if m.diffActive() {
		moved, wrapped, found := m.diffView.JumpError(forward)
		if !found {
			m.notice = "No errors in diff"
			return
		}
		if !moved {
			m.notice = "No other errors in diff"
			return
		}
		if wrapped {
			if forward {
				m.notice = "Wrapped to first error"
			} else {
				m.notice = "Wrapped to last error"
			}
		}
		return
	}

	if m.contextActive() {
		m.jumpErrorInSlice(m.context.entries, forward, "No errors in context")
		return
	}

	if m.waterfallActive() {
		moved, wrapped, found := m.waterfall.JumpError(forward)
		if !found {
			m.notice = "No errors in waterfall"
			return
		}
		if !moved {
			m.notice = "No other errors in waterfall"
			return
		}
		if wrapped {
			if forward {
				m.notice = "Wrapped to first error"
			} else {
				m.notice = "Wrapped to last error"
			}
		}
		return
	}

	if m.traceActive() {
		emptyMsg := "No errors in trace"
		if m.filterActive() {
			emptyMsg = "No errors match current filters"
		}
		m.jumpErrorInSlice(m.trace.filtered, forward, emptyMsg)
		return
	}

	if m.store == nil {
		m.notice = "No errors in buffer"
		return
	}

	if m.filterActive() {
		if m.filter.pending && !m.filter.hasCachedSeqs {
			m.notice = "Filtering in progress..."
			return
		}
		if m.filter.levels.Active() && !m.filter.levels.Enabled(parser.LevelError) {
			m.notice = "No errors match current filters"
			return
		}
		var upper uint64
		if m.paused {
			if m.pausedAtSeq == 0 {
				m.notice = "No errors match current filters"
				return
			}
			upper = m.pausedAtSeq
		}
		liveSeqs := filterSeqBounds(m.filter.seqs, m.stats.OldestSeq, upper)
		if len(liveSeqs) == 0 {
			m.notice = "No errors match current filters"
			return
		}
		cur := m.table.Cursor()
		if cur < 0 {
			cur = 0
		}
		if cur >= len(liveSeqs) {
			cur = len(liveSeqs) - 1
		}
		idx, seq, wrapped, found := m.store.FindErrorInSeqs(liveSeqs, cur, forward)
		if !found {
			m.notice = "No errors match current filters"
			return
		}
		if idx == cur {
			m.table.SetFollow(false)
			m.notice = "No other errors in view"
			return
		}
		m.table.JumpTo(idx, seq)
		m.syncFromStore()
		if wrapped {
			if forward {
				m.notice = "Wrapped to first error"
			} else {
				m.notice = "Wrapped to last error"
			}
		}
		return
	}

	if m.table.TotalRows() == 0 {
		m.notice = "No errors in buffer"
		return
	}

	var maxSeq uint64
	if m.paused {
		if m.pausedAtSeq == 0 {
			m.notice = "No errors in buffer"
			return
		}
		maxSeq = m.pausedAtSeq
	}

	curSeq := m.table.SelectedSeq()
	var targetSeq, oldestSeq uint64
	var wrapped, found bool
	if forward {
		targetSeq, oldestSeq, wrapped, found = m.store.NextError(curSeq, maxSeq)
	} else {
		targetSeq, oldestSeq, wrapped, found = m.store.PrevError(curSeq, maxSeq)
	}
	if !found {
		m.notice = "No errors in buffer"
		return
	}
	if targetSeq == curSeq {
		m.table.SetFollow(false)
		m.notice = "No other errors in view"
		return
	}

	idx := 0
	if oldestSeq != 0 && targetSeq >= oldestSeq {
		idx = int(targetSeq - oldestSeq)
	}
	m.table.JumpTo(idx, targetSeq)
	m.syncFromStore()
	if wrapped {
		if forward {
			m.notice = "Wrapped to first error"
		} else {
			m.notice = "Wrapped to last error"
		}
	}
}

func (m *Model) jumpErrorInSlice(entries []store.StoredEntry, forward bool, emptyMsg string) {
	n := len(entries)
	if n == 0 {
		m.notice = emptyMsg
		return
	}
	cur := m.table.Cursor()
	if cur < 0 {
		cur = 0
	}
	if cur >= n {
		cur = n - 1
	}

	target := -1
	wrapped := false
	if forward {
		for i := cur + 1; i < n; i++ {
			if entries[i].Entry.Level == parser.LevelError {
				target = i
				break
			}
		}
		if target < 0 {
			for i := 0; i < cur; i++ {
				if entries[i].Entry.Level == parser.LevelError {
					target = i
					wrapped = true
					break
				}
			}
		}
	} else {
		for i := cur - 1; i >= 0; i-- {
			if entries[i].Entry.Level == parser.LevelError {
				target = i
				break
			}
		}
		if target < 0 {
			for i := n - 1; i > cur; i-- {
				if entries[i].Entry.Level == parser.LevelError {
					target = i
					wrapped = true
					break
				}
			}
		}
	}

	if target < 0 {
		if entries[cur].Entry.Level == parser.LevelError {
			m.table.SetFollow(false)
			m.notice = "No other errors in view"
			return
		}
		m.notice = emptyMsg
		return
	}

	m.table.JumpTo(target, entries[target].Seq)
	m.syncFromStore()
	if wrapped {
		if forward {
			m.notice = "Wrapped to first error"
		} else {
			m.notice = "Wrapped to last error"
		}
	}
}
