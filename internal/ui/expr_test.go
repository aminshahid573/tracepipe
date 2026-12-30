package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func appendExprFixtureEntries(st *store.Store) {
	lines := []string{
		`{"time":"2026-12-23T10:00:01.000Z","level":"info","service":"api-gateway","msg":"request received","trace_id":"tr-expr-1","span_id":"sp-1","status":200,"duration_ms":25}`,
		`{"time":"2026-12-23T10:00:02.000Z","level":"error","service":"auth","msg":"payment failed: upstream timeout","trace_id":"tr-expr-1","span_id":"sp-2","parent_span_id":"sp-1","status":502,"duration_ms":620}`,
		`{"time":"2026-12-23T10:00:03.000Z","level":"error","service":"auth","msg":"payment failed: fast reject","trace_id":"tr-expr-2","span_id":"sp-3","status":500,"duration_ms":120}`,
		`{"time":"2026-12-23T10:00:04.000Z","level":"error","service":"orders","msg":"payment failed: card error","trace_id":"tr-expr-2","span_id":"sp-4","parent_span_id":"sp-3","status":503,"duration_ms":780}`,
		`{"time":"2026-12-23T10:00:05.000Z","level":"warn","service":"auth","msg":"payment failed retry scheduled","trace_id":"tr-expr-1","span_id":"sp-5","parent_span_id":"sp-1","status":504,"duration_ms":910}`,
		`{"time":"2026-12-23T10:00:06.000Z","level":"debug","service":"health","msg":"healthcheck ok","trace_id":"tr-expr-3","status":200,"duration_ms":5}`,
	}
	entries := make([]parser.Entry, len(lines))
	for i, raw := range lines {
		entries[i] = parser.ParseLine(ingest.Line{
			Text:    ingest.StripLineControl(raw),
			Raw:     raw,
			LineNum: int64(i + 1),
		})
	}
	st.AppendBatch(entries)
}

func TestModelExprInputCursorPasteAndInvalidKeepsLastValid(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendExprFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	m = next.(Model)

	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor before opening expr bar, got %+v", v.Cursor)
	}

	// 'f' opens the expression bar and positions real cursor on exprY.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	if !m.ExprOpen() {
		t.Fatal("expected ExprOpen() == true after 'f'")
	}
	lay := m.currentLayout()
	if !lay.showExpr || lay.showSearch || lay.exprY != 3 || lay.tableY != 4 {
		t.Fatalf("unexpected expr-only layout: %+v", lay)
	}
	v := m.View()
	// marginX(1) + insetW(1) + prompt("f> ", 3) = 5
	if v.Cursor == nil || v.Cursor.Y != lay.exprY || v.Cursor.X != 5 {
		t.Fatalf("unexpected expr cursor = %+v, want X=5 Y=%d", v.Cursor, lay.exprY)
	}

	// While editing, 'q', 'space', 'j', 'k' type literally into expression input.
	m, _ = typeString(t, m, "q j k", true)
	if m.Quitting() || m.QuitOpen() {
		t.Fatal("'q' while expr bar open must not open quit dialog or quit")
	}
	if m.Paused() {
		t.Fatal("'space' while expr bar open must not pause")
	}
	if m.ExprQuery() != "q j k" {
		t.Fatalf("ExprQuery = %q, want %q", m.ExprQuery(), "q j k")
	}

	// Clear and paste the spec expression.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	specExpr := `level:error service:auth status>=500 duration>500ms "payment failed"`
	next, pasteCmd := m.Update(tea.PasteMsg{Content: specExpr})
	m = runFilterCmd(t, next.(Model), pasteCmd)
	if m.ExprErr() != "" {
		t.Fatalf("unexpected ExprErr: %q", m.ExprErr())
	}
	if !m.ActiveExpr().Active() || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("after spec expr paste: active=%v rows=%d seq=%d, want true/1/2",
			m.ActiveExpr().Active(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	viewPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(viewPlain, "[EXPR]") || !strings.Contains(viewPlain, "matches:1/6") {
		t.Errorf("expr view missing [EXPR] or matches:1/6:\n%s", viewPlain)
	}

	// Appending invalid syntax shows an inline error AND keeps the last valid filter active (still 1 row, Seq 2).
	// Pasting " status>=" transitions directly from valid specExpr to invalid syntax without an intermediate valid term.
	next, _ = m.Update(tea.PasteMsg{Content: " status>="})
	m = next.(Model)
	if m.ExprErr() == "" {
		t.Fatal("expected non-empty ExprErr for dangling 'status>='")
	}
	if m.ActiveExpr().Raw() != specExpr || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("invalid expr must keep last valid filter: active=%q rows=%d seq=%d",
			m.ActiveExpr().Raw(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	errView := ingest.StripControl(m.View().Content)
	if !strings.Contains(errView, "err:") {
		t.Errorf("invalid expr view missing inline 'err:':\n%s", errView)
	}

	// Pressing enter while invalid keeps the expression bar open.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.ExprOpen() || m.ExprErr() == "" {
		t.Fatal("enter on invalid expression must keep expression bar open")
	}

	// Fixing the dangling operator clears the error and updates matches.
	m, _ = typeString(t, m, "502", true)
	if m.ExprErr() != "" || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("after fixing expr: err=%q rows=%d seq=%d", m.ExprErr(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Pressing enter locks the bar, hides cursor, and keeps the filter active.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.ExprOpen() || !m.ActiveExpr().Active() || m.Table().TotalRows() != 1 {
		t.Fatalf("after enter lock: open=%v active=%v rows=%d", m.ExprOpen(), m.ActiveExpr().Active(), m.Table().TotalRows())
	}
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor after locking expr bar, got %+v", v.Cursor)
	}

	// In normal mode with a locked expression active, 'q' still opens the quit dialog.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() {
		t.Fatalf("'q' in normal mode with active expr must open quit dialog: quitOpen=%v quitting=%v", m.QuitOpen(), m.Quitting())
	}
	// Esc closes quit dialog.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.QuitOpen() {
		t.Fatal("esc should close quit dialog")
	}

	// Re-open expr bar: first ctrl+c opens quit dialog and hides cursor; second ctrl+c quits.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	if !m.ExprOpen() {
		t.Fatal("expected ExprOpen() after 'f'")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() {
		t.Fatal("first ctrl+c while expr bar open must open quit dialog")
	}
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor when quit dialog overlays expr bar, got %+v", v.Cursor)
	}
	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.Quitting() || quitCmd == nil {
		t.Fatal("second ctrl+c must quit")
	}
}

func TestModelExprEscFocusAndOverlayGuardSemantics(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendExprFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	m = next.(Model)

	// Scroll up to Seq 3 so preFilterScroll captures a specific non-follow position.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	origSeq := m.Table().SelectedSeq()
	origFollow := m.Table().Follow()
	if origFollow || origSeq == 0 {
		t.Fatalf("expected non-follow scroll position before filtering, follow=%v seq=%d", origFollow, origSeq)
	}

	// Open expr, type valid expr, then press esc while editing -> reverts to empty and restores scroll.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	m, _ = typeString(t, m, "service:orders", true)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 4 {
		t.Fatalf("expected 1 row (seq 4) while editing, got rows=%d seq=%d", m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	next, cancelCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runFilterCmd(t, next.(Model), cancelCmd)
	if m.ExprOpen() || m.ActiveExpr().Active() || m.Table().TotalRows() != 6 || m.Table().SelectedSeq() != origSeq {
		t.Fatalf("editing esc must revert expr and scroll: open=%v active=%v rows=%d seq=%d (want %d)",
			m.ExprOpen(), m.ActiveExpr().Active(), m.Table().TotalRows(), m.Table().SelectedSeq(), origSeq)
	}

	// Apply valid expr (`service:auth`) and lock with Enter.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	m, _ = typeString(t, m, "service:auth", true)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.ExprOpen() || m.Table().TotalRows() != 3 {
		t.Fatalf("locked service:auth should show 3 rows, got open=%v rows=%d", m.ExprOpen(), m.Table().TotalRows())
	}

	// Re-open expr, edit to invalid syntax, press esc -> reverts to previous valid `service:auth`!
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	m, _ = typeString(t, m, " status>=", true)
	if m.ExprErr() == "" {
		t.Fatal("expected parse error")
	}
	next, cancelCmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runFilterCmd(t, next.(Model), cancelCmd)
	if m.ExprOpen() || m.ExprErr() != "" || m.ActiveExpr().Raw() != "service:auth" || m.Table().TotalRows() != 3 {
		t.Fatalf("editing esc from invalid edit must keep prior valid expr: open=%v err=%q raw=%q rows=%d",
			m.ExprOpen(), m.ExprErr(), m.ActiveExpr().Raw(), m.Table().TotalRows())
	}

	// Also add a level toggle ('e') and search ('/'), then normal-mode esc clears ALL filters and restores preFilterScroll.
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runFilterCmd(t, next.(Model), cmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "timeout", true)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.Table().TotalRows() != 1 || !m.ActiveExpr().Active() || !m.ActiveSearch().Active() || !m.ActiveLevels().Active() {
		t.Fatalf("expected composed filters active with 1 match, got rows=%d", m.Table().TotalRows())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.ActiveExpr().Active() || m.ActiveSearch().Active() || m.ActiveLevels().Active() || m.ActiveServices().Active() {
		t.Fatal("normal-mode esc must clear all active filters")
	}
	if m.Table().TotalRows() != 6 || m.Table().SelectedSeq() != origSeq || m.Table().Follow() != origFollow {
		t.Fatalf("normal-mode esc must restore preFilterScroll: rows=%d seq=%d (want %d) follow=%v",
			m.Table().TotalRows(), m.Table().SelectedSeq(), origSeq, m.Table().Follow())
	}

	// Verify 'f' is ignored under every overlay and modal/non-filter mode.
	assertFIgnored := func(name string, setup func(Model) Model) {
		t.Helper()
		sub := NewModel(Config{Store: st, Mode: ModeStdin})
		n, _ := sub.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		sub = setup(n.(Model))
		n, _ = sub.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		sub = n.(Model)
		if sub.ExprOpen() {
			t.Errorf("'f' must be ignored under %s", name)
		}
	}

	assertFIgnored("quitOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		return n.(Model)
	})
	assertFIgnored("helpOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
		return n.(Model)
	})
	assertFIgnored("themePickerOpen", func(m Model) Model {
		m.OpenThemePicker()
		return m
	})
	assertFIgnored("exportOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
		return n.(Model)
	})
	assertFIgnored("fieldPickerOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
		return n.(Model)
	})
	assertFIgnored("inspectorOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		return n.(Model)
	})
	assertFIgnored("servicePickerOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
		return n.(Model)
	})
	assertFIgnored("searchOpen", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		return n.(Model)
	})
	assertFIgnored("contextActive", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
		return n.(Model)
	})
	assertFIgnored("waterfallActive", func(m Model) Model {
		n, _ := m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		return n.(Model)
	})
}

func TestModelExprComposesWithSearchLevelsServicesPauseExportAndAsyncGen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{MaxEntries: 100})
	appendExprFixtureEntries(st)

	m := NewModel(Config{Ctx: ctx, Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)

	// 1. Apply structured expression: `status >= 500 duration > 100ms` -> matches Seq 2, 3, 4, 5.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	next, cmd := m.Update(tea.PasteMsg{Content: "status >= 500 duration > 100ms"})
	m = runFilterCmd(t, next.(Model), cmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.Table().TotalRows() != 4 {
		t.Fatalf("expr 'status >= 500 duration > 100ms' rows = %d, want 4", m.Table().TotalRows())
	}

	// 2. Compose with service picker ('s' -> select "auth") -> narrows to Seq 2, 3, 5.
	next, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = next.(Model)
	next, _ = m.Update(tea.PasteMsg{Content: "auth"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runFilterCmd(t, next.(Model), cmd)
	if m.Table().TotalRows() != 3 {
		t.Fatalf("expr + service:auth rows = %d, want 3", m.Table().TotalRows())
	}

	// 3. Compose with level filter ('e' errors only) -> narrows to Seq 2, 3.
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runFilterCmd(t, next.(Model), cmd)
	if m.Table().TotalRows() != 2 {
		t.Fatalf("expr + service:auth + errors-only rows = %d, want 2", m.Table().TotalRows())
	}

	// 4. Compose with regex search ('/' + ctrl+r + `timeout`) -> narrows to Seq 2.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	m = runFilterCmd(t, next.(Model), cmd)
	next, cmd = m.Update(tea.PasteMsg{Content: "timeout"})
	m = runFilterCmd(t, next.(Model), cmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("all 4 filters composed: rows=%d seq=%d, want 1/2", m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Verify stale FilterResultMsg with older Gen is ignored.
	staleGen := m.FilterGen() - 1
	next, _ = m.Update(FilterResultMsg{Gen: staleGen, Seqs: []uint64{1, 2, 3, 4, 5, 6}, UpToSeq: 6})
	m = next.(Model)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("stale FilterResultMsg must be ignored: rows=%d seq=%d", m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// 5. Export ('x') exports only the single entry matching the composed filter.
	outPath := filepath.Join(t.TempDir(), "expr-export.jsonl")
	next, _ = m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	m = next.(Model)
	if !m.ExportOpen() {
		t.Fatal("expected export dialog to open")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	next, _ = m.Update(tea.PasteMsg{Content: outPath})
	m = next.(Model)
	next, expCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if expCmd == nil {
		t.Fatal("expected async export command")
	}
	next, _ = m.Update(expCmd())
	m = next.(Model)
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "upstream timeout") {
		t.Fatalf("expected 1 exported matching line, got %d: %q", len(lines), string(data))
	}

	// 6. Pause freezes filtered view while live ingestion continues; resuming catches up new matching entries.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	st.Append(parser.ParseLine(ingest.Line{
		Text:    `{"time":"2026-12-23T10:00:07.000Z","level":"error","service":"auth","msg":"payment failed: second timeout","trace_id":"tr-expr-4","status":502,"duration_ms":700}`,
		Raw:     `{"time":"2026-12-23T10:00:07.000Z","level":"error","service":"auth","msg":"payment failed: second timeout","trace_id":"tr-expr-4","status":502,"duration_ms":700}`,
		LineNum: 7,
	}))
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.Table().TotalRows() != 1 || m.PausedNew() != 1 {
		t.Fatalf("paused filtered view must stay at 1 row with +1 new, got rows=%d new=%d", m.Table().TotalRows(), m.PausedNew())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	if m.Table().TotalRows() != 2 {
		t.Fatalf("resumed filtered view should catch up to 2 matching rows, got %d", m.Table().TotalRows())
	}
}

func TestModelExprTraceAndContextSaveRestore(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendExprFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m = next.(Model)

	// Apply expression matching tr-expr-1 error (Seq 2).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	next, cmd := m.Update(tea.PasteMsg{Content: `level:error service:auth duration>500ms`})
	m = runFilterCmd(t, next.(Model), cmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("pre-trace rows=%d seq=%d, want 1/2", m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Pivot to trace ('t') clears expression to show all 3 events of tr-expr-1.
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() || m.ActiveExpr().Active() || m.Table().TotalRows() != 3 {
		t.Fatalf("in trace view: active=%v exprActive=%v rows=%d, want true/false/3",
			m.TraceActive(), m.ActiveExpr().Active(), m.Table().TotalRows())
	}

	// Apply an inner expression inside trace view ('f' -> `level>=warn`).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	next, _ = m.Update(tea.PasteMsg{Content: "level>=warn"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.Table().TotalRows() != 2 || !m.ActiveExpr().Active() {
		t.Fatalf("inner trace expr `level>=warn` rows=%d, want 2", m.Table().TotalRows())
	}

	// First esc clears inner trace filter; second esc exits trace and restores original main expression.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if !m.TraceActive() || m.ActiveExpr().Active() || m.Table().TotalRows() != 3 {
		t.Fatalf("first esc in trace should clear inner filter: trace=%v expr=%v rows=%d",
			m.TraceActive(), m.ActiveExpr().Active(), m.Table().TotalRows())
	}
	next, exitCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runFilterCmd(t, next.(Model), exitCmd)
	if m.TraceActive() || m.ActiveExpr().Raw() != `level:error service:auth duration>500ms` || m.Table().TotalRows() != 1 {
		t.Fatalf("exiting trace must restore original expr: trace=%v raw=%q rows=%d",
			m.TraceActive(), m.ActiveExpr().Raw(), m.Table().TotalRows())
	}

	// Context view ('c') also saves and restores the active expression.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	m = next.(Model)
	if !m.ContextActive() || m.ActiveExpr().Active() {
		t.Fatalf("context view should clear active expr: ctx=%v expr=%v", m.ContextActive(), m.ActiveExpr().Active())
	}
	next, ctxExitCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runFilterCmd(t, next.(Model), ctxExitCmd)
	if m.ContextActive() || m.ActiveExpr().Raw() != `level:error service:auth duration>500ms` || m.Table().TotalRows() != 1 {
		t.Fatalf("exiting context must restore original expr: ctx=%v raw=%q rows=%d",
			m.ContextActive(), m.ActiveExpr().Raw(), m.Table().TotalRows())
	}
}

func TestModelExprLayoutDualBarsAndClickHitTesting(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendExprFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Activate BOTH search bar (`payment`) and expression bar (`status>=500`) -> matches Seq 2, 3, 4, 5.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, cmd := m.Update(tea.PasteMsg{Content: "payment"})
	m = runFilterCmd(t, next.(Model), cmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	m = next.(Model)
	next, cmd = m.Update(tea.PasteMsg{Content: "status>=500"})
	m = runFilterCmd(t, next.(Model), cmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	if m.Table().TotalRows() != 4 {
		t.Fatalf("expected 4 rows matching search+expr, got %d", m.Table().TotalRows())
	}

	// Verify exact geometry and click hit-testing at 80x24 and 180x50.
	sizes := []struct {
		w, h       int
		wantSearch int
		wantExpr   int
		wantTableY int
		wantTableH int
		wantFooter bool
	}{
		{w: 80, h: 24, wantSearch: 3, wantExpr: 4, wantTableY: 5, wantTableH: 17, wantFooter: true},
		{w: 180, h: 50, wantSearch: 3, wantExpr: 4, wantTableY: 5, wantTableH: 43, wantFooter: true},
		{w: 40, h: 8, wantSearch: 3, wantExpr: 4, wantTableY: 5, wantTableH: 1, wantFooter: true},
		{w: 40, h: 7, wantSearch: 3, wantExpr: 4, wantTableY: 5, wantTableH: 1, wantFooter: false},
	}

	for _, sz := range sizes {
		next, _ = m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		m = next.(Model)
		lay := m.currentLayout()
		if !lay.showSearch || !lay.showExpr ||
			lay.searchY != sz.wantSearch ||
			lay.exprY != sz.wantExpr ||
			lay.tableY != sz.wantTableY ||
			lay.tableHeight != sz.wantTableH ||
			lay.showFooter != sz.wantFooter {
			t.Fatalf("%dx%d layout = %+v, want searchY=%d exprY=%d tableY=%d tableH=%d footer=%v",
				sz.w, sz.h, lay, sz.wantSearch, sz.wantExpr, sz.wantTableY, sz.wantTableH, sz.wantFooter)
		}

		// Verify rendered lines at searchY, exprY, and tableY match exact row contents.
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) != sz.h {
			t.Fatalf("%dx%d view lines = %d, want %d", sz.w, sz.h, len(lines), sz.h)
		}
		if !strings.Contains(ingest.StripControl(lines[lay.searchY]), "[TEXT]") {
			t.Errorf("%dx%d line %d expected search bar, got %q", sz.w, sz.h, lay.searchY, ingest.StripControl(lines[lay.searchY]))
		}
		if !strings.Contains(ingest.StripControl(lines[lay.exprY]), "[EXPR]") {
			t.Errorf("%dx%d line %d expected expr bar, got %q", sz.w, sz.h, lay.exprY, ingest.StripControl(lines[lay.exprY]))
		}
		if !strings.Contains(ingest.StripControl(lines[lay.tableY]), "TIME") {
			t.Errorf("%dx%d line %d expected table header, got %q", sz.w, sz.h, lay.tableY, ingest.StripControl(lines[lay.tableY]))
		}

		// Clicking on searchY or exprY must not change selection.
		if sz.h >= 24 {
			// Start with row 0 (Seq 2) selected via GotoTop.
			next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
			m = next.(Model)
			if m.Table().SelectedSeq() != 2 {
				t.Fatalf("%dx%d GotoTop seq = %d, want 2", sz.w, sz.h, m.Table().SelectedSeq())
			}

			for _, nonTableY := range []int{0, 1, 2, lay.searchY, lay.exprY, lay.tableY} {
				next, _ = m.Update(tea.MouseClickMsg{X: 10, Y: nonTableY, Button: tea.MouseLeft})
				m = next.(Model)
				if m.Table().SelectedSeq() != 2 {
					t.Errorf("%dx%d click at non-data row Y=%d changed SelectedSeq to %d, want 2",
						sz.w, sz.h, nonTableY, m.Table().SelectedSeq())
				}
			}

			// Clicking tableY+1 selects row 0 (Seq 2); tableY+2 selects row 1 (Seq 3); tableY+3 selects row 2 (Seq 4).
			next, _ = m.Update(tea.MouseClickMsg{X: 10, Y: lay.tableY + 2, Button: tea.MouseLeft})
			m = next.(Model)
			if m.Table().SelectedSeq() != 3 {
				t.Errorf("%dx%d click at tableY+2 (%d) selected seq=%d, want 3", sz.w, sz.h, lay.tableY+2, m.Table().SelectedSeq())
			}
			next, _ = m.Update(tea.MouseClickMsg{X: 10, Y: lay.tableY + 3, Button: tea.MouseLeft})
			m = next.(Model)
			if m.Table().SelectedSeq() != 4 {
				t.Errorf("%dx%d click at tableY+3 (%d) selected seq=%d, want 4", sz.w, sz.h, lay.tableY+3, m.Table().SelectedSeq())
			}
			next, _ = m.Update(tea.MouseClickMsg{X: 10, Y: lay.tableY + 1, Button: tea.MouseLeft})
			m = next.(Model)
			if m.Table().SelectedSeq() != 2 {
				t.Errorf("%dx%d click at tableY+1 (%d) selected seq=%d, want 2", sz.w, sz.h, lay.tableY+1, m.Table().SelectedSeq())
			}
		}
	}

	// Tiny heights where tableHeight == 0 or expr bar sheds cleanly: verify exact layout, no panics, and safe clicks.
	tinyCases := []struct {
		w, h       int
		showSearch bool
		showExpr   bool
		searchY    int
		exprY      int
		tableH     int
	}{
		{w: 40, h: 6, showSearch: true, showExpr: true, searchY: 3, exprY: 4, tableH: 0},
		{w: 40, h: 5, showSearch: true, showExpr: false, searchY: 3, exprY: 0, tableH: 0},
		{w: 40, h: 4, showSearch: true, showExpr: false, searchY: 2, exprY: 0, tableH: 0},
		{w: 40, h: 3, showSearch: true, showExpr: false, searchY: 2, exprY: 0, tableH: 0},
		{w: 20, h: 2, showSearch: true, showExpr: false, searchY: 1, exprY: 0, tableH: 0},
		{w: 10, h: 1, showSearch: false, showExpr: false, searchY: 0, exprY: 0, tableH: 0},
	}
	for _, tc := range tinyCases {
		next, _ = m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
		m = next.(Model)
		lay := m.currentLayout()
		if lay.showSearch != tc.showSearch || lay.showExpr != tc.showExpr ||
			lay.searchY != tc.searchY || lay.exprY != tc.exprY || lay.tableHeight != tc.tableH {
			t.Errorf("tiny %dx%d layout = %+v, want showSearch=%v(Y=%d) showExpr=%v(Y=%d) tableH=%d",
				tc.w, tc.h, lay, tc.showSearch, tc.searchY, tc.showExpr, tc.exprY, tc.tableH)
		}
		v := m.View()
		if gotLines := len(strings.Split(v.Content, "\n")); gotLines != tc.h {
			t.Errorf("tiny %dx%d rendered %d lines, want %d", tc.w, tc.h, gotLines, tc.h)
		}
		// Clicks at tiny heights with tableHeight == 0 must not panic.
		next, _ = m.Update(tea.MouseClickMsg{X: 2, Y: lay.tableY, Button: tea.MouseLeft})
		m = next.(Model)
	}

	// Zero-size fallback renders both search and expr state cleanly without panicking.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	zeroView := m.View().Content
	if !strings.Contains(zeroView, "filter [EXPR]: status>=500") || !strings.Contains(zeroView, "search [TEXT]: payment") {
		t.Errorf("zero-size fallback missing search/expr summary:\n%s", zeroView)
	}
}

func TestModelExprExplicitBackgroundsASCIIAndNoColor(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendExprFixtureEntries(st)

	// 1. Default dark & light themes: explicit theme backgrounds on every cell across widths.
	for _, isDark := range []bool{true, false} {
		th := theme.Default(isDark)
		m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)
		next, cmd := m.Update(tea.PasteMsg{Content: "status>=500"})
		m = runFilterCmd(t, next.(Model), cmd)

		// Editing valid state, editing invalid state, and narrow widths must render exact width without panicking.
		for _, w := range []int{80, 30, 16, 10, 6} {
			next, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 12})
			m = next.(Model)
			v := m.View()
			lines := strings.Split(v.Content, "\n")
			if len(lines) != 12 {
				t.Fatalf("isDark=%v w=%d lines=%d, want 12", isDark, w, len(lines))
			}
			// Check explicit background escapes exist on the expression bar line when colored.
			lay := m.currentLayout()
			if lay.showExpr && !strings.Contains(lines[lay.exprY], "\x1b[") {
				t.Errorf("isDark=%v w=%d expr line missing styled ANSI background: %q", isDark, w, lines[lay.exprY])
			}
		}
	}

	// 2. NO_COLOR mode emits zero ANSI escape sequences in both editing (valid & error) and locked states.
	nc := theme.NoColor()
	mNC := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc})
	next, _ := mNC.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	mNC = next.(Model)
	next, _ = mNC.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	mNC = next.(Model)
	next, cmd := mNC.Update(tea.PasteMsg{Content: "status>=500"})
	mNC = runFilterCmd(t, next.(Model), cmd)
	if v := mNC.View().Content; strings.Contains(v, "\x1b") {
		t.Fatalf("NO_COLOR editing expr view emitted ANSI escape sequences")
	}
	next, _ = mNC.Update(tea.PasteMsg{Content: " status>="})
	mNC = next.(Model)
	if v := mNC.View().Content; strings.Contains(v, "\x1b") || !strings.Contains(v, "err:") {
		t.Fatalf("NO_COLOR error expr view must emit zero ANSI and show err:")
	}
	next, _ = mNC.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	mNC = next.(Model)
	if v := mNC.View().Content; strings.Contains(v, "\x1b") {
		t.Fatalf("NO_COLOR post-esc view emitted ANSI escape sequences")
	}

	// 3. ASCII mode emits pure 7-bit printable ASCII even with long/error expression truncation.
	mASCII := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc, ASCII: true})
	next, _ = mASCII.Update(tea.WindowSizeMsg{Width: 44, Height: 14})
	mASCII = next.(Model)
	next, _ = mASCII.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	mASCII = next.(Model)
	next, _ = mASCII.Update(tea.PasteMsg{Content: "level:not_a_real_level_name_for_truncation"})
	mASCII = next.(Model)
	asciiContent := mASCII.View().Content
	if strings.Contains(asciiContent, "\x1b") {
		t.Fatal("NO_COLOR+ASCII view emitted ANSI escape sequences")
	}
	for _, r := range asciiContent {
		if r != '\n' && (r < 0x20 || r > 0x7e) {
			t.Fatalf("ASCII view emitted non-ASCII rune %U (%q)", r, r)
		}
	}

	// 4. Untrusted control sequences pasted into expr input never leak ESC into the view.
	mSafe := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc})
	next, _ = mSafe.Update(tea.WindowSizeMsg{Width: 80, Height: 14})
	mSafe = next.(Model)
	next, _ = mSafe.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
	mSafe = next.(Model)
	next, _ = mSafe.Update(tea.PasteMsg{Content: "level:\x1b[31mbad\x1b[0m"})
	mSafe = next.(Model)
	if strings.Contains(mSafe.View().Content, "\x1b") {
		t.Fatal("untrusted ESC sequence leaked into expr view")
	}
}

func appendJournaldExprFixtureEntries(st *store.Store) {
	lines := []string{
		`{"__REALTIME_TIMESTAMP":"1798618064959003","PRIORITY":"6","SYSLOG_IDENTIFIER":"sshd","_COMM":"sshd","MESSAGE":"Accepted publickey for root"}`,
		`{"__REALTIME_TIMESTAMP":"1798618065959003","PRIORITY":"4","SYSLOG_IDENTIFIER":"sudo","_COMM":"sudo","MESSAGE":"pam_unix: auth warning"}`,
		`{"__REALTIME_TIMESTAMP":"1798618066959003","PRIORITY":"3","SYSLOG_IDENTIFIER":"nginx","_COMM":"nginx","MESSAGE":"upstream timeout on backend","status":504}`,
		`{"__REALTIME_TIMESTAMP":"1798618067959003","PRIORITY":"2","SYSLOG_IDENTIFIER":"sshd","_COMM":"sshd","MESSAGE":"Failed password for invalid user admin","status":401}`,
		`{"__REALTIME_TIMESTAMP":"1798618068959003","PRIORITY":"7","SYSLOG_IDENTIFIER":"kernel","_COMM":"kernel","MESSAGE":"eth0: link up 1000Mbps"}`,
	}
	entries := make([]parser.Entry, len(lines))
	for i, raw := range lines {
		entries[i] = parser.ParseLine(ingest.Line{
			Text:    ingest.StripLineControl(raw),
			Raw:     raw,
			LineNum: int64(i + 1),
		})
	}
	st.AppendBatch(entries)
}

func TestModelExprIncompleteDraftsJournaldAndFastTyping(t *testing.T) {
	t.Run("level: level:e level:er drafts keep pre-edit filter and show valid level hint", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		appendJournaldExprFixtureEntries(st)

		m := NewModel(Config{Store: st, Mode: ModeStdin, FilterDebounce: time.Millisecond})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m = next.(Model)

		// Open f> with no prior filter and type "level:" character by character.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)

		for _, r := range "level" {
			next, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = next.(Model)
			if m.ActiveExpr().Active() {
				t.Fatalf("after typing %q: bare-word prefix must not apply live filter, got %q", string(r), m.ActiveExpr().Raw())
			}
			if m.FilterDebouncePending() || m.FilterPending() {
				t.Fatalf("after typing %q: expected no pending filter scan, got debounce=%v pending=%v",
					string(r), m.FilterDebouncePending(), m.FilterPending())
			}
			if cmd != nil {
				m = runFilterCmd(t, m, cmd)
			}
		}

		// Typing ':' produces an inline hint with valid levels and never empties the table.
		next, colonCmd := m.Update(tea.KeyPressMsg{Code: ':', Text: ":"})
		m = next.(Model)
		if colonCmd != nil {
			m = runFilterCmd(t, m, colonCmd)
		}
		if m.ActiveExpr().Active() || m.Table().TotalRows() != 5 {
			t.Fatalf("at 'level:': expected pre-edit unfiltered 5 rows, got active=%q rows=%d",
				m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
		if m.FilterDebouncePending() || m.FilterPending() {
			t.Fatalf("at 'level:': expected debounce=false pending=false, got %v/%v",
				m.FilterDebouncePending(), m.FilterPending())
		}
		if !strings.Contains(m.ExprErr(), "debug, info, warn, error") {
			t.Fatalf("at 'level:': expected valid level values in ExprErr, got %q", m.ExprErr())
		}
		viewPlain := ingest.StripControl(m.View().Content)
		if strings.Contains(viewPlain, "No entries match") {
			t.Fatalf("at 'level:': must not render stale no-match empty state:\n%s", viewPlain)
		}
		if !strings.Contains(viewPlain, "debug, info, warn, error") {
			t.Fatalf("at 'level:': expected inline hint in view:\n%s", viewPlain)
		}

		// Enter must stay open while exprErr is set.
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if !m.ExprOpen() || m.ExprErr() == "" || m.Table().TotalRows() != 5 {
			t.Fatalf("Enter on 'level:': open=%v err=%q rows=%d", m.ExprOpen(), m.ExprErr(), m.Table().TotalRows())
		}

		// Continuing with 'e' then 'r' ("level:e", "level:er") still keeps pre-edit filter and shows valid levels.
		for _, ch := range []rune{'e', 'r'} {
			next, cmd := m.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
			m = next.(Model)
			if cmd != nil {
				m = runFilterCmd(t, m, cmd)
			}
			if m.ActiveExpr().Active() || m.Table().TotalRows() != 5 || m.FilterDebouncePending() {
				t.Fatalf("at %q: expected pre-edit 5 rows and no debounce, got active=%q rows=%d debounce=%v",
					m.ExprQuery(), m.ActiveExpr().Raw(), m.Table().TotalRows(), m.FilterDebouncePending())
			}
			if !strings.Contains(m.ExprErr(), "debug, info, warn, error") {
				t.Fatalf("at %q: expected valid level values in ExprErr, got %q", m.ExprQuery(), m.ExprErr())
			}
			if strings.Contains(ingest.StripControl(m.View().Content), "No entries match") {
				t.Fatalf("at %q: must not show stale no-match empty text", m.ExprQuery())
			}
		}

		// Completing "level:error" clears the error and matches journald PRIORITY "2" and "3" entries (Seq 3 and 4).
		m, _ = typeString(t, m, "ror", true)
		if m.ExprErr() != "" || m.ActiveExpr().Raw() != "level:error" || m.Table().TotalRows() != 2 {
			t.Fatalf("after completing 'level:error': err=%q active=%q rows=%d, want empty/'level:error'/2",
				m.ExprErr(), m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if m.ExprOpen() || m.Table().TotalRows() != 2 {
			t.Fatalf("after Enter on 'level:error': open=%v rows=%d", m.ExprOpen(), m.Table().TotalRows())
		}

		// Clear and verify "lvl:err" also matches journald PRIORITY "0"-"3" entries cleanly.
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)
		m, _ = typeString(t, m, "lvl:", true)
		if m.ActiveExpr().Active() || m.Table().TotalRows() != 5 || !strings.Contains(m.ExprErr(), "debug, info, warn, error") {
			t.Fatalf("at 'lvl:': active=%q rows=%d err=%q", m.ActiveExpr().Raw(), m.Table().TotalRows(), m.ExprErr())
		}
		m, _ = typeString(t, m, "err", true)
		if m.ExprErr() != "" || m.ActiveExpr().Raw() != "lvl:err" || m.Table().TotalRows() != 2 {
			t.Fatalf("after completing 'lvl:err': err=%q active=%q rows=%d", m.ExprErr(), m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
	})

	t.Run("service: and status >= drafts with pre-edit filter, 15ms fast typing, and stale gen cancellation", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		appendJournaldExprFixtureEntries(st)

		// Use the real DefaultFilterDebounce (60ms) to exercise 15ms fast typing (< 60ms).
		m := NewModel(Config{Store: st, Mode: ModeStdin, FilterDebounce: DefaultFilterDebounce})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m = next.(Model)

		// Scroll up so pre-edit scroll position is non-follow, then commit "service:sshd" (2 rows: Seq 1 and 4).
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)
		m, _ = typeString(t, m, "service:sshd", true)
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if m.ActiveExpr().Raw() != "service:sshd" || m.Table().TotalRows() != 2 {
			t.Fatalf("committed pre-edit filter: active=%q rows=%d", m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
		preEditSeq := m.Table().SelectedSeq()
		preEditFollow := m.Table().Follow()

		// Re-open f>, clear input, and type "service:" at 15ms per key (faster than 60ms debounce).
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
		m = next.(Model)
		for _, r := range "service:" {
			next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = next.(Model)
			time.Sleep(15 * time.Millisecond)
		}
		if m.ActiveExpr().Active() || m.Table().TotalRows() != 5 || m.FilterDebouncePending() || m.ExprErr() == "" {
			t.Fatalf("fast 'service:': active=%q rows=%d debounce=%v err=%q",
				m.ActiveExpr().Raw(), m.Table().TotalRows(), m.FilterDebouncePending(), m.ExprErr())
		}
		if strings.Contains(ingest.StripControl(m.View().Content), "No entries match expr:service") {
			t.Fatalf("fast 'service:': unexpected no-match empty text:\n%s", ingest.StripControl(m.View().Content))
		}

		// Press esc to verify pre-edit "service:sshd" filter and scroll position restore cleanly.
		next, cancelCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runFilterCmd(t, next.(Model), cancelCmd)
		if m.ExprOpen() || m.ActiveExpr().Raw() != "service:sshd" || m.Table().TotalRows() != 2 ||
			m.Table().SelectedSeq() != preEditSeq || m.Table().Follow() != preEditFollow {
			t.Fatalf("esc restore failed: open=%v active=%q rows=%d seq=%d(want %d) follow=%v(want %v)",
				m.ExprOpen(), m.ActiveExpr().Raw(), m.Table().TotalRows(),
				m.Table().SelectedSeq(), preEditSeq, m.Table().Follow(), preEditFollow)
		}

		// Re-open f> (keeping "service:sshd" pre-edit), append " status >=" at 15ms/key -> active expr stays "service:sshd".
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)
		for _, r := range " status >=" {
			var kp tea.KeyPressMsg
			if r == ' ' {
				kp = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
			} else {
				kp = tea.KeyPressMsg{Code: r, Text: string(r)}
			}
			next, _ = m.Update(kp)
			m = next.(Model)
			time.Sleep(15 * time.Millisecond)
		}
		if m.ActiveExpr().Raw() != "service:sshd" || m.Table().TotalRows() != 2 || m.FilterDebouncePending() || m.ExprErr() == "" {
			t.Fatalf("fast 'service:sshd status >=': active=%q rows=%d debounce=%v err=%q",
				m.ActiveExpr().Raw(), m.Table().TotalRows(), m.FilterDebouncePending(), m.ExprErr())
		}
		if strings.Contains(ingest.StripControl(m.View().Content), "No entries match") {
			t.Fatalf("fast 'status >=': must not show stale no-match empty text:\n%s", ingest.StripControl(m.View().Content))
		}

		// Completing " 400" matches the sshd entry with status 401 (Seq 4).
		m, _ = typeString(t, m, " 400", true)
		if m.ExprErr() != "" || m.ActiveExpr().Raw() != "service:sshd status >= 400" || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 4 {
			t.Fatalf("completed 'service:sshd status >= 400': err=%q active=%q rows=%d seq=%d",
				m.ExprErr(), m.ActiveExpr().Raw(), m.Table().TotalRows(), m.Table().SelectedSeq())
		}

		// Fast typing that passes through a valid structured prefix ("level:err") then immediately hits invalid
		// ("level:erro") before debounce fires must cancel pending debounce and invalidate stale FilterDebounceMsg/FilterResultMsg.
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runFilterCmd(t, next.(Model), nil)
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape}) // clear active filter
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)

		var staleGen uint64
		for _, r := range "level:err" {
			next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = next.(Model)
			time.Sleep(15 * time.Millisecond)
		}
		if !m.FilterDebouncePending() {
			t.Fatal("expected pending debounce immediately after fast 'level:err'")
		}
		staleGen = m.FilterGen()

		// Typing 'o' ("level:erro") before the 60ms timer fires cancels debounce and reverts to pre-edit empty filter.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
		m = next.(Model)
		if m.FilterDebouncePending() || m.FilterPending() || m.ActiveExpr().Active() || m.Table().TotalRows() != 5 {
			t.Fatalf("after fast 'level:erro': debounce=%v pending=%v active=%q rows=%d",
				m.FilterDebouncePending(), m.FilterPending(), m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
		// Delivering stale FilterDebounceMsg and FilterResultMsg from the cancelled draft must be ignored.
		next, lateScan := m.Update(FilterDebounceMsg{Gen: staleGen})
		m = next.(Model)
		if lateScan != nil {
			t.Fatal("stale FilterDebounceMsg from cancelled draft must be ignored")
		}
		next, _ = m.Update(FilterResultMsg{Gen: staleGen, Seqs: nil, UpToSeq: 5})
		m = next.(Model)
		if m.ActiveExpr().Active() || m.Table().TotalRows() != 5 {
			t.Fatalf("stale FilterResultMsg from cancelled draft disrupted table: active=%q rows=%d",
				m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
	})

	t.Run("invalid complete value, intentional bare word on Enter, and ASCII/NO_COLOR safety", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		appendJournaldExprFixtureEntries(st)

		nc := theme.NoColor()
		m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc, ASCII: true, FilterDebounce: time.Millisecond})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
		m = next.(Model)

		// Invalid complete value ("level:bananas") shows error, blocks Enter, emits pure ASCII / zero ANSI.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m = next.(Model)
		m, _ = typeString(t, m, "level:bananas", true)
		if m.ExprErr() == "" || !strings.Contains(m.ExprErr(), "debug, info, warn, error") || m.ActiveExpr().Active() || m.Table().TotalRows() != 5 {
			t.Fatalf("at 'level:bananas': err=%q active=%q rows=%d", m.ExprErr(), m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if !m.ExprOpen() || m.ExprErr() == "" {
			t.Fatal("Enter must refuse to close on 'level:bananas'")
		}
		view := m.View().Content
		if strings.Contains(view, "\x1b") {
			t.Fatal("NO_COLOR+ASCII expr hint view emitted ANSI escape sequences")
		}
		for _, r := range view {
			if r != '\n' && (r < 0x20 || r > 0x7e) {
				t.Fatalf("ASCII expr hint view emitted non-ASCII rune %U (%q)", r, r)
			}
		}

		// Clearing and typing "level:" at 80 cols renders the full valid-level hint cleanly in pure ASCII.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
		m = next.(Model)
		m, _ = typeString(t, m, "level:", true)
		levelHintView := m.View().Content
		if strings.Contains(levelHintView, "\x1b") || !strings.Contains(levelHintView, "debug, info, warn, error") {
			t.Fatalf("80-col NO_COLOR+ASCII 'level:' view missing hint or leaked ANSI:\n%s", levelHintView)
		}

		// Intentional bare word ("timeout") is deferred while typing and applied on Enter.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
		m = next.(Model)
		m, _ = typeString(t, m, "timeout", true)
		if m.ExprErr() != "" || m.ActiveExpr().Active() || m.Table().TotalRows() != 5 {
			t.Fatalf("bare word while editing must not apply early: err=%q active=%q rows=%d",
				m.ExprErr(), m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
		next, commitCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = runFilterCmd(t, next.(Model), commitCmd)
		if m.ExprOpen() || m.ActiveExpr().Raw() != "timeout" || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 3 {
			t.Fatalf("Enter on bare word 'timeout': open=%v active=%q rows=%d seq=%d, want false/'timeout'/1/3",
				m.ExprOpen(), m.ActiveExpr().Raw(), m.Table().TotalRows(), m.Table().SelectedSeq())
		}
	})
}
