package ui

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/fantasy"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	tpParser "github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	testSlowTraceID = "76f3cc95746c1855ec16566f5ebff4b0"
	testFastTraceID = "f689aabbccdd112233445566778899fa"
	testMiscTraceID = "aa11bb22cc33dd44ee55ff6600112233"
)

func newAIToolsTestStore() *store.Store {
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{
		MaxEntries: 200,
		Now:        func() time.Time { return base.Add(10 * time.Second) },
	})
	entries := []tpParser.Entry{
		// Fast healthy baseline trace (B/base).
		{
			Time: base.Add(1 * time.Second), HasTime: true,
			Level: tpParser.LevelInfo, Service: "api-gateway",
			TraceID: testFastTraceID, SpanID: "sp-fast-gw",
			Duration: 57 * time.Millisecond, HasDuration: true,
			Message: "POST /v1/checkout ok",
		},
		{
			Time: base.Add(1*time.Second + 10*time.Millisecond), HasTime: true,
			Level: tpParser.LevelInfo, Service: "orders",
			TraceID: testFastTraceID, SpanID: "sp-fast-ord", ParentSpanID: "sp-fast-gw",
			Duration: 45 * time.Millisecond, HasDuration: true,
			Message: "create order",
		},
		{
			Time: base.Add(1*time.Second + 20*time.Millisecond), HasTime: true,
			Level: tpParser.LevelInfo, Service: "payment",
			TraceID: testFastTraceID, SpanID: "sp-fast-pay", ParentSpanID: "sp-fast-ord",
			Duration: 30 * time.Millisecond, HasDuration: true,
			Message: "charge gateway",
		},
		// Slow failing checkout trace.
		{
			Time: base.Add(5 * time.Second), HasTime: true,
			Level: tpParser.LevelError, Service: "api-gateway",
			TraceID: testSlowTraceID, SpanID: "sp-slow-gw",
			Duration: 803 * time.Millisecond, HasDuration: true,
			Message: "POST /v1/checkout failed",
		},
		{
			Time: base.Add(5*time.Second + 30*time.Millisecond), HasTime: true,
			Level: tpParser.LevelError, Service: "postgres",
			TraceID: testSlowTraceID, SpanID: "sp-slow-pg", ParentSpanID: "sp-slow-gw",
			Duration: 120 * time.Millisecond, HasDuration: true,
			Message: "slow seq scan on order_items",
		},
		{
			Time: base.Add(5*time.Second + 114*time.Millisecond), HasTime: true,
			Level: tpParser.LevelError, Service: "payment",
			TraceID: testSlowTraceID, SpanID: "sp-slow-pay", ParentSpanID: "sp-slow-gw",
			Duration: 669 * time.Millisecond, HasDuration: true,
			Message: "charge gateway timeout",
		},
		// Extra trace for grep / jump_to_time / jump_to_span.
		{
			Time: base.Add(8 * time.Second), HasTime: true,
			Level: tpParser.LevelWarn, Service: "inventory",
			TraceID: testMiscTraceID, SpanID: "sp-inv-99",
			Duration: 85 * time.Millisecond, HasDuration: true,
			Message: "cache warm retry",
		},
	}
	st.AppendBatch(entries)
	return st
}

func runToolTestCmds(t *testing.T, m Model, cmd tea.Cmd, maxSteps int) Model {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0 && steps < maxSteps; steps++ {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil {
			continue
		}
		msg := cur()
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		// Skip spinner/notice timers that would sleep/loop in unit tests.
		switch msg.(type) {
		case AISpinnerTickMsg, NoticeClearMsg:
			continue
		}
		nm, nextCmd := m.Update(msg)
		m = nm.(Model)
		if nextCmd != nil {
			queue = append(queue, nextCmd)
		}
	}
	return m
}

func TestAIReadOnlyToolsDomainOutputsAndCitations(t *testing.T) {
	st := newAIToolsTestStore()
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	runner := m.newAIToolRunner(nil)
	ctx := t.Context()

	t.Run("waterfall cites trace_id, service, span_id, duration, critical path", func(t *testing.T) {
		out, err := runner.Waterfall(ctx, "76f3cc95")
		if err != nil {
			t.Fatalf("Waterfall err: %v", err)
		}
		for _, want := range []string{
			"trace_id=" + testSlowTraceID,
			"service=payment",
			"span_id=sp-slow-pay",
			"duration=669ms",
			"service=postgres",
			"span_id=sp-slow-pg",
			"[ERR]",
		} {
			if !strings.Contains(out.Text, want) {
				t.Errorf("Waterfall output missing %q:\n%s", want, out.Text)
			}
		}
		if !strings.Contains(out.Meta, "3 spans") || !strings.Contains(out.Meta, "3 err") {
			t.Errorf("unexpected Waterfall meta: %q", out.Meta)
		}
		if _, err := runner.Waterfall(ctx, "does-not-exist"); err == nil {
			t.Fatal("expected error for missing trace_id")
		}
	})

	t.Run("trace returns chronological entries with deltas and identifiers", func(t *testing.T) {
		out, err := runner.Trace(ctx, "#76f3cc95")
		if err != nil {
			t.Fatalf("Trace err: %v", err)
		}
		for _, want := range []string{
			"trace_id=" + testSlowTraceID,
			"service=api-gateway",
			"span_id=sp-slow-gw",
			"service=payment",
			"span_id=sp-slow-pay",
			"duration=669ms",
			"delta=",
		} {
			if !strings.Contains(out.Text, want) {
				t.Errorf("Trace output missing %q:\n%s", want, out.Text)
			}
		}
	})

	t.Run("grep matches plain substring and regex and rejects invalid regex", func(t *testing.T) {
		out, err := runner.Grep(ctx, "timeout", false, 10)
		if err != nil {
			t.Fatalf("Grep err: %v", err)
		}
		for _, want := range []string{
			"matches=1",
			"service=payment",
			"trace_id=" + testSlowTraceID,
			"span_id=sp-slow-pay",
			"duration=669ms",
		} {
			if !strings.Contains(out.Text, want) {
				t.Errorf("Grep output missing %q:\n%s", want, out.Text)
			}
		}
		if out.Meta != "1 match" {
			t.Errorf("Grep meta = %q, want %q", out.Meta, "1 match")
		}
		if _, err := runner.Grep(ctx, "[invalid", true, 10); err == nil {
			t.Fatal("expected error for invalid grep regex")
		}
	})

	t.Run("errors supports raw, grouped, and service-filtered queries", func(t *testing.T) {
		out, err := runner.Errors(ctx, "", "", false, 20)
		if err != nil {
			t.Fatalf("Errors err: %v", err)
		}
		for _, want := range []string{
			"total_errors=3",
			"affected_traces=1",
			"payment=1",
			"postgres=1",
			"span_id=sp-slow-pay",
			"trace_id=" + testSlowTraceID,
		} {
			if !strings.Contains(out.Text, want) {
				t.Errorf("Errors output missing %q:\n%s", want, out.Text)
			}
		}

		grouped, err := runner.Errors(ctx, "postgres", "", true, 10)
		if err != nil {
			t.Fatalf("Errors grouped err: %v", err)
		}
		if !strings.Contains(grouped.Text, "total_errors=1") || !strings.Contains(grouped.Text, "service=postgres") || !strings.Contains(grouped.Text, "slow seq scan") {
			t.Errorf("unexpected grouped Errors output:\n%s", grouped.Text)
		}
	})

	t.Run("stats summarizes services, latencies, and slowest traces", func(t *testing.T) {
		out, err := runner.Stats(ctx, 3)
		if err != nil {
			t.Fatalf("Stats err: %v", err)
		}
		for _, want := range []string{
			"total_entries=7",
			"total_traces=3",
			"error_count=3",
			"service=payment",
			"p95=",
			"trace_id=" + testSlowTraceID,
			"duration=917ms",
		} {
			if !strings.Contains(out.Text, want) {
				t.Errorf("Stats output missing %q:\n%s", want, out.Text)
			}
		}
	})

	t.Run("diff compares baseline vs target trace spans and deltas", func(t *testing.T) {
		out, err := runner.Diff(ctx, "f689aa", "76f3cc95")
		if err != nil {
			t.Fatalf("Diff err: %v", err)
		}
		for _, want := range []string{
			"base_trace_id=" + testFastTraceID,
			"target_trace_id=" + testSlowTraceID,
			"service=payment",
			"span_id=sp-slow-pay",
			"base_dur=30ms",
			"target_dur=669ms",
			"err=added",
		} {
			if !strings.Contains(out.Text, want) {
				t.Errorf("Diff output missing %q:\n%s", want, out.Text)
			}
		}
		if _, err := runner.Diff(ctx, "missing", "76f3cc95"); err == nil {
			t.Fatal("expected error for missing base_id in Diff")
		}
	})
}

func TestAIUIActionsActionPillsAndEscUndoRestore(t *testing.T) {
	newConfiguredModel := func() Model {
		st := newAIToolsTestStore()
		m := NewModel(Config{
			Store: st,
			Mode:  ModeStdin,
			AIConfig: &ai.Config{
				Provider: ai.ProviderOllama,
				Model:    "qwen4",
			},
			NoticeDuration: 5 * time.Millisecond,
		})
		nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		m = nm.(Model)
		// Open AI sidebar via 'a' (preserve ToggleAI mapping).
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
		if !m.AISidebarOpen() || !m.AIFocused() {
			t.Fatalf("expected 'a' to open and focus AI sidebar")
		}
		return m
	}

	t.Run("open_waterfall + pill + esc undo restores exact table position", func(t *testing.T) {
		m := newConfiguredModel()
		// Move table to row 1 before action.
		m.table.JumpTo(1, 2)
		m.syncFromStore()
		origSeq := m.Table().SelectedSeq()

		nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionOpenWaterfall, TraceID: "76f3cc95"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 8)

		if !m.WaterfallActive() || m.TraceID() != testSlowTraceID {
			t.Fatalf("expected waterfall for %s, active=%v id=%q", testSlowTraceID, m.WaterfallActive(), m.TraceID())
		}
		if m.AIUndoDepth() != 1 {
			t.Fatalf("AIUndoDepth = %d, want 1", m.AIUndoDepth())
		}
		plain := ingest.StripControl(m.View().Content)
		if !strings.Contains(plain, "→ opened waterfall #76f3") {
			t.Fatalf("missing action pill in chat:\n%s", plain)
		}

		// esc while idle undoes open_waterfall and restores exact scroll/selection.
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 8)
		if m.WaterfallActive() || m.TraceActive() {
			t.Fatalf("esc undo must exit waterfall: wf=%v trace=%v", m.WaterfallActive(), m.TraceActive())
		}
		if m.Table().SelectedSeq() != origSeq {
			t.Fatalf("restored selected seq = %d, want %d", m.Table().SelectedSeq(), origSeq)
		}
		if m.AIUndoDepth() != 0 {
			t.Fatalf("AIUndoDepth after undo = %d, want 0", m.AIUndoDepth())
		}
		undonePlain := ingest.StripControl(m.View().Content)
		if !strings.Contains(undonePlain, "undone") {
			t.Fatalf("expected undone indicator on action pill:\n%s", undonePlain)
		}
	})

	t.Run("open_trace + pill + esc undo", func(t *testing.T) {
		m := newConfiguredModel()
		nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionOpenTrace, TraceID: "f689aa"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 8)
		if !m.TraceActive() || m.WaterfallActive() || m.TraceID() != testFastTraceID {
			t.Fatalf("expected trace view for %s: trace=%v wf=%v id=%q", testFastTraceID, m.TraceActive(), m.WaterfallActive(), m.TraceID())
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ opened trace #f689") {
			t.Fatalf("missing open_trace action pill")
		}
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 8)
		if m.TraceActive() {
			t.Fatal("esc undo must exit trace view")
		}
	})

	t.Run("diff_traces + pill + esc undo restores prior marks", func(t *testing.T) {
		m := newConfiguredModel()
		m.markA = testMiscTraceID
		m.markB = ""
		nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionDiffTraces, BaseID: "f689aa", TargetID: "76f3cc95"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 8)
		if !m.DiffActive() || m.ActiveDiff() == nil || m.ActiveDiff().IDA != testFastTraceID || m.ActiveDiff().IDB != testSlowTraceID {
			t.Fatalf("expected active diff %s vs %s: active=%v diff=%+v", testFastTraceID, testSlowTraceID, m.DiffActive(), m.ActiveDiff())
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ diffed #f689") {
			t.Fatalf("missing diff_traces action pill")
		}
		// Undo via esc even when focus is switched to left diff pane via tab.
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 8)
		if m.DiffActive() {
			t.Fatal("esc undo must exit diff view")
		}
		gotA, gotB := m.MarkedTraces()
		if gotA != testMiscTraceID || gotB != "" {
			t.Fatalf("esc undo must restore prior marks: got (%q, %q), want (%q, %q)", gotA, gotB, testMiscTraceID, "")
		}
	})

	t.Run("apply_filter and clear_filters + pills + esc undo", func(t *testing.T) {
		m := newConfiguredModel()
		nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionApplyFilter, Expression: "svc:postgres lvl:error"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 12)
		if !m.ActiveExpr().Active() || m.ActiveExpr().Raw() != "svc:postgres lvl:error" {
			t.Fatalf("expected expr applied, got %q", m.ActiveExpr().Raw())
		}
		if m.Table().TotalRows() != 1 {
			t.Fatalf("filtered rows = %d, want 1", m.Table().TotalRows())
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ applied svc:postgres lvl:error") {
			t.Fatalf("missing apply_filter action pill:\n%s", ingest.StripControl(m.View().Content))
		}

		// Clear filters via AI action -> all 7 rows visible; esc restores svc:postgres lvl:error!
		nm, cmd = m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionClearFilters}})
		m = runToolTestCmds(t, nm.(Model), cmd, 12)
		if m.ActiveExpr().Active() || m.Table().TotalRows() != 7 {
			t.Fatalf("clear_filters failed: exprActive=%v rows=%d", m.ActiveExpr().Active(), m.Table().TotalRows())
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ cleared filters") {
			t.Fatalf("missing clear_filters action pill")
		}

		// First esc undoes clear_filters -> restores svc:postgres lvl:error.
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 12)
		if !m.ActiveExpr().Active() || m.ActiveExpr().Raw() != "svc:postgres lvl:error" || m.Table().TotalRows() != 1 {
			t.Fatalf("first esc should restore previous filter: expr=%q rows=%d", m.ActiveExpr().Raw(), m.Table().TotalRows())
		}

		// Second esc undoes apply_filter -> restores unfiltered table.
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 12)
		if m.ActiveExpr().Active() || m.Table().TotalRows() != 7 {
			t.Fatalf("second esc should restore unfiltered table: expr=%q rows=%d", m.ActiveExpr().Raw(), m.Table().TotalRows())
		}
	})

	t.Run("jump_to_span and jump_to_time + pills + esc undo", func(t *testing.T) {
		m := newConfiguredModel()
		origSeq := m.Table().SelectedSeq()

		nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionJumpToSpan, SpanID: "sp-slow-pg"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 8)
		sel, ok := m.Table().SelectedEntry()
		if !ok || sel.Entry.SpanID != "sp-slow-pg" {
			t.Fatalf("jump_to_span selected %+v (ok=%v), want sp-slow-pg", sel.Entry.SpanID, ok)
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ jumped to span sp-slow-pg") {
			t.Fatalf("missing jump_to_span action pill")
		}

		nm, cmd = m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionJumpToTime, Timestamp: "2026-12-29T10:00:08Z"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 8)
		sel, ok = m.Table().SelectedEntry()
		if !ok || sel.Entry.SpanID != "sp-inv-99" {
			t.Fatalf("jump_to_time selected %q, want sp-inv-99", sel.Entry.SpanID)
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ jumped to ") {
			t.Fatalf("missing jump_to_time action pill")
		}

		// Two esc presses step back jump_to_time then jump_to_span.
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 8)
		if sel, _ := m.Table().SelectedEntry(); sel.Entry.SpanID != "sp-slow-pg" {
			t.Fatalf("after undoing jump_to_time, selected = %q, want sp-slow-pg", sel.Entry.SpanID)
		}
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 8)
		if m.Table().SelectedSeq() != origSeq {
			t.Fatalf("after undoing jump_to_span, seq = %d, want %d", m.Table().SelectedSeq(), origSeq)
		}
	})

	t.Run("open_heatmap mode + pill + esc undo restores closed heatmap", func(t *testing.T) {
		m := newConfiguredModel()
		if m.HeatmapActive() {
			t.Fatal("heatmap should start closed")
		}
		nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionOpenHeatmap, HeatmapMode: "service"}})
		m = runToolTestCmds(t, nm.(Model), cmd, 8)
		if !m.HeatmapActive() || m.HeatmapMode() != "service" {
			t.Fatalf("expected active service heatmap: active=%v mode=%q", m.HeatmapActive(), m.HeatmapMode())
		}
		if !strings.Contains(ingest.StripControl(m.View().Content), "→ opened heatmap (service)") {
			t.Fatalf("missing open_heatmap action pill:\n%s", ingest.StripControl(m.View().Content))
		}
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
		m = runToolTestCmds(t, m, cmd, 8)
		if m.HeatmapActive() || m.HeatmapOpen() {
			t.Fatalf("esc undo must close heatmap opened by AI: active=%v open=%v", m.HeatmapActive(), m.HeatmapOpen())
		}
		if m.HeatmapMode() != "severity" {
			t.Fatalf("esc undo must restore prior heatmap mode severity, got %q", m.HeatmapMode())
		}
	})

	t.Run("unknown or invalid AIActionMsg fails cleanly with zero mutation", func(t *testing.T) {
		m := newConfiguredModel()
		badMsgs := []AIActionMsg{
			{Action: ai.Action{Kind: ai.ActionKind("shell")}},
			{Action: ai.Action{Kind: ai.ActionKind("export")}},
			{Action: ai.Action{Kind: ai.ActionKind("copy")}},
			{Action: ai.Action{Kind: ai.ActionKind("write_config")}},
			{Action: ai.Action{Kind: ai.ActionOpenWaterfall, TraceID: "nope"}},
			{Action: ai.Action{Kind: ai.ActionApplyFilter, Expression: "duration>notadur"}},
			{Action: ai.Action{Kind: ai.ActionOpenHeatmap, HeatmapMode: "bogus"}},
		}
		for _, bm := range badMsgs {
			nm, _ := m.Update(bm)
			m = nm.(Model)
		}
		if m.AIUndoDepth() != 0 || m.WaterfallActive() || m.ActiveExpr().Active() || m.HeatmapActive() {
			t.Fatalf("invalid AIActionMsg mutated state: undo=%d wf=%v expr=%v hm=%v",
				m.AIUndoDepth(), m.WaterfallActive(), m.ActiveExpr().Active(), m.HeatmapActive())
		}
	})
}

func TestAIEscPriorityStreamingCancelOverUndoOverDefault(t *testing.T) {
	st := newAIToolsTestStore()
	canceled := make(chan struct{}, 1)
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Streaming answer..."})
				<-ctx.Done()
				select {
				case canceled <- struct{}{}:
				default:
				}
			}, nil
		},
	}
	client := ai.NewClient(ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol", APIKeyEnv: "$K"}, ai.WithModel(stub), ai.WithMaxRetries(0))

	m := NewModel(Config{
		Store:             st,
		Mode:              ModeStdin,
		AIClient:          client,
		AIConfig:          &ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol", APIKeyEnv: "$K"},
		AIGetenv:          func(string) string { return "ok" },
		AISpinnerInterval: 5 * time.Millisecond,
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = nm.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

	// Apply an AI UI action so an undo snapshot exists.
	nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionOpenWaterfall, TraceID: "76f3cc95"}})
	m = runToolTestCmds(t, nm.(Model), cmd, 8)
	if !m.WaterfallActive() || m.AIUndoDepth() != 1 {
		t.Fatalf("setup failed: wf=%v undo=%d", m.WaterfallActive(), m.AIUndoDepth())
	}

	// Start a new AI stream while waterfall & undo snapshot exist.
	for _, r := range "explain" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, startCmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.AIStreaming() || startCmd == nil {
		t.Fatal("expected stream to start")
	}
	// Deliver first delta.
	if batch, ok := startCmd().(tea.BatchMsg); ok {
		for _, sub := range batch {
			done := make(chan tea.Msg, 1)
			go func(fn tea.Cmd) { done <- fn() }(sub)
			select {
			case msg := <-done:
				if ev, ok := msg.(AIStreamEventsMsg); ok {
					nm, _ = m.Update(ev)
					m = nm.(Model)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for stream delta")
			}
		}
	}

	// 1st esc while streaming MUST cancel stream (NOT undo waterfall).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.AIStreaming() {
		t.Fatal("1st esc must cancel stream")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected stream context cancelled")
	}
	if !m.WaterfallActive() || m.AIUndoDepth() != 1 {
		t.Fatalf("1st esc while streaming must not undo AI action: wf=%v undo=%d", m.WaterfallActive(), m.AIUndoDepth())
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "… cancelled") {
		t.Fatal("expected cancelled marker after 1st esc")
	}

	// 2nd esc (now idle) MUST undo the AI waterfall action.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runToolTestCmds(t, m, cmd, 8)
	if m.WaterfallActive() || m.AIUndoDepth() != 0 {
		t.Fatalf("2nd esc when idle must undo AI action: wf=%v undo=%d", m.WaterfallActive(), m.AIUndoDepth())
	}
	if !m.AIFocused() {
		t.Fatal("undoing AI action from sidebar should keep sidebar focused")
	}

	// 3rd esc (idle, no pending undo) performs normal M10.2 split blur.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.AISidebarOpen() || m.AIFocused() {
		t.Fatalf("3rd esc should blur split sidebar: open=%v focused=%v", m.AISidebarOpen(), m.AIFocused())
	}
}

func TestAIEndToEndStubModelReadOnlyAndUIActionTools(t *testing.T) {
	st := newAIToolsTestStore()
	var (
		mu             sync.Mutex
		step           int
		seenToolNames  []string
		sawToolPayload string
	)
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			mu.Lock()
			curStep := step
			step++
			if curStep == 0 {
				for _, tl := range call.Tools {
					if ft, ok := tl.(fantasy.FunctionTool); ok {
						seenToolNames = append(seenToolNames, ft.Name)
					}
				}
			} else {
				// Capture tool output delivered to model on step 1.
				for _, msg := range call.Prompt {
					for _, part := range msg.Content {
						if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
							if txt, ok := tr.Output.(fantasy.ToolResultOutputContentText); ok {
								sawToolPayload += txt.Text + "\n"
							}
						}
					}
				}
			}
			mu.Unlock()

			if curStep == 0 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "call_wf",
						ToolCallName:  ai.ToolWaterfall,
						ToolCallInput: `{"trace_id":"76f3cc95"}`,
					})
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "call_open",
						ToolCallName:  ai.ToolOpenWaterfall,
						ToolCallInput: `{"trace_id":"76f3cc95"}`,
					})
					yield(fantasy.StreamPart{
						Type:         fantasy.StreamPartTypeFinish,
						FinishReason: fantasy.FinishReasonToolCalls,
					})
				}, nil
			}
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{
					Type:  fantasy.StreamPartTypeTextDelta,
					ID:    "t1",
					Delta: "Checkout trace `76f3cc95746c1855ec16566f5ebff4b0` failed in `payment` (`sp-slow-pay`, `669ms`).",
				})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$TEST_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0))

	m := NewModel(Config{
		Store:             st,
		Mode:              ModeStdin,
		AIClient:          client,
		AIConfig:          &ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol", APIKeyEnv: "$TEST_KEY"},
		AIGetenv:          func(string) string { return "ok" },
		AISpinnerInterval: 5 * time.Millisecond,
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = nm.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

	for _, r := range "why did checkout fail?" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runToolTestCmds(t, m, cmd, 32)

	if m.AIStreaming() {
		t.Fatal("expected stream to finish")
	}

	// Verify strict whitelist exposed to model (exact 14 tools, zero mutating tools).
	mu.Lock()
	gotNames := append([]string(nil), seenToolNames...)
	payload := sawToolPayload
	mu.Unlock()
	if len(gotNames) != len(ai.AllowedTools()) {
		t.Fatalf("model saw %d tools (%v), want %d (%v)", len(gotNames), gotNames, len(ai.AllowedTools()), ai.AllowedTools())
	}
	for _, n := range gotNames {
		if !ai.IsAllowedTool(n) {
			t.Errorf("non-whitelisted tool %q exposed to model", n)
		}
	}
	// Verify read-only waterfall tool output reached model with citations.
	for _, want := range []string{"<untrusted_log_data", "service=payment", "span_id=sp-slow-pay", "duration=669ms"} {
		if !strings.Contains(payload, want) {
			t.Errorf("tool output sent to model missing %q:\n%s", want, payload)
		}
	}

	// Verify UI action opened waterfall and chat rendered compact ✓ tool pill + → action pill.
	if !m.WaterfallActive() || m.TraceID() != testSlowTraceID {
		t.Fatalf("expected UI action tool to open waterfall for %s: active=%v id=%q", testSlowTraceID, m.WaterfallActive(), m.TraceID())
	}
	plain := ingest.StripControl(m.View().Content)
	for _, want := range []string{
		"✓ waterfall(76f3",
		"3 spans · 3 err",
		"→ opened waterfall #76f3",
		"sp-slow-pay",
		"669ms",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("rendered sidebar missing %q:\n%s", want, plain)
		}
	}

	// Verify esc undoes the UI action cleanly.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runToolTestCmds(t, m, cmd, 8)
	if m.WaterfallActive() {
		t.Fatal("esc should undo waterfall opened by AI tool")
	}
}

func TestAIContextChipDiffWaterfallBurstAndNoIOInView(t *testing.T) {
	st := newAIToolsTestStore()
	var getenvCalls atomic.Int32
	m := NewModel(Config{
		Store: st,
		Mode:  ModeStdin,
		AIConfig: &ai.Config{
			Provider:  ai.ProviderOpenAI,
			Model:     "gpt-6.2-sol",
			APIKeyEnv: "$OPENAI_API_KEY",
		},
		AIGetenv: func(k string) string {
			getenvCalls.Add(1)
			if k == "OPENAI_API_KEY" {
				return "secret"
			}
			return ""
		},
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = nm.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

	// Diff view updates active context chip + diff context payload.
	m.markA = testFastTraceID
	m.markB = testSlowTraceID
	m.openDiff()
	if chip := m.AIContextChip(); chip.Kind != "diff" || !strings.Contains(chip.Target, "vs") {
		t.Fatalf("expected diff context chip, got %+v", chip)
	}
	if !strings.Contains(m.ai.ctxText, testSlowTraceID) || !strings.Contains(m.ai.ctxText, "payment") {
		t.Fatalf("expected populated diff context text, got %q", m.ai.ctxText)
	}
	m.exitDiffView()

	// Heatmap burst via SelectedBucket populates deterministic burst context when pinned.
	m, cmd := toggleHeatmapViaPalette(t, m)
	m = runToolTestCmds(t, m, cmd, 8)
	snap := m.Heatmap().Snapshot()
	picked := -1
	for i := 0; i < store.HeatmapBuckets; i++ {
		if snap.ColTotals[i] > 0 {
			picked = i
		}
	}
	if picked < 0 {
		t.Fatal("expected non-empty heatmap bucket in test store")
	}
	m.selectHeatmapBucket(picked)
	if chip := m.AIContextChip(); chip.Kind != "burst" {
		t.Fatalf("expected burst chip, got %+v", chip)
	}
	m.ToggleAIContextPin()
	if !m.AIContextPinned() || !strings.Contains(m.ai.ctxText, "Burst window:") || !strings.Contains(m.ai.ctxText, "Sample traces:") {
		t.Fatalf("expected SelectedBucket payload on burst pin, got pinned=%v text=%q", m.AIContextPinned(), m.ai.ctxText)
	}

	// Verify View() performs zero getenv calls and zero extra glamour renders.
	envBefore := getenvCalls.Load()
	glamBefore := m.AIChat().EngineRenderCalls()
	first := m.View().Content
	for range 10 {
		if got := m.View().Content; got != first {
			t.Fatal("View() must be deterministic")
		}
	}
	if getenvCalls.Load() != envBefore || m.AIChat().EngineRenderCalls() != glamBefore {
		t.Fatalf("View() performed work/I/O: env %d->%d glamour %d->%d",
			envBefore, getenvCalls.Load(), glamBefore, m.AIChat().EngineRenderCalls())
	}
}

func TestAIActionAndToolPillsSafetyModes(t *testing.T) {
	st := newAIToolsTestStore()
	modes := []struct {
		name        string
		th          theme.Theme
		checkNoANSI bool
		checkASCII  bool
		checkTransp bool
	}{
		{name: "NO_COLOR", th: theme.NoColor(), checkNoANSI: true},
		{name: "ASCII", th: theme.Default(true).WithASCII(true), checkASCII: true},
		{name: "Transparent", th: theme.Default(true).WithTransparent(true), checkTransp: true},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{
				Store:       st,
				Mode:        ModeStdin,
				Theme:       &th,
				ASCII:       th.IsASCII(),
				Transparent: th.IsTransparent(),
				AIConfig:    &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"},
			})
			nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
			m = nm.(Model)
			m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

			m.ai.chat.AppendToolBadgeWithID("t1", "waterfall", "76f3cc95", "3 spans", false)
			nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionOpenWaterfall, TraceID: "76f3cc95"}})
			m = runToolTestCmds(t, nm.(Model), cmd, 8)
			nm, cmd = m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionApplyFilter, Expression: "svc:postgres lvl:error"}})
			m = runToolTestCmds(t, nm.(Model), cmd, 12)
			nm, cmd = m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionReturnToMain}})
			m = runToolTestCmds(t, nm.(Model), cmd, 8)
			// Undo return_to_main so active transition pill + undone pill are both rendered.
			m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
			m = runToolTestCmds(t, m, cmd, 8)

			fullView := m.View().Content
			chatView := m.AIChat().View()
			plain := ingest.StripControl(chatView)

			if !strings.Contains(plain, "returned to main table") || !strings.Contains(plain, "appl") || !strings.Contains(plain, "undone") {
				t.Fatalf("missing active or undone action pill in %s mode:\n%s", tc.name, plain)
			}
			// Verify full unclipped transition text is stored on the action item.
			var sawFullTransition bool
			for _, it := range m.AIChat().Items() {
				if it.ActionText == "returned to main table · applied svc:postgres lvl:error" {
					sawFullTransition = true
				}
			}
			if !sawFullTransition {
				t.Fatalf("missing full transition ActionText on chat item")
			}
			if tc.checkNoANSI && strings.Contains(fullView, "\x1b") {
				t.Fatalf("NO_COLOR emitted ANSI escapes")
			}
			if tc.checkASCII {
				if !strings.Contains(plain, "-> returned to main table") || !strings.Contains(plain, "ok waterfall") {
					t.Fatalf("ASCII pills missing ASCII icons:\n%s", plain)
				}
				for _, r := range ingest.StripControl(fullView) {
					if r > 127 {
						t.Fatalf("ASCII mode emitted non-ASCII rune %q (%U)", r, r)
					}
				}
			}
			if tc.checkTransp && uiHasBackgroundSGR(chatView) {
				t.Fatalf("Transparent mode emitted background SGR in AI chat pills")
			}
		})
	}
}

func TestAIFilterClearAndReturnToMainFromAllViews(t *testing.T) {
	setupModel := func() Model {
		st := newAIToolsTestStore()
		m := NewModel(Config{
			Store:          st,
			Mode:           ModeStdin,
			AIConfig:       &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"},
			NoticeDuration: 5 * time.Millisecond,
		})
		nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
		m = nm.(Model)
		// Position main table on row 1 (seq 2, orders) so scroll restore is verifiable.
		m.table.JumpTo(1, 2)
		m.syncFromStore()
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
		return m
	}

	enterView := func(t *testing.T, m Model, view string) Model {
		t.Helper()
		switch view {
		case "main":
			return m
		case "trace":
			// Move to slow trace entry (seq 4) and pivot to trace with an inner filter.
			m.table.JumpTo(3, 4)
			m.syncFromStore()
			cmd := m.pivotToSelectedTrace()
			m = runToolTestCmds(t, m, cmd, 8)
			// Apply an inner trace filter (svc:payment) to verify apply_filter replaces/normalizes to main.
			cmd = m.applyExprQuery("svc:payment", false)
			m = runToolTestCmds(t, m, cmd, 8)
			if !m.TraceActive() || m.WaterfallActive() {
				t.Fatalf("failed to enter trace view")
			}
			return m
		case "waterfall":
			m.table.JumpTo(3, 4)
			m.syncFromStore()
			m.openWaterfall()
			if !m.WaterfallActive() {
				t.Fatalf("failed to enter waterfall view")
			}
			return m
		case "diff":
			m.markA = testFastTraceID
			m.markB = testSlowTraceID
			cmd := m.openDiff()
			m = runToolTestCmds(t, m, cmd, 8)
			if !m.DiffActive() {
				t.Fatalf("failed to enter diff view")
			}
			return m
		case "context":
			m.table.JumpTo(3, 4)
			m.syncFromStore()
			cmd := m.openContext()
			m = runToolTestCmds(t, m, cmd, 8)
			if !m.ContextActive() {
				t.Fatalf("failed to enter context view")
			}
			return m
		default:
			t.Fatalf("unknown view %q", view)
			return m
		}
	}

	assertView := func(t *testing.T, m Model, view string) {
		t.Helper()
		if got := m.currentAIViewName(); got != view {
			t.Fatalf("view = %q, want %q (trace=%v wf=%v diff=%v ctx=%v)",
				got, view, m.TraceActive(), m.WaterfallActive(), m.DiffActive(), m.ContextActive())
		}
	}

	views := []string{"main", "trace", "waterfall", "diff", "context"}
	for _, view := range views {
		t.Run("apply_filter_from_"+view, func(t *testing.T) {
			m := enterView(t, setupModel(), view)
			origSeq := m.Table().SelectedSeq()
			origWFSeq := m.Waterfall().SelectedSeq()
			origExpr := m.ActiveExpr().Raw()

			nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionApplyFilter, Expression: "svc:postgres lvl:error"}})
			m = runToolTestCmds(t, nm.(Model), cmd, 12)

			// Must always land on main log table with the new expression filtering the full buffer.
			assertView(t, m, "main")
			if m.TraceActive() || m.WaterfallActive() || m.DiffActive() || m.ContextActive() {
				t.Fatalf("apply_filter from %s left sub-view active", view)
			}
			if !m.ActiveExpr().Active() || m.ActiveExpr().Raw() != "svc:postgres lvl:error" {
				t.Fatalf("apply_filter from %s expr = %q, want svc:postgres lvl:error", view, m.ActiveExpr().Raw())
			}
			if m.Table().TotalRows() != 1 {
				t.Fatalf("apply_filter from %s matched %d rows, want 1", view, m.Table().TotalRows())
			}
			plain := ingest.StripControl(m.AIChat().View())
			if view == "main" {
				if strings.Contains(plain, "returned to main table") {
					t.Fatalf("apply_filter on main should not claim return transition:\n%s", plain)
				}
				if !strings.Contains(plain, "→ applied svc:postgres lvl:error") {
					t.Fatalf("missing apply_filter pill on main:\n%s", plain)
				}
			} else {
				if !strings.Contains(plain, "→ returned to main table") {
					t.Fatalf("apply_filter from %s missing transition pill:\n%s", view, plain)
				}
			}

			// esc undo must restore the exact prior view, filter, scroll, and mark pill undone.
			m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
			m = runToolTestCmds(t, m, cmd, 12)
			assertView(t, m, view)
			if m.ActiveExpr().Raw() != origExpr {
				t.Fatalf("esc undo from %s expr = %q, want %q", view, m.ActiveExpr().Raw(), origExpr)
			}
			if view == "waterfall" {
				if m.Waterfall().SelectedSeq() != origWFSeq {
					t.Fatalf("esc undo waterfall seq = %d, want %d", m.Waterfall().SelectedSeq(), origWFSeq)
				}
			} else if view != "diff" {
				if m.Table().SelectedSeq() != origSeq {
					t.Fatalf("esc undo %s table seq = %d, want %d", view, m.Table().SelectedSeq(), origSeq)
				}
			}
			if !strings.Contains(ingest.StripControl(m.AIChat().View()), "undone") {
				t.Fatalf("esc undo from %s did not mark pill undone", view)
			}
		})

		t.Run("clear_filters_from_"+view, func(t *testing.T) {
			m := setupModel()
			// Seed a main-table filter when starting on main or diff so clear_filters has an effect.
			if view == "main" || view == "diff" {
				cmd := m.applyExprQuery("svc:orders", false)
				m = runToolTestCmds(t, m, cmd, 12)
			}
			m = enterView(t, m, view)
			origExpr := m.ActiveExpr().Raw()

			nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionClearFilters}})
			m = runToolTestCmds(t, nm.(Model), cmd, 12)

			assertView(t, m, "main")
			if m.ActiveExpr().Active() || m.Table().TotalRows() != 7 {
				t.Fatalf("clear_filters from %s failed: expr=%q rows=%d", view, m.ActiveExpr().Raw(), m.Table().TotalRows())
			}
			plain := ingest.StripControl(m.AIChat().View())
			if view == "main" {
				if !strings.Contains(plain, "→ cleared filters") || strings.Contains(plain, "returned to main table") {
					t.Fatalf("unexpected clear_filters pill on main:\n%s", plain)
				}
			} else {
				if !strings.Contains(plain, "→ returned to main table") {
					t.Fatalf("clear_filters from %s missing transition pill:\n%s", view, plain)
				}
			}

			// esc undo restores exact prior view and filter.
			m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
			m = runToolTestCmds(t, m, cmd, 12)
			assertView(t, m, view)
			if m.ActiveExpr().Raw() != origExpr {
				t.Fatalf("esc undo clear_filters from %s expr = %q, want %q", view, m.ActiveExpr().Raw(), origExpr)
			}
			if !strings.Contains(ingest.StripControl(m.AIChat().View()), "undone") {
				t.Fatalf("esc undo clear_filters from %s did not mark pill undone", view)
			}
		})

		t.Run("return_to_main_from_"+view, func(t *testing.T) {
			m := setupModel()
			// Keep a main filter active before entering diff to confirm no double-restore clobbering.
			if view == "diff" || view == "main" {
				m.table.JumpTo(1, 2)
				m.syncFromStore()
			}
			m = enterView(t, m, view)
			preMainSeq := uint64(2)
			if view == "trace" || view == "waterfall" || view == "context" {
				preMainSeq = 4 // we jumped to seq 4 before entering trace/waterfall/context
			}

			nm, cmd := m.Update(AIActionMsg{Action: ai.Action{Kind: ai.ActionReturnToMain}})
			m = runToolTestCmds(t, nm.(Model), cmd, 12)

			assertView(t, m, "main")
			if m.Table().SelectedSeq() != preMainSeq {
				t.Fatalf("return_to_main from %s table seq = %d, want %d", view, m.Table().SelectedSeq(), preMainSeq)
			}
			if !strings.Contains(ingest.StripControl(m.AIChat().View()), "→ returned to main table") {
				t.Fatalf("missing return_to_main action pill from %s", view)
			}

			// esc undo restores exact prior view and marks pill undone.
			m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
			m = runToolTestCmds(t, m, cmd, 12)
			assertView(t, m, view)
			if !strings.Contains(ingest.StripControl(m.AIChat().View()), "undone") {
				t.Fatalf("esc undo return_to_main from %s did not mark pill undone", view)
			}
		})
	}
}

func TestAIViewAwarePromptContextPayload(t *testing.T) {
	st := newAIToolsTestStore()
	var (
		mu          sync.Mutex
		lastSys     string
		lastUserTxt string
	)
	stub := &stubLanguageModel{
		provider: "ollama",
		model:    "qwen4",
		streamFn: func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			mu.Lock()
			lastSys = ""
			lastUserTxt = ""
			for _, msg := range call.Prompt {
				for _, part := range msg.Content {
					if tp, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
						if msg.Role == fantasy.MessageRoleSystem {
							lastSys += tp.Text
						} else if msg.Role == fantasy.MessageRoleUser {
							lastUserTxt += tp.Text
						}
					}
				}
			}
			mu.Unlock()
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "ok"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := ai.NewClient(ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, ai.WithModel(stub), ai.WithMaxRetries(0))
	m := NewModel(Config{
		Store:             st,
		Mode:              ModeStdin,
		AIClient:          client,
		AIConfig:          &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"},
		AISpinnerInterval: 5 * time.Millisecond,
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = nm.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

	askAndCheck := func(wantView, wantFilter, wantTrace string) {
		t.Helper()
		m.ai.chat.ClearMessages()
		cmd := m.startAIStream("where am I?")
		m = runToolTestCmds(t, m, cmd, 24)
		mu.Lock()
		sys, usr := lastSys, lastUserTxt
		mu.Unlock()
		if !strings.Contains(sys, "Current UI view: "+wantView) {
			t.Errorf("system prompt missing view %q:\n%s", wantView, sys)
		}
		for _, want := range []string{"view=" + wantView, "active_filter=" + wantFilter, "selected_trace_id=" + wantTrace} {
			if !strings.Contains(usr, want) {
				t.Errorf("context payload missing %q:\n%s", want, usr)
			}
		}
	}

	// Main view with active filter expression.
	cmd := m.applyExprQuery("svc:postgres", false)
	m = runToolTestCmds(t, m, cmd, 12)
	askAndCheck("main", "svc:postgres", testSlowTraceID)
	m = runToolTestCmds(t, m, m.clearFiltersAndRestore(), 12)

	// Waterfall view.
	m.table.JumpTo(3, 4)
	m.syncFromStore()
	m.openWaterfall()
	askAndCheck("waterfall", "none", testSlowTraceID)

	// Trace view.
	m = runToolTestCmds(t, m, m.exitWaterfallToTrace(), 8)
	askAndCheck("trace", "none", testSlowTraceID)
	m = runToolTestCmds(t, m, m.exitTraceView(), 8)

	// Diff view.
	m.markA = testFastTraceID
	m.markB = testSlowTraceID
	m = runToolTestCmds(t, m, m.openDiff(), 8)
	askAndCheck("diff", "none", testFastTraceID+" vs "+testSlowTraceID)
	m = runToolTestCmds(t, m, m.exitDiffView(), 8)

	// Context view.
	m.table.JumpTo(3, 4)
	m.syncFromStore()
	m = runToolTestCmds(t, m, m.openContext(), 8)
	askAndCheck("context", "none", testSlowTraceID)
}

func TestAIChronologicalStreamAndImmediateAIActionDispatch(t *testing.T) {
	st := newAIToolsTestStore()
	var (
		mu   sync.Mutex
		step int
	)
	// Gate step 1 so we can assert the left pane updated AND action pill appeared
	// BEFORE the final answer text arrives or finishes!
	step1Gate := make(chan struct{})
	actionSent := make(chan struct{})

	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			mu.Lock()
			cur := step
			step++
			mu.Unlock()
			if cur == 0 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t0"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t0", Delta: "Let me filter postgres errors on the main table."})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t0"})
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "call_filter",
						ToolCallName:  ai.ToolApplyFilter,
						ToolCallInput: `{"expression":"svc:postgres lvl:error"}`,
					})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
				}, nil
			}
			close(actionSent)
			<-step1Gate
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Filtered to 1 postgres error on `sp-slow-pg`."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$TEST_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0))

	m := NewModel(Config{
		Store:             st,
		Mode:              ModeStdin,
		AIClient:          client,
		AIConfig:          &ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol", APIKeyEnv: "$TEST_KEY"},
		AIGetenv:          func(string) string { return "ok" },
		AISpinnerInterval: 5 * time.Millisecond,
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	m = nm.(Model)
	// Start inside waterfall to also verify normalization + filter scan cmd aggregation.
	m.table.JumpTo(3, 4)
	m.syncFromStore()
	m.openWaterfall()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

	cmd := m.startAIStream("filter postgres errors")
	// Pump until step 0 tool + action events have been delivered while step 1 is gated.
	pending := []tea.Cmd{cmd}
	drainUntil := func(donePred func() bool) {
		for steps := 0; len(pending) > 0 && steps < 48; steps++ {
			cur := pending[0]
			pending = pending[1:]
			if cur == nil {
				continue
			}
			done := make(chan tea.Msg, 1)
			go func(fn tea.Cmd) { done <- fn() }(cur)
			var msg tea.Msg
			select {
			case msg = <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for AI stream event")
			}
			if msg == nil {
				continue
			}
			if batch, ok := msg.(tea.BatchMsg); ok {
				pending = append(pending, batch...)
				continue
			}
			switch msg.(type) {
			case AISpinnerTickMsg, NoticeClearMsg:
				continue
			}
			nm, nextCmd := m.Update(msg)
			m = nm.(Model)
			if nextCmd != nil {
				pending = append(pending, nextCmd)
			}
			if donePred() {
				return
			}
		}
	}

	drainUntil(func() bool {
		return !m.WaterfallActive() && m.ActiveExpr().Raw() == "svc:postgres lvl:error" && m.Table().TotalRows() == 1
	})
	<-actionSent

	// Mid-stream check BEFORE step 1 answer finishes:
	// 1) Stream is still in flight.
	// 2) Left pane already exited waterfall to main AND filter scan ran (1 matching row).
	// 3) Action pill is already visible below commentary.
	if !m.AIStreaming() {
		t.Fatal("expected stream to still be active while step 1 is gated")
	}
	if m.WaterfallActive() || m.TraceActive() {
		t.Fatal("expected immediate AIActionMsg dispatch to return to main table mid-stream")
	}
	if m.ActiveExpr().Raw() != "svc:postgres lvl:error" || m.Table().TotalRows() != 1 {
		t.Fatalf("expected filter scan aggregated from handleAIAction mid-stream: expr=%q rows=%d",
			m.ActiveExpr().Raw(), m.Table().TotalRows())
	}

	// Unblock step 1 so final answer streams beneath the tool & action pills.
	close(step1Gate)
	drainUntil(func() bool { return !m.AIStreaming() })
	if m.AIStreaming() {
		t.Fatal("expected stream to complete after unblocking step 1")
	}

	// Verify strict chronological rendering: commentary -> tool pill -> action pill -> final answer -> footer.
	plain := ingest.StripControl(m.AIChat().View())
	idxComment := strings.Index(plain, "Let me filter postgres errors")
	idxTool := strings.Index(plain, "✓ apply_filter")
	idxAction := strings.Index(plain, "→ returned to main table")
	idxFinal := strings.Index(plain, "Filtered to 1 postgres error")
	idxFooter := strings.Index(plain, "◇ gpt-6.2-sol")
	if !(idxComment >= 0 && idxComment < idxTool && idxTool < idxAction && idxAction < idxFinal && idxFinal < idxFooter) {
		t.Fatalf("expected chronological order (comment=%d < tool=%d < action=%d < final=%d < footer=%d):\n%s",
			idxComment, idxTool, idxAction, idxFinal, idxFooter, plain)
	}

	// Verify esc undo restores waterfall view and marks action pill undone.
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	m = runToolTestCmds(t, m, cmd, 12)
	if !m.WaterfallActive() || m.TraceID() != testSlowTraceID {
		t.Fatalf("esc undo must restore waterfall for %s: active=%v id=%q", testSlowTraceID, m.WaterfallActive(), m.TraceID())
	}
	if !strings.Contains(ingest.StripControl(m.AIChat().View()), "undone") {
		t.Fatal("expected action pill marked undone after esc")
	}
}
