package ui

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/heatmap"
)

// drainHeatmapAndFilterCmds executes FilterResultMsg and HeatmapResultMsg
// commands synchronously (including nested tea.BatchMsg) without running timer
// commands like BatchTickMsg or NoticeClearMsg.
func runHeatmapCmds(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	var dispatch func(tea.Cmd)
	dispatch = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if msg == nil {
			return
		}
		switch v := msg.(type) {
		case tea.BatchMsg:
			for _, sub := range v {
				dispatch(sub)
			}
		case FilterResultMsg, HeatmapResultMsg:
			next, follow := m.Update(v)
			m = next.(Model)
			if follow != nil {
				dispatch(follow)
			}
		}
	}
	dispatch(cmd)
	return m
}

func toggleHeatmapViaPalette(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	return runPaletteQuery(m, "Toggle Heatmap")
}

func newHeatmapTestStoreAndModel(t *testing.T, maxEntries int, maxBytes int64, overrides ...func(*Config)) (Model, *store.Store, *atomic.Int64, time.Time) {
	t.Helper()
	t.Setenv("NO_COLOR", "")

	var nowUnix atomic.Int64
	base := time.Date(2026, 12, 28, 14, 0, 0, 0, time.UTC)
	nowUnix.Store(base.Unix())

	st := store.New(store.Config{
		MaxEntries: maxEntries,
		MaxBytes:   maxBytes,
		Now:        func() time.Time { return time.Unix(nowUnix.Load(), 0).UTC() },
	})

	cfg := Config{
		Ctx:               context.Background(),
		Store:             st,
		Mode:              ModeStdin,
		BatchInterval:     time.Millisecond,
		SparklineInterval: 5 * time.Millisecond,
	}
	for _, fn := range overrides {
		fn(&cfg)
	}
	m := NewModel(cfg)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	return next.(Model), st, &nowUnix, base
}

func TestModelHeatmapHTogglePaletteAndKeyRouting(t *testing.T) {
	m, st, nowUnix, base := newHeatmapTestStoreAndModel(t, 100, 0, func(c *Config) {
		c.TimeZone = "utc"
	})
	longMsg := strings.Repeat("x", 220)
	st.AppendBatch([]parser.Entry{
		{
			Time:        base,
			HasTime:     true,
			Level:       parser.LevelInfo,
			Service:     "api",
			TraceID:     "tr-1",
			SpanID:      "sp-1",
			Duration:    30 * time.Millisecond,
			HasDuration: true,
			Message:     "hello",
			Raw:         fmt.Sprintf(`{"time":"2026-12-28T14:00:00Z","level":"INFO","service":"api","trace_id":"tr-1","msg":"%s"}`, longMsg),
		},
		{
			Time:        base.Add(2 * time.Second),
			HasTime:     true,
			Level:       parser.LevelError,
			Service:     "pay",
			TraceID:     "tr-2",
			SpanID:      "sp-2",
			Duration:    90 * time.Millisecond,
			HasDuration: true,
			Message:     "boom",
			Raw:         fmt.Sprintf(`{"time":"2026-12-28T14:00:02Z","level":"ERROR","service":"pay","trace_id":"tr-2","msg":"%s"}`, longMsg),
		},
	})
	nowUnix.Store(base.Add(2 * time.Second).Unix())
	m.syncFromStore()

	// Closed by default.
	if m.HeatmapOpen() || m.HeatmapVisible() {
		t.Fatal("heatmap should start closed")
	}

	// Uppercase 'H' must NOT toggle heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'H', Text: "H"})
	if m.HeatmapOpen() {
		t.Fatal("uppercase H must not toggle heatmap")
	}

	// Verify command palette lists "Toggle Heatmap" with shortcut "h".
	m = openPalette(m)
	found := false
	for i := 0; i < m.CommandPalette().VisibleCount(); i++ {
		c, _ := m.CommandPalette().VisibleCommand(i)
		if c.ID == paletteCmdToggleHeatmap && c.Name == "Toggle Heatmap" && c.Shortcut == "h" {
			found = true
			break
		}
	}
	if !found {
		t.Fatal(`command palette missing "Toggle Heatmap" with shortcut "h"`)
	}
	// Typing 'h' inside command palette filters input and must NOT toggle heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if !m.CommandPaletteOpen() || m.HeatmapOpen() || m.CommandPalette().Query() != "h" {
		t.Fatalf("h in command palette: palOpen=%v hmOpen=%v query=%q",
			m.CommandPaletteOpen(), m.HeatmapOpen(), m.CommandPalette().Query())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// Footer shows "h heatmap" in main table (180 cols).
	if foot := ingest.StripControl(m.renderFooter(178)); !strings.Contains(foot, "h heatmap") {
		t.Errorf("main table footer missing 'h heatmap': %q", foot)
	}

	// Main table 'h' toggles heatmap open (single action, does NOT scrub).
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if !m.HeatmapOpen() || !m.HeatmapVisible() || m.Heatmap().SelectedBucket() != -1 {
		t.Fatalf("after h open: open=%v vis=%v bucket=%d", m.HeatmapOpen(), m.HeatmapVisible(), m.Heatmap().SelectedBucket())
	}
	m = runHeatmapCmds(t, m, cmd)
	if m.Heatmap().Snapshot().Total != 2 {
		t.Fatalf("total = %d, want 2", m.Heatmap().Snapshot().Total)
	}

	// Open heatmap footer advertises arrow scrubbing and h toggle.
	if foot := ingest.StripControl(m.renderFooter(178)); !strings.Contains(foot, "←/→ scrub") || !strings.Contains(foot, "h heatmap") {
		t.Errorf("open heatmap footer missing expected hints: %q", foot)
	}

	// Arrow scrubbing works; 'l' does NOT scrub; '←' does NOT toggle heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.Heatmap().SelectedBucket() != -1 {
		t.Fatalf("'l' must not scrub heatmap, got bucket %d", m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if !m.HeatmapOpen() || m.Heatmap().SelectedBucket() != 59 {
		t.Fatalf("left arrow scrub: open=%v bucket=%d, want true/59", m.HeatmapOpen(), m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.Heatmap().SelectedBucket() != 58 {
		t.Fatalf("second left arrow scrub = %d, want 58", m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if !m.HeatmapOpen() || m.Heatmap().SelectedBucket() != 59 {
		t.Fatalf("right arrow scrub: open=%v bucket=%d, want true/59", m.HeatmapOpen(), m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.Heatmap().SelectedBucket() != 59 {
		t.Fatalf("'l' with active bucket must not scrub, got %d", m.Heatmap().SelectedBucket())
	}

	// Main table 'h' while bucket 59 is selected handles ToggleHeatmap ONCE (closes heatmap, no scrub side effect).
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || m.HeatmapVisible() || m.Heatmap().SelectedBucket() != -1 || cmd != nil {
		t.Fatalf("after h close: open=%v vis=%v bucket=%d cmd=%v",
			m.HeatmapOpen(), m.HeatmapVisible(), m.Heatmap().SelectedBucket(), cmd != nil)
	}

	// ctrl+p -> "Toggle Heatmap" still toggles open and closed.
	m, cmd = toggleHeatmapViaPalette(t, m)
	if !m.HeatmapOpen() || !m.HeatmapVisible() {
		t.Fatalf("palette toggle open: open=%v vis=%v", m.HeatmapOpen(), m.HeatmapVisible())
	}
	m = runHeatmapCmds(t, m, cmd)

	// Inspector raw view key-routing assertion (with heatmap OPEN):
	// h/l MUST scroll inspector horizontally exactly once and NEVER toggle heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("enter should open inspector when no bucket is selected")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'r', Text: "r"}) // switch to Raw mode
	if m.Inspector().HorizOffset() != 0 {
		t.Fatalf("initial inspector HorizOffset = %d, want 0", m.Inspector().HorizOffset())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'l', Text: "l"})
	afterL := m.Inspector().HorizOffset()
	if afterL <= 0 || !m.HeatmapOpen() || m.Heatmap().SelectedBucket() != -1 {
		t.Fatalf("inspector raw 'l': hOff=%d hmOpen=%v bucket=%d", afterL, m.HeatmapOpen(), m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	afterH := m.Inspector().HorizOffset()
	if afterH != 0 || !m.HeatmapOpen() || !m.HeatmapVisible() || !m.InspectorOpen() {
		t.Fatalf("inspector raw 'h' (heatmap open): hOff=%d hmOpen=%v hmVis=%v inspOpen=%v",
			afterH, m.HeatmapOpen(), m.HeatmapVisible(), m.InspectorOpen())
	}
	// Close inspector, close heatmap, reopen inspector raw: 'h'/'l' still must NOT open heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() {
		t.Fatal("h should close heatmap back in main table")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'r', Text: "r"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.Inspector().HorizOffset() <= 0 || m.HeatmapOpen() {
		t.Fatalf("inspector raw 'l' (heatmap closed): hOff=%d hmOpen=%v", m.Inspector().HorizOffset(), m.HeatmapOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.Inspector().HorizOffset() != 0 || m.HeatmapOpen() {
		t.Fatalf("inspector raw 'h' (heatmap closed): hOff=%d hmOpen=%v", m.Inspector().HorizOffset(), m.HeatmapOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// Modal, inline input, context, waterfall, and diff views must NEVER toggle heatmap on 'h'.
	// 1. Inline search ('/')
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || m.SearchQuery() != "h" {
		t.Fatalf("h in search: hmOpen=%v query=%q", m.HeatmapOpen(), m.SearchQuery())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// 2. Inline filter expr ('f')
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || m.exprInput.Value() != "h" {
		t.Fatalf("h in filter expr: hmOpen=%v val=%q", m.HeatmapOpen(), m.exprInput.Value())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// 3. Help modal ('?')
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || !m.HelpOpen() {
		t.Fatalf("h in help modal: hmOpen=%v helpOpen=%v", m.HeatmapOpen(), m.HelpOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// 4. Context view ('c')
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'c', Text: "c"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || !m.ContextActive() {
		t.Fatalf("h in context view: hmOpen=%v ctx=%v", m.HeatmapOpen(), m.ContextActive())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// 5. Waterfall view ('w')
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || !m.WaterfallActive() {
		t.Fatalf("h in waterfall view: hmOpen=%v wf=%v", m.HeatmapOpen(), m.WaterfallActive())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// 6. Diff view ('m', 'm', 'd')
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'G', Text: "G"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Text: "d"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.HeatmapOpen() || !m.DiffActive() {
		t.Fatalf("h in diff view: hmOpen=%v diff=%v", m.HeatmapOpen(), m.DiffActive())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
}

func TestModelHeatmapLiveIngestShiftPauseAndEmptyPauseFreeze(t *testing.T) {
	m, st, nowUnix, base := newHeatmapTestStoreAndModel(t, 200, 0)

	// Open heatmap while empty and pause immediately (pausedAtSeq == 0).
	var cmd tea.Cmd
	m, cmd = toggleHeatmapViaPalette(t, m)
	m = runHeatmapCmds(t, m, cmd)

	next, pCmd := m.Update(spaceKeyMsg())
	m = runHeatmapCmds(t, next.(Model), pCmd)
	if !m.Paused() {
		t.Fatal("expected Paused() == true")
	}

	// Ingest entries while paused at seq 0 -> must NOT leak into heatmap!
	st.Append(parser.Entry{Level: parser.LevelError, Service: "pay", Message: "paused-zero-leak"})
	next, uCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.Heatmap().Snapshot().Total != 0 {
		t.Fatalf("paused-at-0 heatmap leaked %d entries", m.Heatmap().Snapshot().Total)
	}
	_ = uCmd

	// Unpause -> immediately catches up and counts the error at bucket 59 (now).
	next, unpCmd := m.Update(spaceKeyMsg())
	m = runHeatmapCmds(t, next.(Model), unpCmd)
	if m.Paused() {
		t.Fatal("expected Paused() == false")
	}
	snap := m.Heatmap().Snapshot()
	if snap.Rows[store.HeatmapRowError].Counts[59] != 1 {
		t.Fatalf("after unpause ERR[59] = %d, want 1", snap.Rows[store.HeatmapRowError].Counts[59])
	}

	// Advance clock by 10s, ingest 2 WRN entries, fire BatchTickMsg -> old ERR shifts left to 49, new WRN at 59.
	nowUnix.Store(base.Add(10 * time.Second).Unix())
	st.AppendBatch([]parser.Entry{
		{Level: parser.LevelWarn, Service: "auth", Message: "w1"},
		{Level: parser.LevelWarn, Service: "auth", Message: "w2"},
	})
	m.batchPending = true
	m.batchGen++
	next, batchCmd := m.Update(BatchTickMsg{Gen: m.batchGen})
	m = runHeatmapCmds(t, next.(Model), batchCmd)
	snap = m.Heatmap().Snapshot()
	if snap.Rows[store.HeatmapRowError].Counts[49] != 1 || snap.Rows[store.HeatmapRowError].Counts[59] != 0 {
		t.Fatalf("t+10s ERR did not shift left: b[49]=%d b[59]=%d",
			snap.Rows[store.HeatmapRowError].Counts[49], snap.Rows[store.HeatmapRowError].Counts[59])
	}
	if snap.Rows[store.HeatmapRowWarn].Counts[59] != 2 {
		t.Fatalf("t+10s WRN[59] = %d, want 2", snap.Rows[store.HeatmapRowWarn].Counts[59])
	}

	// Pause at t+10s: freeze immediately! Advance clock by 20s and ingest 5 DBG entries.
	next, pCmd = m.Update(spaceKeyMsg())
	m = runHeatmapCmds(t, next.(Model), pCmd)
	frozenSnap := m.Heatmap().Snapshot()

	nowUnix.Store(base.Add(30 * time.Second).Unix())
	for i := 0; i < 5; i++ {
		st.Append(parser.Entry{Level: parser.LevelDebug, Service: "api", Message: "while-paused"})
	}
	m.batchPending = true
	m.batchGen++
	next, _ = m.Update(BatchTickMsg{Gen: m.batchGen})
	m = next.(Model)
	// Also fire an idle SparklineTickMsg while paused: must NOT shift columns!
	m.batchPending = false
	m.sparklineGen++
	next, _ = m.Update(SparklineTickMsg{Gen: m.sparklineGen})
	m = next.(Model)

	if m.Heatmap().Snapshot() != frozenSnap {
		t.Fatalf("paused heatmap mutated or shifted: got %+v, want %+v", m.Heatmap().Snapshot(), frozenSnap)
	}
	if !m.Heatmap().Paused() {
		t.Fatal("expected heatmap component Paused() == true while paused")
	}

	// Unpause at t+30s -> now shifts forward and includes the 5 DBG entries at bucket 59.
	next, unpCmd = m.Update(spaceKeyMsg())
	m = runHeatmapCmds(t, next.(Model), unpCmd)
	snap = m.Heatmap().Snapshot()
	if snap.Rows[store.HeatmapRowDebug].Counts[59] != 5 {
		t.Fatalf("after resume DBG[59] = %d, want 5", snap.Rows[store.HeatmapRowDebug].Counts[59])
	}
	if snap.Rows[store.HeatmapRowError].Counts[29] != 1 {
		t.Fatalf("after resume ERR[29] = %d, want 1", snap.Rows[store.HeatmapRowError].Counts[29])
	}
}

func TestModelHeatmapReflectsFiltersSearchServiceExprAndTraceView(t *testing.T) {
	m, st, _, base := newHeatmapTestStoreAndModel(t, 200, 0)
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelDebug, Service: "auth", TraceID: "tr-1", Message: "token debug"},
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-1", Message: "checkout start"},
		{Time: base, HasTime: true, Level: parser.LevelWarn, Service: "orders", TraceID: "tr-1", Message: "slow query"},
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "payment", TraceID: "tr-1", Message: "payment failed"},
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "auth", TraceID: "tr-2", Message: "auth timeout"},
	})
	m.syncFromStore()

	var cmd tea.Cmd
	m, cmd = toggleHeatmapViaPalette(t, m)
	m = runHeatmapCmds(t, m, cmd)

	// Unfiltered: 2 ERR, 1 WRN, 1 INF, 1 DBG.
	snap := m.Heatmap().Snapshot()
	if snap.Total != 5 || snap.Rows[store.HeatmapRowError].Total != 2 || snap.Rows[store.HeatmapRowWarn].Total != 1 ||
		snap.Rows[store.HeatmapRowInfo].Total != 1 || snap.Rows[store.HeatmapRowDebug].Total != 1 {
		t.Fatalf("unfiltered counts wrong: total=%d ERR=%d WRN=%d INF=%d DBG=%d",
			snap.Total,
			snap.Rows[store.HeatmapRowError].Total,
			snap.Rows[store.HeatmapRowWarn].Total,
			snap.Rows[store.HeatmapRowInfo].Total,
			snap.Rows[store.HeatmapRowDebug].Total)
	}

	// 1. Errors-only ('e'): only 2 ERR remain, all other rows 0.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.Total != 2 || snap.Rows[store.HeatmapRowError].Total != 2 || snap.Rows[store.HeatmapRowInfo].Total != 0 {
		t.Fatalf("errors-only counts = total:%d ERR:%d INF:%d, want 2/2/0",
			snap.Total, snap.Rows[store.HeatmapRowError].Total, snap.Rows[store.HeatmapRowInfo].Total)
	}
	// Clear filters with esc -> restores all 5.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if m.Heatmap().Snapshot().Total != 5 {
		t.Fatalf("after esc clear total = %d, want 5", m.Heatmap().Snapshot().Total)
	}

	// 2. Service filter via service picker (select "auth": 1 DBG + 1 ERR).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	// "All services" (0), "api" (1), "auth" (2).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.Total != 2 || snap.Rows[store.HeatmapRowDebug].Total != 1 || snap.Rows[store.HeatmapRowError].Total != 1 {
		t.Fatalf("service:auth counts = total:%d DBG:%d ERR:%d, want 2/1/1",
			snap.Total, snap.Rows[store.HeatmapRowDebug].Total, snap.Rows[store.HeatmapRowError].Total)
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)

	// 3. Plain search ("payment"): only 1 ERR matches.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "payment" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.Total != 1 || snap.Rows[store.HeatmapRowError].Total != 1 {
		t.Fatalf("search 'payment' counts = total:%d ERR:%d, want 1/1",
			snap.Total, snap.Rows[store.HeatmapRowError].Total)
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)

	// 4. Structured filter expression ("level:warn"): only 1 WRN matches.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
	for _, r := range "level:warn" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.Total != 1 || snap.Rows[store.HeatmapRowWarn].Total != 1 {
		t.Fatalf("expr 'level:warn' counts = total:%d WRN:%d, want 1/1",
			snap.Total, snap.Rows[store.HeatmapRowWarn].Total)
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)

	// 5. Trace pivot ('t') on row 0 (tr-1): 4 entries (1 each of DBG, INF, WRN, ERR; excludes tr-2's ERR).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if !m.TraceActive() || snap.Total != 4 || snap.Rows[store.HeatmapRowError].Total != 1 {
		t.Fatalf("trace tr-1 counts = total:%d ERR:%d, want 4/1",
			snap.Total, snap.Rows[store.HeatmapRowError].Total)
	}
}

func TestModelHeatmapBoundedRingEvictionCountAndBytes(t *testing.T) {
	t.Run("eviction by entry count", func(t *testing.T) {
		m, st, _, _ := newHeatmapTestStoreAndModel(t, 5, 0)
		for i := 0; i < 3; i++ {
			st.Append(parser.Entry{Level: parser.LevelError, Service: "pay", Message: "err"})
		}
		m.syncFromStore()

		var cmd tea.Cmd
		m, cmd = toggleHeatmapViaPalette(t, m)
		m = runHeatmapCmds(t, m, cmd)
		if m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total != 3 {
			t.Fatalf("initial ERR = %d, want 3", m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total)
		}

		// Append 5 INFO entries -> evicts all 3 ERR entries from the 5-entry ring!
		for i := 0; i < 5; i++ {
			st.Append(parser.Entry{Level: parser.LevelInfo, Service: "api", Message: "info"})
		}
		m.batchPending = true
		m.batchGen++
		next, bCmd := m.Update(BatchTickMsg{Gen: m.batchGen})
		m = runHeatmapCmds(t, next.(Model), bCmd)

		snap := m.Heatmap().Snapshot()
		if snap.Rows[store.HeatmapRowError].Total != 0 {
			t.Fatalf("evicted ERR entries must drop to 0, got %d", snap.Rows[store.HeatmapRowError].Total)
		}
		if snap.Rows[store.HeatmapRowInfo].Total != 5 {
			t.Fatalf("live INF entries = %d, want 5", snap.Rows[store.HeatmapRowInfo].Total)
		}
	})

	t.Run("eviction by byte cap", func(t *testing.T) {
		// Small byte cap (~2 KB) so pushing large payloads evicts earlier errors.
		m, st, _, _ := newHeatmapTestStoreAndModel(t, 100, 2048)
		st.Append(parser.Entry{Level: parser.LevelError, Service: "pay", Message: strings.Repeat("E", 600)})
		m.syncFromStore()

		var cmd tea.Cmd
		m, cmd = toggleHeatmapViaPalette(t, m)
		m = runHeatmapCmds(t, m, cmd)
		if m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total != 1 {
			t.Fatalf("initial ERR = %d, want 1", m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total)
		}

		// Push 3 large WARN entries (~1 KB each) to evict the ERR by bytes.
		for i := 0; i < 3; i++ {
			st.Append(parser.Entry{Level: parser.LevelWarn, Service: "api", Message: strings.Repeat("W", 700)})
		}
		m.batchPending = true
		m.batchGen++
		next, bCmd := m.Update(BatchTickMsg{Gen: m.batchGen})
		m = runHeatmapCmds(t, next.(Model), bCmd)

		snap := m.Heatmap().Snapshot()
		if snap.Rows[store.HeatmapRowError].Total != 0 {
			t.Fatalf("byte-evicted ERR must drop to 0, got %d", snap.Rows[store.HeatmapRowError].Total)
		}
		if snap.Rows[store.HeatmapRowWarn].Total == 0 {
			t.Fatal("expected live WARN entries in heatmap after byte eviction")
		}
	})
}

func TestModelHeatmapStaleGenerationDiscard(t *testing.T) {
	m, st, _, base := newHeatmapTestStoreAndModel(t, 100, 0)
	st.Append(parser.Entry{Level: parser.LevelInfo, Service: "api", Message: "first"})
	m.syncFromStore()

	// Dispatch scan #1 (do NOT apply yet).
	var cmd1 tea.Cmd
	m, cmd1 = toggleHeatmapViaPalette(t, m)
	gen1 := m.HeatmapGen()

	// Ingest an error and dispatch scan #2 (higher gen).
	st.Append(parser.Entry{Level: parser.LevelError, Service: "pay", Message: "second"})
	m.batchPending = true
	m.batchGen++
	next, cmd2 := m.Update(BatchTickMsg{Gen: m.batchGen})
	m = next.(Model)
	gen2 := m.HeatmapGen()
	if gen2 <= gen1 {
		t.Fatalf("expected gen2 > gen1, got %d <= %d", gen2, gen1)
	}

	// Apply scan #2 first.
	m = runHeatmapCmds(t, m, cmd2)
	if m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total != 1 || m.Heatmap().Snapshot().Total != 2 {
		t.Fatalf("after gen2 total=%d ERR=%d, want 2/1",
			m.Heatmap().Snapshot().Total, m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total)
	}

	// Now deliver stale scan #1 (and an explicit synthetic stale HeatmapResultMsg): must be discarded!
	m = runHeatmapCmds(t, m, cmd1)
	staleSnap := store.NewHeatmapSnapshot(base)
	staleSnap.Total = 999
	next, _ = m.Update(HeatmapResultMsg{Gen: gen1, Snapshot: staleSnap})
	m = next.(Model)
	if m.Heatmap().Snapshot().Total != 2 || m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total != 1 {
		t.Fatalf("stale generation overwrote current snapshot: total=%d ERR=%d",
			m.Heatmap().Snapshot().Total, m.Heatmap().Snapshot().Rows[store.HeatmapRowError].Total)
	}
}

func TestModelHeatmapSmallTerminalAutoHideAndLayoutAt80x24And180x50(t *testing.T) {
	m, st, _, _ := newHeatmapTestStoreAndModel(t, 100, 0)
	st.Append(parser.Entry{Level: parser.LevelError, Service: "pay", Message: "boom"})
	m.syncFromStore()

	// Open at 180x50: visible, 7-line card, table keeps well over 12 rows.
	var cmd tea.Cmd
	m, cmd = toggleHeatmapViaPalette(t, m)
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapOpen() || !m.HeatmapVisible() || m.HeatmapAutoHidden() {
		t.Fatalf("180x50 state = (open=%v vis=%v autoHide=%v), want true/true/false",
			m.HeatmapOpen(), m.HeatmapVisible(), m.HeatmapAutoHidden())
	}
	lay180 := m.currentLayout()
	if !lay180.showHeatmap || lay180.heatmapHeight != heatmap.CardHeight || lay180.tableHeight < 13 {
		t.Fatalf("180x50 layout = %+v", lay180)
	}
	v180 := m.View()
	lines180 := strings.Split(v180.Content, "\n")
	if len(lines180) != 50 {
		t.Fatalf("180x50 lines = %d, want 50", len(lines180))
	}
	for i, line := range lines180 {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("hm-180x50[%d]", i), line, 180)
	}
	plain180 := ingest.StripControl(v180.Content)
	for _, want := range []string{"ERR", "WRN", "INF", "DBG", "-60s", "-45s", "-30s", "-15s", "now"} {
		if !strings.Contains(plain180, want) {
			t.Errorf("180x50 view missing %q", want)
		}
	}

	// Rows-based small-terminal guard boundaries:
	// Show whenever width >= 80 and table keeps >= 12 visible rows (tableHeight >= 13).
	for _, tc := range []struct {
		w, h        int
		wantVis     bool
		wantSummary bool
	}{
		{79, 30, false, false},  // width < 80
		{80, 24, false, false},  // 11 table rows < 12
		{80, 25, true, false},   // exact minimum: width=80, 12 visible table rows
		{100, 24, false, false}, // 11 table rows < 12
		{100, 30, true, true},   // 17 table rows + Burst Summary
		{120, 32, true, true},   // 19 table rows + Burst Summary
		{140, 34, true, true},   // 21 table rows + Burst Summary
		{180, 50, true, true},   // 37 table rows + Burst Summary
		{200, 50, true, true},   // wide fluid grid + Burst Summary
	} {
		next, rCmd := m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
		m = runHeatmapCmds(t, next.(Model), rCmd)
		if m.HeatmapVisible() != tc.wantVis {
			t.Errorf("%dx%d HeatmapVisible() = %v, want %v", tc.w, tc.h, m.HeatmapVisible(), tc.wantVis)
		}
		if m.HeatmapAutoHidden() != !tc.wantVis {
			t.Errorf("%dx%d HeatmapAutoHidden() = %v, want %v", tc.w, tc.h, m.HeatmapAutoHidden(), !tc.wantVis)
		}
		lay := m.currentLayout()
		if tc.wantVis && lay.tableHeight < 13 {
			t.Errorf("%dx%d tableHeight = %d, want >= 13 (1 header + 12 rows)", tc.w, tc.h, lay.tableHeight)
		}
		if tc.wantVis && m.Heatmap().ShowingSummary() != tc.wantSummary {
			t.Errorf("%dx%d ShowingSummary() = %v, want %v", tc.w, tc.h, m.Heatmap().ShowingSummary(), tc.wantSummary)
		}
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) != tc.h {
			t.Errorf("%dx%d rendered %d lines, want %d", tc.w, tc.h, len(lines), tc.h)
		}
		for i, line := range lines {
			assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("hm-%dx%d[%d]", tc.w, tc.h, i), line, tc.w)
		}
		if tc.wantVis && tc.wantSummary {
			plain := ingest.StripControl(v.Content)
			if !strings.Contains(plain, "now │") {
				t.Errorf("%dx%d heatmap has empty gap between 'now' and Burst Summary divider", tc.w, tc.h)
			}
		}
	}

	// Extra chrome bar (inline search) at 100x25 pushes table below 12 rows -> auto-hides heatmap,
	// and dismissing search restores it.
	next, rCmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 25})
	m = runHeatmapCmds(t, next.(Model), rCmd)
	if !m.HeatmapVisible() || m.currentLayout().tableHeight != 13 {
		t.Fatalf("100x25 pre-search: vis=%v tableHeight=%d, want true/13", m.HeatmapVisible(), m.currentLayout().tableHeight)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	if m.HeatmapVisible() || !m.HeatmapAutoHidden() {
		t.Fatalf("100x25 with search open: vis=%v autoHide=%v, want false/true", m.HeatmapVisible(), m.HeatmapAutoHidden())
	}
	m, rCmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, rCmd)
	if !m.HeatmapVisible() {
		t.Fatal("100x25 after closing search: heatmap should become visible again")
	}

	// Toggling open while on an 80x24 terminal shows rows-based auto-hidden notice and stays safe.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	m, _ = toggleHeatmapViaPalette(t, m) // close
	m, noticeCmd := toggleHeatmapViaPalette(t, m)
	if !m.HeatmapOpen() || m.HeatmapVisible() || !m.HeatmapAutoHidden() || noticeCmd == nil ||
		!strings.Contains(m.Notice(), "80 cols") || !strings.Contains(m.Notice(), "12 table rows") {
		t.Fatalf("80x24 toggle open: open=%v vis=%v autoHide=%v notice=%q",
			m.HeatmapOpen(), m.HeatmapVisible(), m.HeatmapAutoHidden(), m.Notice())
	}
}

func TestModelHeatmapWaterfallAndDiffHideAndRestore(t *testing.T) {
	m, st, _, base := newHeatmapTestStoreAndModel(t, 100, 0)
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-a", SpanID: "sp-1", Duration: 40 * time.Millisecond, HasDuration: true, Message: "a"},
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-b", SpanID: "sp-2", Duration: 80 * time.Millisecond, HasDuration: true, Message: "b"},
	})
	m.syncFromStore()

	// 1. Open heatmap -> enter WATERFALL ('w') -> auto-hidden -> esc back -> restored!
	var cmd tea.Cmd
	m, cmd = toggleHeatmapViaPalette(t, m)
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapVisible() {
		t.Fatal("expected heatmap visible before waterfall")
	}

	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !m.WaterfallActive() || m.HeatmapVisible() || !m.HeatmapOpen() {
		t.Fatalf("in waterfall: wf=%v vis=%v open=%v, want true/false/true",
			m.WaterfallActive(), m.HeatmapVisible(), m.HeatmapOpen())
	}
	if strings.Contains(ingest.StripControl(m.View().Content), "-60s") {
		t.Fatal("heatmap time axis must not render in WATERFALL view")
	}
	// Toggling heatmap inside waterfall shows notice without altering saved open state.
	m, nCmd := toggleHeatmapViaPalette(t, m)
	if nCmd == nil || !m.HeatmapOpen() || m.HeatmapVisible() {
		t.Fatalf("toggle in waterfall: nCmd=%v open=%v vis=%v", nCmd != nil, m.HeatmapOpen(), m.HeatmapVisible())
	}

	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if m.WaterfallActive() || !m.HeatmapVisible() || !m.HeatmapOpen() {
		t.Fatalf("after esc from waterfall: wf=%v vis=%v open=%v, want false/true/true",
			m.WaterfallActive(), m.HeatmapVisible(), m.HeatmapOpen())
	}

	// 2. Mark two traces -> enter DIFF ('d') -> auto-hidden -> esc back -> restored!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'G', Text: "G"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Text: "d"})
	if !m.DiffActive() || m.HeatmapVisible() || !m.HeatmapOpen() {
		t.Fatalf("in diff: diff=%v vis=%v open=%v, want true/false/true",
			m.DiffActive(), m.HeatmapVisible(), m.HeatmapOpen())
	}
	if strings.Contains(ingest.StripControl(m.View().Content), "-60s") {
		t.Fatal("heatmap time axis must not render in DIFF view")
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if m.DiffActive() || !m.HeatmapVisible() || !m.HeatmapOpen() {
		t.Fatalf("after esc from diff: diff=%v vis=%v open=%v, want false/true/true",
			m.DiffActive(), m.HeatmapVisible(), m.HeatmapOpen())
	}

	// 3. When heatmap is CLOSED before entering WATERFALL/DIFF, esc back keeps it CLOSED.
	m, _ = toggleHeatmapViaPalette(t, m)
	if m.HeatmapOpen() {
		t.Fatal("expected heatmap closed")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HeatmapOpen() || m.HeatmapVisible() {
		t.Fatal("closed heatmap must remain closed after WATERFALL esc")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Text: "d"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HeatmapOpen() || m.HeatmapVisible() {
		t.Fatal("closed heatmap must remain closed after DIFF esc")
	}
}

func TestModelHeatmapASCIINoColorTransparentAndNoIOInView(t *testing.T) {
	for _, tc := range []struct {
		name        string
		th          theme.Theme
		ascii       bool
		transparent bool
		noColor     bool
	}{
		{"solid_dark", theme.Default(true), false, false, false},
		{"solid_light", theme.Default(false), false, false, false},
		{"transparent_dark", theme.Default(true), false, true, false},
		{"ascii_dark", theme.Default(true), true, false, false},
		{"nocolor", theme.NoColor(), false, false, true},
		{"nocolor_ascii_transparent", theme.NoColor(), true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m, st, _, _ := newHeatmapTestStoreAndModel(t, 100, 0, func(c *Config) {
				c.Theme = &th
				c.ASCII = tc.ascii
				c.Transparent = tc.transparent
			})
			st.AppendBatch([]parser.Entry{
				{Level: parser.LevelError, Service: "pay", Message: "err"},
				{Level: parser.LevelWarn, Service: "auth", Message: "warn"},
				{Level: parser.LevelInfo, Service: "api", Message: "info"},
				{Level: parser.LevelDebug, Service: "db", Message: "dbg"},
			})
			m.syncFromStore()

			var cmd tea.Cmd
			m, cmd = toggleHeatmapViaPalette(t, m)
			m = runHeatmapCmds(t, m, cmd)

			// View() must be pure/deterministic with zero side effects.
			statsBefore := st.Stats()
			v1 := m.View()
			v2 := m.View()
			if v1.Content != v2.Content {
				t.Fatal("View() is not deterministic")
			}
			if st.Stats() != statsBefore {
				t.Fatal("View() mutated store state")
			}

			lines := strings.Split(v1.Content, "\n")
			if len(lines) != 50 {
				t.Fatalf("rendered %d lines, want 50", len(lines))
			}

			switch {
			case tc.noColor:
				if strings.Contains(v1.Content, "\x1b") {
					t.Fatalf("%s emitted ANSI escapes", tc.name)
				}
			case tc.transparent:
				assertTransparentSurfaceSGR(t, tc.name, m.Theme(), v1.Content)
			default:
				for i, line := range lines {
					assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s[%d]", tc.name, i), line, 180)
				}
			}

			if tc.ascii {
				plain := ingest.StripControl(v1.Content)
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("%s emitted non-ASCII byte 0x%02x", tc.name, plain[i])
					}
				}
			}
		})
	}
}

func TestModelHeatmapPaletteModeAndResolutionSwitching(t *testing.T) {
	m, st, _, base := newHeatmapTestStoreAndModel(t, 200, 0)
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "db err 1"},
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "db err 2"},
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "ok"},
	})
	m.syncFromStore()

	// Verify palette lists mode and resolution commands with no global shortcuts.
	m = openPalette(m)
	var foundMode, foundRes bool
	for i := 0; i < m.CommandPalette().VisibleCount(); i++ {
		c, _ := m.CommandPalette().VisibleCommand(i)
		if c.ID == paletteCmdHeatmapMode && c.Shortcut == "" {
			foundMode = true
		}
		if c.ID == paletteCmdHeatmapResolution && c.Shortcut == "" {
			foundRes = true
		}
	}
	if !foundMode || !foundRes {
		t.Fatalf("palette missing heatmap mode/resolution commands: mode=%v res=%v", foundMode, foundRes)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})

	// Switch to Service mode via palette (opens heatmap automatically).
	var cmd tea.Cmd
	m, cmd = runPaletteQuery(m, "Switch to Service")
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapOpen() || !m.HeatmapVisible() {
		t.Fatal("switching mode should open heatmap")
	}
	snap := m.Heatmap().Snapshot()
	if snap.EffectiveMode() != store.HeatmapModeService || snap.ServiceRowCount != 2 || snap.ServiceRows[0].Label != "postgres" {
		t.Fatalf("service mode snapshot = (mode=%q cnt=%d top=%q)",
			snap.EffectiveMode(), snap.ServiceRowCount, snap.ServiceRows[0].Label)
	}

	// Switch to 60m log-time resolution via palette.
	m, cmd = runPaletteQuery(m, "Switch to 60m")
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.EffectiveResolution() != store.HeatmapResolution60m || snap.Total != 3 {
		t.Fatalf("60m snapshot = (res=%q total=%d), want (60m, 3)", snap.EffectiveResolution(), snap.Total)
	}
	plain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"60m", "-60m", "postgres", "PEAK 3/m", "BURST postgres (2)", "explain burst"} {
		if !strings.Contains(plain, want) {
			t.Errorf("60m service view missing %q", want)
		}
	}

	// Switch back to Severity and 60s via palette.
	m, cmd = runPaletteQuery(m, "Switch to Severity")
	m = runHeatmapCmds(t, m, cmd)
	m, cmd = runPaletteQuery(m, "Switch to 60s")
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.EffectiveMode() != store.HeatmapModeSeverity || snap.EffectiveResolution() != store.HeatmapResolution60s {
		t.Fatalf("restored mode/res = (%q, %q), want (severity, 60s)", snap.EffectiveMode(), snap.EffectiveResolution())
	}
}

func TestModelHeatmap60mLogTimeFilterPauseEOFEvictionAndStaleGen(t *testing.T) {
	m, st, nowUnix, _ := newHeatmapTestStoreAndModel(t, 6, 0)
	// Historical log timestamps from 2 days earlier (proving log time, not receive time!).
	logBase := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{Time: logBase, HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "err-a"},
		{Time: logBase.Add(15 * time.Minute), HasTime: true, Level: parser.LevelWarn, Service: "payment", Message: "wrn-b"},
		{Time: logBase.Add(30 * time.Minute), HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "inf-c"},
	})
	m.syncFromStore()

	// Switch to 60m + service mode.
	var cmd tea.Cmd
	m, cmd = runPaletteQuery(m, "Switch to 60m")
	m = runHeatmapCmds(t, m, cmd)
	m, cmd = runPaletteQuery(m, "Switch to Service")
	m = runHeatmapCmds(t, m, cmd)

	snap := m.Heatmap().Snapshot()
	if snap.Total != 3 || !snap.WindowEnd().Equal(logBase.Add(30*time.Minute)) {
		t.Fatalf("60m historical snapshot = (total=%d end=%v)", snap.Total, snap.WindowEnd())
	}
	if snap.ServiceRows[0].Label != "postgres" || snap.BurstService != "postgres" {
		t.Fatalf("60m top service = (%q, burst=%q), want postgres", snap.ServiceRows[0].Label, snap.BurstService)
	}

	// Filter to errors only ('e'): only postgres error remains.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runHeatmapCmds(t, m, cmd)
	snap = m.Heatmap().Snapshot()
	if snap.Total != 1 || snap.ServiceRowCount != 1 || snap.ServiceRows[0].Label != "postgres" {
		t.Fatalf("60m filtered ERR snapshot = (total=%d svcCnt=%d)", snap.Total, snap.ServiceRowCount)
	}
	// Clear filter with esc -> all 3 return while heatmap stays open.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapOpen() || m.Heatmap().Snapshot().Total != 3 {
		t.Fatalf("after esc filter clear: open=%v total=%d", m.HeatmapOpen(), m.Heatmap().Snapshot().Total)
	}

	// Pause: ingesting newer log-time entries must NOT update frozen 60m heatmap.
	next, pCmd := m.Update(spaceKeyMsg())
	m = runHeatmapCmds(t, next.(Model), pCmd)
	frozenSnap := m.Heatmap().Snapshot()
	nowUnix.Add(5)
	st.Append(parser.Entry{Time: logBase.Add(45 * time.Minute), HasTime: true, Level: parser.LevelError, Service: "auth", Message: "paused-err"})
	m.batchPending = true
	m.batchGen++
	next, _ = m.Update(BatchTickMsg{Gen: m.batchGen})
	m = next.(Model)
	if m.Heatmap().Snapshot() != frozenSnap {
		t.Fatal("paused 60m heatmap mutated while paused")
	}

	// Resume: picks up auth error at +45m and keeps generation guard accurate.
	next, unpCmd := m.Update(spaceKeyMsg())
	m = runHeatmapCmds(t, next.(Model), unpCmd)
	if m.Heatmap().Snapshot().Total != 4 {
		t.Fatalf("resumed 60m total = %d, want 4", m.Heatmap().Snapshot().Total)
	}

	// Bounded-ring eviction (MaxEntries=6): push 6 INFO entries to evict postgres & auth errors!
	for i := 0; i < 6; i++ {
		st.Append(parser.Entry{Time: logBase.Add(time.Duration(46+i) * time.Minute), HasTime: true, Level: parser.LevelInfo, Service: "gateway", Message: "evict"})
	}
	genBefore := m.HeatmapGen()
	m.batchPending = true
	m.batchGen++
	next, bCmd := m.Update(BatchTickMsg{Gen: m.batchGen})
	m = runHeatmapCmds(t, next.(Model), bCmd)
	snap = m.Heatmap().Snapshot()
	if snap.Rows[store.HeatmapRowError].Total != 0 || snap.BurstService != "gateway" {
		t.Fatalf("evicted 60m errors still present or wrong burst: err=%d burst=%q",
			snap.Rows[store.HeatmapRowError].Total, snap.BurstService)
	}

	// Stale generation discard.
	next, _ = m.Update(HeatmapResultMsg{Gen: genBefore, Snapshot: frozenSnap})
	m = next.(Model)
	if m.Heatmap().Snapshot().BurstService != "gateway" {
		t.Fatal("stale HeatmapResultMsg overwrote current 60m snapshot")
	}

	// EOF freeze keeps 60m snapshot intact.
	next, eofCmd := m.Update(IngestDoneMsg{})
	m = runHeatmapCmds(t, next.(Model), eofCmd)
	if !m.EOF() || m.Heatmap().Snapshot().Total != 6 {
		t.Fatalf("after EOF: eof=%v total=%d", m.EOF(), m.Heatmap().Snapshot().Total)
	}
}

func TestModelHeatmapBurstSummaryAndAISidebarOpenFlag(t *testing.T) {
	m, st, _, base := newHeatmapTestStoreAndModel(t, 100, 0)
	if m.AISidebarOpen() {
		t.Fatal("AISidebarOpen() must default to false")
	}
	st.Append(parser.Entry{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "boom"})
	m.syncFromStore()

	// Open heatmap at 180x50 -> Burst Summary visible.
	var cmd tea.Cmd
	m, cmd = toggleHeatmapViaPalette(t, m)
	m = runHeatmapCmds(t, m, cmd)
	if !m.Heatmap().ShowingSummary() {
		t.Fatal("expected Burst Summary visible when AI sidebar is closed")
	}
	plain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"PEAK 1/s", "BURST postgres (1)", "explain burst"} {
		if !strings.Contains(plain, want) {
			t.Errorf("180x50 heatmap missing Burst Summary %q", want)
		}
	}

	// Set AI sidebar open on wide terminal -> heatmap stays visible, Burst Summary hidden!
	if aiCmd := m.SetAISidebarOpen(true); aiCmd != nil {
		m = runHeatmapCmds(t, m, aiCmd)
	}
	if !m.AISidebarOpen() || !m.HeatmapVisible() || !m.Heatmap().HideSummary() || m.Heatmap().ShowingSummary() {
		t.Fatalf("wide AI-open state: ai=%v vis=%v hide=%v show=%v",
			m.AISidebarOpen(), m.HeatmapVisible(), m.Heatmap().HideSummary(), m.Heatmap().ShowingSummary())
	}
	aiPlain := ingest.StripControl(m.View().Content)
	if strings.Contains(aiPlain, "explain burst") || strings.Contains(aiPlain, "BURST postgres") {
		t.Fatal("Burst Summary must be hidden when AI sidebar is open")
	}

	// Closing AI sidebar restores Burst Summary immediately.
	m.SetAISidebarOpen(false)
	if !m.Heatmap().ShowingSummary() {
		t.Fatal("expected Burst Summary restored when AI sidebar closes")
	}

	// Small terminal guard (rows-based: 80x24 leaves only 11 table rows < 12):
	// opening AI auto-hides heatmap, and opening heatmap auto-hides AI.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	m.SetAISidebarOpen(true)
	if !m.AISidebarOpen() || m.HeatmapOpen() {
		t.Fatalf("small terminal AI open: ai=%v hmOpen=%v, want true/false", m.AISidebarOpen(), m.HeatmapOpen())
	}
	m, _ = toggleHeatmapViaPalette(t, m)
	if m.AISidebarOpen() || !m.HeatmapOpen() || m.HeatmapVisible() {
		t.Fatalf("small terminal heatmap open: ai=%v hmOpen=%v hmVis=%v, want false/true/false",
			m.AISidebarOpen(), m.HeatmapOpen(), m.HeatmapVisible())
	}
}

func TestModelHeatmapScrubEnterJumpEscRestoreMouseAndModalYield(t *testing.T) {
	m, st, nowUnix, base := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
		c.TimeZone = "utc"
	})

	// Seed 3 distinct 1-second buckets:
	//   t+0s  (bucket 49 at end=t+10s): 2 INFO entries (seq 1, 2)
	//   t+5s  (bucket 54 at end=t+10s): 2 ERROR + 1 WARN entries (seq 3, 4, 5)
	//   t+10s (bucket 59 at end=t+10s): 1 INFO entry (seq 6)
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "first-0"},
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "second-0"},
	})
	nowUnix.Store(base.Add(5 * time.Second).Unix())
	eBucket5 := st.Append(parser.Entry{Time: base.Add(5 * time.Second), HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "burst-first"})
	st.Append(parser.Entry{Time: base.Add(5 * time.Second), HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "burst-second"})
	st.Append(parser.Entry{Time: base.Add(5 * time.Second), HasTime: true, Level: parser.LevelWarn, Service: "payment", Message: "burst-warn"})
	nowUnix.Store(base.Add(10 * time.Second).Unix())
	eLast := st.Append(parser.Entry{Time: base.Add(10 * time.Second), HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "tail"})
	m.syncFromStore()

	// Closed heatmap: existing enter/esc/left/right behavior completely unchanged.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.Heatmap().SelectedBucket() != -1 {
		t.Fatal("left key must do nothing when heatmap is closed")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("enter must open inspector when heatmap is closed")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.InspectorOpen() {
		t.Fatal("esc must close inspector")
	}

	// Open heatmap -> table is currently in follow mode at eLast (seq 6).
	var cmd tea.Cmd
	m, cmd = toggleHeatmapViaPalette(t, m)
	m = runHeatmapCmds(t, m, cmd)
	if !m.Table().Follow() || m.Table().SelectedSeq() != eLast.Seq {
		t.Fatalf("pre-jump table = (follow=%v seq=%d), want (true, %d)", m.Table().Follow(), m.Table().SelectedSeq(), eLast.Seq)
	}

	// Scrub left from closed selection -> selects bucket 59, then 5x left -> bucket 54 (t+5s: 2 ERR, 1 WRN).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.Heatmap().SelectedBucket() != 59 {
		t.Fatalf("first left = %d, want 59", m.Heatmap().SelectedBucket())
	}
	for i := 0; i < 5; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	}
	if m.Heatmap().SelectedBucket() != 54 {
		t.Fatalf("scrubbed bucket = %d, want 54", m.Heatmap().SelectedBucket())
	}
	viewPlain := ingest.StripControl(m.View().Content)
	wantBadge := "▼ 14:00:05 · 2 ERR · 1 WRN"
	if !strings.Contains(viewPlain, wantBadge) {
		t.Errorf("scrubbed view missing cursor badge %q", wantBadge)
	}

	// Yield check: while inline search ('/') is open, left/right/enter/esc belong to search, NOT heatmap!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.Heatmap().SelectedBucket() != 54 {
		t.Fatal("heatmap scrub must yield to inline search input")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // cancels search, keeps bucket 54 selected!
	if m.SearchOpen() || m.Heatmap().SelectedBucket() != 54 {
		t.Fatalf("esc in search should close search without clearing bucket: search=%v bucket=%d",
			m.SearchOpen(), m.Heatmap().SelectedBucket())
	}

	// Yield check: help modal owns esc and enter while open.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HelpOpen() || m.Heatmap().SelectedBucket() != 54 {
		t.Fatalf("esc in help should close help without clearing bucket: help=%v bucket=%d",
			m.HelpOpen(), m.Heatmap().SelectedBucket())
	}

	// Enter jumps table to eBucket5 (first entry in bucket 54) and saves scroll snapshot!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.InspectorOpen() {
		t.Fatal("first enter on unjumped selected bucket should jump table, not open inspector")
	}
	if m.Table().Follow() || m.Table().SelectedSeq() != eBucket5.Seq {
		t.Fatalf("after enter jump: follow=%v seq=%d, want (false, %d)",
			m.Table().Follow(), m.Table().SelectedSeq(), eBucket5.Seq)
	}
	if !strings.Contains(m.Notice(), "Jumped to 14:00:05 (3 entries") {
		t.Errorf("jump notice = %q, want Jumped to 14:00:05 (3 entries...)", m.Notice())
	}

	// Once jumped to that bucket, pressing enter again opens inspector on the jumped row, and esc closes inspector!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("enter after bucket jump should open inspector on selected row")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.InspectorOpen() || m.Heatmap().SelectedBucket() != 54 {
		t.Fatalf("esc in inspector must close inspector only: insp=%v bucket=%d", m.InspectorOpen(), m.Heatmap().SelectedBucket())
	}

	// First esc clears active bucket selection AND restores pre-jump scroll snapshot (follow=true at eLast)!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.HeatmapOpen() || !m.HeatmapVisible() {
		t.Fatal("first esc must keep heatmap open after clearing bucket selection")
	}
	if m.Heatmap().SelectedBucket() != -1 {
		t.Fatalf("bucket after first esc = %d, want -1", m.Heatmap().SelectedBucket())
	}
	if !m.Table().Follow() || m.Table().SelectedSeq() != eLast.Seq {
		t.Fatalf("after esc restore: follow=%v seq=%d, want (true, %d)",
			m.Table().Follow(), m.Table().SelectedSeq(), eLast.Seq)
	}

	// Mouse click on an empty bucket column (bucket 50) selects it; enter shows empty notice without moving table.
	lay := m.currentLayout()
	// Find X coordinate inside heatmap card that maps to bucket 50.
	clickX := -1
	for x := 0; x < lay.contentW; x++ {
		if b, ok := m.Heatmap().BucketAt(x, 2); ok && b == 50 {
			clickX = lay.marginX + x
			break
		}
	}
	if clickX < 0 {
		t.Fatal("could not locate screen X for bucket 50")
	}
	next, _ := m.Update(tea.MouseClickMsg{X: clickX, Y: lay.heatmapY + 2, Button: tea.MouseLeft})
	m = next.(Model)
	if m.Heatmap().SelectedBucket() != 50 {
		t.Fatalf("mouse click bucket = %d, want 50", m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !strings.Contains(m.Notice(), "No entries in bucket") || !m.Table().Follow() {
		t.Fatalf("empty bucket enter: notice=%q follow=%v", m.Notice(), m.Table().Follow())
	}

	// esc #1 clears mouse-selected bucket; esc #2 closes heatmap!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.HeatmapOpen() || m.Heatmap().SelectedBucket() != -1 {
		t.Fatalf("after esc #1: open=%v bucket=%d, want true/-1", m.HeatmapOpen(), m.Heatmap().SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HeatmapOpen() || m.HeatmapVisible() {
		t.Fatalf("after esc #2: open=%v vis=%v, want false/false", m.HeatmapOpen(), m.HeatmapVisible())
	}
}

func TestModelHeatmap60mAndFilteredBucketJumpWithRestore(t *testing.T) {
	m, st, _, _ := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
		c.TimeZone = "utc"
	})
	logBase := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	st.Append(parser.Entry{Time: logBase, HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "m0"})
	eTarget := st.Append(parser.Entry{Time: logBase.Add(20 * time.Minute), HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "db-boom"})
	st.Append(parser.Entry{Time: logBase.Add(40 * time.Minute), HasTime: true, Level: parser.LevelError, Service: "payment", Message: "pay-boom"})
	m.syncFromStore()

	// Switch to 60m log-time mode and filter to errors-only ('e').
	var cmd tea.Cmd
	m, cmd = runPaletteQuery(m, "Switch to 60m")
	m = runHeatmapCmds(t, m, cmd)
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runHeatmapCmds(t, m, cmd)

	// WindowEnd = 08:40 -> bucket 59 is 08:40, bucket 39 is 08:20 (eTarget).
	m.selectHeatmapBucket(39)
	if !strings.Contains(ingest.StripControl(m.View().Content), "▼ 08:20 · 1 ERR · 0 WRN") {
		t.Fatalf("60m scrub badge missing expected timestamp/counts")
	}

	// Enter jumps within filtered view to eTarget; esc #1 restores filtered scroll; esc #2 clears filter; esc #3 closes heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Table().SelectedSeq() != eTarget.Seq {
		t.Fatalf("60m filtered jump seq = %d, want %d", m.Table().SelectedSeq(), eTarget.Seq)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.Heatmap().SelectedBucket() != -1 || !m.filterActive() || !m.HeatmapOpen() {
		t.Fatalf("esc #1 state = (bucket=%d filter=%v open=%v), want (-1, true, true)",
			m.Heatmap().SelectedBucket(), m.filterActive(), m.HeatmapOpen())
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if m.filterActive() || !m.HeatmapOpen() {
		t.Fatalf("esc #2 state = (filter=%v open=%v), want (false, true)", m.filterActive(), m.HeatmapOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HeatmapOpen() {
		t.Fatal("esc #3 should close heatmap")
	}
}

func TestModelHeatmapM92ASCIINoColorTransparentAndViewSafety(t *testing.T) {
	for _, tc := range []struct {
		name        string
		th          theme.Theme
		ascii       bool
		transparent bool
		noColor     bool
		w, h        int
	}{
		{"solid_dark_200x50", theme.Default(true), false, false, false, 200, 50},
		{"solid_dark_180x50", theme.Default(true), false, false, false, 180, 50},
		{"solid_dark_140x34", theme.Default(true), false, false, false, 140, 34},
		{"solid_light_120x32", theme.Default(false), false, false, false, 120, 32},
		{"solid_dark_100x30", theme.Default(true), false, false, false, 100, 30},
		{"solid_dark_80x24", theme.Default(true), false, false, false, 80, 24},
		{"transparent_dark_180x50", theme.Default(true), false, true, false, 180, 50},
		{"ascii_dark_180x50", theme.Default(true), true, false, false, 180, 50},
		{"nocolor_180x50", theme.NoColor(), false, false, true, 180, 50},
		{"nocolor_ascii_transparent_180x50", theme.NoColor(), true, true, true, 180, 50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m, st, _, base := newHeatmapTestStoreAndModel(t, 100, 0, func(c *Config) {
				c.Theme = &th
				c.ASCII = tc.ascii
				c.Transparent = tc.transparent
				c.TimeZone = "utc"
			})
			st.AppendBatch([]parser.Entry{
				{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", Message: "err"},
				{Time: base, HasTime: true, Level: parser.LevelWarn, Service: "payment", Message: "warn"},
				{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "info"},
			})
			m.syncFromStore()

			var cmd tea.Cmd
			m, cmd = runPaletteQuery(m, "Switch to Service")
			m = runHeatmapCmds(t, m, cmd)
			m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft}) // active scrub hairline + top badge

			next, rCmd := m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = runHeatmapCmds(t, next.(Model), rCmd)

			// View() must be pure/deterministic with zero I/O or store mutation.
			statsBefore := st.Stats()
			v1 := m.View()
			v2 := m.View()
			if v1.Content != v2.Content {
				t.Fatal("View() is not deterministic")
			}
			if st.Stats() != statsBefore {
				t.Fatal("View() mutated store state")
			}

			lines := strings.Split(v1.Content, "\n")
			if len(lines) != tc.h {
				t.Fatalf("rendered %d lines, want %d", len(lines), tc.h)
			}
			switch {
			case tc.noColor:
				if strings.Contains(v1.Content, "\x1b") {
					t.Fatalf("%s emitted ANSI escapes", tc.name)
				}
			case tc.transparent:
				assertTransparentSurfaceSGR(t, tc.name, m.Theme(), v1.Content)
			default:
				for i, line := range lines {
					assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s[%d]", tc.name, i), line, tc.w)
				}
			}
			if tc.ascii {
				plain := ingest.StripControl(v1.Content)
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("%s emitted non-ASCII byte 0x%02x", tc.name, plain[i])
					}
				}
			}
		})
	}
}

func TestModelHeatmapReadOnlyAccessorsDefaultsAndPaletteSwitches(t *testing.T) {
	// Zero-value Model must be safe and report closed defaults.
	var zero Model
	if zero.HeatmapActive() {
		t.Fatal("zero Model HeatmapActive() = true, want false")
	}
	if zero.HeatmapMode() != "severity" {
		t.Fatalf("zero Model HeatmapMode() = %q, want severity", zero.HeatmapMode())
	}
	if zero.HeatmapResolution() != "60s" {
		t.Fatalf("zero Model HeatmapResolution() = %q, want 60s", zero.HeatmapResolution())
	}
	if zero.SelectedBucket() != nil {
		t.Fatalf("zero Model SelectedBucket() = %+v, want nil", zero.SelectedBucket())
	}

	m, st, _, base := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
		c.TimeZone = "utc"
	})
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-a", SpanID: "sp-1", Duration: 25 * time.Millisecond, HasDuration: true, Message: "ok"},
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-b", SpanID: "sp-2", Duration: 75 * time.Millisecond, HasDuration: true, Message: "err"},
	})
	m.syncFromStore()

	// Closed-state defaults.
	if m.HeatmapActive() {
		t.Fatal("closed heatmap must report HeatmapActive() == false")
	}
	if m.HeatmapMode() != "severity" {
		t.Fatalf("closed HeatmapMode() = %q, want severity", m.HeatmapMode())
	}
	if m.HeatmapResolution() != "60s" {
		t.Fatalf("closed HeatmapResolution() = %q, want 60s", m.HeatmapResolution())
	}
	if m.SelectedBucket() != nil {
		t.Fatalf("closed SelectedBucket() = %+v, want nil", m.SelectedBucket())
	}

	// Open heatmap: active, defaults preserved, SelectedBucket still nil before scrub.
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() {
		t.Fatal("open heatmap must report HeatmapActive() == true")
	}
	if m.HeatmapMode() != "severity" || m.HeatmapResolution() != "60s" {
		t.Fatalf("open defaults = (%q, %q), want (severity, 60s)", m.HeatmapMode(), m.HeatmapResolution())
	}
	if m.SelectedBucket() != nil {
		t.Fatalf("unscrubbed SelectedBucket() = %+v, want nil", m.SelectedBucket())
	}

	// Palette switch to Service mode and 60m resolution.
	m, cmd = runPaletteQuery(m, "Switch to Service")
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() || m.HeatmapMode() != "service" || m.HeatmapResolution() != "60s" {
		t.Fatalf("after service switch = (active=%v mode=%q res=%q), want (true, service, 60s)",
			m.HeatmapActive(), m.HeatmapMode(), m.HeatmapResolution())
	}

	m, cmd = runPaletteQuery(m, "Switch to 60m")
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() || m.HeatmapMode() != "service" || m.HeatmapResolution() != "60m" {
		t.Fatalf("after 60m switch = (active=%v mode=%q res=%q), want (true, service, 60m)",
			m.HeatmapActive(), m.HeatmapMode(), m.HeatmapResolution())
	}

	// Switch back to Severity and 60s via palette.
	m, cmd = runPaletteQuery(m, "Switch to Severity")
	m = runHeatmapCmds(t, m, cmd)
	m, cmd = runPaletteQuery(m, "Switch to 60s")
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() || m.HeatmapMode() != "severity" || m.HeatmapResolution() != "60s" {
		t.Fatalf("after restore = (active=%v mode=%q res=%q), want (true, severity, 60s)",
			m.HeatmapActive(), m.HeatmapMode(), m.HeatmapResolution())
	}

	// Select a bucket, then verify WATERFALL, DIFF, and small-terminal auto-hide
	// all report HeatmapActive() == false and SelectedBucket() == nil, and restore on exit.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.SelectedBucket() == nil {
		t.Fatal("expected non-nil SelectedBucket() after scrubbing")
	}

	// WATERFALL hides heatmap (and clears scrub selection); esc restores HeatmapActive().
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("in waterfall: active=%v bucket=%+v, want false/nil", m.HeatmapActive(), m.SelectedBucket())
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("after waterfall esc: active=%v bucket=%+v, want true/nil", m.HeatmapActive(), m.SelectedBucket())
	}

	// DIFF hides heatmap (and clears scrub selection); esc restores HeatmapActive().
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.SelectedBucket() == nil {
		t.Fatal("expected non-nil SelectedBucket() before diff")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'G', Text: "G"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'm', Text: "m"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Text: "d"})
	if m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("in diff: active=%v bucket=%+v, want false/nil", m.HeatmapActive(), m.SelectedBucket())
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("after diff esc: active=%v bucket=%+v, want true/nil", m.HeatmapActive(), m.SelectedBucket())
	}

	// Small terminal (80x24) auto-hides heatmap without clearing selection;
	// resizing back to 180x50 restores both HeatmapActive() and SelectedBucket().
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	if m.SelectedBucket() == nil {
		t.Fatal("expected non-nil SelectedBucket() before small-terminal resize")
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	if m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("at 80x24 auto-hide: active=%v bucket=%+v, want false/nil", m.HeatmapActive(), m.SelectedBucket())
	}
	next, rCmd := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = runHeatmapCmds(t, next.(Model), rCmd)
	if !m.HeatmapActive() || m.SelectedBucket() == nil {
		t.Fatalf("restored at 180x50: active=%v bucket=%+v, want true/non-nil", m.HeatmapActive(), m.SelectedBucket())
	}
}

func TestModelHeatmapSelectedBucketScrubCountsSampleTracesAndEscClear(t *testing.T) {
	m, st, nowUnix, base := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
		c.TimeZone = "utc"
	})

	// Populate bucket t+0s with 5 distinct services (>4 rendered service rows),
	// all 4 severity levels plus LevelUnknown, duplicate trace IDs, and an empty trace ID.
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-1", Message: "db-1"},
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-1", Message: "db-2"},
		{Time: base, HasTime: true, Level: parser.LevelWarn, Service: "payment", TraceID: "tr-2", Message: "pay-1"},
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "orders", TraceID: "tr-3", Message: "ord-1"},
		{Time: base, HasTime: true, Level: parser.LevelDebug, Service: "auth", TraceID: "", Message: "auth-no-trace"},
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "gateway", TraceID: "tr-4", Message: "gw-1"},
		{Time: base, HasTime: true, Level: parser.LevelUnknown, Service: "gateway", TraceID: "tr-5", Message: "raw-gw"},
	})

	// Populate bucket t+10s (now) with 12 distinct trace IDs to verify MaxHeatmapSampleTraceIDs cap.
	nowUnix.Store(base.Add(10 * time.Second).Unix())
	for i := 0; i < 12; i++ {
		st.Append(parser.Entry{
			Time:    base.Add(10 * time.Second),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "api",
			TraceID: fmt.Sprintf("tr-cap-%02d", i),
			Message: "cap-entry",
		})
	}
	m.syncFromStore()

	// Open heatmap at windowEnd = t+10s -> bucket 59 is t+10s, bucket 49 is t+0s, bucket 55 is empty.
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	m = runHeatmapCmds(t, m, cmd)

	// Scrub left once -> bucket 59 (t+10s). Verify cap on SampleTraceIDs.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	bNow := m.SelectedBucket()
	if bNow == nil {
		t.Fatal("SelectedBucket() at bucket 59 is nil")
	}
	if !bNow.Start.Equal(base.Add(10*time.Second)) || !bNow.End.Equal(base.Add(11*time.Second)) {
		t.Fatalf("bucket 59 range = [%v, %v), want [%v, %v)", bNow.Start, bNow.End, base.Add(10*time.Second), base.Add(11*time.Second))
	}
	if !reflect.DeepEqual(bNow.CountsByLevel, map[string]int{"INFO": 12}) {
		t.Fatalf("bucket 59 CountsByLevel = %v, want {INFO:12}", bNow.CountsByLevel)
	}
	if !reflect.DeepEqual(bNow.CountsByService, map[string]int{"api": 12}) {
		t.Fatalf("bucket 59 CountsByService = %v, want {api:12}", bNow.CountsByService)
	}
	if len(bNow.SampleTraceIDs) != MaxHeatmapSampleTraceIDs {
		t.Fatalf("bucket 59 SampleTraceIDs len = %d, want %d", len(bNow.SampleTraceIDs), MaxHeatmapSampleTraceIDs)
	}
	if bNow.SampleTraceIDs[0] != "tr-cap-00" || bNow.SampleTraceIDs[MaxHeatmapSampleTraceIDs-1] != "tr-cap-09" {
		t.Fatalf("bucket 59 SampleTraceIDs = %v", bNow.SampleTraceIDs)
	}

	// Scrub 10 more steps left -> bucket 49 (t+0s).
	for i := 0; i < 10; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
	}
	bBurst := m.SelectedBucket()
	if bBurst == nil {
		t.Fatal("SelectedBucket() at bucket 49 is nil")
	}
	if !bBurst.Start.Equal(base) || !bBurst.End.Equal(base.Add(time.Second)) {
		t.Fatalf("bucket 49 range = [%v, %v), want [%v, %v)", bBurst.Start, bBurst.End, base, base.Add(time.Second))
	}
	wantLevels := map[string]int{"ERROR": 2, "WARN": 1, "INFO": 2, "DEBUG": 1}
	if !reflect.DeepEqual(bBurst.CountsByLevel, wantLevels) {
		t.Fatalf("bucket 49 CountsByLevel = %v, want %v", bBurst.CountsByLevel, wantLevels)
	}
	wantServices := map[string]int{"postgres": 2, "payment": 1, "orders": 1, "auth": 1, "gateway": 2}
	if !reflect.DeepEqual(bBurst.CountsByService, wantServices) {
		t.Fatalf("bucket 49 CountsByService = %v, want %v", bBurst.CountsByService, wantServices)
	}
	wantTraces := []string{"tr-1", "tr-2", "tr-3", "tr-4", "tr-5"}
	if !reflect.DeepEqual(bBurst.SampleTraceIDs, wantTraces) {
		t.Fatalf("bucket 49 SampleTraceIDs = %v, want %v", bBurst.SampleTraceIDs, wantTraces)
	}

	// Scrub to an empty bucket (bucket 55): non-nil struct with valid range and empty counts/traces.
	m.selectHeatmapBucket(55)
	bEmpty := m.SelectedBucket()
	if bEmpty == nil {
		t.Fatal("empty selected bucket should return non-nil *HeatmapBucket")
	}
	if !bEmpty.Start.Equal(base.Add(6*time.Second)) || !bEmpty.End.Equal(base.Add(7*time.Second)) {
		t.Fatalf("bucket 55 range = [%v, %v)", bEmpty.Start, bEmpty.End)
	}
	if len(bEmpty.CountsByLevel) != 0 || len(bEmpty.CountsByService) != 0 || len(bEmpty.SampleTraceIDs) != 0 {
		t.Fatalf("empty bucket counts/traces not empty: %+v", bEmpty)
	}

	// First esc clears selection while keeping heatmap active; second esc closes heatmap.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("after esc #1: active=%v bucket=%+v, want true/nil", m.HeatmapActive(), m.SelectedBucket())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HeatmapActive() || m.SelectedBucket() != nil {
		t.Fatalf("after esc #2: active=%v bucket=%+v, want false/nil", m.HeatmapActive(), m.SelectedBucket())
	}
}

func TestModelHeatmapSelectedBucket60mLogTimeResolution(t *testing.T) {
	m, st, _, _ := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
		c.TimeZone = "utc"
	})
	logBase := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{Time: logBase.Add(15 * time.Second), HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-m0-a", Message: "m0-1"},
		{Time: logBase.Add(45 * time.Second), HasTime: true, Level: parser.LevelWarn, Service: "payment", TraceID: "tr-m0-b", Message: "m0-2"},
		{Time: logBase.Add(20*time.Minute + 5*time.Second), HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-m20", Message: "m20"},
	})
	m.syncFromStore()

	// Switch to 60m log-time mode (anchors WindowEnd to 10:20 -> bucket 59 is 10:20, bucket 39 is 10:00).
	var cmd tea.Cmd
	m, cmd = runPaletteQuery(m, "Switch to 60m")
	m = runHeatmapCmds(t, m, cmd)
	if !m.HeatmapActive() || m.HeatmapResolution() != "60m" {
		t.Fatalf("60m state = (active=%v res=%q), want (true, 60m)", m.HeatmapActive(), m.HeatmapResolution())
	}

	m.selectHeatmapBucket(39)
	b := m.SelectedBucket()
	if b == nil {
		t.Fatal("60m bucket 39 SelectedBucket() is nil")
	}
	if !b.Start.Equal(logBase) || !b.End.Equal(logBase.Add(time.Minute)) {
		t.Fatalf("60m bucket 39 range = [%v, %v), want [%v, %v)", b.Start, b.End, logBase, logBase.Add(time.Minute))
	}
	if !reflect.DeepEqual(b.CountsByLevel, map[string]int{"ERROR": 1, "WARN": 1}) {
		t.Fatalf("60m bucket 39 CountsByLevel = %v", b.CountsByLevel)
	}
	if !reflect.DeepEqual(b.CountsByService, map[string]int{"postgres": 1, "payment": 1}) {
		t.Fatalf("60m bucket 39 CountsByService = %v", b.CountsByService)
	}
	if !reflect.DeepEqual(b.SampleTraceIDs, []string{"tr-m0-a", "tr-m0-b"}) {
		t.Fatalf("60m bucket 39 SampleTraceIDs = %v", b.SampleTraceIDs)
	}
}

func TestModelHeatmapSelectedBucketFiltersTracePauseAndEvictionAccuracy(t *testing.T) {
	t.Run("active filters and trace pivot", func(t *testing.T) {
		m, st, _, base := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
			c.TimeZone = "utc"
		})
		st.AppendBatch([]parser.Entry{
			{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-1", Message: "db timeout"},
			{Time: base, HasTime: true, Level: parser.LevelError, Service: "payment", TraceID: "tr-2", Message: "card declined"},
			{Time: base, HasTime: true, Level: parser.LevelWarn, Service: "payment", TraceID: "tr-2", Message: "retry slow"},
			{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-1", Message: "checkout start"},
		})
		m.syncFromStore()

		var cmd tea.Cmd
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
		m = runHeatmapCmds(t, m, cmd)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft}) // bucket 59

		// Unfiltered baseline.
		b := m.SelectedBucket()
		if b == nil || !reflect.DeepEqual(b.CountsByLevel, map[string]int{"ERROR": 2, "WARN": 1, "INFO": 1}) {
			t.Fatalf("unfiltered SelectedBucket = %+v", b)
		}

		// Errors-only ('e'): only postgres + payment errors remain.
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
		m = runHeatmapCmds(t, m, cmd)
		b = m.SelectedBucket()
		if b == nil ||
			!reflect.DeepEqual(b.CountsByLevel, map[string]int{"ERROR": 2}) ||
			!reflect.DeepEqual(b.CountsByService, map[string]int{"postgres": 1, "payment": 1}) ||
			!reflect.DeepEqual(b.SampleTraceIDs, []string{"tr-1", "tr-2"}) {
			t.Fatalf("errors-only SelectedBucket = %+v", b)
		}

		// Clear errors-only, then apply structured expr `service:payment` and verify cached + pending fallback.
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // clears bucket selection
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runHeatmapCmds(t, m, cmd)

		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'f', Text: "f"})
		for _, r := range "service:payment" {
			m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
		}
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
		// Before draining FilterResultMsg (pending fallback path), SelectedBucket still stays filter-accurate!
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
		bPending := m.SelectedBucket()
		if bPending == nil ||
			!reflect.DeepEqual(bPending.CountsByLevel, map[string]int{"ERROR": 1, "WARN": 1}) ||
			!reflect.DeepEqual(bPending.CountsByService, map[string]int{"payment": 2}) ||
			!reflect.DeepEqual(bPending.SampleTraceIDs, []string{"tr-2"}) {
			t.Fatalf("pending-filter SelectedBucket = %+v", bPending)
		}
		// After FilterResultMsg resolves (cached seqs path), counts match identically.
		m = runHeatmapCmds(t, m, cmd)
		bCached := m.SelectedBucket()
		if bCached == nil ||
			!reflect.DeepEqual(bCached.CountsByLevel, map[string]int{"ERROR": 1, "WARN": 1}) ||
			!reflect.DeepEqual(bCached.CountsByService, map[string]int{"payment": 2}) ||
			!reflect.DeepEqual(bCached.SampleTraceIDs, []string{"tr-2"}) {
			t.Fatalf("cached-filter SelectedBucket = %+v", bCached)
		}

		// Clear selection & filter, then pivot to trace tr-1 ('t').
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runHeatmapCmds(t, m, cmd)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
		m = runHeatmapCmds(t, m, cmd)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})
		bTrace := m.SelectedBucket()
		if bTrace == nil ||
			!reflect.DeepEqual(bTrace.CountsByLevel, map[string]int{"ERROR": 1, "INFO": 1}) ||
			!reflect.DeepEqual(bTrace.CountsByService, map[string]int{"postgres": 1, "api": 1}) ||
			!reflect.DeepEqual(bTrace.SampleTraceIDs, []string{"tr-1"}) {
			t.Fatalf("trace-pivot SelectedBucket = %+v", bTrace)
		}
	})

	t.Run("pause freeze and pause at empty", func(t *testing.T) {
		m, st, _, base := newHeatmapTestStoreAndModel(t, 200, 0, func(c *Config) {
			c.TimeZone = "utc"
		})
		// Open heatmap on empty store, pause immediately (pausedAtSeq == 0), scrub bucket 59.
		var cmd tea.Cmd
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
		m = runHeatmapCmds(t, m, cmd)
		next, pCmd := m.Update(spaceKeyMsg())
		m = runHeatmapCmds(t, next.(Model), pCmd)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})

		// Ingest while paused at empty -> must not leak into SelectedBucket().
		st.Append(parser.Entry{Time: base, HasTime: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-leak", Message: "paused-zero"})
		bEmpty := m.SelectedBucket()
		if bEmpty == nil || len(bEmpty.CountsByLevel) != 0 || len(bEmpty.CountsByService) != 0 || len(bEmpty.SampleTraceIDs) != 0 {
			t.Fatalf("paused-at-empty SelectedBucket leaked data: %+v", bEmpty)
		}

		// Unpause -> picks up tr-leak; pause again -> subsequent entries do not leak.
		next, unpCmd := m.Update(spaceKeyMsg())
		m = runHeatmapCmds(t, next.(Model), unpCmd)
		bLive := m.SelectedBucket()
		if bLive == nil || !reflect.DeepEqual(bLive.CountsByLevel, map[string]int{"ERROR": 1}) ||
			!reflect.DeepEqual(bLive.SampleTraceIDs, []string{"tr-leak"}) {
			t.Fatalf("unpaused SelectedBucket = %+v", bLive)
		}

		next, pCmd = m.Update(spaceKeyMsg())
		m = runHeatmapCmds(t, next.(Model), pCmd)
		st.Append(parser.Entry{Time: base, HasTime: true, Level: parser.LevelWarn, Service: "auth", TraceID: "tr-post-pause", Message: "should-freeze"})
		bFrozen := m.SelectedBucket()
		if bFrozen == nil ||
			!reflect.DeepEqual(bFrozen.CountsByLevel, map[string]int{"ERROR": 1}) ||
			!reflect.DeepEqual(bFrozen.CountsByService, map[string]int{"pay": 1}) ||
			!reflect.DeepEqual(bFrozen.SampleTraceIDs, []string{"tr-leak"}) {
			t.Fatalf("frozen paused SelectedBucket leaked post-pause entry: %+v", bFrozen)
		}
	})

	t.Run("bounded-ring eviction by count and bytes", func(t *testing.T) {
		// Eviction by entry count (MaxEntries=4).
		m, st, _, base := newHeatmapTestStoreAndModel(t, 4, 0, func(c *Config) {
			c.TimeZone = "utc"
		})
		st.AppendBatch([]parser.Entry{
			{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-evict-1", Message: "e1"},
			{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-evict-2", Message: "e2"},
		})
		m.syncFromStore()

		var cmd tea.Cmd
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
		m = runHeatmapCmds(t, m, cmd)
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft}) // bucket 59
		b := m.SelectedBucket()
		if b == nil || b.CountsByLevel["ERROR"] != 2 || b.CountsByService["postgres"] != 2 {
			t.Fatalf("pre-eviction SelectedBucket = %+v", b)
		}

		// Push 4 INFO entries -> evicts both ERROR entries.
		for i := 0; i < 4; i++ {
			st.Append(parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-live", Message: "ok"})
		}
		m.batchPending = true
		m.batchGen++
		next, bCmd := m.Update(BatchTickMsg{Gen: m.batchGen})
		m = runHeatmapCmds(t, next.(Model), bCmd)

		b = m.SelectedBucket()
		if b == nil ||
			!reflect.DeepEqual(b.CountsByLevel, map[string]int{"INFO": 4}) ||
			!reflect.DeepEqual(b.CountsByService, map[string]int{"api": 4}) ||
			!reflect.DeepEqual(b.SampleTraceIDs, []string{"tr-live"}) {
			t.Fatalf("post-count-eviction SelectedBucket = %+v", b)
		}

		// Eviction by byte cap (MaxBytes=2048).
		mb, stb, _, baseb := newHeatmapTestStoreAndModel(t, 100, 2048, func(c *Config) {
			c.TimeZone = "utc"
		})
		stb.Append(parser.Entry{Time: baseb, HasTime: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-byte-old", Message: strings.Repeat("E", 600)})
		mb.syncFromStore()
		mb, cmd = pressKey(mb, tea.KeyPressMsg{Code: 'h', Text: "h"})
		mb = runHeatmapCmds(t, mb, cmd)
		mb, _ = pressKey(mb, tea.KeyPressMsg{Code: tea.KeyLeft})

		for i := 0; i < 3; i++ {
			stb.Append(parser.Entry{Time: baseb, HasTime: true, Level: parser.LevelWarn, Service: "gateway", TraceID: "tr-byte-new", Message: strings.Repeat("W", 700)})
		}
		mb.batchPending = true
		mb.batchGen++
		next, bCmd = mb.Update(BatchTickMsg{Gen: mb.batchGen})
		mb = runHeatmapCmds(t, next.(Model), bCmd)

		bb := mb.SelectedBucket()
		if bb == nil || bb.CountsByLevel["ERROR"] != 0 || bb.CountsByLevel["WARN"] == 0 ||
			bb.CountsByService["pay"] != 0 || bb.CountsByService["gateway"] == 0 ||
			!reflect.DeepEqual(bb.SampleTraceIDs, []string{"tr-byte-new"}) {
			t.Fatalf("post-byte-eviction SelectedBucket = %+v", bb)
		}
	})
}

func TestModelHeatmapSelectedBucketDefensiveCopyIsolation(t *testing.T) {
	m, st, _, base := newHeatmapTestStoreAndModel(t, 100, 0, func(c *Config) {
		c.TimeZone = "utc"
	})
	st.AppendBatch([]parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelError, Service: "postgres", TraceID: "tr-orig-1", Message: "err"},
		{Time: base, HasTime: true, Level: parser.LevelWarn, Service: "payment", TraceID: "tr-orig-2", Message: "warn"},
	})
	m.syncFromStore()

	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'h', Text: "h"})
	m = runHeatmapCmds(t, m, cmd)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyLeft})

	snapBefore := m.Heatmap().Snapshot()
	b1 := m.SelectedBucket()
	if b1 == nil {
		t.Fatal("b1 is nil")
	}

	// Mutate every field, map, and slice element of b1 aggressively.
	b1.Start = time.Time{}
	b1.End = time.Time{}
	b1.CountsByLevel["ERROR"] = 999
	b1.CountsByLevel["INJECTED"] = 42
	delete(b1.CountsByLevel, "WARN")
	b1.CountsByService["postgres"] = 999
	b1.CountsByService["evil"] = 7
	delete(b1.CountsByService, "payment")
	b1.SampleTraceIDs[0] = "mutated-trace"
	b1.SampleTraceIDs = append(b1.SampleTraceIDs, "extra-trace")

	// Subsequent call must be completely isolated and match original state.
	b2 := m.SelectedBucket()
	if b2 == nil {
		t.Fatal("b2 is nil")
	}
	if !b2.Start.Equal(base) || !b2.End.Equal(base.Add(time.Second)) {
		t.Fatalf("b2 range mutated: [%v, %v)", b2.Start, b2.End)
	}
	if !reflect.DeepEqual(b2.CountsByLevel, map[string]int{"ERROR": 1, "WARN": 1}) {
		t.Fatalf("b2 CountsByLevel mutated: %v", b2.CountsByLevel)
	}
	if !reflect.DeepEqual(b2.CountsByService, map[string]int{"postgres": 1, "payment": 1}) {
		t.Fatalf("b2 CountsByService mutated: %v", b2.CountsByService)
	}
	if !reflect.DeepEqual(b2.SampleTraceIDs, []string{"tr-orig-1", "tr-orig-2"}) {
		t.Fatalf("b2 SampleTraceIDs mutated: %v", b2.SampleTraceIDs)
	}
	if m.Heatmap().Snapshot() != snapBefore {
		t.Fatal("SelectedBucket() or caller mutations altered Model heatmap snapshot")
	}
}
