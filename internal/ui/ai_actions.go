package ui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

const maxAIUndoStack = 20

// AIActionMsg is emitted by whitelisted non-destructive AI UI action tools and
// consumed by Model.Update in app.go, reusing existing view state and
// snapshots while appending a visible action pill in the AI chat.
type AIActionMsg struct {
	Gen    uint64
	Action ai.Action
}

type aiUndoEntry struct {
	action         ai.Action
	pillID         string
	pillText       string
	viewSnap       traceViewSnapshot
	editCancel     *searchEditSnapshot
	exprCancel     *exprEditSnapshot
	hadTrace       bool
	traceID        string
	traceWF        bool
	traceEnteredWF bool
	traceSaved     traceViewSnapshot
	waterfallSeq   uint64
	hadContext     bool
	contextCopy    *contextState
	hadDiff        bool
	diffIDA        string
	diffIDB        string
	markA          string
	markB          string
	heatmapOpen    bool
	heatmapMode    store.HeatmapMode
	heatmapRes     store.HeatmapResolution
	heatmapBucket  int
	heatmapJumped  bool
	heatmapPreJump *scrollSnapshot
}

// AIUndoDepth returns the number of AI UI actions currently available to undo
// via esc.
func (m Model) AIUndoDepth() int {
	return len(m.ai.undoStack)
}

func (m Model) hasAIUndo() bool {
	return len(m.ai.undoStack) > 0
}

func (m *Model) captureAIUndoSnapshot(action ai.Action) aiUndoEntry {
	var editCancelCopy *searchEditSnapshot
	if m.editCancel != nil {
		cp := *m.editCancel
		editCancelCopy = &cp
	}
	var exprCancelCopy *exprEditSnapshot
	if m.exprCancel != nil {
		cp := *m.exprCancel
		exprCancelCopy = &cp
	}
	var hmPreJumpCopy *scrollSnapshot
	if m.heatmap.preJumpScroll != nil {
		cp := *m.heatmap.preJumpScroll
		hmPreJumpCopy = &cp
	}

	entry := aiUndoEntry{
		action:         action,
		viewSnap:       m.captureViewSnapshot(),
		editCancel:     editCancelCopy,
		exprCancel:     exprCancelCopy,
		markA:          m.markA,
		markB:          m.markB,
		heatmapOpen:    m.heatmap.open,
		heatmapMode:    m.heatmap.mode,
		heatmapRes:     m.heatmap.resolution,
		heatmapBucket:  m.heatmap.selectedBucket,
		heatmapJumped:  m.heatmap.jumped,
		heatmapPreJump: hmPreJumpCopy,
	}

	if m.trace != nil {
		entry.hadTrace = true
		entry.traceID = m.trace.id
		entry.traceWF = m.trace.waterfall
		entry.traceEnteredWF = m.trace.enteredViaWaterfall
		entry.traceSaved = m.trace.saved
		if m.trace.waterfall {
			entry.waterfallSeq = m.waterfall.SelectedSeq()
		}
	}
	if m.context != nil {
		cp := *m.context
		if len(m.context.entries) > 0 {
			cp.entries = make([]store.StoredEntry, len(m.context.entries))
			copy(cp.entries, m.context.entries)
		}
		entry.hadContext = true
		entry.contextCopy = &cp
	}
	if m.diff != nil {
		entry.hadDiff = true
		entry.diffIDA = m.diff.idA
		entry.diffIDB = m.diff.idB
	}
	return entry
}

func (m *Model) pushAIUndo(entry aiUndoEntry) {
	m.ai.undoStack = append(m.ai.undoStack, entry)
	if len(m.ai.undoStack) > maxAIUndoStack {
		m.ai.undoStack = m.ai.undoStack[len(m.ai.undoStack)-maxAIUndoStack:]
	}
}

func (m Model) handleAIAction(msg AIActionMsg) (tea.Model, tea.Cmd) {
	if m.quitting {
		return m, nil
	}
	// Reject stale actions from a cancelled or superseded stream while allowing
	// Gen == 0 for direct deterministic calls/tests.
	if msg.Gen != 0 && msg.Gen != m.ai.streamGen {
		return m, nil
	}
	if err := ai.ValidateAction(msg.Action); err != nil {
		return m, m.setTimedNotice("AI action rejected: " + sanitizeInline(err.Error()))
	}

	snap := m.captureAIUndoSnapshot(msg.Action)

	var (
		pillText string
		cmd      tea.Cmd
		err      error
	)

	switch msg.Action.Kind {
	case ai.ActionOpenWaterfall:
		pillText, cmd, err = m.applyAIOpenWaterfall(msg.Action.TraceID)

	case ai.ActionOpenTrace:
		pillText, cmd, err = m.applyAIOpenTrace(msg.Action.TraceID)

	case ai.ActionDiffTraces:
		pillText, cmd, err = m.applyAIDiffTraces(msg.Action.BaseID, msg.Action.TargetID)

	case ai.ActionApplyFilter:
		pillText, cmd, err = m.applyAIFilter(msg.Action.Expression)

	case ai.ActionClearFilters:
		pillText, cmd, err = m.applyAIClearFilters()

	case ai.ActionJumpToSpan:
		pillText, cmd, err = m.applyAIJumpToSpan(msg.Action.SpanID)

	case ai.ActionJumpToTime:
		pillText, cmd, err = m.applyAIJumpToTime(msg.Action.Timestamp)

	case ai.ActionOpenHeatmap:
		pillText, cmd, err = m.applyAIOpenHeatmap(msg.Action.HeatmapMode)

	case ai.ActionReturnToMain:
		pillText, cmd, err = m.applyAIReturnToMain()

	default:
		return m, m.setTimedNotice("AI action rejected: unsupported action")
	}

	if err != nil {
		return m, m.setTimedNotice("AI action failed: " + sanitizeInline(err.Error()))
	}

	pill := m.ai.chat.AppendActionPillWithKind(string(msg.Action.Kind), pillText)
	snap.pillID = pill.ID
	snap.pillText = pillText
	m.pushAIUndo(snap)

	m.syncAIContext()
	m.syncAIHeader()
	return m, cmd
}

func (m *Model) applyAIOpenWaterfall(rawTraceID string) (string, tea.Cmd, error) {
	id, err := resolveStoreTraceID(m.store, rawTraceID)
	if err != nil {
		return "", nil, err
	}
	anchor, ok := m.pickTraceAnchorEntry(id)
	if !ok {
		return "", nil, fmt.Errorf("trace %q has no visible entries", id)
	}

	m.clearTransientSubViewsForAction()

	if m.traceActive() && m.trace.id == id {
		m.trace.waterfall = true
		m.invalidateHeatmap()
		m.resizeTable()
		m.syncFromStore()
		if m.trace.tree != nil {
			m.waterfall.SetTraceWithAnchor(m.trace.tree, anchor.Seq)
		}
		m.updateWaterfallEmptyText()
	} else {
		m.enterTrace(anchor, true)
	}

	return fmt.Sprintf("opened waterfall %s", m.shortTraceLabel(id)), nil, nil
}

func (m *Model) applyAIOpenTrace(rawTraceID string) (string, tea.Cmd, error) {
	id, err := resolveStoreTraceID(m.store, rawTraceID)
	if err != nil {
		return "", nil, err
	}
	anchor, ok := m.pickTraceAnchorEntry(id)
	if !ok {
		return "", nil, fmt.Errorf("trace %q has no visible entries", id)
	}

	m.clearTransientSubViewsForAction()

	var hmCmd tea.Cmd
	if m.traceActive() && m.trace.id == id {
		if m.waterfallActive() {
			hmCmd = m.exitWaterfallToTrace()
		} else {
			m.syncFromStore()
			hmCmd = m.startHeatmapScan()
		}
	} else {
		m.enterTrace(anchor, false)
		hmCmd = m.startHeatmapScan()
	}

	return fmt.Sprintf("opened trace %s", m.shortTraceLabel(id)), hmCmd, nil
}

func (m *Model) applyAIDiffTraces(rawBase, rawTarget string) (string, tea.Cmd, error) {
	idA, err := resolveStoreTraceID(m.store, rawBase)
	if err != nil {
		return "", nil, fmt.Errorf("base_id: %w", err)
	}
	idB, err := resolveStoreTraceID(m.store, rawTarget)
	if err != nil {
		return "", nil, fmt.Errorf("target_id: %w", err)
	}

	m.markA = idA
	m.markB = idB
	m.syncTableMarks()
	cmd := m.openDiff()
	return fmt.Sprintf("diffed %s vs %s", m.shortTraceLabel(idA), m.shortTraceLabel(idB)), cmd, nil
}

// normalizeToMainTable exits any active sub-view (DIFF, CONTEXT, WATERFALL,
// TRACE) back to the main log table using existing traceViewSnapshot state.
//
// When already on the main log table, normalizeToMainTable is a strict no-op
// returning (false, nil). When exiting DIFF opened directly from main (with no
// trace or context snapshot), it clears DIFF cleanly without double-restoring
// scroll or filter state.
func (m *Model) normalizeToMainTable(restoreFilters, startScans bool) (bool, tea.Cmd) {
	if !m.diffActive() && !m.contextActive() && !m.waterfallActive() && !m.traceActive() {
		return false, nil
	}

	var (
		mainSnap    traceViewSnapshot
		hasMainSnap bool
	)
	switch {
	case m.trace != nil:
		mainSnap = m.trace.saved
		hasMainSnap = true
	case m.context != nil:
		mainSnap = m.context.saved
		hasMainSnap = true
	}

	if m.diff != nil {
		m.diff = nil
		m.diffView.Clear()
	}
	if m.context != nil {
		m.context = nil
		m.table.SetAnchorSeq(0)
	}
	if m.trace != nil {
		m.waterfall.Clear()
		m.trace = nil
	}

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

	var filterCmd tea.Cmd
	if hasMainSnap {
		if restoreFilters {
			m.filter.search = mainSnap.search
			m.filter.expr = mainSnap.expr
			m.filter.levels = mainSnap.levels
			m.filter.services = mainSnap.services
			m.preErrorsLevels = mainSnap.preErrorsLevels
			m.hasPreErrorsLevels = mainSnap.hasPreErrorsLevels
			m.preFilterScroll = mainSnap.preFilterScroll

			m.searchRegex = mainSnap.search.Regex()
			m.searchInput.SetValue(mainSnap.search.Query())
			m.exprInput.SetValue(mainSnap.expr.Raw())
			m.applySearchInputStyles()
			m.applyExprInputStyles()
		} else {
			m.preFilterScroll = mainSnap.preFilterScroll
		}

		m.resizeTable()
		m.table.RestorePosition(mainSnap.scroll.follow, mainSnap.scroll.selectedSeq, mainSnap.scroll.cursor, mainSnap.scroll.offset)

		if restoreFilters {
			if !m.filterActive() {
				m.resetFilterCache()
				m.syncFromStore()
				m.updateEmptyText()
			} else {
				canReuseCache := mainSnap.hasCachedSeqs && !mainSnap.pending &&
					(!m.paused || mainSnap.upToSeq >= m.pausedAtSeq)
				if canReuseCache {
					m.filter.gen++
					m.filter.pending = false
					m.filter.hasCachedSeqs = true
					m.filter.seqs = mainSnap.seqs
					m.filter.upToSeq = mainSnap.upToSeq
					m.syncFromStore()
					m.updateEmptyText()
				} else {
					m.resetFilterCache()
					if startScans {
						filterCmd = m.startFilterScan()
					}
				}
			}
		} else {
			m.resetFilterCache()
		}
	} else {
		// Exiting DIFF opened directly from the main table: main table filters
		// and scroll position are already intact, so avoid double-restoring.
		m.resizeTable()
		m.syncFromStore()
		m.updateEmptyText()
	}

	var hmCmd tea.Cmd
	if startScans && m.heatmapVisible() {
		hmCmd = m.startHeatmapScan()
	}
	return true, batchCmds(filterCmd, hmCmd)
}

func (m *Model) applyAIReturnToMain() (string, tea.Cmd, error) {
	_, cmd := m.normalizeToMainTable(true, true)
	return "returned to main table", cmd, nil
}

func (m *Model) applyAIFilter(rawExpr string) (string, tea.Cmd, error) {
	compiled, err := filter.ParseExpression(rawExpr)
	if err != nil {
		return "", nil, fmt.Errorf("invalid filter expression: %w", err)
	}
	if !compiled.Active() {
		return "", nil, fmt.Errorf("filter expression cannot be empty")
	}

	// Deterministically normalize to the main log table before applying a
	// filter so filtering from TRACE, WATERFALL, DIFF, or CONTEXT always
	// filters the main log stream rather than a trace inner-filter.
	returned, _ := m.normalizeToMainTable(true, false)

	if !m.filterActive() && m.preFilterScroll == nil {
		saved := m.captureScroll()
		m.preFilterScroll = &saved
	}
	m.exprOpen = false
	m.exprInput.Blur()
	m.exprErr = ""
	m.exprCancel = nil
	m.exprInput.SetValue(compiled.Raw())
	m.applyExprInputStyles()
	m.resizeTable()

	cmd := m.applyExprQuery(compiled.Raw(), false)
	m.syncFromStore()
	m.updateEmptyText()

	pill := fmt.Sprintf("applied %s", sanitizeInline(compiled.Raw()))
	if returned {
		pill = "returned to main table · " + pill
	}
	return pill, cmd, nil
}

func (m *Model) applyAIClearFilters() (string, tea.Cmd, error) {
	returned, _ := m.normalizeToMainTable(false, false)
	cmd := m.clearFiltersAndRestore()
	if returned {
		return "returned to main table · cleared filters", cmd, nil
	}
	return "cleared filters", cmd, nil
}

func (m *Model) applyAIJumpToSpan(rawSpanID string) (string, tea.Cmd, error) {
	var preferredTrace string
	if m.trace != nil {
		preferredTrace = m.trace.id
	}
	found, err := findSpanEntryInStore(m.store, rawSpanID, preferredTrace, m.paused, m.pausedAtSeq)
	if err != nil {
		return "", nil, err
	}

	// If already viewing this trace's waterfall, select the span in place.
	if m.waterfallActive() && m.trace != nil && found.Entry.TraceID == m.trace.id {
		m.waterfall.SetTraceWithAnchor(m.trace.tree, found.Seq)
		return fmt.Sprintf("jumped to span %s", sanitizeInline(found.Entry.SpanID)), nil, nil
	}

	// If viewing this trace in table mode, jump directly inside the trace rows.
	if m.traceActive() && m.trace != nil && found.Entry.TraceID == m.trace.id {
		if idx := indexOfSeq(m.trace.filtered, found.Seq); idx >= 0 {
			m.table.JumpTo(idx, found.Seq)
			m.syncFromStore()
			return fmt.Sprintf("jumped to span %s", sanitizeInline(found.Entry.SpanID)), nil, nil
		}
		// Clear inner trace filters so the span is visible.
		cmd := m.clearFiltersAndRestore()
		if idx := indexOfSeq(m.trace.filtered, found.Seq); idx >= 0 {
			m.table.JumpTo(idx, found.Seq)
			m.syncFromStore()
		}
		return fmt.Sprintf("jumped to span %s", sanitizeInline(found.Entry.SpanID)), cmd, nil
	}

	// Otherwise navigate in the main log table.
	var cmd tea.Cmd
	if m.diffActive() {
		m.diff = nil
		m.diffView.Clear()
	}
	if m.contextActive() {
		m.context = nil
		m.table.SetAnchorSeq(0)
	}
	if m.traceActive() {
		m.waterfall.Clear()
		m.trace = nil
	}
	m.resizeTable()

	// If currently filtered and span is present in cached filtered seqs, keep
	// filters; otherwise clear filters so the span is visible and selected.
	if m.filterActive() {
		var upper uint64
		if m.paused {
			upper = m.pausedAtSeq
		}
		liveSeqs := filterSeqBounds(m.filter.seqs, m.stats.OldestSeq, upper)
		idx := sort.Search(len(liveSeqs), func(i int) bool { return liveSeqs[i] >= found.Seq })
		if idx < len(liveSeqs) && liveSeqs[idx] == found.Seq {
			m.table.JumpTo(idx, found.Seq)
			m.syncFromStore()
			return fmt.Sprintf("jumped to span %s", sanitizeInline(found.Entry.SpanID)), nil, nil
		}
		cmd = m.clearFiltersAndRestore()
	}

	st := m.store.Stats()
	if found.Seq >= st.OldestSeq {
		idx := int(found.Seq - st.OldestSeq)
		m.table.JumpTo(idx, found.Seq)
		m.syncFromStore()
	}
	return fmt.Sprintf("jumped to span %s", sanitizeInline(found.Entry.SpanID)), cmd, nil
}

func (m *Model) applyAIJumpToTime(rawTS string) (string, tea.Cmd, error) {
	loc := m.TimeZone().Location()
	target, err := parseJumpTimestamp(rawTS, m.store, loc)
	if err != nil {
		return "", nil, err
	}

	if m.diffActive() {
		m.diff = nil
		m.diffView.Clear()
	}
	if m.contextActive() {
		m.context = nil
		m.table.SetAnchorSeq(0)
	}
	if m.waterfallActive() {
		m.waterfall.Clear()
		m.trace.waterfall = false
		m.trace.tree = nil
	}
	m.resizeTable()

	var (
		idx   int
		seq   uint64
		found bool
	)

	switch {
	case m.traceActive():
		idx, seq, found = findClosestTimeInSlice(m.trace.filtered, target)
	case m.store == nil:
		found = false
	case m.filterActive() && !m.filter.pending && m.filter.hasCachedSeqs:
		var upper uint64
		if m.paused {
			upper = m.pausedAtSeq
		}
		liveSeqs := filterSeqBounds(m.filter.seqs, m.stats.OldestSeq, upper)
		idx, seq, found = findClosestTimeInSeqs(m.store, liveSeqs, target)
	default:
		var maxSeq uint64
		if m.paused {
			maxSeq = m.pausedAtSeq
		}
		idx, seq, found = findClosestTimeInStore(m.store, target, maxSeq)
	}

	if !found {
		return "", nil, fmt.Errorf("no timestamped entries available to jump to")
	}

	m.table.JumpTo(idx, seq)
	m.syncFromStore()
	return fmt.Sprintf("jumped to %s", target.In(loc).Format("15:04:05")), nil, nil
}

func (m *Model) applyAIOpenHeatmap(rawMode string) (string, tea.Cmd, error) {
	modeStr := strings.ToLower(strings.TrimSpace(rawMode))
	nextMode := m.heatmapMode()
	switch modeStr {
	case "":
		// keep current mode
	case string(store.HeatmapModeSeverity):
		nextMode = store.HeatmapModeSeverity
	case string(store.HeatmapModeService):
		nextMode = store.HeatmapModeService
	default:
		return "", nil, fmt.Errorf("invalid heatmap mode %q: expected severity or service", rawMode)
	}

	prevOpen := m.heatmap.open
	prevMode := m.heatmap.mode
	prevDiff := m.diff
	prevTraceWF := false
	var prevTraceTree *trace.Trace
	if m.trace != nil {
		prevTraceWF = m.trace.waterfall
		prevTraceTree = m.trace.tree
	}

	// Heatmap is hidden in waterfall and diff views; step back to table view
	// so opening the heatmap is visibly effective (undo restores cleanly).
	if m.diffActive() {
		m.diff = nil
		m.diffView.Clear()
	}
	if m.waterfallActive() {
		m.waterfall.Clear()
		m.trace.waterfall = false
		m.trace.tree = nil
	}

	m.heatmap.mode = nextMode
	m.heatmap.open = true
	m.resizeTable()
	m.resizeSparkline()

	if !m.heatmapVisible() {
		// Roll back state cleanly if terminal cannot fit the heatmap card.
		m.heatmap.open = prevOpen
		m.heatmap.mode = prevMode
		m.diff = prevDiff
		if m.trace != nil && prevTraceWF {
			m.trace.waterfall = true
			m.trace.tree = prevTraceTree
			m.waterfall.SetTrace(prevTraceTree)
		}
		m.resizeTable()
		m.resizeSparkline()
		return "", nil, fmt.Errorf("heatmap requires at least 80 cols and 12 visible table rows")
	}

	cmd := m.startHeatmapScan()
	return fmt.Sprintf("opened heatmap (%s)", m.HeatmapMode()), cmd, nil
}

func (m *Model) clearTransientSubViewsForAction() {
	if m.diff != nil {
		m.diff = nil
		m.diffView.Clear()
	}
	if m.context != nil {
		m.context = nil
		m.table.SetAnchorSeq(0)
	}
}

func (m Model) pickTraceAnchorEntry(traceID string) (store.StoredEntry, bool) {
	if m.store == nil {
		return store.StoredEntry{}, false
	}
	entries := m.store.TraceEntries(traceID)
	if m.paused {
		if m.pausedAtSeq == 0 {
			return store.StoredEntry{}, false
		}
		end := sort.Search(len(entries), func(i int) bool {
			return entries[i].Seq > m.pausedAtSeq
		})
		entries = entries[:end]
	}
	if len(entries) == 0 {
		return store.StoredEntry{}, false
	}
	sorted := sortTraceEntriesChronologically(entries)
	for i := range sorted {
		if sorted[i].Entry.Level == parser.LevelError {
			return sorted[i], true
		}
	}
	return sorted[0], true
}

func (m *Model) undoLastAIAction() tea.Cmd {
	if len(m.ai.undoStack) == 0 {
		return nil
	}
	lastIdx := len(m.ai.undoStack) - 1
	snap := m.ai.undoStack[lastIdx]
	m.ai.undoStack = m.ai.undoStack[:lastIdx]

	if snap.pillID != "" {
		m.ai.chat.MarkActionUndone(snap.pillID)
	}

	// Reset inline edit/picker state cleanly.
	m.searchOpen = false
	m.searchInput.Blur()
	m.searchErr = ""
	m.exprOpen = false
	m.exprInput.Blur()
	m.exprErr = ""
	m.servicePickerOpen = false
	m.servicePicker.Close()
	m.editCancel = snap.editCancel
	m.exprCancel = snap.exprCancel

	// Restore marked traces.
	m.markA = snap.markA
	m.markB = snap.markB
	m.syncTableMarks()

	// Restore diff, context, and trace/waterfall view state.
	if snap.hadDiff {
		m.diff = &diffState{idA: snap.diffIDA, idB: snap.diffIDB}
	} else {
		m.diff = nil
		m.diffView.Clear()
	}

	if snap.hadContext && snap.contextCopy != nil {
		cp := *snap.contextCopy
		m.context = &cp
		m.table.SetAnchorSeq(cp.anchorSeq)
	} else {
		m.context = nil
		m.table.SetAnchorSeq(0)
	}

	if snap.hadTrace {
		m.trace = &traceState{
			id:                  snap.traceID,
			saved:               snap.traceSaved,
			waterfall:           snap.traceWF,
			enteredViaWaterfall: snap.traceEnteredWF,
		}
		if !snap.traceWF {
			m.waterfall.Clear()
		}
	} else {
		m.trace = nil
		m.waterfall.Clear()
	}

	// Restore filter state using the existing traceViewSnapshot fields.
	saved := snap.viewSnap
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

	// Restore heatmap state.
	m.heatmap.open = snap.heatmapOpen
	m.heatmap.mode = snap.heatmapMode
	m.heatmap.resolution = snap.heatmapRes
	m.heatmap.selectedBucket = snap.heatmapBucket
	m.heatmap.jumped = snap.heatmapJumped
	m.heatmap.preJumpScroll = snap.heatmapPreJump
	if snap.heatmapBucket >= 0 {
		m.heatmap.comp.SetSelectedBucket(snap.heatmapBucket)
	} else {
		m.heatmap.comp.ClearSelection()
	}
	if !m.heatmapVisible() {
		m.invalidateHeatmap()
	}

	m.resizeTable()
	m.resizeSparkline()

	// Restore exact pre-action scroll/cursor position.
	m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)

	var filterCmd tea.Cmd
	switch {
	case m.diffActive():
		m.syncDiffStore(false)
	case m.contextActive() || m.traceActive():
		m.resetFilterCache()
		m.syncFromStore()
		if m.waterfallActive() && snap.waterfallSeq != 0 && m.trace != nil && m.trace.tree != nil {
			m.waterfall.SetTraceWithAnchor(m.trace.tree, snap.waterfallSeq)
		}
		m.updateEmptyText()
	case !m.filterActive():
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
	default:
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
		} else {
			m.resetFilterCache()
			filterCmd = m.startFilterScan()
		}
	}

	var hmCmd tea.Cmd
	if m.heatmapVisible() {
		hmCmd = m.startHeatmapScan()
	}

	m.syncAIContext()
	m.syncAIHeader()

	notice := "Undid AI action"
	if snap.pillText != "" {
		notice = "Undid: " + snap.pillText
	}
	return batchCmds(batchCmds(filterCmd, hmCmd), m.setTimedNotice(notice))
}

func indexOfSeq(entries []store.StoredEntry, seq uint64) int {
	for i := range entries {
		if entries[i].Seq == seq {
			return i
		}
	}
	return -1
}

func findClosestTimeInSlice(entries []store.StoredEntry, target time.Time) (idx int, seq uint64, found bool) {
	lastIdx := -1
	var lastSeq uint64
	for i := range entries {
		if !entries[i].Entry.HasTime {
			continue
		}
		if !entries[i].Entry.Time.Before(target) {
			return i, entries[i].Seq, true
		}
		lastIdx = i
		lastSeq = entries[i].Seq
	}
	if lastIdx >= 0 {
		return lastIdx, lastSeq, true
	}
	return -1, 0, false
}

func findClosestTimeInSeqs(st *store.Store, seqs []uint64, target time.Time) (idx int, seq uint64, found bool) {
	if st == nil || len(seqs) == 0 {
		return -1, 0, false
	}
	lastIdx := -1
	var lastSeq uint64
	for pos := 0; pos < len(seqs); pos += filterScanChunkSize {
		end := pos + filterScanChunkSize
		if end > len(seqs) {
			end = len(seqs)
		}
		chunkSeqs := seqs[pos:end]
		_, fetched := st.SnapshotSeqs(func(store.Stats) []uint64 { return chunkSeqs })
		for i, se := range fetched {
			if !se.Entry.HasTime {
				continue
			}
			if !se.Entry.Time.Before(target) {
				return pos + i, se.Seq, true
			}
			lastIdx = pos + i
			lastSeq = se.Seq
		}
	}
	if lastIdx >= 0 {
		return lastIdx, lastSeq, true
	}
	return -1, 0, false
}

func findClosestTimeInStore(st *store.Store, target time.Time, maxSeq uint64) (idx int, seq uint64, found bool) {
	if st == nil {
		return -1, 0, false
	}
	stats := st.Stats()
	if stats.LiveEntries == 0 {
		return -1, 0, false
	}
	scanEnd := stats.NewestSeq
	if maxSeq > 0 && maxSeq < scanEnd {
		scanEnd = maxSeq
	}
	if scanEnd < stats.OldestSeq {
		return -1, 0, false
	}

	lastIdx := -1
	var lastSeq uint64
	var afterSeq uint64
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
			if se.Entry.HasTime {
				rowIdx := int(se.Seq - stats.OldestSeq)
				if !se.Entry.Time.Before(target) {
					return rowIdx, se.Seq, true
				}
				lastIdx = rowIdx
				lastSeq = se.Seq
			}
			afterSeq = se.Seq
		}
		if stop {
			break
		}
	}
	if lastIdx >= 0 {
		return lastIdx, lastSeq, true
	}
	return -1, 0, false
}
