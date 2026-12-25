package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/diff"
)

func buildDiffTestStore() *store.Store {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	appendSpan := func(traceID, spanID, parentID, svc, msg string, lvl parser.Level, endOff, dur time.Duration, hasDur bool) {
		e := parser.Entry{
			HasTime:      true,
			Time:         base.Add(endOff),
			Level:        lvl,
			Service:      svc,
			Message:      msg,
			TraceID:      traceID,
			SpanID:       spanID,
			ParentSpanID: parentID,
			HasDuration:  hasDur,
			Duration:     dur,
			IsJSON:       true,
			Fields: map[string]any{
				"service":  svc,
				"msg":      msg,
				"trace_id": traceID,
				"span_id":  spanID,
			},
			Raw: fmt.Sprintf(`{"service":%q,"msg":%q,"trace_id":%q}`, svc, msg, traceID),
		}
		st.Append(e)
	}

	// Row 1: untagged line (no trace ID).
	appendSpan("", "", "", "worker", "background heartbeat", parser.LevelInfo, 0, 0, false)

	// Trace A (healthy checkout, 5 spans, 100ms, 0 errors): seqs 2..6.
	appendSpan("tr-alpha-1111", "a-auth", "a-root", "auth", "verify jwt", parser.LevelInfo, 20*time.Millisecond, 15*time.Millisecond, true)
	appendSpan("tr-alpha-1111", "a-pg", "a-ord", "postgres", "SELECT stock", parser.LevelDebug, 35*time.Millisecond, 10*time.Millisecond, true)
	appendSpan("tr-alpha-1111", "a-pay", "a-ord", "payment", "charge ok", parser.LevelInfo, 80*time.Millisecond, 35*time.Millisecond, true)
	appendSpan("tr-alpha-1111", "a-ord", "a-root", "orders", "order ok", parser.LevelInfo, 90*time.Millisecond, 65*time.Millisecond, true)
	appendSpan("tr-alpha-1111", "a-root", "", "api-gateway", "POST /checkout", parser.LevelInfo, 100*time.Millisecond, 100*time.Millisecond, true)

	// Trace B (slow failing checkout, 5 spans, 720ms, 3 errors): seqs 7..11.
	appendSpan("tr-bravo-2222", "b-auth", "b-root", "auth", "verify jwt", parser.LevelInfo, 1018*time.Millisecond, 12*time.Millisecond, true)
	appendSpan("tr-bravo-2222", "b-pay", "b-ord", "payment", "charge timeout", parser.LevelError, 1690*time.Millisecond, 650*time.Millisecond, true)
	appendSpan("tr-bravo-2222", "b-pt", "b-ord", "orders", "retry queued", parser.LevelWarn, 1695*time.Millisecond, 0, false)
	appendSpan("tr-bravo-2222", "b-ord", "b-root", "orders", "order failed", parser.LevelError, 1710*time.Millisecond, 680*time.Millisecond, true)
	appendSpan("tr-bravo-2222", "b-root", "", "api-gateway", "POST /checkout", parser.LevelError, 1720*time.Millisecond, 720*time.Millisecond, true)

	// Trace C (third trace for slide test): seq 12.
	appendSpan("tr-charlie-3333", "c-root", "", "api-gateway", "GET /health", parser.LevelInfo, 2000*time.Millisecond, 5*time.Millisecond, true)

	return st
}

func TestModelMarkTransitionsAndGuardNotices(t *testing.T) {
	st := buildDiffTestStore()
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	// 1. d with 0 marks shows timed notice and makes zero state change.
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("d with 0 marks should return timed notice cmd")
	}
	if m.DiffActive() || m.Notice() == "" {
		t.Fatalf("d with 0 marks: diffActive=%v notice=%q", m.DiffActive(), m.Notice())
	}

	// 2. Move to top (seq 1: untagged line) -> m shows notice, marks remain empty.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if cmd == nil || !strings.Contains(m.Notice(), "No correlation ID") {
		t.Fatalf("m on untagged line: cmd=%v notice=%q", cmd != nil, m.Notice())
	}
	if a, b := m.MarkedTraces(); a != "" || b != "" {
		t.Fatalf("marks after untagged m = (%q, %q), want empty", a, b)
	}

	// 3. Move to seq 2 (Trace A) -> mark A.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if cmd == nil {
		t.Fatal("m for Trace A should return timed notice cmd")
	}
	if a, b := m.MarkedTraces(); a != "tr-alpha-1111" || b != "" {
		t.Fatalf("after marking A: (%q, %q), want (tr-alpha-1111, \"\")", a, b)
	}

	// 4. d with only 1 mark shows timed notice with zero state change.
	preCur := m.Table().Cursor()
	preSeq := m.Table().SelectedSeq()
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	if cmd == nil || m.DiffActive() || !strings.Contains(m.Notice(), "Mark a second trace") {
		t.Fatalf("d with 1 mark: cmd=%v diff=%v notice=%q", cmd != nil, m.DiffActive(), m.Notice())
	}
	if m.Table().Cursor() != preCur || m.Table().SelectedSeq() != preSeq {
		t.Fatalf("d with 1 mark altered cursor/seq")
	}

	// 5. Move to Trace B (seq 7) -> mark B (A, B).
	for range 5 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if a, b := m.MarkedTraces(); a != "tr-alpha-1111" || b != "tr-bravo-2222" {
		t.Fatalf("after marking B: (%q, %q), want (tr-alpha-1111, tr-bravo-2222)", a, b)
	}

	// 6. Move to Trace C (seq 12) -> slide (A, B) -> (B, C).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if a, b := m.MarkedTraces(); a != "tr-bravo-2222" || b != "tr-charlie-3333" {
		t.Fatalf("after marking C (slide): (%q, %q), want (tr-bravo-2222, tr-charlie-3333)", a, b)
	}

	// 7. Re-mark current B (Trace C) -> unmarks B, leaving (B, "").
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if a, b := m.MarkedTraces(); a != "tr-bravo-2222" || b != "" {
		t.Fatalf("after unmarking B: (%q, %q), want (tr-bravo-2222, \"\")", a, b)
	}

	// 8. Re-mark Trace C -> (B, C), then move to Trace B and unmark A -> shifts C to A (C, "").
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if a, b := m.MarkedTraces(); a != "tr-charlie-3333" || b != "" {
		t.Fatalf("after unmarking A: (%q, %q), want (tr-charlie-3333, \"\")", a, b)
	}

	// 9. Unmark remaining Trace C -> ("", "").
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	if a, b := m.MarkedTraces(); a != "" || b != "" {
		t.Fatalf("after unmarking sole mark: (%q, %q), want empty", a, b)
	}
}

func TestModelMarkAndDiffIgnoredUnderAllOverlays(t *testing.T) {
	st := buildDiffTestStore()
	newReady := func() Model {
		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)
		// Mark Trace A (seq 2) and Trace B (seq 11) so d would open diff if not ignored.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
		m = next.(Model)
		// Move to Trace C so m would slide marks if not ignored.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
		m = next.(Model)
		return m
	}

	overlaysToTest := []struct {
		name string
		open func(m Model) Model
	}{
		{"help", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
			return next.(Model)
		}},
		{"inspector", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			return next.(Model)
		}},
		{"service_picker", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
			return next.(Model)
		}},
		{"field_picker", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
			return next.(Model)
		}},
		{"theme_picker", func(m Model) Model {
			m.OpenThemePicker()
			return m
		}},
		{"export", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
			return next.(Model)
		}},
		{"quit", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
			return next.(Model)
		}},
		{"search", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
			return next.(Model)
		}},
		{"expr", func(m Model) Model {
			next, _ := m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
			return next.(Model)
		}},
	}

	for _, tc := range overlaysToTest {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.open(newReady())
			next, _ := m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
			m = next.(Model)
			next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
			m = next.(Model)

			if m.DiffActive() {
				t.Fatalf("overlay %s: d unexpectedly opened diff view", tc.name)
			}
			a, b := m.MarkedTraces()
			if a != "tr-alpha-1111" || b != "tr-bravo-2222" {
				t.Fatalf("overlay %s: m unexpectedly mutated marks to (%q, %q)", tc.name, a, b)
			}
		})
	}
}

func TestModelTwoTraceDiffInspectCopyErrorsQuitAndOneLayerEsc(t *testing.T) {
	st := buildDiffTestStore()
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m = next.(Model)

	// Mark Trace A (seq 2) and Trace B (seq 7).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	for range 5 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)

	// Verify table shows A/B markers and header shows mark chip.
	mainPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(mainPlain, "mark:A,B (d)") {
		t.Errorf("main header missing mark chip:\n%s", mainPlain)
	}

	// Apply a filter ('e' errors-only) and move to a specific row (follow=false)
	// so we can verify one-layer esc restores filters and scroll position.
	m, _ = pressChar(t, m, 'e', true)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	preSeq := m.Table().SelectedSeq()
	preCur := m.Table().Cursor()
	preOff := m.Table().Offset()
	preFollow := m.Table().Follow()
	if !m.ErrorsOnly() || preFollow {
		t.Fatalf("pre-diff state = (errOnly=%v follow=%v)", m.ErrorsOnly(), preFollow)
	}

	// Press d -> enter aligned diff view.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	if !m.DiffActive() || m.ActiveDiff() == nil {
		t.Fatal("d with 2 marks did not open diff view")
	}

	diffPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"DIFF", "5 vs 5 spans", "+620ms", "err 0→3", "api-gateway", "auth", "orders", "postgres", "payment", "+615ms", "-3ms", "only A", "only B", "[ERR+]"} {
		if !strings.Contains(diffPlain, want) {
			t.Errorf("diff view missing %q:\n%s", want, diffPlain)
		}
	}

	// Row 0 is matched api-gateway (seq 6 in A, seq 11 in B).
	// Default inspect side is B -> enter inspects seq 11.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || m.Inspector().Entry().Seq != 11 {
		t.Fatalf("enter on matched row (side B): open=%v seq=%d, want true/11", m.InspectorOpen(), m.Inspector().Entry().Seq)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.InspectorOpen() || !m.DiffActive() {
		t.Fatalf("esc from inspector should stay in diff: inspector=%v diff=%v", m.InspectorOpen(), m.DiffActive())
	}

	// Press tab -> switches inspect side to A -> enter inspects seq 6.
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if cmd == nil || m.DiffView().InspectSide() != diff.SideA {
		t.Fatalf("tab side toggle: side=%v cmd=%v", m.DiffView().InspectSide(), cmd != nil)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || m.Inspector().Entry().Seq != 6 {
		t.Fatalf("enter on matched row (side A): open=%v seq=%d, want true/6", m.InspectorOpen(), m.Inspector().Entry().Seq)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)

	// y copies selected line; Y copies active side trace.
	next, copyLineCmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	m = next.(Model)
	if copyLineCmd == nil || !strings.Contains(m.Notice(), "Copied") {
		t.Fatalf("y in diff: cmd=%v notice=%q", copyLineCmd != nil, m.Notice())
	}
	next, copyTraceCmd := m.Update(tea.KeyPressMsg{Code: 'Y', Text: "Y"})
	m = next.(Model)
	if copyTraceCmd == nil || !strings.Contains(m.Notice(), "Copied") {
		t.Fatalf("Y in diff: cmd=%v notice=%q", copyTraceCmd != nil, m.Notice())
	}

	// n jumps to next error row (orders, row 2), then payment (row 4), then wraps to api-gateway (row 0).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = next.(Model)
	if m.DiffView().Cursor() != 2 {
		t.Fatalf("n #1 cursor = %d, want 2 (orders)", m.DiffView().Cursor())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = next.(Model)
	if m.DiffView().Cursor() != 4 {
		t.Fatalf("n #2 cursor = %d, want 4 (payment)", m.DiffView().Cursor())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	m = next.(Model)
	if m.DiffView().Cursor() != 0 || !strings.Contains(m.Notice(), "Wrapped") {
		t.Fatalf("n #3 wrap: cursor=%d notice=%q", m.DiffView().Cursor(), m.Notice())
	}

	// q opens quit confirmation dialog from diff view; esc cancels back to diff view.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if !m.QuitOpen() || !m.DiffActive() {
		t.Fatalf("q in diff: quitOpen=%v diffActive=%v, want true/true", m.QuitOpen(), m.DiffActive())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.QuitOpen() || !m.DiffActive() {
		t.Fatalf("esc from quit dialog: quitOpen=%v diffActive=%v, want false/true", m.QuitOpen(), m.DiffActive())
	}

	// One-layer esc exits diff view and restores exact previous filters & scroll.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.DiffActive() {
		t.Fatal("esc should exit diff view")
	}
	if !m.ErrorsOnly() || m.Table().SelectedSeq() != preSeq || m.Table().Cursor() != preCur || m.Table().Offset() != preOff || m.Table().Follow() != preFollow {
		t.Fatalf("after esc: errOnly=%v seq=%d cur=%d off=%d follow=%v, want true/%d/%d/%d/%v",
			m.ErrorsOnly(), m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Table().Follow(),
			preSeq, preCur, preOff, preFollow)
	}

	// Enter diff from waterfall view -> one-layer esc returns directly to waterfall.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall active")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	if !m.DiffActive() {
		t.Fatal("expected diff active from waterfall")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.DiffActive() || !m.WaterfallActive() {
		t.Fatalf("one-layer esc from diff should return to waterfall: diff=%v wf=%v", m.DiffActive(), m.WaterfallActive())
	}

	// Enter diff from context view -> one-layer esc returns directly to context view.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
	m = next.(Model)
	if !m.ContextActive() {
		t.Fatal("expected context active")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	if !m.DiffActive() {
		t.Fatal("expected diff active from context")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.DiffActive() || !m.ContextActive() {
		t.Fatalf("one-layer esc from diff should return to context: diff=%v ctx=%v", m.DiffActive(), m.ContextActive())
	}
}

func TestModelDiffEvictedTraceBannersAndReadableRemainingSide(t *testing.T) {
	// Small ring buffer so older marked trace A evicts while trace B remains live.
	st := store.New(store.Config{MaxEntries: 6})
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	appendEntry := func(traceID, spanID, svc, msg string, lvl parser.Level, off, dur time.Duration) {
		st.Append(parser.Entry{
			HasTime:     true,
			Time:        base.Add(off),
			Level:       lvl,
			Service:     svc,
			Message:     msg,
			TraceID:     traceID,
			SpanID:      spanID,
			HasDuration: true,
			Duration:    dur,
		})
	}

	// Trace A (2 spans) then Trace B (2 spans).
	appendEntry("evict-a-0001", "a1", "api", "trace-a root", parser.LevelInfo, 10*time.Millisecond, 10*time.Millisecond)
	appendEntry("evict-a-0001", "a2", "db", "trace-a db", parser.LevelInfo, 20*time.Millisecond, 5*time.Millisecond)
	appendEntry("live-b-0002", "b1", "api", "trace-b root", parser.LevelInfo, 30*time.Millisecond, 15*time.Millisecond)
	appendEntry("live-b-0002", "b2", "payment", "trace-b timeout", parser.LevelError, 90*time.Millisecond, 60*time.Millisecond)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 22})
	m = next.(Model)

	// Mark Trace A (row 0) and Trace B (row 2).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m = next.(Model)

	// Push 4 filler entries so Trace A (seqs 1..2) is evicted while Trace B (seqs 3..4) remains live.
	for i := range 4 {
		appendEntry("filler-c", fmt.Sprintf("f%d", i), "worker", "filler", parser.LevelInfo, time.Duration(100+i)*time.Millisecond, time.Millisecond)
	}

	// Open diff -> explicit Trace A evicted banner, Trace B spans remain readable & inspectable!
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m = next.(Model)
	if !m.DiffActive() || !m.ActiveDiff().MissingA || m.ActiveDiff().MissingB {
		t.Fatalf("evicted A diff state: active=%v missA=%v missB=%v", m.DiffActive(), m.ActiveDiff().MissingA, m.ActiveDiff().MissingB)
	}
	plain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"Trace A", "evicted or absent", "showing Trace B only", "trace-b root", "trace-b timeout", "only B"} {
		if !strings.Contains(plain, want) {
			t.Errorf("evicted-A diff view missing %q:\n%s", want, plain)
		}
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || m.Inspector().Entry().Entry.TraceID != "live-b-0002" {
		t.Fatalf("remaining Trace B should be inspectable: open=%v trace=%q", m.InspectorOpen(), m.Inspector().Entry().Entry.TraceID)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)

	// Evict Trace B too while diff is open and deliver live store update.
	for i := range 6 {
		appendEntry("filler-d", fmt.Sprintf("d%d", i), "worker", "filler2", parser.LevelInfo, time.Duration(200+i)*time.Millisecond, time.Millisecond)
	}
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.ActiveDiff().MissingA || !m.ActiveDiff().MissingB || m.DiffView().RowCount() != 0 {
		t.Fatalf("both-evicted state = (missA=%v missB=%v rows=%d)", m.ActiveDiff().MissingA, m.ActiveDiff().MissingB, m.DiffView().RowCount())
	}
	bothPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(bothPlain, "Traces A") || !strings.Contains(bothPlain, "evicted or absent") || !strings.Contains(bothPlain, "Both marked traces were evicted") {
		t.Errorf("both-evicted diff missing banner/empty text:\n%s", bothPlain)
	}

	// Also verify the symmetric case: Trace B evicted while Trace A remains live and readable.
	st2 := store.New(store.Config{MaxEntries: 4})
	appendTo := func(traceID, spanID, svc, msg string, off, dur time.Duration) {
		st2.Append(parser.Entry{
			HasTime:     true,
			Time:        base.Add(off),
			Level:       parser.LevelInfo,
			Service:     svc,
			Message:     msg,
			TraceID:     traceID,
			SpanID:      spanID,
			HasDuration: true,
			Duration:    dur,
		})
	}
	appendTo("evict-b-0002", "b1", "payment", "trace-b gone", 10*time.Millisecond, 10*time.Millisecond)
	appendTo("live-a-0001", "a1", "api", "trace-a alive", 20*time.Millisecond, 20*time.Millisecond)

	m2 := NewModel(Config{Store: st2, Mode: ModeStdin})
	next, _ = m2.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m2 = next.(Model)
	// Mark Trace A (row 1) first, then Trace B (row 0).
	next, _ = m2.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m2 = next.(Model)
	next, _ = m2.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m2 = next.(Model)
	next, _ = m2.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m2 = next.(Model)
	next, _ = m2.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
	m2 = next.(Model)
	// Push 3 filler entries so evict-b-0002 (seq 1) evicts while live-a-0001 (seq 2) remains live.
	for i := range 3 {
		appendTo("filler-e", fmt.Sprintf("e%d", i), "worker", "pad", time.Duration(30+i)*time.Millisecond, time.Millisecond)
	}
	next, _ = m2.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	m2 = next.(Model)
	if !m2.DiffActive() || m2.ActiveDiff().MissingA || !m2.ActiveDiff().MissingB {
		t.Fatalf("evicted B diff state: active=%v missA=%v missB=%v", m2.DiffActive(), m2.ActiveDiff().MissingA, m2.ActiveDiff().MissingB)
	}
	bEvictedPlain := ingest.StripControl(m2.View().Content)
	for _, want := range []string{"Trace B", "evicted or absent", "showing Trace A only", "trace-a alive", "only A"} {
		if !strings.Contains(bEvictedPlain, want) {
			t.Errorf("evicted-B diff view missing %q:\n%s", want, bEvictedPlain)
		}
	}
	next, _ = m2.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m2 = next.(Model)
	if !m2.InspectorOpen() || m2.Inspector().Entry().Entry.TraceID != "live-a-0001" {
		t.Fatalf("remaining Trace A should be inspectable: open=%v trace=%q", m2.InspectorOpen(), m2.Inspector().Entry().Entry.TraceID)
	}
}

func TestModelDiffCyclicTracesNoColorASCIIAndHelp(t *testing.T) {
	st := loadSpansStore(t)

	cases := []struct {
		name  string
		th    theme.Theme
		ascii bool
		w, h  int
	}{
		{"dark-80x24", theme.Default(true), false, 80, 24},
		{"light-180x50", theme.Default(false), false, 180, 50},
		{"no-color-80x24", theme.NoColor(), false, 80, 24},
		{"ascii-no-color-80x24", theme.NoColor(), true, 80, 24},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th, ASCII: tc.ascii})
			next, _ := m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = next.(Model)

			// Mark first trace (a94f...) and second cyclic/orphan/dup trace (b102...).
			next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
			m = next.(Model)
			next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
			m = next.(Model)
			next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
			m = next.(Model)
			next, _ = m.Update(tea.KeyPressMsg{Code: 'm', Text: "m"})
			m = next.(Model)

			next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
			m = next.(Model)
			if !m.DiffActive() {
				t.Fatal("expected diff active")
			}

			out := m.View().Content
			lines := strings.Split(out, "\n")
			if len(lines) != tc.h {
				t.Fatalf("rendered %d lines, want %d", len(lines), tc.h)
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w != tc.w {
					t.Errorf("line %d width = %d, want %d", i, w, tc.w)
				}
			}

			if tc.th.IsNoColor() && strings.Contains(out, "\x1b") {
				t.Fatalf("NO_COLOR emitted ANSI: %q", out)
			}
			if tc.ascii {
				plain := ingest.StripControl(out)
				for i := 0; i < len(plain); i++ {
					if plain[i] >= 0x80 {
						t.Fatalf("ASCII mode emitted non-ASCII byte 0x%02x in:\n%s", plain[i], plain)
					}
				}
			}

			plain := ingest.StripControl(out)
			for _, want := range []string{"DIFF", "1 cycle broken", "1 orphan", "1 duplicate span_id"} {
				if !strings.Contains(plain, want) {
					t.Errorf("cyclic diff missing %q:\n%s", want, plain)
				}
			}

			// Verify ? help overlay documents m and d bindings.
			next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
			m = next.(Model)
			helpPlain := m.help.PlainText()
			if !strings.Contains(helpPlain, "mark trace") || !strings.Contains(helpPlain, "diff traces") {
				t.Errorf("help overlay missing mark/diff docs:\n%s", helpPlain)
			}
		})
	}
}
