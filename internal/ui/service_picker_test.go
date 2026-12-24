package ui

import (
	"fmt"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func runPickerFilterCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	if msg == nil {
		return m
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			if sub == nil {
				continue
			}
			m = runPickerFilterCmd(t, m, sub)
		}
		return m
	}
	next, nextCmd := m.Update(msg)
	m = next.(Model)
	if nextCmd != nil {
		if _, isFilter := msg.(FilterResultMsg); !isFilter {
			m = runPickerFilterCmd(t, m, nextCmd)
		}
	}
	return m
}

func pressKey(m Model, msg tea.KeyPressMsg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

func typePickerChars(m Model, s string) Model {
	for _, r := range s {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func newServicePickerTestModel(maxEntries int) (Model, *store.Store) {
	st := store.New(store.Config{MaxEntries: maxEntries})
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	entries := []parser.Entry{
		{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api-gateway", TraceID: "tr-1", SpanID: "sp-1", Duration: 400 * time.Millisecond, HasDuration: true, Message: "POST /checkout"},
		{Time: base.Add(50 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "auth", TraceID: "tr-1", SpanID: "sp-2", ParentSpanID: "sp-1", Duration: 30 * time.Millisecond, HasDuration: true, Message: "verify token"},
		{Time: base.Add(100 * time.Millisecond), HasTime: true, Level: parser.LevelWarn, Service: "orders", TraceID: "tr-1", SpanID: "sp-3", ParentSpanID: "sp-1", Duration: 250 * time.Millisecond, HasDuration: true, Message: "retrying payment"},
		{Time: base.Add(150 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payment", TraceID: "tr-1", SpanID: "sp-4", ParentSpanID: "sp-3", Duration: 200 * time.Millisecond, HasDuration: true, Message: "gateway timeout"},
		{Time: base.Add(200 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "", Message: "raw untagged timeout error"},
		{Time: base.Add(250 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "queue-worker", TraceID: "tr-2", Message: "job queued"},
		{Time: base.Add(300 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "orders", TraceID: "tr-2", Message: "order timeout failed"},
	}
	st.AppendBatch(entries)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	return next.(Model), st
}

func TestModelServicePickerSingleMultiAllAndClearLast(t *testing.T) {
	m, _ := newServicePickerTestModel(100)
	if m.Table().TotalRows() != 7 {
		t.Fatalf("initial rows = %d, want 7", m.Table().TotalRows())
	}

	// Open picker with 's'.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if !m.ServicePickerOpen() {
		t.Fatal("expected service picker to open on 's'")
	}
	v := m.View()
	if v.Cursor == nil {
		t.Fatal("expected non-nil terminal cursor while service picker is open")
	}

	// Verify ctrl+p is NOT bound (reserved for command palette M5.6).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	if m.ServicePicker().Cursor() != 1 {
		t.Fatalf("cursor after down = %d, want 1", m.ServicePicker().Cursor())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if m.ServicePicker().Cursor() != 1 || m.ServicePicker().Query() != "" {
		t.Fatalf("ctrl+p must be ignored in service picker: cursor=%d query=%q",
			m.ServicePicker().Cursor(), m.ServicePicker().Query())
	}

	// Arrow / ctrl+j / ctrl+k / mouse wheel navigation.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	if m.ServicePicker().Cursor() != 2 {
		t.Fatalf("cursor after ctrl+j = %d, want 2", m.ServicePicker().Cursor())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	if m.ServicePicker().Cursor() != 1 {
		t.Fatalf("cursor after ctrl+k = %d, want 1", m.ServicePicker().Cursor())
	}
	next, _ := m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(Model)
	if m.ServicePicker().Cursor() != 2 {
		t.Fatalf("cursor after wheel down = %d, want 2", m.ServicePicker().Cursor())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if m.ServicePicker().Cursor() != 1 {
		t.Fatalf("cursor after wheel up = %d, want 1", m.ServicePicker().Cursor())
	}

	// 1. Single-select fast path: filter to "pay" and press enter.
	m = typePickerChars(m, "pay")
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.ServicePickerOpen() {
		t.Fatal("expected picker to close after single-select enter")
	}
	m = runPickerFilterCmd(t, m, cmd)

	if !m.ActiveServices().Active() || !slices.Equal(m.ActiveServices().Services(), []string{"payment"}) {
		t.Fatalf("ActiveServices = %v, want [payment]", m.ActiveServices().Services())
	}
	// Only seq 4 (payment) matches; seq 5 (empty Service) MUST be excluded.
	if m.Table().TotalRows() != 1 {
		t.Fatalf("rows for svc:payment = %d, want 1 (empty Service must be excluded)", m.Table().TotalRows())
	}
	if sel, ok := m.Table().SelectedEntry(); !ok || sel.Entry.Service != "payment" {
		t.Fatalf("selected entry = (%+v, %v), want payment", sel, ok)
	}
	hdrPlain := ingest.StripControl(m.renderHeader(100))
	if !strings.Contains(hdrPlain, "svc:payment") {
		t.Errorf("header missing svc:payment chip: %q", hdrPlain)
	}
	footPlain := ingest.StripControl(m.renderFooter(100))
	if !strings.Contains(footPlain, "esc clear service") {
		t.Errorf("footer missing 'esc clear service': %q", footPlain)
	}

	// 2. Multi-select via tab: reopen (payment already checked), add orders, press enter.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if !slices.Equal(m.ServicePicker().Checked(), []string{"payment"}) {
		t.Fatalf("reopened checked = %v, want [payment]", m.ServicePicker().Checked())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyUp}) // orders
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)

	if !slices.Equal(m.ActiveServices().Services(), []string{"orders", "payment"}) {
		t.Fatalf("multi-select ActiveServices = %v, want [orders payment]", m.ActiveServices().Services())
	}
	// orders (2 rows) + payment (1 row) = 3 rows; empty Service still excluded.
	if m.Table().TotalRows() != 3 {
		t.Fatalf("multi-select rows = %d, want 3", m.Table().TotalRows())
	}
	hdrPlain = ingest.StripControl(m.renderHeader(100))
	if !strings.Contains(hdrPlain, "svc:orders,+1") {
		t.Errorf("header missing multi-service chip svc:orders,+1: %q", hdrPlain)
	}

	// 3. All services row ALWAYS clears filter, even after toggling another service.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // api-gateway
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})  // dirty = true
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyHome}) // "All services"
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)

	if m.ActiveServices().Active() {
		t.Fatalf("All services enter should clear filter, got %v", m.ActiveServices().Services())
	}
	if m.Table().TotalRows() != 7 {
		t.Fatalf("rows after All services = %d, want 7 (including empty Service)", m.Table().TotalRows())
	}

	// 4. Clearing the last checked service with tab + enter clears the filter.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m = typePickerChars(m, "queue")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)
	if !slices.Equal(m.ActiveServices().Services(), []string{"queue-worker"}) || m.Table().TotalRows() != 1 {
		t.Fatalf("after picking queue-worker: svcs=%v rows=%d", m.ActiveServices().Services(), m.Table().TotalRows())
	}

	// Reopen (cursor lands on sole active service queue-worker), uncheck via tab, enter -> clears.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)
	if m.ActiveServices().Active() || m.Table().TotalRows() != 7 {
		t.Fatalf("after clearing last checked: active=%v rows=%d, want false/7",
			m.ActiveServices().Active(), m.Table().TotalRows())
	}

	// 5. No-match filter without toggling stays open on enter; esc cancels.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m = typePickerChars(m, "no-such-svc")
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.ServicePickerOpen() {
		t.Fatal("picker should remain open on enter when filter has 0 matches and !dirty")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ServicePickerOpen() {
		t.Fatal("esc should close service picker")
	}
}

func TestModelServicePickerComposesWithSearchLevelsPauseAndEviction(t *testing.T) {
	m, st := newServicePickerTestModel(10)

	// Select {orders, payment}.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // api-gateway
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // auth
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // orders
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // payment
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)
	if m.Table().TotalRows() != 3 {
		t.Fatalf("orders+payment rows = %d, want 3", m.Table().TotalRows())
	}

	// Compose with ErrorsOnly ('e'): drops orders warn (seq 3), leaves payment err (seq 4) + orders err (seq 7).
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = runPickerFilterCmd(t, m, cmd)
	if m.Table().TotalRows() != 2 {
		t.Fatalf("orders+payment + ERR ONLY rows = %d, want 2", m.Table().TotalRows())
	}

	// Compose with '/' search "gateway": leaves only payment err (seq 4).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "gateway" {
		m, cmd = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
		m = runPickerFilterCmd(t, m, cmd)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.Table().TotalRows() != 1 {
		t.Fatalf("composed levels+service+search rows = %d, want 1", m.Table().TotalRows())
	}
	hdr := ingest.StripControl(m.renderHeader(120))
	if !strings.Contains(hdr, "ERR ONLY") || !strings.Contains(hdr, "svc:orders,+1") || !strings.Contains(hdr, "matches:1/7") {
		t.Errorf("composed header missing chips/matches: %q", hdr)
	}
	foot := ingest.StripControl(m.renderFooter(100))
	if !strings.Contains(foot, "esc clear filters") {
		t.Errorf("composed footer missing 'esc clear filters': %q", foot)
	}

	// Live incremental catch-up through single filtered-sequence seam:
	// Matching entry is added; empty-service entry is excluded.
	st.Append(parser.Entry{Level: parser.LevelError, Service: "", Message: "gateway empty service"})
	st.Append(parser.Entry{Level: parser.LevelError, Service: "payment", Message: "gateway retry err"})
	next, _ := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.Table().TotalRows() != 2 {
		t.Fatalf("after live append: rows = %d, want 2 (empty Service must stay excluded)", m.Table().TotalRows())
	}

	// Pause, append another matching entry, verify frozen + pausedNew, then resume.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	st.Append(parser.Entry{Level: parser.LevelError, Service: "orders", Message: "gateway post-pause"})
	next, _ = m.Update(BatchTickMsg{Gen: m.batchGen})
	m = next.(Model)
	if m.Table().TotalRows() != 2 || m.PausedNew() != 1 {
		t.Fatalf("while paused: rows=%d pausedNew=%d, want 2/1", m.Table().TotalRows(), m.PausedNew())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	if m.Table().TotalRows() != 3 {
		t.Fatalf("after resume: rows = %d, want 3", m.Table().TotalRows())
	}

	// Evict all entries for active services (ring MaxEntries=10) -> empty state + picker still shows evicted active services.
	for i := 0; i < 12; i++ {
		st.Append(parser.Entry{Level: parser.LevelInfo, Service: "other-svc", Message: fmt.Sprintf("fill-%d", i)})
	}
	if m.BatchPending() {
		next, _ = m.Update(BatchTickMsg{Gen: m.batchGen})
	} else {
		next, _ = m.Update(StoreUpdatedMsg{})
	}
	m = next.(Model)
	if m.Table().TotalRows() != 0 {
		t.Fatalf("after eviction of matching services: rows = %d, want 0", m.Table().TotalRows())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if !slices.Equal(m.ServicePicker().Checked(), []string{"orders", "payment"}) {
		t.Fatalf("evicted active services should remain checked in picker: %v", m.ServicePicker().Checked())
	}
}

func TestModelServicePickerPreservesPreFilterScrollOnRefinement(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	svcs := []string{"auth", "payment", "orders", ""}
	for i := 1; i <= 40; i++ {
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: svcs[i%len(svcs)],
			Message: fmt.Sprintf("line-%d", i),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	m = next.(Model)

	// Scroll to top then move down to row 11 (seq 12, follow == false).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'g', Text: "g"})
	for i := 0; i < 11; i++ {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	origSeq := m.Table().SelectedSeq()
	origCursor := m.Table().Cursor()
	origOffset := m.Table().Offset()
	origFollow := m.Table().Follow()
	if origSeq != 12 || origFollow {
		t.Fatalf("pre-filter position = (seq=%d follow=%v), want (12, false)", origSeq, origFollow)
	}

	// 1. Apply first service filter ("auth") -> captures preFilterScroll.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m = typePickerChars(m, "auth")
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)

	// Scroll to bottom of filtered auth view.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'G', Text: "G"})

	// 2. Switch to another service ("payment") while service filter is already active.
	// Must NOT overwrite preFilterScroll!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m = typePickerChars(m, "payment")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)

	// 3. Also toggle level filter while service filter is active (must NOT overwrite preFilterScroll).
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: '1', Text: "1"})
	m = runPickerFilterCmd(t, m, cmd)

	// 4. Press esc -> clears all filters and restores the ORIGINAL pre-filter scroll position.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.filterActive() {
		t.Fatal("esc should clear all active filters")
	}
	if m.Table().SelectedSeq() != origSeq || m.Table().Cursor() != origCursor ||
		m.Table().Offset() != origOffset || m.Table().Follow() != origFollow {
		t.Fatalf("restored scroll = (seq=%d cur=%d off=%d follow=%v), want (%d, %d, %d, %v)",
			m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Table().Follow(),
			origSeq, origCursor, origOffset, origFollow)
	}
}

func TestModelServicePickerEscLayeringAndQuitKey(t *testing.T) {
	m, _ := newServicePickerTestModel(100)

	// 1. Outside picker: 'q' opens quit dialog; 's' is ignored while quit dialog is open; esc closes quit.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'q', Text: "q"})
	if !m.QuitOpen() || m.Quitting() {
		t.Fatalf("q should open quit dialog: quitOpen=%v quitting=%v", m.QuitOpen(), m.Quitting())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.ServicePickerOpen() {
		t.Fatal("s must not open service picker while quit dialog is open")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.QuitOpen() {
		t.Fatal("esc should close quit dialog")
	}

	// 2. While help is open: 's' is ignored; esc closes help.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	if !m.HelpOpen() {
		t.Fatal("? should open help")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.ServicePickerOpen() {
		t.Fatal("s must not open service picker while help is open")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HelpOpen() {
		t.Fatal("esc should close help")
	}

	// 3. Inside picker: 'q' types into filter input (for services like queue-worker), does NOT open quit dialog.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'q', Text: "q"})
	if m.QuitOpen() || !m.ServicePickerOpen() || m.ServicePicker().Query() != "q" {
		t.Fatalf("q inside picker should filter text: quitOpen=%v pickerOpen=%v query=%q",
			m.QuitOpen(), m.ServicePickerOpen(), m.ServicePicker().Query())
	}

	// 4. Help over picker ('?'): esc closes help only, keeping picker & query intact.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	if !m.HelpOpen() || !m.ServicePickerOpen() {
		t.Fatalf("? inside picker should layer help over picker: help=%v picker=%v",
			m.HelpOpen(), m.ServicePickerOpen())
	}
	if m.View().Cursor != nil {
		t.Fatal("cursor must be hidden while help covers picker")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.HelpOpen() || !m.ServicePickerOpen() || m.ServicePicker().Query() != "q" {
		t.Fatalf("esc over help+picker should close help only: help=%v picker=%v query=%q",
			m.HelpOpen(), m.ServicePickerOpen(), m.ServicePicker().Query())
	}

	// 5. Quit over picker (ctrl+c): esc closes quit only, keeping picker open; next esc closes picker.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if !m.QuitOpen() || !m.ServicePickerOpen() {
		t.Fatalf("ctrl+c inside picker should layer quit over picker: quit=%v picker=%v",
			m.QuitOpen(), m.ServicePickerOpen())
	}
	if m.View().Cursor != nil {
		t.Fatal("cursor must be hidden while quit covers picker")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.QuitOpen() || !m.ServicePickerOpen() {
		t.Fatalf("first esc should close quit only: quit=%v picker=%v", m.QuitOpen(), m.ServicePickerOpen())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ServicePickerOpen() {
		t.Fatal("second esc should close picker")
	}

	// 6. Active service filter in main view + 'q' still opens quit dialog.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m = typePickerChars(m, "payment")
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'q', Text: "q"})
	if !m.QuitOpen() || m.Quitting() {
		t.Fatalf("q with active service filter must open quit dialog: quitOpen=%v quitting=%v",
			m.QuitOpen(), m.Quitting())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.QuitOpen() || !m.ActiveServices().Contains("payment") {
		t.Fatalf("esc on quit dialog must preserve active service filter: quitOpen=%v svcs=%v",
			m.QuitOpen(), m.ActiveServices().Services())
	}

	// 7. Trace pivot saves/clears main service filter, allows in-trace service picker with layered esc,
	//    and restores main service filter on exiting trace.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Text: "t"})
	if !m.TraceActive() || m.TraceID() != "tr-1" {
		t.Fatalf("trace pivot failed: active=%v id=%q", m.TraceActive(), m.TraceID())
	}
	if m.ActiveServices().Active() || m.Table().TotalRows() != 4 {
		t.Fatalf("trace view should reveal all 4 entries across services: activeSvc=%v rows=%d",
			m.ActiveServices().Active(), m.Table().TotalRows())
	}

	// Open picker in trace view -> esc closes picker only (stays in trace view).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if !m.ServicePickerOpen() {
		t.Fatal("expected picker to open in trace view")
	}
	// Trace tr-1 has 4 services (api-gateway, auth, orders, payment), NOT queue-worker.
	pickerPlain := ingest.StripControl(func() string {
		c, _, _, _ := m.ServicePicker().Render()
		return c
	}())
	if strings.Contains(pickerPlain, "queue-worker") {
		t.Errorf("trace service picker should only list trace services, found queue-worker:\n%s", pickerPlain)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.ServicePickerOpen() || !m.TraceActive() {
		t.Fatalf("esc in trace+picker should close picker only: picker=%v trace=%v",
			m.ServicePickerOpen(), m.TraceActive())
	}

	// Apply inner service filter in trace view ("auth") -> 1st esc clears inner filter, 2nd esc exits trace
	// and restores main view's svc:payment filter.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	m = typePickerChars(m, "auth")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runPickerFilterCmd(t, m, cmd)
	if !m.TraceActive() || m.Table().TotalRows() != 1 || !m.ActiveServices().Contains("auth") {
		t.Fatalf("in-trace service filter failed: trace=%v rows=%d svcs=%v",
			m.TraceActive(), m.Table().TotalRows(), m.ActiveServices().Services())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.TraceActive() || m.ActiveServices().Active() || m.Table().TotalRows() != 4 {
		t.Fatalf("1st esc in filtered trace should clear inner filter only: trace=%v activeSvc=%v rows=%d",
			m.TraceActive(), m.ActiveServices().Active(), m.Table().TotalRows())
	}

	// 8. Waterfall from trace: 's' is ignored, 'q' opens quit dialog, esc steps back cleanly.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	if !m.WaterfallActive() {
		t.Fatal("expected waterfall to open from trace view")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.ServicePickerOpen() {
		t.Fatal("s must not open service picker inside waterfall view")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'q', Text: "q"})
	if !m.QuitOpen() {
		t.Fatal("q in waterfall must open quit dialog")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // closes quit
	if m.QuitOpen() || !m.WaterfallActive() {
		t.Fatalf("esc on quit over waterfall failed: quit=%v wf=%v", m.QuitOpen(), m.WaterfallActive())
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // waterfall -> trace
	if m.WaterfallActive() || !m.TraceActive() {
		t.Fatalf("esc in waterfall should return to trace: wf=%v trace=%v", m.WaterfallActive(), m.TraceActive())
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // trace -> main (restores svc:payment)
	m = runPickerFilterCmd(t, m, cmd)
	if m.TraceActive() || !slices.Equal(m.ActiveServices().Services(), []string{"payment"}) {
		t.Fatalf("esc exiting trace should restore main svc:payment filter: trace=%v svcs=%v",
			m.TraceActive(), m.ActiveServices().Services())
	}
}

func TestModelServicePickerRenderThemesUntrustedAndLiveRefresh(t *testing.T) {
	evilSvc := "svc\x1b[31m-evil\x1b]52;c;cHdu\x07"
	st := store.New(store.Config{MaxEntries: 50})
	st.Append(parser.Entry{Level: parser.LevelError, Service: evilSvc, Message: "boom"})
	st.Append(parser.Entry{Level: parser.LevelInfo, Service: "auth", Message: "ok"})

	// 1. Dark & Light themes at 80x24 and 180x50.
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 's', Text: "s"})

	// Zero-size fallback renders plain text cleanly.
	zeroView := m.View().Content
	if !strings.Contains(zeroView, "Services") || !strings.Contains(zeroView, "svc-evil") {
		t.Errorf("zero-size picker fallback unexpected:\n%s", zeroView)
	}
	if strings.Contains(zeroView, "\x1b") || strings.Contains(zeroView, "\x07") {
		t.Fatalf("zero-size picker leaked control sequences: %q", zeroView)
	}

	for _, sz := range [][2]int{{80, 24}, {180, 50}} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		m = next.(Model)
		v := m.View()
		if v.Cursor == nil {
			t.Fatalf("size %dx%d expected non-nil picker cursor", sz[0], sz[1])
		}
		plain := ingest.StripControl(v.Content)
		if !strings.Contains(plain, "Services") || !strings.Contains(plain, "svc-evil") {
			t.Errorf("size %dx%d picker view missing expected text", sz[0], sz[1])
		}
		if strings.Contains(plain, "\x1b") || strings.Contains(plain, "\x07") {
			t.Fatalf("size %dx%d view leaked control sequences", sz[0], sz[1])
		}
	}

	// BackgroundColorMsg updates picker theme cleanly while open.
	next, _ := m.Update(tea.BackgroundColorMsg{Color: color.White})
	m = next.(Model)
	if m.IsDark() {
		t.Fatal("expected IsDark == false after white background")
	}

	// Live store append while picker is open refreshes options/counts without losing query.
	m = typePickerChars(m, "new")
	st.Append(parser.Entry{Level: parser.LevelError, Service: "new-billing", Message: "charge err"})
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.ServicePicker().Query() != "new" || m.ServicePicker().VisibleCount() != 1 {
		t.Fatalf("live refresh while open: query=%q visible=%d, want 'new'/1",
			m.ServicePicker().Query(), m.ServicePicker().VisibleCount())
	}

	// 2. NO_COLOR emits zero ANSI sequences for picker + active service chip.
	nc := theme.NoColor()
	mNC := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc})
	next, _ = mNC.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	mNC = next.(Model)
	mNC, _ = pressKey(mNC, tea.KeyPressMsg{Code: 's', Text: "s"})
	if content := mNC.View().Content; strings.Contains(content, "\x1b") {
		t.Fatalf("NO_COLOR picker view emitted ANSI sequences: %q", content)
	}
	mNC = typePickerChars(mNC, "auth")
	mNC, cmd := pressKey(mNC, tea.KeyPressMsg{Code: tea.KeyEnter})
	mNC = runPickerFilterCmd(t, mNC, cmd)
	if content := mNC.View().Content; strings.Contains(content, "\x1b") {
		t.Fatalf("NO_COLOR service-filtered view emitted ANSI sequences: %q", content)
	}
	if !strings.Contains(mNC.View().Content, "svc:auth") {
		t.Errorf("NO_COLOR view missing svc:auth chip:\n%s", mNC.View().Content)
	}
}
