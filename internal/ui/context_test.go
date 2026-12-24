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
)

func keyNextError() tea.KeyPressMsg { return tea.KeyPressMsg{Code: 'n', Text: "n"} }
func keyPrevError() tea.KeyPressMsg { return tea.KeyPressMsg{Code: 'N', Text: "N"} }
func keyContext() tea.KeyPressMsg   { return tea.KeyPressMsg{Code: 'c', Text: "c"} }
func keyEsc() tea.KeyPressMsg       { return tea.KeyPressMsg{Code: tea.KeyEscape} }

func TestModelErrorJumpUnfilteredPausedAndWrap(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// 25 entries; errors at seq 3, 12, 22.
	for i := 1; i <= 25; i++ {
		lvl := parser.LevelInfo
		if i == 3 || i == 12 || i == 22 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   lvl,
			Service: "api",
			Message: fmt.Sprintf("entry-%02d", i),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 14}) // compact body to test off-screen centering
	m = next.(Model)

	// Initially in follow mode at seq 25. Press N (prev error) -> jumps to seq 22, disables follow.
	m, _ = pressKey(m, keyPrevError())
	if m.Table().Follow() || m.Table().SelectedSeq() != 22 {
		t.Fatalf("N from seq 25: follow=%v seq=%d, want false/22", m.Table().Follow(), m.Table().SelectedSeq())
	}
	if m.Notice() != "" {
		t.Fatalf("non-wrapped N set unexpected notice: %q", m.Notice())
	}

	// Shift+n representation also works for previous error.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'n', Mod: tea.ModShift})
	if m.Table().SelectedSeq() != 12 {
		t.Fatalf("shift+n from seq 22: seq=%d, want 12", m.Table().SelectedSeq())
	}

	// N again -> seq 3.
	m, _ = pressKey(m, keyPrevError())
	if m.Table().SelectedSeq() != 3 {
		t.Fatalf("N from seq 12: seq=%d, want 3", m.Table().SelectedSeq())
	}

	// N at first error wraps to last error (seq 22) with notice.
	m, _ = pressKey(m, keyPrevError())
	if m.Table().SelectedSeq() != 22 || !strings.Contains(m.Notice(), "Wrapped to last error") {
		t.Fatalf("wrapped N: seq=%d notice=%q, want 22 / Wrapped to last error", m.Table().SelectedSeq(), m.Notice())
	}

	// n at last error wraps to first error (seq 3) with notice.
	m, _ = pressKey(m, keyNextError())
	if m.Table().SelectedSeq() != 3 || !strings.Contains(m.Notice(), "Wrapped to first error") {
		t.Fatalf("wrapped n: seq=%d notice=%q, want 3 / Wrapped to first error", m.Table().SelectedSeq(), m.Notice())
	}

	// n moves forward without wrap to seq 12.
	m, _ = pressKey(m, keyNextError())
	if m.Table().SelectedSeq() != 12 || m.Notice() != "" {
		t.Fatalf("n from 3: seq=%d notice=%q, want 12 / empty", m.Table().SelectedSeq(), m.Notice())
	}

	// Pause at seq 25, then append a new error at seq 26 -> n/N must NOT jump above pausedAtSeq.
	m, _ = pressKey(m, spaceKeyMsg())
	st.Append(parser.Entry{
		Time:    base.Add(260 * time.Millisecond),
		HasTime: true,
		Level:   parser.LevelError,
		Service: "api",
		Message: "post-pause-err",
	})
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)

	m, _ = pressKey(m, keyNextError()) // 12 -> 22
	if m.Table().SelectedSeq() != 22 {
		t.Fatalf("paused n from 12: seq=%d, want 22", m.Table().SelectedSeq())
	}
	m, _ = pressKey(m, keyNextError()) // 22 -> wraps to 3, skipping post-pause seq 26!
	if m.Table().SelectedSeq() != 3 || !strings.Contains(m.Notice(), "Wrapped to first error") {
		t.Fatalf("paused n from 22 leaked post-pause error: seq=%d notice=%q", m.Table().SelectedSeq(), m.Notice())
	}

	// Resume -> post-pause error seq 26 is now reachable.
	m, _ = pressKey(m, spaceKeyMsg())
	m, _ = pressKey(m, keyPrevError()) // from 3 wraps to 26
	if m.Table().SelectedSeq() != 26 {
		t.Fatalf("resumed N from 3: seq=%d, want 26", m.Table().SelectedSeq())
	}
}

func TestModelErrorJumpEdgeCasesFilteredTraceAndWaterfall(t *testing.T) {
	// 1. No errors and single error notices.
	stEmpty := store.New(store.Config{MaxEntries: 20})
	stEmpty.Append(parser.Entry{Level: parser.LevelInfo, Service: "api", Message: "ok-1"})
	stEmpty.Append(parser.Entry{Level: parser.LevelWarn, Service: "api", Message: "warn-2"})

	m := NewModel(Config{Store: stEmpty, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m = next.(Model)
	m, _ = pressKey(m, keyNextError())
	if !strings.Contains(m.Notice(), "No errors") {
		t.Fatalf("no-error notice = %q, want 'No errors...'", m.Notice())
	}

	// Add sole error at seq 3 -> jump to it, then pressing n reports no other errors.
	stEmpty.Append(parser.Entry{Level: parser.LevelError, Service: "api", Message: "boom-3"})
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"}) // seq 1
	m, _ = pressKey(m, keyNextError())
	if m.Table().SelectedSeq() != 3 {
		t.Fatalf("jump to sole error: seq=%d, want 3", m.Table().SelectedSeq())
	}
	m, _ = pressKey(m, keyNextError())
	if m.Table().SelectedSeq() != 3 || !strings.Contains(m.Notice(), "No other errors") {
		t.Fatalf("second n on sole error: seq=%d notice=%q", m.Table().SelectedSeq(), m.Notice())
	}

	// 2. Filtered view (search, service, level excluding error, pending scan).
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{Time: base.Add(300 * time.Millisecond), HasTime: true, Duration: 300 * time.Millisecond, HasDuration: true, Level: parser.LevelError, Service: "gw", TraceID: "tr-1", SpanID: "sp-root", Message: "checkout failed"},                     // seq 1
		{Time: base.Add(50 * time.Millisecond), HasTime: true, Duration: 40 * time.Millisecond, HasDuration: true, Level: parser.LevelInfo, Service: "auth", TraceID: "tr-1", SpanID: "sp-auth", ParentSpanID: "sp-root", Message: "ok"},          // seq 2
		{Time: base.Add(150 * time.Millisecond), HasTime: true, Duration: 80 * time.Millisecond, HasDuration: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-1", SpanID: "sp-pay", ParentSpanID: "sp-root", Message: "pay timeout"}, // seq 3
		{Time: base.Add(400 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-2", Message: "other pay timeout"},                                                                                          // seq 4
	})

	fm := NewModel(Config{Store: st, Mode: ModeStdin})
	fm.table.SetLocation(time.UTC)
	next, _ = fm.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	fm = next.(Model)

	// Open service picker -> filter to "pay" (seqs 3 and 4, both errors).
	fm, _ = pressKey(fm, tea.KeyPressMsg{Code: 's', Text: "s"})
	fm = typePickerChars(fm, "pay")
	fm, cmd := pressKey(fm, tea.KeyPressMsg{Code: tea.KeyEnter})
	// While async filter scan is still pending (before cmd executes), n shows pending notice.
	fm, _ = pressKey(fm, keyNextError())
	if !strings.Contains(fm.Notice(), "Filtering in progress") {
		t.Fatalf("pending filter n notice = %q, want 'Filtering in progress...'", fm.Notice())
	}
	fm = runPickerFilterCmd(t, fm, cmd)

	// Filtered rows: [seq 3, seq 4]; starts at bottom (seq 4).
	fm, _ = pressKey(fm, keyPrevError()) // 4 -> 3
	if fm.Table().SelectedSeq() != 3 {
		t.Fatalf("filtered N: seq=%d, want 3", fm.Table().SelectedSeq())
	}
	fm, _ = pressKey(fm, keyNextError()) // 3 -> 4
	if fm.Table().SelectedSeq() != 4 {
		t.Fatalf("filtered n: seq=%d, want 4", fm.Table().SelectedSeq())
	}

	// Disable ERROR level (key '4') -> n reports no errors match filters.
	fm, cmd = pressKey(fm, tea.KeyPressMsg{Code: '4', Text: "4"})
	fm = runPickerFilterCmd(t, fm, cmd)
	fm, _ = pressKey(fm, keyNextError())
	if !strings.Contains(fm.Notice(), "No errors match") {
		t.Fatalf("error-excluded filter n notice = %q", fm.Notice())
	}

	// Clear filters, pivot into trace tr-1 (chronological order: seq 2 auth INF, seq 3 pay ERR, seq 1 gw ERR).
	fm, _ = pressKey(fm, keyEsc())
	fm, _ = pressKey(fm, tea.KeyPressMsg{Code: 'g', Text: "g"}) // seq 1 (tr-1)
	fm, _ = pressKey(fm, tea.KeyPressMsg{Code: 't', Text: "t"})
	if !fm.TraceActive() || fm.Table().SelectedSeq() != 1 {
		t.Fatalf("trace pivot: active=%v seq=%d", fm.TraceActive(), fm.Table().SelectedSeq())
	}
	// Chronological trace rows are [seq 2 (INF), seq 3 (ERR), seq 1 (ERR)]; cursor is at index 2 (seq 1).
	fm, _ = pressKey(fm, keyPrevError()) // visual prev error -> index 1 (seq 3)
	if fm.Table().SelectedSeq() != 3 || fm.Table().Cursor() != 1 {
		t.Fatalf("trace N: cur=%d seq=%d, want 1/3", fm.Table().Cursor(), fm.Table().SelectedSeq())
	}
	fm, _ = pressKey(fm, keyNextError()) // visual next error -> index 2 (seq 1)
	if fm.Table().SelectedSeq() != 1 || fm.Table().Cursor() != 2 {
		t.Fatalf("trace n: cur=%d seq=%d, want 2/1", fm.Table().Cursor(), fm.Table().SelectedSeq())
	}

	// Switch to waterfall (w) -> pre-order spans are [seq 1 (root ERR), seq 2 (auth INF), seq 3 (pay ERR)].
	fm, _ = pressKey(fm, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !fm.WaterfallActive() || fm.Waterfall().SelectedSeq() != 1 {
		t.Fatalf("waterfall open: active=%v seq=%d", fm.WaterfallActive(), fm.Waterfall().SelectedSeq())
	}
	fm, _ = pressKey(fm, keyNextError()) // seq 1 -> seq 3
	if fm.Waterfall().SelectedSeq() != 3 {
		t.Fatalf("waterfall n: seq=%d, want 3", fm.Waterfall().SelectedSeq())
	}
	fm, _ = pressKey(fm, keyNextError()) // seq 3 -> wraps to seq 1
	if fm.Waterfall().SelectedSeq() != 1 || !strings.Contains(fm.Notice(), "Wrapped to first error") {
		t.Fatalf("waterfall wrapped n: seq=%d notice=%q", fm.Waterfall().SelectedSeq(), fm.Notice())
	}
}

func TestModelContextScopesTraceServiceAndStreamFallback(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// 1. Trace scope: 15 entries in tr-A (out of order arrival, sorted chronologically)
	// interleaved with noise. Context shows ±5 (11 lines) around anchor, unfiltered!
	t.Run("same_trace_chronological_unfiltered", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		for i := 1; i <= 15; i++ {
			lvl := parser.LevelInfo
			if i == 8 {
				lvl = parser.LevelError
			}
			// Reverse arrival order for entries 1..15 to verify chronological sorting.
			ts := base.Add(time.Duration(16-i) * 10 * time.Millisecond)
			st.Append(parser.Entry{
				Time:    ts,
				HasTime: true,
				Level:   lvl,
				Service: "orders",
				TraceID: "tr-ctx-1",
				Message: fmt.Sprintf("step-%02d", 16-i),
			})
			st.Append(parser.Entry{
				Time:    ts,
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "noise",
				TraceID: "tr-other",
				Message: "unrelated",
			})
		}

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		m.table.SetLocation(time.UTC)
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		// Filter to errors only ('e') -> only 1 row visible (seq 15, step-08).
		m, cmd := pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
		m = runPickerFilterCmd(t, m, cmd)
		if m.Table().TotalRows() != 1 {
			t.Fatalf("errors-only rows = %d, want 1", m.Table().TotalRows())
		}
		anchorSeq := m.Table().SelectedSeq() // seq 15 (step-08)

		// Press 'c' -> enters trace context showing step-03..step-13 (11 lines, unfiltered!).
		m, _ = pressKey(m, keyContext())
		if !m.ContextActive() || m.ContextScope() != ContextScopeTrace || m.ContextAnchorSeq() != anchorSeq {
			t.Fatalf("context state = (active=%v scope=%v anchor=%d)", m.ContextActive(), m.ContextScope(), m.ContextAnchorSeq())
		}
		entries := m.ContextEntries()
		if len(entries) != 11 {
			t.Fatalf("trace context len = %d, want 11", len(entries))
		}
		if entries[0].Entry.Message != "step-03" || entries[5].Seq != anchorSeq || entries[10].Entry.Message != "step-13" {
			t.Fatalf("trace context range = [%s .. anchor=%s .. %s], want step-03..step-08..step-13",
				entries[0].Entry.Message, entries[5].Entry.Message, entries[10].Entry.Message)
		}
		if m.Table().SelectedSeq() != anchorSeq {
			t.Fatalf("context cursor seq = %d, want anchor %d", m.Table().SelectedSeq(), anchorSeq)
		}
		plain := ingest.StripControl(m.View().Content)
		if !strings.Contains(plain, "CONTEXT") || !strings.Contains(plain, "trace #tr-ctx-1") || !strings.Contains(plain, "11 lines") {
			t.Errorf("trace context banner missing expected text:\n%s", plain)
		}

		// esc restores errors-only filter and exact selection.
		m, cmd = pressKey(m, keyEsc())
		m = runPickerFilterCmd(t, m, cmd)
		if m.ContextActive() || !m.ErrorsOnly() || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != anchorSeq {
			t.Fatalf("after esc: ctx=%v errOnly=%v rows=%d seq=%d",
				m.ContextActive(), m.ErrorsOnly(), m.Table().TotalRows(), m.Table().SelectedSeq())
		}
	})

	// 2. Service scope (when TraceID is empty).
	t.Run("same_service_when_no_trace", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		for i := 1; i <= 15; i++ {
			lvl := parser.LevelInfo
			if i == 8 {
				lvl = parser.LevelError
			}
			st.Append(parser.Entry{
				Time:    base.Add(time.Duration(i*2) * 10 * time.Millisecond),
				HasTime: true,
				Level:   lvl,
				Service: "billing",
				Message: fmt.Sprintf("bill-%02d", i),
			})
			st.Append(parser.Entry{
				Time:    base.Add(time.Duration(i*2+1) * 10 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "other-svc",
				Message: fmt.Sprintf("other-%02d", i),
			})
		}

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		m.table.SetLocation(time.UTC)
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		// Jump to the billing error with N, then press c.
		m, _ = pressKey(m, keyPrevError())
		anchorSeq := m.Table().SelectedSeq()
		m, _ = pressKey(m, keyContext())

		if !m.ContextActive() || m.ContextScope() != ContextScopeService {
			t.Fatalf("service context = (active=%v scope=%v)", m.ContextActive(), m.ContextScope())
		}
		entries := m.ContextEntries()
		if len(entries) != 11 {
			t.Fatalf("service context len = %d, want 11", len(entries))
		}
		for _, e := range entries {
			if e.Entry.Service != "billing" {
				t.Fatalf("service context leaked service %q", e.Entry.Service)
			}
		}
		if entries[0].Entry.Message != "bill-03" || entries[5].Seq != anchorSeq || entries[10].Entry.Message != "bill-13" {
			t.Fatalf("service context window = [%s .. %s .. %s]",
				entries[0].Entry.Message, entries[5].Entry.Message, entries[10].Entry.Message)
		}
		plain := ingest.StripControl(m.View().Content)
		if !strings.Contains(plain, "CONTEXT") || !strings.Contains(plain, "svc:billing") {
			t.Errorf("service context banner missing svc:billing:\n%s", plain)
		}
	})

	// 3. Stream fallback when neither TraceID nor Service is present; banner reads "CONTEXT stream".
	t.Run("stream_fallback_untagged_banner_CONTEXT_stream", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		for i := 1; i <= 15; i++ {
			lvl := parser.LevelInfo
			if i == 8 {
				lvl = parser.LevelError
			}
			st.Append(parser.Entry{
				Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
				HasTime: true,
				Level:   lvl,
				Raw:     fmt.Sprintf("raw-line-%02d", i),
				Message: fmt.Sprintf("raw-line-%02d", i),
			})
		}

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		m.table.SetLocation(time.UTC)
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		m, _ = pressKey(m, keyPrevError()) // seq 8
		m, _ = pressKey(m, keyContext())

		if !m.ContextActive() || m.ContextScope() != ContextScopeStream || m.ContextAnchorSeq() != 8 {
			t.Fatalf("stream context = (active=%v scope=%v anchor=%d)", m.ContextActive(), m.ContextScope(), m.ContextAnchorSeq())
		}
		entries := m.ContextEntries()
		if len(entries) != 11 || entries[0].Seq != 3 || entries[5].Seq != 8 || entries[10].Seq != 13 {
			t.Fatalf("stream context seqs = [%d..%d..%d] len=%d, want [3..8..13] len=11",
				entries[0].Seq, entries[5].Seq, entries[10].Seq, len(entries))
		}

		// Verify rendered banner labels "CONTEXT" and "stream" cleanly (collapsed spaces == "CONTEXT stream").
		barPlain := strings.Join(strings.Fields(ingest.StripControl(m.renderContextBar(98))), " ")
		if !strings.HasPrefix(barPlain, "CONTEXT stream") {
			t.Fatalf("stream context bar = %q, want prefix 'CONTEXT stream'", barPlain)
		}

		// Zero-size fallback also contains "CONTEXT stream".
		mZero := m
		mZero.width = 0
		mZero.height = 0
		if z := mZero.View().Content; !strings.Contains(z, "CONTEXT stream") {
			t.Errorf("zero-size stream context view missing 'CONTEXT stream':\n%s", z)
		}
	})
}

func TestModelContextRepeatedCTransitionsNeverNestRestoreSnapshots(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 25; i++ {
		lvl := parser.LevelInfo
		if i == 10 || i == 20 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   lvl,
			Service: "api",
			Message: fmt.Sprintf("msg-%02d", i),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	// Set up compound filters (search "msg-" + ErrorsOnly) and select seq 10.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	var cmd tea.Cmd
	for _, r := range "msg-" {
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
		m = runPickerFilterCmd(t, m, cmd)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runPickerFilterCmd(t, m, cmd)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"}) // select seq 10
	if m.Table().SelectedSeq() != 10 || m.Table().TotalRows() != 2 {
		t.Fatalf("pre-context setup: seq=%d rows=%d, want 10/2", m.Table().SelectedSeq(), m.Table().TotalRows())
	}

	// 1st c: enter context anchored on seq 10 ([5..15]).
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.ContextAnchorSeq() != 10 {
		t.Fatalf("1st c: active=%v anchor=%d", m.ContextActive(), m.ContextAnchorSeq())
	}

	// Move down 3 rows to seq 13 and press c -> re-centers on seq 13 ([8..18]) WITHOUT nesting!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.Table().SelectedSeq() != 13 {
		t.Fatalf("moved inside context to seq=%d, want 13", m.Table().SelectedSeq())
	}
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.ContextAnchorSeq() != 13 {
		t.Fatalf("2nd c (re-center): active=%v anchor=%d, want true/13", m.ContextActive(), m.ContextAnchorSeq())
	}
	if entries := m.ContextEntries(); len(entries) != 11 || entries[0].Seq != 8 || entries[10].Seq != 18 {
		t.Fatalf("re-centered window = [%d..%d] len=%d, want [8..18] len=11", entries[0].Seq, entries[len(entries)-1].Seq, len(entries))
	}

	// Move down 4 rows to seq 17 and press c again -> re-centers on seq 17 ([12..22]), still no nesting!
	for i := 0; i < 4; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.ContextAnchorSeq() != 17 {
		t.Fatalf("3rd c (re-center): active=%v anchor=%d, want true/17", m.ContextActive(), m.ContextAnchorSeq())
	}

	// A SINGLE esc must return directly to the original pre-context filtered Main view on seq 10!
	m, cmd = pressKey(m, keyEsc())
	m = runPickerFilterCmd(t, m, cmd)
	if m.ContextActive() {
		t.Fatal("single esc after repeated c re-centers must exit context completely")
	}
	if !m.ErrorsOnly() || m.ActiveSearch().Query() != "msg-" || m.Table().TotalRows() != 2 || m.Table().SelectedSeq() != 10 {
		t.Fatalf("restored state after single esc: errOnly=%v search=%q rows=%d seq=%d, want true/'msg-'/2/10",
			m.ErrorsOnly(), m.ActiveSearch().Query(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Pressing c on the same anchor toggles context off cleanly and restores original state.
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.ContextAnchorSeq() != 10 {
		t.Fatalf("re-enter context: active=%v anchor=%d", m.ContextActive(), m.ContextAnchorSeq())
	}
	m, cmd = pressKey(m, keyContext())
	m = runPickerFilterCmd(t, m, cmd)
	if m.ContextActive() || !m.ErrorsOnly() || m.Table().SelectedSeq() != 10 {
		t.Fatalf("toggle c off on anchor: ctx=%v errOnly=%v seq=%d", m.ContextActive(), m.ErrorsOnly(), m.Table().SelectedSeq())
	}
}

func TestModelContextErrorJumpStaysInsideContextWindow(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// Errors outside window: seq 1 and seq 25.
	// Errors inside window around anchor seq 12 ([7..17]): seq 9 and seq 15.
	for i := 1; i <= 25; i++ {
		lvl := parser.LevelInfo
		if i == 1 || i == 9 || i == 15 || i == 25 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   lvl,
			Service: "api",
			Message: fmt.Sprintf("line-%02d", i),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	// Select seq 12 and open context -> window is [7..17].
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	for i := 1; i < 12; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	if m.Table().SelectedSeq() != 12 {
		t.Fatalf("selectedSeq = %d, want 12", m.Table().SelectedSeq())
	}
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || len(m.ContextEntries()) != 11 {
		t.Fatalf("context len = %d, want 11", len(m.ContextEntries()))
	}

	// n moves from 12 -> 15 (never jumps to 25!).
	m, _ = pressKey(m, keyNextError())
	if m.Table().SelectedSeq() != 15 || m.Notice() != "" {
		t.Fatalf("context n #1: seq=%d notice=%q, want 15/empty", m.Table().SelectedSeq(), m.Notice())
	}
	// n again wraps inside context window to seq 9 (never jumps to seq 25 or seq 1!).
	m, _ = pressKey(m, keyNextError())
	if m.Table().SelectedSeq() != 9 || !strings.Contains(m.Notice(), "Wrapped to first error") {
		t.Fatalf("context n #2 (must wrap inside window): seq=%d notice=%q, want 9 / Wrapped", m.Table().SelectedSeq(), m.Notice())
	}
	// N wraps inside context window back to seq 15 (never jumps to seq 1 or seq 25!).
	m, _ = pressKey(m, keyPrevError())
	if m.Table().SelectedSeq() != 15 || !strings.Contains(m.Notice(), "Wrapped to last error") {
		t.Fatalf("context N (must wrap inside window): seq=%d notice=%q, want 15 / Wrapped", m.Table().SelectedSeq(), m.Notice())
	}
	if !m.ContextActive() {
		t.Fatal("n/N inside context must keep context view active")
	}
}

func TestModelContextAnchorMarkersAndNoColorAlignment(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 50})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 7; i++ {
		lvl := parser.LevelInfo
		if i == 4 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   lvl,
			Service: "api",
			TraceID: "tr-align",
			Message: fmt.Sprintf("m-%d", i),
		})
	}

	for _, tc := range []struct {
		name string
		th   *theme.Theme
	}{
		{"no_color", func() *theme.Theme { th := theme.NoColor(); return &th }()},
		{"dark", func() *theme.Theme { th := theme.Default(true); return &th }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: tc.th})
			m.table.SetLocation(time.UTC)
			next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m = next.(Model)

			m, _ = pressKey(m, keyPrevError()) // seq 4
			m, _ = pressKey(m, keyContext())
			if m.Table().AnchorSeq() != 4 {
				t.Fatalf("AnchorSeq = %d, want 4", m.Table().AnchorSeq())
			}

			// Verify full view width & NO_COLOR purity at 80x24 and 180x50.
			for _, sz := range [][2]int{{80, 24}, {180, 50}} {
				next, _ = m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				m = next.(Model)
				out := m.View().Content
				if tc.th.IsNoColor() && strings.Contains(out, "\x1b") {
					t.Fatalf("NO_COLOR context view at %dx%d emitted ANSI", sz[0], sz[1])
				}
				lines := strings.Split(out, "\n")
				if len(lines) != sz[1] {
					t.Fatalf("%dx%d lines = %d, want %d", sz[0], sz[1], len(lines), sz[1])
				}
				for i, line := range lines {
					if w := lipgloss.Width(line); w != sz[0] {
						t.Errorf("%dx%d line %d width = %d, want %d", sz[0], sz[1], i, w, sz[0])
					}
				}
			}

			// Check marker rendering: selected anchor has ">*", moved away anchor has "* " and new selection has "> ".
			tblSelected := strings.Split(m.Table().View(), "\n")
			if got := ingest.StripControl(tblSelected[4]); !strings.HasPrefix(got, ">*10:00:00.040") {
				t.Errorf("selected anchor row = %q, want prefix '>*10:00:00.040'", got)
			}
			m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"}) // move to seq 5
			tblMoved := strings.Split(m.Table().View(), "\n")
			if got := ingest.StripControl(tblMoved[4]); !strings.HasPrefix(got, "* 10:00:00.040") {
				t.Errorf("unselected anchor row = %q, want prefix '* 10:00:00.040'", got)
			}
			if got := ingest.StripControl(tblMoved[5]); !strings.HasPrefix(got, "> 10:00:00.050") {
				t.Errorf("selected non-anchor row = %q, want prefix '> 10:00:00.050'", got)
			}

			// Exit context clears AnchorSeq back to 0.
			m, _ = pressKey(m, keyEsc())
			if m.Table().AnchorSeq() != 0 {
				t.Fatalf("AnchorSeq after esc = %d, want 0", m.Table().AnchorSeq())
			}
		})
	}
}

func TestModelContextPausedAtSeqUpperBoundAcrossAllScopes(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	scopes := []struct {
		name    string
		traceID string
		service string
		want    ContextScope
	}{
		{"trace", "tr-pause", "api", ContextScopeTrace},
		{"service", "", "api", ContextScopeService},
		{"stream", "", "", ContextScopeStream},
	}

	for _, sc := range scopes {
		t.Run(sc.name, func(t *testing.T) {
			st := store.New(store.Config{MaxEntries: 100})
			for i := 1; i <= 5; i++ {
				lvl := parser.LevelInfo
				if i == 3 {
					lvl = parser.LevelError
				}
				st.Append(parser.Entry{
					Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
					HasTime: true,
					Level:   lvl,
					Service: sc.service,
					TraceID: sc.traceID,
					Message: fmt.Sprintf("pre-%d", i),
				})
			}

			m := NewModel(Config{Store: st, Mode: ModeStdin})
			m.table.SetLocation(time.UTC)
			next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
			m = next.(Model)

			// Pause at seq 5, then append 3 post-pause entries (seqs 6..8).
			m, _ = pressKey(m, spaceKeyMsg())
			for i := 6; i <= 8; i++ {
				st.Append(parser.Entry{
					Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
					HasTime: true,
					Level:   parser.LevelInfo,
					Service: sc.service,
					TraceID: sc.traceID,
					Message: fmt.Sprintf("post-%d", i),
				})
			}
			next, _ = m.Update(StoreUpdatedMsg{})
			m = next.(Model)

			// Jump to error seq 3 and open context while paused.
			m, _ = pressKey(m, keyPrevError())
			m, _ = pressKey(m, keyContext())
			if !m.ContextActive() || m.ContextScope() != sc.want {
				t.Fatalf("scope = %v, want %v", m.ContextScope(), sc.want)
			}
			got := m.ContextEntries()
			if len(got) != 5 {
				t.Fatalf("paused %s context len = %d, want 5 (must not include post-pause seqs 6..8)", sc.name, len(got))
			}
			for _, e := range got {
				if e.Seq > 5 {
					t.Fatalf("paused %s context leaked seq %d > pausedAtSeq 5", sc.name, e.Seq)
				}
			}

			// Resume with space -> post-pause seqs 6..8 now fill in the +5 tail!
			m, _ = pressKey(m, spaceKeyMsg())
			gotResumed := m.ContextEntries()
			if len(gotResumed) != 8 || gotResumed[7].Seq != 8 {
				t.Fatalf("resumed %s context len=%d last=%d, want 8/8", sc.name, len(gotResumed), gotResumed[len(gotResumed)-1].Seq)
			}
		})
	}
}

func TestModelContextFromTraceWaterfallPivotAndEviction(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 10})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{Time: base.Add(300 * time.Millisecond), HasTime: true, Duration: 300 * time.Millisecond, HasDuration: true, Level: parser.LevelInfo, Service: "gw", TraceID: "tr-w", SpanID: "s0", Message: "root"},
		{Time: base.Add(100 * time.Millisecond), HasTime: true, Duration: 50 * time.Millisecond, HasDuration: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-w", SpanID: "s1", ParentSpanID: "s0", Message: "pay-err"},
		{Time: base.Add(200 * time.Millisecond), HasTime: true, Duration: 40 * time.Millisecond, HasDuration: true, Level: parser.LevelInfo, Service: "db", TraceID: "tr-w", SpanID: "s2", ParentSpanID: "s0", Message: "db-ok"},
	})

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	// 1. Open waterfall -> jump to error (seq 2) -> press c -> enter inspector -> esc -> esc back to waterfall.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	m, _ = pressKey(m, keyNextError())
	if !m.WaterfallActive() || m.Waterfall().SelectedSeq() != 2 {
		t.Fatalf("waterfall before c: active=%v seq=%d", m.WaterfallActive(), m.Waterfall().SelectedSeq())
	}
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.WaterfallActive() || m.ContextAnchorSeq() != 2 {
		t.Fatalf("context from waterfall: ctx=%v wf=%v anchor=%d", m.ContextActive(), m.WaterfallActive(), m.ContextAnchorSeq())
	}
	// Inspector works inside context.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.InspectorOpen() {
		t.Fatal("enter inside context should open inspector")
	}
	m, _ = pressKey(m, keyEsc())
	if m.InspectorOpen() || !m.ContextActive() {
		t.Fatalf("esc from inspector: insp=%v ctx=%v", m.InspectorOpen(), m.ContextActive())
	}
	// esc exits context directly back to waterfall on the same span.
	m, _ = pressKey(m, keyEsc())
	if m.ContextActive() || !m.WaterfallActive() || m.Waterfall().SelectedSeq() != 2 {
		t.Fatalf("esc back to waterfall: ctx=%v wf=%v seq=%d", m.ContextActive(), m.WaterfallActive(), m.Waterfall().SelectedSeq())
	}
	// esc exits waterfall back to Main.
	m, _ = pressKey(m, keyEsc())
	if m.TraceActive() || m.WaterfallActive() {
		t.Fatal("esc from waterfall should return to main")
	}

	// 2. From filtered Main -> c -> t pivots to full trace, and esc restores original Main filter!
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runPickerFilterCmd(t, m, cmd)
	m, _ = pressKey(m, keyContext())
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	if m.ContextActive() || !m.TraceActive() || m.TraceID() != "tr-w" {
		t.Fatalf("t from context: ctx=%v trace=%v id=%q", m.ContextActive(), m.TraceActive(), m.TraceID())
	}
	m, cmd = pressKey(m, keyEsc())
	m = runPickerFilterCmd(t, m, cmd)
	if m.TraceActive() || !m.ErrorsOnly() {
		t.Fatalf("esc from trace pivoted via context must restore original Main filter: trace=%v errOnly=%v", m.TraceActive(), m.ErrorsOnly())
	}

	// 3. Evicting the context anchor shows a clear message without panicking.
	m, _ = pressKey(m, keyContext())
	for i := 0; i < 12; i++ {
		st.Append(parser.Entry{Level: parser.LevelInfo, Service: "noise", Message: "evict"})
	}
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "evicted") {
		t.Errorf("evicted anchor view missing eviction notice:\n%s", plain)
	}
}

func TestModelContextRepeatedCFromTraceAndSanitization(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 15; i++ {
		lvl := parser.LevelInfo
		if i == 8 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   lvl,
			Service: "svc-\x1b[31mred\x1b[0m",
			TraceID: "tr-\x1b]52;c;evil\x07san",
			Message: fmt.Sprintf("tstep-%02d", i),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	// Enter Trace view, apply inner ErrorsOnly ('e'), enter context ('c'),
	// move down and re-center with 'c' twice -> single esc restores Trace view WITH inner ErrorsOnly!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !m.TraceActive() || !m.ErrorsOnly() || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 8 {
		t.Fatalf("trace inner filter setup: trace=%v errOnly=%v rows=%d seq=%d",
			m.TraceActive(), m.ErrorsOnly(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.TraceActive() || m.ContextAnchorSeq() != 8 {
		t.Fatalf("context from trace: ctx=%v trace=%v anchor=%d", m.ContextActive(), m.TraceActive(), m.ContextAnchorSeq())
	}
	// Verify untrusted escape sequences in trace ID never leak into context bar.
	if rawBar := m.renderContextBar(98); strings.Contains(rawBar, "\x1b]52;") {
		t.Fatalf("context bar leaked OSC 52 from untrusted trace ID: %q", rawBar)
	}

	// Move down twice and re-center with c; move up once and re-center again.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	m, _ = pressKey(m, keyContext())
	if m.ContextAnchorSeq() != 10 {
		t.Fatalf("re-centered anchor = %d, want 10", m.ContextAnchorSeq())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	m, _ = pressKey(m, keyContext())
	if m.ContextAnchorSeq() != 9 {
		t.Fatalf("second re-centered anchor = %d, want 9", m.ContextAnchorSeq())
	}

	// Single esc restores Trace view with its inner ErrorsOnly filter and seq 8!
	m, _ = pressKey(m, keyEsc())
	if m.ContextActive() || !m.TraceActive() || !m.ErrorsOnly() || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 8 {
		t.Fatalf("single esc from trace-context: ctx=%v trace=%v errOnly=%v rows=%d seq=%d",
			m.ContextActive(), m.TraceActive(), m.ErrorsOnly(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
}

func TestContextBarTraceBadgesNarrowASCIIAndNoColor(t *testing.T) {
	base := time.Date(2026, 12, 24, 12, 30, 0, 0, time.UTC)
	const longTrace = "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2"
	st := store.New(store.Config{MaxEntries: 50})
	for i := 1; i <= 6; i++ {
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "orders",
			TraceID: longTrace,
			Message: fmt.Sprintf("step-%d", i),
		})
	}

	sgrFG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
	sgrBG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}

	th := theme.Default(true)
	badgeBG := sgrBG(th.Palette.BgLessVisible)
	badgeFG := sgrFG(th.TraceColor(longTrace))
	barBG := sgrBG(th.Palette.BgLeastVisible)

	m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	m = next.(Model)
	m, _ = pressKey(m, keyContext())
	if !m.ContextActive() || m.ContextScope() != ContextScopeTrace {
		t.Fatalf("expected trace context active, got active=%v scope=%v", m.ContextActive(), m.ContextScope())
	}

	// Wide bar: single trace #<full-id> with deterministic trace foreground color
	// on bar BG (no wide BgLessVisible fill, no duplicated short badge).
	barWide := m.renderContextBar(118)
	if gotW := lipgloss.Width(barWide); gotW != 118 {
		t.Fatalf("wide context bar width = %d, want 118", gotW)
	}
	plainWide := ingest.StripControl(barWide)
	if !strings.Contains(plainWide, "trace #"+longTrace) {
		t.Errorf("wide context bar missing 'trace #%s': %q", longTrace, plainWide)
	}
	if strings.Contains(plainWide, "#a94f…c2") {
		t.Errorf("wide context bar should not duplicate short badge alongside full ID: %q", plainWide)
	}
	if !strings.Contains(barWide, badgeFG) || !strings.Contains(barWide, barBG) {
		t.Errorf("wide context bar missing deterministic TraceColor FG / bar BG: %q", barWide)
	}
	if strings.Contains(barWide, badgeBG) {
		t.Errorf("wide context bar should not paint a wide BgLessVisible fill on full ID: %q", barWide)
	}

	// 80-col bar: full ID still fits cleanly at exact width.
	bar80 := m.renderContextBar(78)
	if gotW := lipgloss.Width(bar80); gotW != 78 {
		t.Fatalf("80-col context bar width = %d, want 78", gotW)
	}
	if !strings.Contains(ingest.StripControl(bar80), "trace #"+longTrace) {
		t.Errorf("80-col context bar missing 'trace #%s': %q", longTrace, ingest.StripControl(bar80))
	}

	// Narrow bar where full ID does not fit: degrades to plain grapheme-safe
	// truncation (no BgLessVisible, no TraceColor).
	barNarrow := m.renderContextBar(24)
	if gotW := lipgloss.Width(barNarrow); gotW != 24 {
		t.Fatalf("narrow context bar width = %d, want 24", gotW)
	}
	if strings.Contains(barNarrow, badgeBG) || strings.Contains(barNarrow, badgeFG) {
		t.Errorf("narrow context bar should degrade to plain truncation, got styled ID: %q", barNarrow)
	}
	if !strings.Contains(ingest.StripControl(barNarrow), "…") {
		t.Errorf("narrow context bar missing ellipsis in plain truncation: %q", ingest.StripControl(barNarrow))
	}

	// ASCII + NO_COLOR checks across the full context view.
	for _, tc := range []struct {
		label string
		th    theme.Theme
	}{
		{"color_ascii", theme.Default(true).WithASCII(true)},
		{"nocolor_unicode", theme.NoColor()},
		{"nocolor_ascii", theme.NoColor().WithASCII(true)},
	} {
		cm := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &tc.th, ASCII: tc.th.IsASCII()})
		cm.table.SetLocation(time.UTC)
		n, _ := cm.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
		cm = n.(Model)
		cm, _ = pressKey(cm, keyContext())

		view := cm.View().Content
		if tc.th.IsNoColor() && strings.Contains(view, "\x1b") {
			t.Fatalf("context/%s emitted ANSI: %q", tc.label, view)
		}
		plain := ingest.StripControl(view)
		wantTableBadge := "#a94f…c2"
		if tc.th.IsASCII() {
			wantTableBadge = "#a94..c2"
			for i := 0; i < len(plain); i++ {
				if plain[i] > 0x7e {
					t.Fatalf("context/%s emitted non-ASCII byte 0x%02x:\n%s", tc.label, plain[i], plain)
				}
			}
			if narrowBar := ingest.StripControl(cm.renderContextBar(24)); !strings.Contains(narrowBar, "...") {
				t.Errorf("context/%s narrow ASCII bar missing '...' truncation: %q", tc.label, narrowBar)
			}
		}
		if !strings.Contains(plain, "trace #"+longTrace) {
			t.Errorf("context/%s missing full trace ID 'trace #%s':\n%s", tc.label, longTrace, plain)
		}
		if !strings.Contains(plain, wantTableBadge) {
			t.Errorf("context/%s missing table short badge %q:\n%s", tc.label, wantTableBadge, plain)
		}
	}
}
