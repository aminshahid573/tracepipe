package ui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/ui/components/heatmap"
)

// HeatmapResultMsg delivers a computed 60-second receive-time severity heatmap
// snapshot for generation Gen.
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
	open      bool
	comp      heatmap.Model
	gen       uint64
	pending   bool
	pausedEnd time.Time
	hasPaused bool
	eofEnd    time.Time
	hasEOFEnd bool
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

// HeatmapAutoHidden reports whether the heatmap is toggled open in a table
// view but automatically hidden due to small terminal dimensions (< 120x32 or
// fewer than 12 remaining table rows).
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

func (m *Model) toggleHeatmap() tea.Cmd {
	if m.waterfallActive() {
		return m.setTimedNotice("Heatmap is hidden in waterfall view")
	}
	if m.diffActive() {
		return m.setTimedNotice("Heatmap is hidden in diff view")
	}

	m.heatmap.open = !m.heatmap.open
	m.resizeTable()
	if !m.heatmap.open {
		m.invalidateHeatmap()
		return nil
	}
	if !m.heatmapVisible() {
		m.invalidateHeatmap()
		return m.setTimedNotice("Heatmap auto-hidden on small terminal (requires >= 120x32)")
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
	windowEnd := m.heatmapWindowEnd()
	m.heatmap.comp.SetPaused(m.paused)

	if m.contextActive() {
		entries := make([]store.StoredEntry, len(m.context.entries))
		copy(entries, m.context.entries)
		m.heatmap.pending = true
		return heatmapScanEntriesCmd(m.ctx, entries, windowEnd, gen)
	}

	if m.traceActive() {
		entries := make([]store.StoredEntry, len(m.trace.filtered))
		copy(entries, m.trace.filtered)
		m.heatmap.pending = true
		return heatmapScanEntriesCmd(m.ctx, entries, windowEnd, gen)
	}

	if m.store == nil {
		m.heatmap.pending = false
		m.heatmap.comp.SetSnapshot(store.NewHeatmapSnapshot(windowEnd))
		return nil
	}

	if m.paused && m.pausedAtSeq == 0 {
		m.heatmap.pending = true
		return heatmapScanEntriesCmd(m.ctx, nil, windowEnd, gen)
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
			return heatmapScanSeqsCmd(m.ctx, m.store, copied, windowEnd, gen)
		}
		m.heatmap.pending = true
		return heatmapScanStoreCmd(m.ctx, m.store, m.activeFilterMatcher(), m.paused, m.pausedAtSeq, windowEnd, gen)
	}

	m.heatmap.pending = true
	return heatmapScanStoreCmd(m.ctx, m.store, nil, m.paused, m.pausedAtSeq, windowEnd, gen)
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
	windowEnd time.Time,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		acc := store.NewHeatmapAccumulator(windowEnd)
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
			Snapshot: acc.Snapshot(),
		}
	}
}

func heatmapScanSeqsCmd(
	ctx context.Context,
	st *store.Store,
	seqs []uint64,
	windowEnd time.Time,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		acc := store.NewHeatmapAccumulator(windowEnd)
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
			Snapshot: acc.Snapshot(),
		}
	}
}

func heatmapScanStoreCmd(
	ctx context.Context,
	st *store.Store,
	matcher filter.Matcher,
	paused bool,
	pausedAtSeq uint64,
	windowEnd time.Time,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		acc := store.NewHeatmapAccumulator(windowEnd)
		if paused && pausedAtSeq == 0 {
			return HeatmapResultMsg{Gen: gen, Snapshot: acc.Snapshot()}
		}

		initial := st.Stats()
		scanEnd := initial.NewestSeq
		if paused && pausedAtSeq < scanEnd {
			scanEnd = pausedAtSeq
		}
		if scanEnd == 0 || initial.LiveEntries == 0 || initial.OldestSeq > scanEnd {
			return HeatmapResultMsg{Gen: gen, Snapshot: acc.Snapshot()}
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
			Snapshot: acc.Snapshot(),
		}
	}
}
