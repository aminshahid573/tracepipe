package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/waterfall"
)

func loadSpansStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", "spans.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open spans.jsonl: %v", err)
	}
	defer func() { _ = f.Close() }()

	st := store.New(store.Config{MaxEntries: 100})
	rr := ingest.NewRecordReader(f)
	for {
		rec, err := rr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read spans.jsonl: %v", err)
		}
		st.Append(parser.ParseRecord(rec))
	}
	return st
}

func TestModelWaterfallFromTraceViewAnchorInspectorAndTwoStepEsc(t *testing.T) {
	st := loadSpansStore(t)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m = next.(Model)

	// 1. Apply pre-trace filter ('e' errors-only) and move to middle error row seq 3 (orders, follow=false).
	m, _ = pressChar(t, m, 'e', true)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	// Filtered errors in spans.jsonl: seq 1 (api-gateway), seq 3 (orders), seq 5 (payment).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	preSeq := m.Table().SelectedSeq()
	preCur := m.Table().Cursor()
	preOff := m.Table().Offset()
	preFollow := m.Table().Follow()
	if preSeq != 3 || preFollow {
		t.Fatalf("pre-trace pos = (seq=%d, follow=%v), want 3/false", preSeq, preFollow)
	}

	// 2. Press t to enter trace view (seq 3 selected), move to payment (seq 5),
	//    then press w to open waterfall anchored on seq 5.
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() || m.WaterfallActive() || m.Table().SelectedSeq() != 3 {
		t.Fatalf("after t: trace=%v wf=%v seq=%d, want true/false/3", m.TraceActive(), m.WaterfallActive(), m.Table().SelectedSeq())
	}
	// Chronological order in trace a94f...: [seq 2, seq 4, seq 5, seq 6, seq 3, seq 1].
	// Move up 2 rows from seq 3 (idx 4) to seq 5 (idx 2, payment).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	if m.Table().SelectedSeq() != 5 {
		t.Fatalf("expected seq 5 before w, got %d", m.Table().SelectedSeq())
	}

	next, cmd := m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if cmd != nil {
		t.Fatalf("w returned unexpected cmd")
	}
	m = next.(Model)
	if !m.WaterfallActive() || !m.TraceActive() {
		t.Fatalf("after w: trace=%v wf=%v, want true/true", m.TraceActive(), m.WaterfallActive())
	}
	if m.Waterfall().SelectedSeq() != 5 {
		t.Fatalf("waterfall anchor seq = %d, want 5 (payment)", m.Waterfall().SelectedSeq())
	}
	if m.Waterfall().FallbackMode() != waterfall.ModeFull {
		t.Fatalf("waterfall mode = %v, want ModeFull", m.Waterfall().FallbackMode())
	}

	plain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"WATERFALL", "#a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2", "6 spans", "3 err", "5 svcs", "620ms", "crit~:5", "payment", "480ms", "+115ms", "esc back"} {
		if !strings.Contains(plain, want) {
			t.Errorf("waterfall view missing %q:\n%s", want, plain)
		}
	}

	// 3. Move up 1 span to postgres (seq 4) and press enter -> opens JSON inspector for postgres!
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	if m.Waterfall().SelectedSeq() != 4 {
		t.Fatalf("after k: selectedSeq = %d, want 4 (postgres)", m.Waterfall().SelectedSeq())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || m.Inspector().Entry().Seq != 4 {
		t.Fatalf("enter in waterfall: inspectorOpen=%v seq=%d, want true/4", m.InspectorOpen(), m.Inspector().Entry().Seq)
	}
	// esc closes inspector back to waterfall on seq 4.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.InspectorOpen() || !m.WaterfallActive() || m.Waterfall().SelectedSeq() != 4 {
		t.Fatalf("after inspector esc: insp=%v wf=%v seq=%d, want false/true/4", m.InspectorOpen(), m.WaterfallActive(), m.Waterfall().SelectedSeq())
	}

	// 4. First esc exits waterfall back to trace table keeping seq 4 anchored.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.WaterfallActive() || !m.TraceActive() || m.Table().SelectedSeq() != 4 {
		t.Fatalf("after 1st esc: wf=%v trace=%v seq=%d, want false/true/4", m.WaterfallActive(), m.TraceActive(), m.Table().SelectedSeq())
	}

	// 5. Second esc exits trace view and restores pre-trace errors-only filter + exact scroll position.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.TraceActive() || m.WaterfallActive() {
		t.Fatalf("after 2nd esc: trace=%v wf=%v, want false/false", m.TraceActive(), m.WaterfallActive())
	}
	if !m.ErrorsOnly() || m.Table().SelectedSeq() != preSeq || m.Table().Cursor() != preCur || m.Table().Offset() != preOff || m.Table().Follow() != preFollow {
		t.Fatalf("restored state = (errOnly=%v seq=%d cur=%d off=%d follow=%v), want (true %d %d %d %v)",
			m.ErrorsOnly(), m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Table().Follow(),
			preSeq, preCur, preOff, preFollow)
	}
}

func TestModelWaterfallAnchorFallsBackToFirstSpanWhenTraceHasNoSelection(t *testing.T) {
	st := loadSpansStore(t)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m = next.(Model)

	// Pivot into trace a94f... (seq 1).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)

	// Apply an inner search filter that matches 0 rows so table has no selected entry.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	for _, ch := range "nomatchxyz" {
		next, _ = m.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if _, ok := m.Table().SelectedEntry(); ok {
		t.Fatal("expected no selected entry when inner trace filter matches 0 rows")
	}

	// Pressing w must still build the full waterfall and anchor on the first span (index 0, seq 1 api-gateway).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	if !m.WaterfallActive() {
		t.Fatal("expected WaterfallActive() == true")
	}
	if m.Waterfall().SpanCount() != 6 || m.Waterfall().Cursor() != 0 || m.Waterfall().SelectedSeq() != 1 {
		t.Fatalf("fallback anchor = (count=%d cur=%d seq=%d), want (6 0 1)",
			m.Waterfall().SpanCount(), m.Waterfall().Cursor(), m.Waterfall().SelectedSeq())
	}
}

func TestModelWaterfallDirectEntrySingleStepEscRestoreAndSwitchToTrace(t *testing.T) {
	st := loadSpansStore(t)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m = next.(Model)

	// Apply search "create order" + errors-only so only seq 3 matches, then press w directly.
	m, _ = pressChar(t, m, 'e', true)
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	for _, ch := range "create order" {
		m, _ = pressChar(t, m, ch, true)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 3 {
		t.Fatalf("pre-waterfall filtered state = (rows=%d seq=%d), want 1/3", m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Direct w opens waterfall anchored on seq 3 ("create order").
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	if !m.WaterfallActive() || m.Waterfall().SelectedSeq() != 3 || m.Waterfall().SpanCount() != 6 {
		t.Fatalf("direct w: active=%v seq=%d count=%d, want true/3/6",
			m.WaterfallActive(), m.Waterfall().SelectedSeq(), m.Waterfall().SpanCount())
	}
	// Search bar is hidden while waterfall is active.
	if m.currentLayout().showSearch {
		t.Fatal("search bar should be hidden while waterfall is active")
	}

	// Single esc restores pre-waterfall search ("create order") + errors-only + scroll in ONE step!
	clone := m
	next, _ = clone.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	clone = next.(Model)
	if clone.WaterfallActive() || clone.TraceActive() {
		t.Fatalf("single esc after direct w should exit trace/waterfall: trace=%v wf=%v", clone.TraceActive(), clone.WaterfallActive())
	}
	if !clone.ErrorsOnly() || clone.ActiveSearch().Query() != "create order" || clone.Table().SelectedSeq() != 3 {
		t.Fatalf("restored after direct w->esc: errOnly=%v query=%q seq=%d, want true/'create order'/3",
			clone.ErrorsOnly(), clone.ActiveSearch().Query(), clone.Table().SelectedSeq())
	}

	// Alternatively, pressing t from direct waterfall switches cleanly to trace table preserving selection.
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if m.WaterfallActive() || !m.TraceActive() || m.Table().SelectedSeq() != 3 {
		t.Fatalf("w->t switch: wf=%v trace=%v seq=%d, want false/true/3",
			m.WaterfallActive(), m.TraceActive(), m.Table().SelectedSeq())
	}
}

func TestModelWaterfallNoCorrelationIDNoticeAndMissingFieldFallback(t *testing.T) {
	t.Run("no_correlation_id_notice", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 20})
		st.Append(parser.ParseLine(ingest.Line{Text: "plain raw line", Raw: "plain raw line", LineNum: 1}))

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = next.(Model)

		next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		m = next.(Model)
		if m.WaterfallActive() || m.TraceActive() {
			t.Fatal("should not open waterfall when selected line has no correlation ID")
		}
		if !strings.Contains(m.Notice(), "No correlation ID") {
			t.Fatalf("notice = %q, want No correlation ID", m.Notice())
		}
	})

	t.Run("missing_span_fields_event_timeline_fallback", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 20})
		lines := []string{
			`{"time":"2026-12-23T10:00:00.000Z","level":"info","service":"gw","msg":"start","request_id":"req-fb-1"}`,
			`{"time":"2026-12-23T10:00:00.085Z","level":"error","service":"pay","msg":"failed","request_id":"req-fb-1"}`,
		}
		for i, l := range lines {
			st.Append(parser.ParseLine(ingest.Line{Text: l, Raw: l, LineNum: int64(i + 1)}))
		}

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
		m = next.(Model)

		next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		m = next.(Model)
		if !m.WaterfallActive() || m.Waterfall().FallbackMode() != waterfall.ModeEventTimeline {
			t.Fatalf("fallback mode = %v (active=%v), want ModeEventTimeline", m.Waterfall().FallbackMode(), m.WaterfallActive())
		}
		plain := ingest.StripControl(m.View().Content)
		for _, want := range []string{"Flat event timeline", "span_id/spanId", "duration_ms", "+85ms"} {
			if !strings.Contains(plain, want) {
				t.Errorf("fallback waterfall view missing %q:\n%s", want, plain)
			}
		}
		// enter still inspects the selected event in fallback mode.
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if !m.InspectorOpen() || m.Inspector().Entry().Seq != 2 {
			t.Fatalf("enter in fallback waterfall: insp=%v seq=%d, want true/2", m.InspectorOpen(), m.Inspector().Entry().Seq)
		}
	})
}

func TestModelWaterfallMouseClickAndWheelExactPositions(t *testing.T) {
	st := loadSpansStore(t)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m = next.(Model)

	// Open waterfall on trace a94f... (6 spans, no banner).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)

	lay := m.currentLayout()
	wfLay := m.Waterfall().Layout()
	// Screen Y layout at height 20:
	// Y=0: marginY, Y=1: header, Y=2: header rule, Y=3: WATERFALL bar,
	// Y=4 (lay.tableY): waterfall ruler (wfLay.RulerRow == 0)
	// Y=5..10: 6 spans (wfLay.BodyStartRow == 1)
	// Y=11..15: blank padding (wfLay.BodyHeight == 11 -> body rows 0..10 -> Y=5..15)
	// Y=16: detail section rule (lay.tableY + wfLay.DetailRow)
	// Y=17: detail metadata line
	// Y=18: footer, Y=19: bottom margin
	if lay.tableY != 4 || wfLay.RulerRow != 0 || wfLay.BodyStartRow != 1 || !wfLay.ShowDetail {
		t.Fatalf("unexpected layout: screen=%+v wf=%+v", lay, wfLay)
	}

	// Click exact span row 4 (payment, seq 5): Y = lay.tableY + wfLay.BodyStartRow + 4.
	next, _ = m.Update(tea.MouseClickMsg{X: lay.marginX + 10, Y: lay.tableY + wfLay.BodyStartRow + 4, Button: tea.MouseLeft})
	m = next.(Model)
	if m.Waterfall().Cursor() != 4 || m.Waterfall().SelectedSeq() != 5 {
		t.Fatalf("click span 4: cur=%d seq=%d, want 4/5", m.Waterfall().Cursor(), m.Waterfall().SelectedSeq())
	}

	// Non-span clicks must all be ignored.
	ignored := []tea.MouseClickMsg{
		{X: 10, Y: 0, Button: tea.MouseLeft},                                   // top margin
		{X: 10, Y: 1, Button: tea.MouseLeft},                                   // header
		{X: 10, Y: 2, Button: tea.MouseLeft},                                   // header rule
		{X: 10, Y: 3, Button: tea.MouseLeft},                                   // waterfall bar
		{X: 10, Y: lay.tableY + wfLay.RulerRow, Button: tea.MouseLeft},         // time ruler
		{X: 10, Y: lay.tableY + wfLay.BodyStartRow + 6, Button: tea.MouseLeft}, // first blank padding row
		{X: 10, Y: lay.tableY + wfLay.DetailRow, Button: tea.MouseLeft},        // detail section rule
		{X: 10, Y: lay.tableY + wfLay.DetailRow + 1, Button: tea.MouseLeft},    // detail line
		{X: 10, Y: lay.tableY + lay.tableHeight, Button: tea.MouseLeft},        // footer
		{X: 0, Y: lay.tableY + wfLay.BodyStartRow, Button: tea.MouseLeft},      // left outer margin
		{X: 99, Y: lay.tableY + wfLay.BodyStartRow, Button: tea.MouseLeft},     // right outer margin
	}
	for _, click := range ignored {
		next, _ = m.Update(click)
		m = next.(Model)
		if m.Waterfall().Cursor() != 4 || m.Waterfall().SelectedSeq() != 5 {
			t.Fatalf("click (%d,%d) should be ignored; changed cursor to %d", click.X, click.Y, m.Waterfall().Cursor())
		}
	}

	// Mouse wheel up moves cursor toward top.
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if m.Waterfall().Cursor() != 1 {
		t.Fatalf("after wheel up: cur=%d, want 1", m.Waterfall().Cursor())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(Model)
	if m.Waterfall().Cursor() != 4 {
		t.Fatalf("after wheel down: cur=%d, want 4", m.Waterfall().Cursor())
	}
}

func TestModelWaterfallPauseAndLiveStreaming(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{MaxEntries: 100})
	st.AppendBatch([]parser.Entry{
		{Time: base.Add(100 * time.Millisecond), HasTime: true, Duration: 100 * time.Millisecond, HasDuration: true, Service: "gw", Message: "root", TraceID: "tr-live", SpanID: "sp-1"},
		{Time: base.Add(60 * time.Millisecond), HasTime: true, Duration: 40 * time.Millisecond, HasDuration: true, Service: "auth", Message: "jwt", TraceID: "tr-live", SpanID: "sp-2", ParentSpanID: "sp-1"},
	})

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	if m.Waterfall().SpanCount() != 2 || m.Waterfall().SelectedSeq() != 2 {
		t.Fatalf("initial waterfall = (count=%d seq=%d), want 2/2", m.Waterfall().SpanCount(), m.Waterfall().SelectedSeq())
	}

	// Pause inside waterfall, append new span for same trace -> excluded until resume.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	st.Append(parser.Entry{
		Time: base.Add(95 * time.Millisecond), HasTime: true, Duration: 30 * time.Millisecond, HasDuration: true,
		Level: parser.LevelError, Service: "db", Message: "late-span", TraceID: "tr-live", SpanID: "sp-3", ParentSpanID: "sp-1",
	})
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 1 || m.Waterfall().SpanCount() != 2 {
		t.Fatalf("while paused: paused=%v new=%d spans=%d, want true/1/2", m.Paused(), m.PausedNew(), m.Waterfall().SpanCount())
	}

	// Resume -> new span appears in waterfall while selectedSeq 2 stays anchored!
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.Waterfall().SpanCount() != 3 || m.Waterfall().SelectedSeq() != 2 {
		t.Fatalf("after resume: paused=%v spans=%d seq=%d, want false/3/2", m.Paused(), m.Waterfall().SpanCount(), m.Waterfall().SelectedSeq())
	}
}

func TestModelWaterfallThemesNoColorHelpQuitAndZeroSize(t *testing.T) {
	st := loadSpansStore(t)

	// Dark & light themes at 80x24 and 180x50: explicit background on every cell.
	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"dark", theme.Default(true)},
		{"light", theme.Default(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th})
			next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			m = next.(Model)
			next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
			m = next.(Model)
			next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
			m = next.(Model)

			for _, sz := range [][2]int{{80, 24}, {180, 50}} {
				next, _ = m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				m = next.(Model)
				lines := strings.Split(m.View().Content, "\n")
				if len(lines) != sz[1] {
					t.Fatalf("%s %dx%d lines=%d, want %d", tc.name, sz[0], sz[1], len(lines), sz[1])
				}
				for i, line := range lines {
					assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("wf-%s-%dx%d[%d]", tc.name, sz[0], sz[1], i), line, sz[0])
				}
			}
		})
	}

	// NO_COLOR emits zero ANSI escapes in waterfall view.
	noColor := theme.NoColor()
	m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &noColor})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	m = next.(Model)
	viewStr := m.View().Content
	if strings.Contains(viewStr, "\x1b") {
		t.Fatalf("NO_COLOR waterfall view leaked ANSI escapes:\n%q", viewStr)
	}
	for i, line := range strings.Split(viewStr, "\n") {
		if w := lipgloss.Width(line); w != 80 {
			t.Errorf("NO_COLOR line %d width = %d, want 80", i, w)
		}
	}

	// Help overlay opens above waterfall and documents 'w' waterfall binding.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	if !m.HelpOpen() || !strings.Contains(m.View().Content, "waterfall") {
		t.Fatalf("help overlay from waterfall: open=%v", m.HelpOpen())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// Quit confirmation opens above waterfall and esc returns to waterfall.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() {
		t.Fatal("q in waterfall must open quit dialog")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.QuitOpen() || !m.WaterfallActive() {
		t.Fatal("esc from quit dialog must return to waterfall")
	}

	// Zero-size fallback renders PlainText safely.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	if zeroView := m.View().Content; !strings.Contains(zeroView, "Waterfall #") || !strings.Contains(zeroView, "esc back") {
		t.Fatalf("zero-size waterfall fallback unexpected:\n%s", zeroView)
	}
}
