package ui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/heatmap"
)

// HeatmapResultMsg delivers a computed heatmap snapshot for generation Gen.
//
// Generation rule:
//   - Every scan dispatch, heatmap hide/close, or quit increments heatmap.gen.
//   - HeatmapResultMsg is applied only when !quitting, heatmapVisible(), and
//     msg.Gen == heatmap.gen; stale results are discarded.
type HeatmapResultMsg struct {
	Gen      uint64
	Snapshot store.HeatmapSnapshot
}

type heatmapState struct {
	open           bool
	mode           store.HeatmapMode
	resolution     store.HeatmapResolution
	comp           heatmap.Model
	gen            uint64
	pending        bool
	pausedEnd      time.Time
	hasPaused      bool
	eofEnd         time.Time
	hasEOFEnd      bool
	selectedBucket int
	jumped         bool
	preJumpScroll  *scrollSnapshot
}

func newHeatmapState(th theme.Theme, loc *time.Location) heatmapState {
	comp := heatmap.NewWithTheme(th)
	comp.SetLocation(loc)
	return heatmapState{
		mode:           store.HeatmapModeSeverity,
		resolution:     store.HeatmapResolution60s,
		comp:           comp,
		selectedBucket: -1,
	}
}

// MaxHeatmapSampleTraceIDs caps the number of distinct sample trace IDs
// returned by Model.SelectedBucket.
const MaxHeatmapSampleTraceIDs = 10

// HeatmapBucket is a read-only summary of the currently selected heatmap time
// bucket for on-demand consumers such as M10 AI tools ("open_heatmap" and
// "Explain Heatmap Burst").
type HeatmapBucket struct {
	Start           time.Time
	End             time.Time
	CountsByLevel   map[string]int
	CountsByService map[string]int
	SampleTraceIDs  []string
}

// HeatmapOpen reports whether the user has toggled the heatmap card open
// (independent of temporary auto-hide on small terminals or WATERFALL/DIFF).
func (m Model) HeatmapOpen() bool {
	return m.heatmap.open
}

// HeatmapVisible reports whether the heatmap card is currently displayed.
func (m Model) HeatmapVisible() bool {
	return m.heatmapVisible()
}

// HeatmapActive reports whether the heatmap card is currently open and active
// on screen (false when closed, hidden in WATERFALL/DIFF, or auto-hidden on a
// small terminal).
func (m Model) HeatmapActive() bool {
	return m.heatmapVisible()
}

// HeatmapMode returns the active heatmap Y-axis mode ("severity" or "service").
func (m Model) HeatmapMode() string {
	return string(m.heatmapMode())
}

// HeatmapResolution returns the active heatmap time resolution ("60s" or "60m").
func (m Model) HeatmapResolution() string {
	return string(m.heatmapResolution())
}

// SelectedBucket returns a freshly allocated, read-only summary of the
// currently scrubbed heatmap bucket, or nil when the heatmap is inactive, no
// bucket is selected, or the current snapshot has no valid bucket range.
//
// SelectedBucket is strictly on-demand (for future M10 AI tools and tests) and
// must never be invoked from View() or per-frame rendering code because it
// scans entries in the selected bucket. Every returned map and slice is newly
// allocated so callers cannot mutate model state.
func (m Model) SelectedBucket() *HeatmapBucket {
	if !m.HeatmapActive() {
		return nil
	}
	idx := m.heatmap.selectedBucket
	if idx < 0 || idx >= store.HeatmapBuckets {
		return nil
	}
	snap := m.heatmap.comp.Snapshot()
	start, end, ok := snap.BucketRange(idx)
	if !ok {
		return nil
	}

	res := snap.EffectiveResolution()
	countsByLevel := make(map[string]int)
	countsByService := make(map[string]int)
	var sampleTraceIDs []string
	seenTraces := make(map[string]struct{})

	record := func(e store.StoredEntry) {
		if !store.EntryInHeatmapBucket(e, res, start, end) {
			return
		}
		if lvl := e.Entry.Level.String(); lvl != "" {
			countsByLevel[lvl]++
		}
		if e.Entry.Service != "" {
			countsByService[e.Entry.Service]++
		}
		if e.Entry.TraceID != "" && len(sampleTraceIDs) < MaxHeatmapSampleTraceIDs {
			if _, dup := seenTraces[e.Entry.TraceID]; !dup {
				seenTraces[e.Entry.TraceID] = struct{}{}
				sampleTraceIDs = append(sampleTraceIDs, e.Entry.TraceID)
			}
		}
	}

	switch {
	case m.contextActive():
		for i := range m.context.entries {
			record(m.context.entries[i])
		}

	case m.traceActive():
		for i := range m.trace.filtered {
			record(m.trace.filtered[i])
		}

	case m.store == nil:
		// No backing store; return empty bucket counts.

	case m.paused && m.pausedAtSeq == 0:
		// Frozen while stream was empty.

	case m.filterActive():
		if !m.filter.pending && m.filter.hasCachedSeqs {
			var upper uint64
			if m.paused {
				upper = m.pausedAtSeq
			}
			oldest := m.store.Stats().OldestSeq
			liveSeqs := filterSeqBounds(m.filter.seqs, oldest, upper)
			firstIdx, _, _, found := m.store.FindFirstInHeatmapBucketSeqs(liveSeqs, res, start, end)
			if found {
				for pos := firstIdx; pos < len(liveSeqs); pos += filterScanChunkSize {
					chunkEnd := pos + filterScanChunkSize
					if chunkEnd > len(liveSeqs) {
						chunkEnd = len(liveSeqs)
					}
					chunkSeqs := liveSeqs[pos:chunkEnd]
					_, fetched := m.store.SnapshotSeqs(func(store.Stats) []uint64 {
						return chunkSeqs
					})
					for i := range fetched {
						record(fetched[i])
					}
				}
			}
		} else {
			scanHeatmapBucketStoreFrom(m.store, m.activeFilterMatcher(), m.paused, m.pausedAtSeq, 0, res, start, end, record)
		}

	default:
		var maxSeq uint64
		if m.paused {
			maxSeq = m.pausedAtSeq
		}
		_, firstSeq, _, found := m.store.FindFirstInHeatmapBucket(res, start, end, maxSeq)
		if found {
			scanHeatmapBucketStoreFrom(m.store, nil, m.paused, m.pausedAtSeq, firstSeq, res, start, end, record)
		}
	}

	return &HeatmapBucket{
		Start:           start,
		End:             end,
		CountsByLevel:   countsByLevel,
		CountsByService: countsByService,
		SampleTraceIDs:  sampleTraceIDs,
	}
}

func scanHeatmapBucketStoreFrom(
	st *store.Store,
	matcher filter.Matcher,
	paused bool,
	pausedAtSeq uint64,
	firstSeq uint64,
	res store.HeatmapResolution,
	start, end time.Time,
	visit func(store.StoredEntry),
) {
	if st == nil || (paused && pausedAtSeq == 0) {
		return
	}
	initial := st.Stats()
	scanEnd := initial.NewestSeq
	if paused && pausedAtSeq < scanEnd {
		scanEnd = pausedAtSeq
	}
	if scanEnd == 0 || initial.LiveEntries == 0 || initial.OldestSeq > scanEnd {
		return
	}

	var afterSeq uint64
	if firstSeq > 1 {
		afterSeq = firstSeq - 1
	}
	for {
		chunk, _ := st.Since(afterSeq, filterScanChunkSize)
		if len(chunk) == 0 {
			break
		}
		done := false
		var lastSeq uint64
		for i := range chunk {
			e := chunk[i]
			if e.Seq > scanEnd {
				done = true
				break
			}
			if store.EntryInHeatmapBucket(e, res, start, end) && (matcher == nil || matcher.MatchEntry(e.Entry)) {
				visit(e)
			}
			lastSeq = e.Seq
		}
		if done || lastSeq >= scanEnd {
			break
		}
		afterSeq = lastSeq
	}
}

// HeatmapAutoHidden reports whether the heatmap is toggled open in a table
// view but automatically hidden due to insufficient terminal space (width < 80
// or fewer than 12 remaining visible table rows).
func (m Model) HeatmapAutoHidden() bool {
	return m.heatmapDesired() && !m.heatmapVisible()
}

// Heatmap returns a value copy of the heatmap card component model.
func (m Model) Heatmap() heatmap.Model {
	return m.heatmap.comp
}

// HeatmapGen returns the current asynchronous heatmap scan generation counter.
func (m Model) HeatmapGen() uint64 {
	return m.heatmap.gen
}

// HeatmapPending reports whether an asynchronous heatmap scan is currently in flight.
func (m Model) HeatmapPending() bool {
	return m.heatmap.pending
}

// AISidebarOpen reports whether the M10 AI sidebar layout flag is currently set.
// Defaults to false; M10 wires the actual sidebar UI and toggle.
func (m Model) AISidebarOpen() bool {
	return m.aiSidebarOpen
}

// SetAISidebarOpen sets the M10 AI sidebar layout flag. When true on wide
// terminals, the heatmap hides its right-side Burst Summary pane so the grid
// keeps horizontal breathing room; on small terminals where the heatmap cannot
// fit, opening the AI sidebar auto-hides the heatmap.
func (m *Model) SetAISidebarOpen(open bool) tea.Cmd {
	if m.aiSidebarOpen == open {
		return nil
	}
	wasVisible := m.heatmapVisible()
	m.aiSidebarOpen = open
	if !open {
		m.ai.fullscreen = false
		m.setAIFocused(false)
	}
	if open && m.heatmap.open && m.isSmallTerminalForHeatmap() {
		m.clearHeatmapSelection(false)
		m.heatmap.open = false
		m.invalidateHeatmap()
	}
	m.resizeTable()
	m.resizeSparkline()
	if open {
		m.syncAIContext()
		m.syncAIHeader()
	}
	nowVisible := m.heatmapVisible()
	if !wasVisible && nowVisible {
		return m.startHeatmapScan()
	}
	if wasVisible && !nowVisible {
		m.invalidateHeatmap()
	}
	return nil
}

func (m Model) isSmallTerminalForHeatmap() bool {
	if m.width <= 0 || m.height <= 0 {
		return false
	}
	hasSources := m.mode == ModeFiles && len(m.sources) > 0
	hasErr := m.ingestErr != ""
	showBanner := m.diffActive() || m.contextActive() || m.traceActive()
	showSearchBar := !m.diffActive() && !m.waterfallActive() && !m.contextActive() && (m.searchOpen || m.filter.search.Active())
	showExprBar := !m.diffActive() && !m.waterfallActive() && !m.contextActive() && (m.exprOpen || m.filter.expr.Active())
	return !computeScreenLayoutWithOptions(m.width, m.height, true, m.aiSidebarOpen, showBanner, showSearchBar, showExprBar, hasSources, hasErr).showHeatmap
}

func (m Model) heatmapMode() store.HeatmapMode {
	return m.heatmap.mode.Normalize()
}

func (m Model) heatmapResolution() store.HeatmapResolution {
	return m.heatmap.resolution.Normalize()
}

func (m Model) heatmapDesired() bool {
	return m.heatmap.open && !m.waterfallActive() && !m.diffActive()
}

func (m Model) heatmapVisible() bool {
	if !m.heatmapDesired() {
		return false
	}
	if m.width <= 0 || m.height <= 0 {
		return true
	}
	return m.currentLayout().showHeatmap
}

// heatmapCanInteract reports whether the heatmap is visible in the main table
// context (never active when modals, inline inputs, inspector, waterfall,
// context, or diff views own interaction).
func (m Model) heatmapCanInteract() bool {
	return m.heatmapVisible() && !m.waterfallActive() && !m.diffActive() && !m.contextActive()
}

func (m Model) heatmapNow() time.Time {
	if m.store != nil {
		return m.store.Now()
	}
	return m.nowFn()
}

func (m Model) heatmapWindowEnd() time.Time {
	if m.paused && m.heatmap.hasPaused {
		return m.heatmap.pausedEnd
	}
	if m.eof && m.heatmap.hasEOFEnd {
		return m.heatmap.eofEnd
	}
	return m.heatmapNow()
}

func (m *Model) invalidateHeatmap() {
	m.heatmap.gen++
	m.heatmap.pending = false
}

func (m *Model) clearHeatmapSelection(restoreScroll bool) {
	m.heatmap.selectedBucket = -1
	m.heatmap.jumped = false
	m.heatmap.comp.ClearSelection()
	if restoreScroll && m.heatmap.preJumpScroll != nil {
		s := *m.heatmap.preJumpScroll
		m.heatmap.preJumpScroll = nil
		m.table.RestorePosition(s.follow, s.selectedSeq, s.cursor, s.offset)
		m.syncFromStore()
	} else {
		m.heatmap.preJumpScroll = nil
	}
	if m.aiSidebarOpen {
		m.syncAIContext()
	}
}

func (m *Model) closeHeatmap() {
	m.clearHeatmapSelection(false)
	m.heatmap.open = false
	m.invalidateHeatmap()
	m.resizeTable()
}

func (m *Model) scrubHeatmapLeft() {
	if m.heatmap.selectedBucket < 0 {
		m.heatmap.selectedBucket = store.HeatmapBuckets - 1
	} else if m.heatmap.selectedBucket > 0 {
		m.heatmap.selectedBucket--
	}
	m.heatmap.jumped = false
	m.heatmap.comp.SetSelectedBucket(m.heatmap.selectedBucket)
	if m.aiSidebarOpen {
		m.syncAIContext()
	}
}

func (m *Model) scrubHeatmapRight() {
	if m.heatmap.selectedBucket < 0 {
		m.heatmap.selectedBucket = 0
	} else if m.heatmap.selectedBucket < store.HeatmapBuckets-1 {
		m.heatmap.selectedBucket++
	}
	m.heatmap.jumped = false
	m.heatmap.comp.SetSelectedBucket(m.heatmap.selectedBucket)
	if m.aiSidebarOpen {
		m.syncAIContext()
	}
}

func (m *Model) selectHeatmapBucket(idx int) {
	if idx < 0 {
		idx = 0
	}
	if idx >= store.HeatmapBuckets {
		idx = store.HeatmapBuckets - 1
	}
	m.heatmap.selectedBucket = idx
	m.heatmap.jumped = false
	m.heatmap.comp.SetSelectedBucket(idx)
	if m.aiSidebarOpen {
		m.syncAIContext()
	}
}

func (m *Model) applyHeatmapResult(snap store.HeatmapSnapshot) {
	prev := m.heatmap.comp.Snapshot()
	if m.heatmap.selectedBucket >= 0 &&
		!m.paused &&
		prev.EffectiveResolution() == store.HeatmapResolution60s &&
		snap.EffectiveResolution() == store.HeatmapResolution60s &&
		prev.WindowEndUnix > 0 &&
		snap.WindowEndUnix > prev.WindowEndUnix {
		delta := snap.WindowEndUnix - prev.WindowEndUnix
		nextIdx := m.heatmap.selectedBucket - int(delta)
		if nextIdx < 0 {
			m.clearHeatmapSelection(false)
		} else {
			m.heatmap.selectedBucket = nextIdx
			m.heatmap.comp.SetSelectedBucket(nextIdx)
		}
	}
	m.heatmap.pending = false
	m.heatmap.comp.SetSnapshot(snap)
	if m.aiSidebarOpen && m.heatmap.selectedBucket >= 0 {
		m.syncAIContext()
	}
}

func (m *Model) jumpToSelectedHeatmapBucket() tea.Cmd {
	if !m.heatmapCanInteract() || m.heatmap.selectedBucket < 0 {
		return nil
	}
	snap := m.heatmap.comp.Snapshot()
	start, end, ok := snap.BucketRange(m.heatmap.selectedBucket)
	if !ok {
		return m.setTimedNotice("Selected heatmap bucket has no timestamp")
	}

	res := snap.EffectiveResolution()
	loc := m.TimeZone().Location()
	tsFmt := "15:04:05"
	if res == store.HeatmapResolution60m {
		tsFmt = "15:04"
	}
	tsLabel := start.In(loc).Format(tsFmt)

	var (
		idx   int
		seq   uint64
		count int
		found bool
	)

	switch {
	case m.traceActive():
		idx, seq, count, found = findFirstInHeatmapBucketSlice(m.trace.filtered, res, start, end)

	case m.store == nil:
		found = false

	case m.filterActive():
		if m.filter.pending && !m.filter.hasCachedSeqs {
			return m.setTimedNotice("Filtering in progress...")
		}
		var upper uint64
		if m.paused {
			if m.pausedAtSeq == 0 {
				return m.setTimedNotice(fmt.Sprintf("No entries in bucket %s", tsLabel))
			}
			upper = m.pausedAtSeq
		}
		liveSeqs := filterSeqBounds(m.filter.seqs, m.stats.OldestSeq, upper)
		idx, seq, count, found = m.store.FindFirstInHeatmapBucketSeqs(liveSeqs, res, start, end)

	default:
		var maxSeq uint64
		if m.paused {
			if m.pausedAtSeq == 0 {
				return m.setTimedNotice(fmt.Sprintf("No entries in bucket %s", tsLabel))
			}
			maxSeq = m.pausedAtSeq
		}
		idx, seq, count, found = m.store.FindFirstInHeatmapBucket(res, start, end, maxSeq)
	}

	if !found {
		return m.setTimedNotice(fmt.Sprintf("No entries in bucket %s", tsLabel))
	}

	if m.heatmap.preJumpScroll == nil {
		saved := m.captureScroll()
		m.heatmap.preJumpScroll = &saved
	}
	m.table.JumpTo(idx, seq)
	m.heatmap.jumped = true
	m.syncFromStore()

	word := "entries"
	if count == 1 {
		word = "entry"
	}
	return m.setTimedNotice(fmt.Sprintf("Jumped to %s (%d %s; esc to restore)", tsLabel, count, word))
}

func findFirstInHeatmapBucketSlice(
	entries []store.StoredEntry,
	res store.HeatmapResolution,
	start, end time.Time,
) (idx int, seq uint64, count int, found bool) {
	idx = -1
	for i := range entries {
		if store.EntryInHeatmapBucket(entries[i], res, start, end) {
			if !found {
				idx = i
				seq = entries[i].Seq
				found = true
			}
			count++
		}
	}
	return idx, seq, count, found
}

func (m *Model) toggleHeatmap() tea.Cmd {
	if m.waterfallActive() {
		return m.setTimedNotice("Heatmap is hidden in waterfall view")
	}
	if m.diffActive() {
		return m.setTimedNotice("Heatmap is hidden in diff view")
	}

	m.heatmap.open = !m.heatmap.open
	if !m.heatmap.open {
		m.clearHeatmapSelection(false)
		m.resizeTable()
		m.invalidateHeatmap()
		return nil
	}
	if m.aiSidebarOpen && m.isSmallTerminalForHeatmap() {
		m.aiSidebarOpen = false
		m.setAIFocused(false)
	}
	m.resizeTable()
	m.resizeSparkline()
	if !m.heatmapVisible() {
		m.invalidateHeatmap()
		return m.setTimedNotice("Heatmap auto-hidden: needs >= 80 cols and >= 12 table rows")
	}
	return m.startHeatmapScan()
}

func (m *Model) toggleHeatmapMode() tea.Cmd {
	if m.waterfallActive() {
		return m.setTimedNotice("Heatmap is hidden in waterfall view")
	}
	if m.diffActive() {
		return m.setTimedNotice("Heatmap is hidden in diff view")
	}

	if m.heatmapMode() == store.HeatmapModeSeverity {
		m.heatmap.mode = store.HeatmapModeService
	} else {
		m.heatmap.mode = store.HeatmapModeSeverity
	}
	if !m.heatmap.open {
		m.heatmap.open = true
		if m.aiSidebarOpen && m.isSmallTerminalForHeatmap() {
			m.aiSidebarOpen = false
		}
		m.resizeTable()
		if !m.heatmapVisible() {
			m.invalidateHeatmap()
			return m.setTimedNotice("Heatmap auto-hidden: needs >= 80 cols and >= 12 table rows")
		}
	}
	return m.startHeatmapScan()
}

func (m *Model) toggleHeatmapResolution() tea.Cmd {
	if m.waterfallActive() {
		return m.setTimedNotice("Heatmap is hidden in waterfall view")
	}
	if m.diffActive() {
		return m.setTimedNotice("Heatmap is hidden in diff view")
	}

	if m.heatmapResolution() == store.HeatmapResolution60s {
		m.heatmap.resolution = store.HeatmapResolution60m
	} else {
		m.heatmap.resolution = store.HeatmapResolution60s
	}
	m.clearHeatmapSelection(false)
	if !m.heatmap.open {
		m.heatmap.open = true
		if m.aiSidebarOpen && m.isSmallTerminalForHeatmap() {
			m.aiSidebarOpen = false
		}
		m.resizeTable()
		if !m.heatmapVisible() {
			m.invalidateHeatmap()
			return m.setTimedNotice("Heatmap auto-hidden: needs >= 80 cols and >= 12 table rows")
		}
	}
	return m.startHeatmapScan()
}

func (m *Model) startHeatmapScan() tea.Cmd {
	if !m.heatmapVisible() || m.quitting {
		m.invalidateHeatmap()
		return nil
	}

	m.heatmap.gen++
	gen := m.heatmap.gen
	mode := m.heatmapMode()
	res := m.heatmapResolution()
	fallbackEnd := m.heatmapWindowEnd()
	scanCfg := store.HeatmapConfig{
		Mode:       mode,
		Resolution: res,
		WindowEnd:  fallbackEnd,
	}
	if res == store.HeatmapResolution60m {
		// Auto-anchor to the newest log timestamp in the filtered visible sequence.
		scanCfg.WindowEnd = time.Time{}
	}
	m.heatmap.comp.SetPaused(m.paused)

	if m.contextActive() {
		entries := make([]store.StoredEntry, len(m.context.entries))
		copy(entries, m.context.entries)
		m.heatmap.pending = true
		return heatmapScanEntriesCmd(m.ctx, entries, scanCfg, fallbackEnd, gen)
	}

	if m.traceActive() {
		entries := make([]store.StoredEntry, len(m.trace.filtered))
		copy(entries, m.trace.filtered)
		m.heatmap.pending = true
		return heatmapScanEntriesCmd(m.ctx, entries, scanCfg, fallbackEnd, gen)
	}

	if m.store == nil {
		m.heatmap.pending = false
		emptyCfg := store.HeatmapConfig{Mode: mode, Resolution: res, WindowEnd: fallbackEnd}
		m.heatmap.comp.SetSnapshot(store.NewHeatmapSnapshotWithConfig(emptyCfg))
		return nil
	}

	if m.paused && m.pausedAtSeq == 0 {
		m.heatmap.pending = true
		return heatmapScanEntriesCmd(m.ctx, nil, scanCfg, fallbackEnd, gen)
	}

	if m.filterActive() {
		if !m.filter.pending && m.filter.hasCachedSeqs {
			var upper uint64
			if m.paused {
				upper = m.pausedAtSeq
			}
			liveSeqs := filterSeqBounds(m.filter.seqs, m.stats.OldestSeq, upper)
			copied := make([]uint64, len(liveSeqs))
			copy(copied, liveSeqs)
			m.heatmap.pending = true
			return heatmapScanSeqsCmd(m.ctx, m.store, copied, scanCfg, fallbackEnd, gen)
		}
		m.heatmap.pending = true
		return heatmapScanStoreCmd(m.ctx, m.store, m.activeFilterMatcher(), m.paused, m.pausedAtSeq, scanCfg, fallbackEnd, gen)
	}

	m.heatmap.pending = true
	return heatmapScanStoreCmd(m.ctx, m.store, nil, m.paused, m.pausedAtSeq, scanCfg, fallbackEnd, gen)
}

func finalizeScannedSnapshot(snap store.HeatmapSnapshot, cfg store.HeatmapConfig, fallbackEnd time.Time) store.HeatmapSnapshot {
	if snap.WindowEndUnix == 0 && !fallbackEnd.IsZero() {
		empty := store.NewHeatmapSnapshotWithConfig(store.HeatmapConfig{
			Mode:       cfg.Mode,
			Resolution: cfg.Resolution,
			WindowEnd:  fallbackEnd,
		})
		snap.WindowEndUnix = empty.WindowEndUnix
	}
	return snap
}

func batchCmds(a, b tea.Cmd) tea.Cmd {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return tea.Batch(a, b)
}

func heatmapScanEntriesCmd(
	ctx context.Context,
	entries []store.StoredEntry,
	cfg store.HeatmapConfig,
	fallbackEnd time.Time,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		acc := store.NewHeatmapAccumulatorWithConfig(cfg)
		for start := 0; start < len(entries); start += filterScanChunkSize {
			if ctx.Err() != nil {
				return nil
			}
			end := start + filterScanChunkSize
			if end > len(entries) {
				end = len(entries)
			}
			acc.AddSlice(entries[start:end])
		}
		return HeatmapResultMsg{
			Gen:      gen,
			Snapshot: finalizeScannedSnapshot(acc.Snapshot(), cfg, fallbackEnd),
		}
	}
}

func heatmapScanSeqsCmd(
	ctx context.Context,
	st *store.Store,
	seqs []uint64,
	cfg store.HeatmapConfig,
	fallbackEnd time.Time,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		acc := store.NewHeatmapAccumulatorWithConfig(cfg)
		for start := 0; start < len(seqs); start += filterScanChunkSize {
			if ctx.Err() != nil {
				return nil
			}
			end := start + filterScanChunkSize
			if end > len(seqs) {
				end = len(seqs)
			}
			chunkSeqs := seqs[start:end]
			_, fetched := st.SnapshotSeqs(func(store.Stats) []uint64 {
				return chunkSeqs
			})
			acc.AddSlice(fetched)
		}
		return HeatmapResultMsg{
			Gen:      gen,
			Snapshot: finalizeScannedSnapshot(acc.Snapshot(), cfg, fallbackEnd),
		}
	}
}

func heatmapScanStoreCmd(
	ctx context.Context,
	st *store.Store,
	matcher filter.Matcher,
	paused bool,
	pausedAtSeq uint64,
	cfg store.HeatmapConfig,
	fallbackEnd time.Time,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		acc := store.NewHeatmapAccumulatorWithConfig(cfg)
		if paused && pausedAtSeq == 0 {
			return HeatmapResultMsg{Gen: gen, Snapshot: finalizeScannedSnapshot(acc.Snapshot(), cfg, fallbackEnd)}
		}

		initial := st.Stats()
		scanEnd := initial.NewestSeq
		if paused && pausedAtSeq < scanEnd {
			scanEnd = pausedAtSeq
		}
		if scanEnd == 0 || initial.LiveEntries == 0 || initial.OldestSeq > scanEnd {
			return HeatmapResultMsg{Gen: gen, Snapshot: finalizeScannedSnapshot(acc.Snapshot(), cfg, fallbackEnd)}
		}

		afterSeq := uint64(0)
		lastSeq := uint64(0)
		for {
			if ctx.Err() != nil {
				return nil
			}
			chunk, _ := st.Since(afterSeq, filterScanChunkSize)
			if len(chunk) == 0 {
				break
			}
			done := false
			for i := range chunk {
				e := chunk[i]
				if e.Seq > scanEnd {
					done = true
					break
				}
				if matcher == nil || matcher.MatchEntry(e.Entry) {
					acc.Add(e)
				}
				lastSeq = e.Seq
			}
			if done || lastSeq >= scanEnd {
				break
			}
			afterSeq = lastSeq
		}

		return HeatmapResultMsg{
			Gen:      gen,
			Snapshot: finalizeScannedSnapshot(acc.Snapshot(), cfg, fallbackEnd),
		}
	}
}
