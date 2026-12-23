package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func TestModelInitAndWaitCmds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{})
	doneCh := make(chan error, 1)

	m := NewModel(Config{
		Ctx:        ctx,
		Store:      st,
		Mode:       ModeStdin,
		IngestDone: doneCh,
	})

	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init() returned nil cmd")
	}

	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		t.Fatalf("Init() msg = %T, want tea.BatchMsg", msg)
	}
	if len(batch) != 3 {
		t.Fatalf("len(Init batch) = %d, want 3 (bg query, store notify, ingest done)", len(batch))
	}

	st.Append(parser.Entry{Message: "hello", TraceID: "trace-1"})
	if got := batch[1](); got != (StoreUpdatedMsg{}) {
		t.Fatalf("store wait cmd returned %#v, want StoreUpdatedMsg{}", got)
	}

	doneCh <- nil
	if got := batch[2](); got != (IngestDoneMsg{}) {
		t.Fatalf("ingest done cmd returned %#v, want IngestDoneMsg{}", got)
	}
}

func TestModelWaitCmdRespectsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	st := store.New(store.Config{})
	doneCh := make(chan error)

	cancel()

	if msg := waitStoreUpdateCmd(ctx, st.Notify())(); msg != nil {
		t.Fatalf("cancelled store wait returned %#v, want nil", msg)
	}
	if msg := waitIngestDoneCmd(ctx, doneCh)(); msg != nil {
		t.Fatalf("cancelled done wait returned %#v, want nil", msg)
	}
}

func TestModelQuitKeys(t *testing.T) {
	cases := []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{
			name: "q",
			msg:  tea.KeyPressMsg{Code: 'q', Text: "q"},
		},
		{
			name: "ctrl+c",
			msg:  tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewModel(Config{Store: store.New(store.Config{})})

			next, cmd := m.Update(tc.msg)
			got := next.(Model)
			if !got.Quitting() {
				t.Fatal("expected Quitting() == true")
			}
			if cmd == nil {
				t.Fatal("expected tea.Quit cmd, got nil")
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatalf("cmd() = %T, want tea.QuitMsg", cmd())
			}

			view := got.View()
			if !view.AltScreen {
				t.Error("expected AltScreen == true")
			}
			if view.Content != "" {
				t.Errorf("quitting view content = %q, want empty", view.Content)
			}
		})
	}
}

func TestModelResizeAndBackgroundColor(t *testing.T) {
	m := NewModel(Config{Store: store.New(store.Config{})})
	if !m.IsDark() {
		t.Fatal("expected default IsDark() == true")
	}

	next, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	if cmd != nil {
		t.Fatalf("WindowSizeMsg returned unexpected cmd: %v", cmd)
	}
	m = next.(Model)
	if m.Width() != 120 || m.Height() != 40 {
		t.Fatalf("size = %dx%d, want 120x40", m.Width(), m.Height())
	}

	next, cmd = m.Update(tea.BackgroundColorMsg{Color: color.White})
	if cmd != nil {
		t.Fatalf("BackgroundColorMsg returned unexpected cmd: %v", cmd)
	}
	m = next.(Model)
	if m.IsDark() {
		t.Error("expected IsDark() == false for white background")
	}

	next, _ = m.Update(tea.BackgroundColorMsg{Color: color.Black})
	m = next.(Model)
	if !m.IsDark() {
		t.Error("expected IsDark() == true for black background")
	}
}

func TestModelStoreUpdatesAndStaysOpenAfterEOF(t *testing.T) {
	st := store.New(store.Config{})
	m := NewModel(Config{
		Store: st,
		Mode:  ModeStdin,
	})

	st.Append(parser.Entry{Message: "first", TraceID: "t-1"})
	st.Append(parser.Entry{Message: "second", TraceID: "t-1"})

	next, cmd := m.Update(StoreUpdatedMsg{})
	if cmd == nil {
		t.Fatal("StoreUpdatedMsg should re-arm store notification listener")
	}
	m = next.(Model)
	if m.Stats().LiveEntries != 2 || m.Stats().ActiveTraces != 1 {
		t.Fatalf("stats = %+v, want LiveEntries=2 ActiveTraces=1", m.Stats())
	}

	view := m.View()
	if !view.AltScreen {
		t.Error("expected AltScreen == true")
	}
	if !strings.Contains(view.Content, "[LIVE]") || !strings.Contains(view.Content, "entries:2") {
		t.Errorf("unexpected live view:\n%s", view.Content)
	}

	// EOF must keep the UI open (no tea.Quit).
	st.Append(parser.Entry{Message: "final"})
	next, cmd = m.Update(IngestDoneMsg{Err: nil})
	if cmd != nil {
		t.Fatalf("IngestDoneMsg returned cmd %v, want nil (UI must stay open)", cmd)
	}
	m = next.(Model)
	if !m.EOF() {
		t.Fatal("expected EOF() == true")
	}
	if m.Quitting() {
		t.Fatal("expected Quitting() == false after EOF")
	}
	if m.Stats().LiveEntries != 3 {
		t.Fatalf("final LiveEntries = %d, want 3", m.Stats().LiveEntries)
	}

	eofView := m.View()
	if !strings.Contains(eofView.Content, "[EOF]") || !strings.Contains(eofView.Content, "entries:3") {
		t.Errorf("unexpected EOF view:\n%s", eofView.Content)
	}
}

func TestModelSanitizesUntrustedSourcesAndErrors(t *testing.T) {
	st := store.New(store.Config{})
	st.Append(parser.Entry{
		Service: "api",
		Level:   parser.LevelError,
		Raw:     "\x1b[31mraw-boom\x1b]0;title\x07\x1b[0m\nsecond line",
	})
	m := NewModel(Config{
		Store:   st,
		Mode:    ModeFiles,
		Sources: []string{"\x1b[31mapp.log\x1b[0m", "evil\x1b]0;title\x07.log"},
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	next, cmd := m.Update(IngestDoneMsg{Err: errors.New("\x1b[31mread boom\x07\x1b[0m")})
	if cmd != nil {
		t.Fatalf("IngestDoneMsg with err should not quit; got cmd %v", cmd)
	}
	m = next.(Model)

	if strings.Contains(m.IngestErr(), "\x1b") || strings.Contains(m.IngestErr(), "\x07") {
		t.Fatalf("IngestErr contains control sequences: %q", m.IngestErr())
	}
	if !strings.Contains(m.IngestErr(), "read boom") {
		t.Fatalf("IngestErr = %q, want to contain 'read boom'", m.IngestErr())
	}

	view := m.View()
	for _, injected := range []string{"\x1b[31m", "\x1b]0;", "\x07", "title"} {
		if strings.Contains(view.Content, injected) {
			t.Fatalf("View() leaked injected sequence %q in %q", injected, view.Content)
		}
	}
	plain := ingest.StripControl(view.Content)
	for _, want := range []string{"app.log", "evil.log", "read boom", "raw-boom"} {
		if !strings.Contains(plain, want) {
			t.Errorf("StripControl(View()) missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "second line") {
		t.Errorf("StripControl(View()) leaked second line of Raw:\n%s", plain)
	}
}

func TestModelNilStoreAndZeroSizeSafe(t *testing.T) {
	m := NewModel(Config{})
	if cmd := m.Init(); cmd == nil {
		t.Fatal("Init() should still return RequestBackgroundColor with nil store")
	}

	next, _ := m.Update(StoreUpdatedMsg{})
	next, _ = next.Update(IngestDoneMsg{})
	v := next.View()
	if !v.AltScreen {
		t.Error("expected AltScreen == true")
	}
	if !strings.Contains(v.Content, "Stream ended with no log entries.") {
		t.Errorf("unexpected view content:\n%s", v.Content)
	}
}

func TestModelBatchedTickSingleFlightAndIdleRearm(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{})
	m := NewModel(Config{
		Ctx:           ctx,
		Store:         st,
		Mode:          ModeStdin,
		BatchInterval: time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m = next.(Model)

	// 1. First StoreUpdatedMsg syncs immediately and starts one single-flight tick.
	st.Append(parser.Entry{Message: "m1"})
	next, cmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.BatchPending() {
		t.Fatal("expected BatchPending() == true after first StoreUpdatedMsg")
	}
	if cmd == nil {
		t.Fatal("expected batch tick cmd after StoreUpdatedMsg")
	}
	if m.Stats().LiveEntries != 1 {
		t.Fatalf("LiveEntries = %d, want 1", m.Stats().LiveEntries)
	}

	// 2. Duplicate StoreUpdatedMsg while tick is in flight must be single-flight (nil cmd, no extra sync).
	st.Append(parser.Entry{Message: "m2"})
	st.Append(parser.Entry{Message: "m3"})
	next, dupCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if dupCmd != nil {
		t.Fatalf("duplicate StoreUpdatedMsg during active tick returned cmd %v, want nil", dupCmd)
	}
	if m.Stats().LiveEntries != 1 {
		t.Fatalf("stats changed before BatchTickMsg fired: got %d, want 1", m.Stats().LiveEntries)
	}

	// 3. Fire the batch tick -> coalesces m2 & m3 in one refresh and schedules next tick.
	tickMsg := cmd()
	btm, ok := tickMsg.(BatchTickMsg)
	if !ok {
		t.Fatalf("tick cmd returned %T, want BatchTickMsg", tickMsg)
	}
	next, cmd2 := m.Update(btm)
	m = next.(Model)
	if m.Stats().LiveEntries != 3 || m.Table().TotalRows() != 3 {
		t.Fatalf("after batch tick: live=%d tableTotal=%d, want 3/3", m.Stats().LiveEntries, m.Table().TotalRows())
	}
	if !m.BatchPending() || cmd2 == nil {
		t.Fatal("expected continued batch tick cmd while stream had changes")
	}

	// 4. Stale generation BatchTickMsg is ignored.
	next, staleCmd := m.Update(btm)
	m = next.(Model)
	if staleCmd != nil {
		t.Fatalf("stale BatchTickMsg returned cmd %v, want nil", staleCmd)
	}

	// 5. Quiet tick (no new entries) stops ticking and re-arms waitStoreUpdateCmd.
	tickMsg2 := cmd2()
	next, rearmCmd := m.Update(tickMsg2)
	m = next.(Model)
	if m.BatchPending() {
		t.Fatal("expected BatchPending() == false after quiet tick")
	}
	if rearmCmd == nil {
		t.Fatal("expected waitStoreUpdateCmd re-arm after quiet tick")
	}

	// Drain any coalesced token in st.Notify() and append a fresh entry -> rearmCmd fires StoreUpdatedMsg.
	select {
	case <-st.Notify():
	default:
	}
	st.Append(parser.Entry{Message: "m4"})
	if got := rearmCmd(); got != (StoreUpdatedMsg{}) {
		t.Fatalf("re-armed cmd returned %#v, want StoreUpdatedMsg{}", got)
	}
}

func TestModelBatchTickCancelledOnShutdownAndLateTickAfterQuitIgnored(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	// Even with a very long batch interval, cancelling ctx must immediately cancel batchTickCmd.
	longCmd := batchTickCmd(ctx, 10*time.Second, 1)
	cancel()
	done := make(chan tea.Msg, 1)
	go func() { done <- longCmd() }()
	select {
	case msg := <-done:
		if msg != nil {
			t.Fatalf("cancelled batchTickCmd returned %#v, want nil", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("batchTickCmd did not cancel promptly on ctx.Done()")
	}

	// Start a real tick, then quit before the tick is delivered: late BatchTickMsg must be ignored.
	st := store.New(store.Config{})
	m := NewModel(Config{
		Store:         st,
		BatchInterval: time.Millisecond,
	})
	st.Append(parser.Entry{Message: "before-quit"})
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	lateMsg := tickCmd()

	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if !m.Quitting() || m.BatchPending() || quitCmd == nil {
		t.Fatalf("expected quitting state with cleared batchPending")
	}

	// Append more data after quit and deliver the late BatchTickMsg.
	st.Append(parser.Entry{Message: "after-quit"})
	next, afterCmd := m.Update(lateMsg)
	m = next.(Model)
	if afterCmd != nil {
		t.Fatalf("late BatchTickMsg after quit returned cmd %v, want nil", afterCmd)
	}
	if m.BatchPending() {
		t.Fatal("late BatchTickMsg re-armed BatchPending after quit")
	}
	if m.Stats().LiveEntries != 1 {
		t.Fatalf("late BatchTickMsg mutated stats after quit: LiveEntries=%d, want 1", m.Stats().LiveEntries)
	}
}

func TestModelVirtualizedHighVolumeTableAndResize(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 25_000})
	const total = 20_000
	base := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC)
	batch := make([]parser.Entry, total)
	for i := range batch {
		batch[i] = parser.Entry{
			Time:    base.Add(time.Duration(i) * time.Millisecond),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "api",
			TraceID: fmt.Sprintf("trace-%06d", i),
			Message: fmt.Sprintf("entry-%d", i),
		}
	}
	st.AppendBatch(batch)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	tbl := m.Table()
	if tbl.TotalRows() != total {
		t.Fatalf("TotalRows = %d, want %d", tbl.TotalRows(), total)
	}
	// Layout: 1 status + 1 footer = 2 lines -> table height = 22 -> 1 header + 21 body rows.
	if tbl.VisibleCount() != tbl.BodyHeight() || tbl.VisibleCount() > 24 {
		t.Fatalf("VisibleCount = %d (BodyHeight=%d), expected virtualized viewport only",
			tbl.VisibleCount(), tbl.BodyHeight())
	}

	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "entry-19999") {
		t.Errorf("virtualized tail view missing latest entry-19999:\n%s", plain)
	}
	if strings.Contains(plain, "entry-0 ") {
		t.Errorf("virtualized tail view should not contain old entry-0:\n%s", plain)
	}

	// Resize larger -> immediately materializes more visible rows.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = next.(Model)
	if m.Table().VisibleCount() != m.Table().BodyHeight() || m.Table().VisibleCount() <= tbl.VisibleCount() {
		t.Fatalf("after resize to 180x50: VisibleCount=%d BodyHeight=%d (was %d)",
			m.Table().VisibleCount(), m.Table().BodyHeight(), tbl.VisibleCount())
	}
}

func appendSequentialEntries(st *store.Store, start, count int) {
	base := time.Date(2026, 12, 23, 17, 0, 0, 0, time.UTC)
	batch := make([]parser.Entry, count)
	for i := range batch {
		n := start + i
		batch[i] = parser.Entry{
			Time:    base.Add(time.Duration(n) * 10 * time.Millisecond),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "api",
			Message: fmt.Sprintf("msg-%d", n),
		}
	}
	st.AppendBatch(batch)
}

func TestModelKeyboardNavigationAndFollowTransitions(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 200})
	appendSequentialEntries(st, 1, 60)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	// Height 13: 1 status + 1 footer = 2 -> tableHeight = 11 -> 1 header + 10 body rows.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 13})
	m = next.(Model)

	if v := m.View(); v.MouseMode != tea.MouseModeCellMotion {
		t.Fatalf("View().MouseMode = %v, want MouseModeCellMotion", v.MouseMode)
	}
	if !m.Table().Follow() || m.Table().Cursor() != 59 || m.Table().SelectedSeq() != 60 {
		t.Fatalf("initial table: follow=%v cursor=%d seq=%d", m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}

	sendKey := func(msg tea.KeyPressMsg) {
		t.Helper()
		updated, cmd := m.Update(msg)
		if cmd != nil {
			t.Fatalf("navigation key %q returned unexpected cmd %v", msg.String(), cmd)
		}
		m = updated.(Model)
	}

	// k / up disables follow and moves up.
	sendKey(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if m.Table().Follow() || m.Table().Cursor() != 58 || m.Table().SelectedSeq() != 59 {
		t.Fatalf("after k: follow=%v cursor=%d seq=%d", m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}
	sendKey(tea.KeyPressMsg{Code: tea.KeyUp})
	if m.Table().Follow() || m.Table().Cursor() != 57 || m.Table().SelectedSeq() != 58 {
		t.Fatalf("after up: follow=%v cursor=%d seq=%d", m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}

	// j / down moves down; reaching bottom re-enables follow.
	sendKey(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.Table().Follow() || m.Table().Cursor() != 58 {
		t.Fatalf("after j: follow=%v cursor=%d, want false/58", m.Table().Follow(), m.Table().Cursor())
	}
	sendKey(tea.KeyPressMsg{Code: tea.KeyDown})
	if !m.Table().Follow() || m.Table().Cursor() != 59 {
		t.Fatalf("after down to bottom: follow=%v cursor=%d, want true/59", m.Table().Follow(), m.Table().Cursor())
	}

	// ctrl+u / ctrl+d (half page = 5).
	sendKey(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if m.Table().Follow() || m.Table().Cursor() != 54 || m.Table().Offset() != 45 || m.Table().SelectedSeq() != 55 {
		t.Fatalf("after ctrl+u: follow=%v cursor=%d offset=%d seq=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}
	sendKey(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if !m.Table().Follow() || m.Table().Cursor() != 59 || m.Table().Offset() != 50 {
		t.Fatalf("after ctrl+d to bottom: follow=%v cursor=%d offset=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset())
	}

	// pgup / pgdown (full page = 10).
	sendKey(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if m.Table().Follow() || m.Table().Cursor() != 49 || m.Table().Offset() != 40 || m.Table().SelectedSeq() != 50 {
		t.Fatalf("after pgup: follow=%v cursor=%d offset=%d seq=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}
	sendKey(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if !m.Table().Follow() || m.Table().Cursor() != 59 || m.Table().Offset() != 50 {
		t.Fatalf("after pgdown to bottom: follow=%v cursor=%d offset=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset())
	}

	// g / home jump to top and fetch virtualized head window.
	sendKey(tea.KeyPressMsg{Code: 'g', Text: "g"})
	if m.Table().Follow() || m.Table().Cursor() != 0 || m.Table().Offset() != 0 || m.Table().SelectedSeq() != 1 {
		t.Fatalf("after g: follow=%v cursor=%d offset=%d seq=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}
	topPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(topPlain, "msg-1") || strings.Contains(topPlain, "msg-60") {
		t.Errorf("top view should contain msg-1 and not msg-60:\n%s", topPlain)
	}

	// G jumps to bottom and re-enables follow.
	sendKey(tea.KeyPressMsg{Code: 'G', Text: "G"})
	if !m.Table().Follow() || m.Table().Cursor() != 59 || m.Table().Offset() != 50 || m.Table().SelectedSeq() != 60 {
		t.Fatalf("after G: follow=%v cursor=%d offset=%d seq=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}
	botPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(botPlain, "msg-60") || strings.Contains(botPlain, "msg-1 ") {
		t.Errorf("bottom view should contain msg-60 and not msg-1:\n%s", botPlain)
	}

	// home and end work equivalently.
	sendKey(tea.KeyPressMsg{Code: tea.KeyHome})
	if m.Table().Follow() || m.Table().Cursor() != 0 {
		t.Fatalf("after home: follow=%v cursor=%d", m.Table().Follow(), m.Table().Cursor())
	}
	sendKey(tea.KeyPressMsg{Code: tea.KeyEnd})
	if !m.Table().Follow() || m.Table().Cursor() != 59 {
		t.Fatalf("after end: follow=%v cursor=%d", m.Table().Follow(), m.Table().Cursor())
	}

	// Quitting disables MouseMode and ignores subsequent navigation/mouse events.
	updated, quitCmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if quitCmd == nil {
		t.Fatal("expected tea.Quit cmd")
	}
	m = updated.(Model)
	if v := m.View(); v.MouseMode != tea.MouseModeNone {
		t.Fatalf("quitting View().MouseMode = %v, want MouseModeNone", v.MouseMode)
	}
	updated, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = updated.(Model)
	updated, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = updated.(Model)
	updated, _ = m.Update(tea.MouseClickMsg{X: 5, Y: 2, Button: tea.MouseLeft})
	m = updated.(Model)
	if m.Table().Cursor() != 59 {
		t.Fatalf("navigation after quit mutated cursor to %d, want 59", m.Table().Cursor())
	}
}

func TestModelMouseWheelAndClickRowMapping(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendSequentialEntries(st, 1, 30)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	// Height 12: status (Y=0), table (Y=1..10: header at Y=1, 9 body rows at Y=2..10), footer (Y=11).
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	m = next.(Model)

	// Wheel up scrolls 3 rows up and disables follow.
	next, _ = m.Update(tea.MouseWheelMsg{X: 10, Y: 5, Button: tea.MouseWheelUp})
	m = next.(Model)
	if m.Table().Follow() || m.Table().Cursor() != 26 || m.Table().Offset() != 18 || m.Table().SelectedSeq() != 27 {
		t.Fatalf("after wheel up: follow=%v cursor=%d offset=%d seq=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}

	// Wheel down scrolls back to bottom and re-enables follow.
	next, _ = m.Update(tea.MouseWheelMsg{X: 10, Y: 5, Button: tea.MouseWheelDown})
	m = next.(Model)
	if !m.Table().Follow() || m.Table().Cursor() != 29 || m.Table().Offset() != 21 || m.Table().SelectedSeq() != 30 {
		t.Fatalf("after wheel down: follow=%v cursor=%d offset=%d seq=%d",
			m.Table().Follow(), m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}

	// Left-click mapping with status (Y=0) + sources (Y=1) + error (Y=2) -> table starts at Y=3:
	//   Y=3: table header (ignored)
	//   Y=4: body row 0
	//   Y=5: body row 1
	//   Y=6: body row 2
	//   Y=7..10: blank padding (only 3 entries in store)
	//   Y=11: footer (ignored)
	shortSt := store.New(store.Config{MaxEntries: 100})
	appendSequentialEntries(shortSt, 1, 3)
	mf := NewModel(Config{
		Store:   shortSt,
		Mode:    ModeFiles,
		Sources: []string{"app.log"},
	})
	next, _ = mf.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	mf = next.(Model)
	next, _ = mf.Update(IngestDoneMsg{Err: errors.New("partial read")})
	mf = next.(Model)

	lay := mf.currentLayout()
	if !lay.showSources || !lay.showError || lay.tableY != 3 || lay.tableHeight != 8 {
		t.Fatalf("unexpected layout = %+v, want showSources=true showError=true tableY=3 tableHeight=8", lay)
	}

	// Clicks outside valid body rows must leave selection/follow untouched.
	ignoredClicks := []tea.MouseClickMsg{
		{X: 5, Y: 0, Button: tea.MouseLeft},  // status bar
		{X: 5, Y: 1, Button: tea.MouseLeft},  // sources line
		{X: 5, Y: 2, Button: tea.MouseLeft},  // error line
		{X: 5, Y: 3, Button: tea.MouseLeft},  // table header
		{X: 5, Y: 7, Button: tea.MouseLeft},  // blank padding below 3 rows
		{X: 5, Y: 10, Button: tea.MouseLeft}, // last blank padding line
		{X: 5, Y: 11, Button: tea.MouseLeft}, // footer
		{X: -1, Y: 4, Button: tea.MouseLeft}, // negative X
		{X: 80, Y: 4, Button: tea.MouseLeft}, // X == width (out of bounds)
		{X: 5, Y: 4, Button: tea.MouseRight}, // right click ignored
	}
	for _, click := range ignoredClicks {
		next, _ = mf.Update(click)
		mf = next.(Model)
		if !mf.Table().Follow() || mf.Table().Cursor() != 2 || mf.Table().SelectedSeq() != 3 {
			t.Fatalf("click %+v mutated state: follow=%v cursor=%d seq=%d",
				click, mf.Table().Follow(), mf.Table().Cursor(), mf.Table().SelectedSeq())
		}
	}

	// Click Y=4 -> body row 0 (Seq 1), disables follow.
	next, _ = mf.Update(tea.MouseClickMsg{X: 10, Y: 4, Button: tea.MouseLeft})
	mf = next.(Model)
	if mf.Table().Follow() || mf.Table().Cursor() != 0 || mf.Table().SelectedSeq() != 1 {
		t.Fatalf("click Y=4: follow=%v cursor=%d seq=%d, want false/0/1",
			mf.Table().Follow(), mf.Table().Cursor(), mf.Table().SelectedSeq())
	}

	// Click Y=5 -> body row 1 (Seq 2).
	next, _ = mf.Update(tea.MouseClickMsg{X: 10, Y: 5, Button: tea.MouseLeft})
	mf = next.(Model)
	if mf.Table().Follow() || mf.Table().Cursor() != 1 || mf.Table().SelectedSeq() != 2 {
		t.Fatalf("click Y=5: follow=%v cursor=%d seq=%d, want false/1/2",
			mf.Table().Follow(), mf.Table().Cursor(), mf.Table().SelectedSeq())
	}
}

func TestModelScrollUpAnchoredAcrossBurstAppendsAndEvictions(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Ring buffer holds at most 50 live entries.
	st := store.New(store.Config{MaxEntries: 50})
	appendSequentialEntries(st, 1, 40) // Seq 1..40

	m := NewModel(Config{
		Ctx:           ctx,
		Store:         st,
		Mode:          ModeStdin,
		BatchInterval: time.Millisecond,
	})
	// Height 12: 1 status + 1 footer -> tableHeight = 10 -> 1 header + 9 body rows.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	if !m.Table().Follow() || m.Table().SelectedSeq() != 40 {
		t.Fatalf("initial state: follow=%v seq=%d, want true/40", m.Table().Follow(), m.Table().SelectedSeq())
	}

	// Scroll up twice via half-page (2 * 4 = 8 rows) + 2 wheel/k steps -> anchor on Seq 30 (cursor 29).
	for _, msg := range []tea.Msg{
		tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}, // 39 -> 35 (Seq 36)
		tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}, // 35 -> 31 (Seq 32)
		tea.KeyPressMsg{Code: 'k', Text: "k"},        // 31 -> 30 (Seq 31)
		tea.KeyPressMsg{Code: 'k', Text: "k"},        // 30 -> 29 (Seq 30)
	} {
		next, _ = m.Update(msg)
		m = next.(Model)
	}
	if m.Table().Follow() || m.Table().SelectedSeq() != 30 || m.Table().Cursor() != 29 {
		t.Fatalf("anchored state: follow=%v cursor=%d seq=%d, want false/29/30",
			m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}
	relVisualRow := m.Table().Cursor() - m.Table().Offset()

	// Burst append 25 entries (Seq 41..65): ring buffer evicts Seq 1..15, OldestSeq becomes 16.
	appendSequentialEntries(st, 41, 25)
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if tickCmd == nil {
		t.Fatal("expected batch tick cmd after StoreUpdatedMsg")
	}

	// Selected entry must remain Seq 30 at the exact same relative visual row.
	if m.Stats().OldestSeq != 16 || m.Stats().LiveEntries != 50 {
		t.Fatalf("stats after burst = %+v, want OldestSeq=16 LiveEntries=50", m.Stats())
	}
	if m.Table().Follow() {
		t.Fatal("burst append must not re-enable follow")
	}
	if m.Table().SelectedSeq() != 30 || m.Table().Cursor() != 14 {
		t.Fatalf("after eviction sync: cursor=%d seq=%d, want 14/30", m.Table().Cursor(), m.Table().SelectedSeq())
	}
	if gotRel := m.Table().Cursor() - m.Table().Offset(); gotRel != relVisualRow {
		t.Fatalf("visual row jumped from %d to %d after eviction", relVisualRow, gotRel)
	}
	sel, ok := m.Table().SelectedEntry()
	if !ok || sel.Seq != 30 || sel.Entry.Message != "msg-30" {
		t.Fatalf("SelectedEntry = %+v (ok=%v), want Seq 30 / msg-30", sel, ok)
	}

	// Second burst of 30 entries (Seq 66..95) evicts past Seq 30 (OldestSeq = 46).
	// Deliver via BatchTickMsg -> clamps cleanly to index 0 (Seq 46) without panicking.
	appendSequentialEntries(st, 66, 30)
	next, _ = m.Update(tickCmd())
	m = next.(Model)
	if m.Stats().OldestSeq != 46 || m.Table().Cursor() != 0 || m.Table().SelectedSeq() != 46 {
		t.Fatalf("after evicting past selection: oldest=%d cursor=%d seq=%d, want 46/0/46",
			m.Stats().OldestSeq, m.Table().Cursor(), m.Table().SelectedSeq())
	}

	// Pressing G jumps to the latest live entry (Seq 95) and resumes follow mode.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	if !m.Table().Follow() || m.Table().Cursor() != 49 || m.Table().SelectedSeq() != 95 {
		t.Fatalf("after G: follow=%v cursor=%d seq=%d, want true/49/95",
			m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}
}

func spaceKeyMsg() tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
}

func TestModelPauseAndResumeWithBadgeAndLosslessIngestion(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{MaxEntries: 1000})
	appendSequentialEntries(st, 1, 20) // Seq 1..20

	m := NewModel(Config{
		Ctx:           ctx,
		Store:         st,
		Mode:          ModeStdin,
		BatchInterval: time.Millisecond,
	})
	// Height 12: status (1) + table (10: 1 header + 9 body) + footer (1).
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m = next.(Model)

	if m.Paused() || m.PausedNew() != 0 {
		t.Fatalf("initial pause state: paused=%v new=%d, want false/0", m.Paused(), m.PausedNew())
	}

	// Append 5 entries before pausing without delivering StoreUpdatedMsg yet:
	// pressing space must sync first so pausedAtSeq/TotalIngested freeze on the
	// fresh snapshot (Seq 25) and PausedNew starts at 0.
	appendSequentialEntries(st, 21, 5) // Seq 21..25
	next, cmd := m.Update(spaceKeyMsg())
	if cmd != nil {
		t.Fatalf("space pause returned unexpected cmd %v", cmd)
	}
	m = next.(Model)

	if !m.Paused() || m.PausedNew() != 0 {
		t.Fatalf("after pause: paused=%v new=%d, want true/0", m.Paused(), m.PausedNew())
	}
	if m.Table().TotalRows() != 25 || m.Table().SelectedSeq() != 25 {
		t.Fatalf("pause did not sync fresh snapshot first: totalRows=%d seq=%d, want 25/25",
			m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	pausedZeroPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(pausedZeroPlain, "[PAUSED]") || strings.Contains(pausedZeroPlain, "new") {
		t.Errorf("paused with 0 new should show [PAUSED] without +N badge:\n%s", pausedZeroPlain)
	}
	if !strings.Contains(pausedZeroPlain, "space: resume") {
		t.Errorf("paused footer missing 'space: resume':\n%s", pausedZeroPlain)
	}

	// Burst ingest 500 entries while paused (well within MaxEntries=1000).
	// Ingestion continues in Store; table remains frozen at Seq 1..25; +N grows monotonically.
	appendSequentialEntries(st, 26, 12) // +12
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	if tickCmd == nil {
		t.Fatal("StoreUpdatedMsg while paused should start batch tick")
	}
	m = next.(Model)
	if m.PausedNew() != 12 {
		t.Fatalf("PausedNew = %d, want 12", m.PausedNew())
	}
	if m.Table().TotalRows() != 25 || m.Table().SelectedSeq() != 25 {
		t.Fatalf("table mutated while paused: totalRows=%d seq=%d, want 25/25",
			m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	plain12 := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain12, "[PAUSED] +12 new") {
		t.Errorf("view missing '[PAUSED] +12 new':\n%s", plain12)
	}
	if strings.Contains(plain12, "msg-26") {
		t.Errorf("frozen table leaked post-pause entry msg-26:\n%s", plain12)
	}

	// Deliver remaining 488 entries across batch tick.
	appendSequentialEntries(st, 38, 488) // total +500 since pause (Seq 26..525)
	next, tickCmd2 := m.Update(tickCmd())
	if tickCmd2 == nil {
		t.Fatal("expected follow-up batch tick after changes while paused")
	}
	m = next.(Model)
	if m.PausedNew() != 500 {
		t.Fatalf("PausedNew = %d, want 500", m.PausedNew())
	}
	if m.Table().TotalRows() != 25 || m.Table().SelectedSeq() != 25 {
		t.Fatalf("table mutated after 500 paused entries: totalRows=%d seq=%d, want 25/25",
			m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	plain500 := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain500, "[PAUSED] +500 new") {
		t.Errorf("view missing '[PAUSED] +500 new':\n%s", plain500)
	}

	// Press space to resume: badge clears, table immediately jumps to live tail (Seq 525),
	// and all 525 entries are present in Store with zero loss.
	next, cmd = m.Update(spaceKeyMsg())
	if cmd != nil {
		t.Fatalf("space resume returned unexpected cmd %v", cmd)
	}
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 {
		t.Fatalf("after resume: paused=%v new=%d, want false/0", m.Paused(), m.PausedNew())
	}
	if m.Table().TotalRows() != 525 || m.Table().SelectedSeq() != 525 || !m.Table().Follow() {
		t.Fatalf("after resume table = rows:%d seq:%d follow:%v, want 525/525/true",
			m.Table().TotalRows(), m.Table().SelectedSeq(), m.Table().Follow())
	}
	resumedPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(resumedPlain, "[LIVE]") || strings.Contains(resumedPlain, "[PAUSED]") || strings.Contains(resumedPlain, "+500 new") {
		t.Errorf("badge did not clear on resume:\n%s", resumedPlain)
	}
	if !strings.Contains(resumedPlain, "msg-525") || !strings.Contains(resumedPlain, "space: pause") {
		t.Errorf("resumed view missing msg-525 or 'space: pause':\n%s", resumedPlain)
	}
	// Verify every entry in 1..525 is retained in Store.
	for seq := uint64(1); seq <= 525; seq++ {
		if _, ok := st.Get(seq); !ok {
			t.Fatalf("entry Seq %d lost while paused within buffer capacity", seq)
		}
	}
}

func TestModelPauseNavigationResizeAndResumeFollowRules(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 200})
	appendSequentialEntries(st, 1, 40) // Seq 1..40

	m := NewModel(Config{Store: st, Mode: ModeStdin, BatchInterval: time.Millisecond})
	// Height 12: status (1) + table (10: 1 header + 9 body) + footer (1).
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	var tickCmd tea.Cmd
	flushStore := func() {
		t.Helper()
		var msg tea.Msg = StoreUpdatedMsg{}
		if m.BatchPending() {
			msg = tickCmd()
		}
		updated, cmd := m.Update(msg)
		m = updated.(Model)
		if m.BatchPending() {
			tickCmd = cmd
		} else {
			tickCmd = nil
		}
	}

	// Case 1: Paused from live tail, scroll up/down/resize while paused -> bounded to Seq 1..40.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	appendSequentialEntries(st, 41, 20) // Seq 41..60 arrive while paused
	flushStore()

	// Navigate up, to top, down, and to bottom (G) while paused.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.Table().Cursor() != 0 || m.Table().SelectedSeq() != 1 || m.Table().TotalRows() != 40 {
		t.Fatalf("paused g: cursor=%d seq=%d rows=%d, want 0/1/40",
			m.Table().Cursor(), m.Table().SelectedSeq(), m.Table().TotalRows())
	}

	// G while paused must jump to the frozen bottom (Seq 40), NOT unpause or show Seq 60.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	if !m.Paused() || m.Table().Cursor() != 39 || m.Table().SelectedSeq() != 40 || m.Table().TotalRows() != 40 {
		t.Fatalf("paused G: paused=%v cursor=%d seq=%d rows=%d, want true/39/40/40",
			m.Paused(), m.Table().Cursor(), m.Table().SelectedSeq(), m.Table().TotalRows())
	}

	// Resize larger while paused must still stay bounded to Seq 1..40.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	m = next.(Model)
	if m.Table().TotalRows() != 40 || m.Table().SelectedSeq() != 40 {
		t.Fatalf("paused resize: rows=%d seq=%d, want 40/40", m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if strings.Contains(ingest.StripControl(m.View().Content), "msg-41") {
		t.Fatal("paused resize leaked post-pause entry msg-41")
	}

	// Scroll up while paused, then press space to resume -> because we were following
	// before pausing (pausedBeforeFollow == true), resuming jumps to live tail (Seq 60).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.Table().Cursor() >= 39 {
		t.Fatalf("expected cursor above frozen bottom after ctrl+u, got %d", m.Table().Cursor())
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || !m.Table().Follow() || m.Table().Cursor() != 59 || m.Table().SelectedSeq() != 60 {
		t.Fatalf("resume after live-pause+scroll: paused=%v follow=%v cursor=%d seq=%d, want false/true/59/60",
			m.Paused(), m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}

	// Case 2: Already scrolled up BEFORE pausing (pausedBeforeFollow == false).
	// Stay above frozen bottom and resume -> stay anchored on selected entry, unlock new entries below.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	anchorSeq := m.Table().SelectedSeq()
	anchorCursor := m.Table().Cursor()
	if m.Table().Follow() || anchorCursor >= 59 {
		t.Fatalf("expected unfollowed mid-list anchor, got follow=%v cursor=%d", m.Table().Follow(), anchorCursor)
	}
	next, _ = m.Update(spaceKeyMsg()) // pause while unfollowed at Seq 60
	m = next.(Model)
	appendSequentialEntries(st, 61, 15) // Seq 61..75
	flushStore()
	if m.PausedNew() != 15 || m.Table().TotalRows() != 60 {
		t.Fatalf("unfollowed pause: new=%d rows=%d, want 15/60", m.PausedNew(), m.Table().TotalRows())
	}

	next, _ = m.Update(spaceKeyMsg()) // resume while still above frozen bottom
	m = next.(Model)
	if m.Paused() || m.Table().Follow() || m.Table().SelectedSeq() != anchorSeq || m.Table().TotalRows() != 75 {
		t.Fatalf("resume from unfollowed mid-list: paused=%v follow=%v seq=%d rows=%d, want false/false/%d/75",
			m.Paused(), m.Table().Follow(), m.Table().SelectedSeq(), m.Table().TotalRows(), anchorSeq)
	}

	// Case 3: Already scrolled up BEFORE pausing, then navigate to frozen bottom via
	// ClickRow (which sets cursor == frozenCount-1 with table.Follow() == false!).
	// Resuming must use cursor == frozenCount-1 and jump to live tail.
	next, _ = m.Update(spaceKeyMsg()) // pause while unfollowed at Seq 75
	m = next.(Model)
	appendSequentialEntries(st, 76, 10) // Seq 76..85
	flushStore()
	// Jump to bottom of frozen view with G, then click the bottom visible body row
	// so table.Follow() == false while cursor == frozenCount-1 (74).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	lay := m.currentLayout()
	lastBodyY := lay.tableY + m.Table().VisibleCount() // tableY + 1 (header) + VisibleCount - 1
	next, _ = m.Update(tea.MouseClickMsg{X: 5, Y: lastBodyY, Button: tea.MouseLeft})
	m = next.(Model)
	if m.Table().Follow() || m.Table().Cursor() != 74 {
		t.Fatalf("after clicking frozen bottom row: follow=%v cursor=%d, want false/74",
			m.Table().Follow(), m.Table().Cursor())
	}

	next, _ = m.Update(spaceKeyMsg()) // resume at frozen bottom -> jumps to Seq 85
	m = next.(Model)
	if m.Paused() || !m.Table().Follow() || m.Table().Cursor() != 84 || m.Table().SelectedSeq() != 85 {
		t.Fatalf("resume at clicked frozen bottom: paused=%v follow=%v cursor=%d seq=%d, want false/true/84/85",
			m.Paused(), m.Table().Follow(), m.Table().Cursor(), m.Table().SelectedSeq())
	}
}

func TestModelPauseDoubleToggleAndBadgeClearing(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 200})
	appendSequentialEntries(st, 1, 10) // Seq 1..10

	m := NewModel(Config{Store: st, Mode: ModeStdin, BatchInterval: time.Millisecond})
	// Test both pre-resize compact fallback and full-size rendering.

	// First pause -> ingest 5 -> badge "+5 new" appears in compact fallback.
	next, _ := m.Update(spaceKeyMsg())
	m = next.(Model)
	appendSequentialEntries(st, 11, 5) // Seq 11..15
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 5 {
		t.Fatalf("first pause: paused=%v new=%d, want true/5", m.Paused(), m.PausedNew())
	}
	if content := m.View().Content; !strings.Contains(content, "[PAUSED] +5 new") {
		t.Errorf("compact fallback missing '[PAUSED] +5 new':\n%s", content)
	}

	// First resume -> badge clears completely.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 {
		t.Fatalf("first resume: paused=%v new=%d, want false/0", m.Paused(), m.PausedNew())
	}
	if content := m.View().Content; strings.Contains(content, "+5 new") || strings.Contains(content, "[PAUSED]") {
		t.Errorf("compact fallback did not clear badge on resume:\n%s", content)
	}

	// Now size the terminal and perform a second pause/resume cycle (double-toggle).
	next, _ = m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	// Second pause freezes at Seq 15 with PausedNew == 0 (old +5 must not reappear).
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 15 || m.Table().SelectedSeq() != 15 {
		t.Fatalf("second pause: paused=%v new=%d rows=%d seq=%d, want true/0/15/15",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if plain := ingest.StripControl(m.View().Content); strings.Contains(plain, "new") {
		t.Errorf("second pause with 0 new should not show +N badge:\n%s", plain)
	}

	// Ingest 3 entries -> deliver in-flight batch tick -> badge shows "+3 new", frozen rows stay 15.
	appendSequentialEntries(st, 16, 3) // Seq 16..18
	next, _ = m.Update(tickCmd())
	m = next.(Model)
	if m.PausedNew() != 3 || m.Table().TotalRows() != 15 {
		t.Fatalf("second pause +3: new=%d rows=%d, want 3/15", m.PausedNew(), m.Table().TotalRows())
	}
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "[PAUSED] +3 new") {
		t.Errorf("second pause view missing '[PAUSED] +3 new':\n%s", plain)
	}

	// Immediate double-toggle (resume then pause again with no new entries in between):
	// resume clears badge & catches up to 18; pause freezes at 18 with PausedNew == 0.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 18 || m.Table().SelectedSeq() != 18 {
		t.Fatalf("second resume: paused=%v new=%d rows=%d seq=%d, want false/0/18/18",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if plain := ingest.StripControl(m.View().Content); strings.Contains(plain, "+3 new") || !strings.Contains(plain, "[LIVE]") {
		t.Errorf("second resume did not clear badge:\n%s", plain)
	}

	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 18 || m.Table().SelectedSeq() != 18 {
		t.Fatalf("third pause: paused=%v new=%d rows=%d seq=%d, want true/0/18/18",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "[PAUSED]") || strings.Contains(plain, "new") {
		t.Errorf("third pause should show [PAUSED] without stale badge:\n%s", plain)
	}
}

func TestModelPauseDuringActiveBatchTick(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{MaxEntries: 200})
	m := NewModel(Config{
		Ctx:           ctx,
		Store:         st,
		Mode:          ModeStdin,
		BatchInterval: time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	// 1. Trigger an active single-flight batch tick via StoreUpdatedMsg.
	appendSequentialEntries(st, 1, 5) // Seq 1..5
	next, tickCmd1 := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.BatchPending() || tickCmd1 == nil || m.Table().TotalRows() != 5 {
		t.Fatalf("after first StoreUpdatedMsg: pending=%v rows=%d", m.BatchPending(), m.Table().TotalRows())
	}

	// 2. More entries arrive in Store while BatchTickMsg #1 is in flight (not yet delivered).
	appendSequentialEntries(st, 6, 4) // Seq 6..9

	// 3. User presses space BEFORE BatchTickMsg #1 fires.
	// Pause must sync first so Seq 6..9 are included in the frozen snapshot and PausedNew == 0.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 9 || m.Table().SelectedSeq() != 9 {
		t.Fatalf("pause during batch tick: paused=%v new=%d rows=%d seq=%d, want true/0/9/9",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if !m.BatchPending() {
		t.Fatal("pause should preserve in-flight batch tick")
	}

	// 4. Entries arriving AFTER pause must be counted by the in-flight BatchTickMsg #1
	// while keeping the table frozen at Seq 1..9.
	appendSequentialEntries(st, 10, 6) // Seq 10..15 (+6 after pause)
	next, tickCmd2 := m.Update(tickCmd1())
	m = next.(Model)
	if !m.BatchPending() || tickCmd2 == nil {
		t.Fatal("expected continued batch tick while stream changed during pause")
	}
	if m.PausedNew() != 6 || m.Table().TotalRows() != 9 || m.Table().SelectedSeq() != 9 {
		t.Fatalf("after in-flight tick while paused: new=%d rows=%d seq=%d, want 6/9/9",
			m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// 5. Quiet tick while paused stops ticking and re-arms waitStoreUpdateCmd.
	next, rearmCmd := m.Update(tickCmd2())
	m = next.(Model)
	if m.BatchPending() || rearmCmd == nil {
		t.Fatalf("quiet tick while paused: pending=%v rearmCmd=%v, want false/non-nil", m.BatchPending(), rearmCmd)
	}

	// 6. Start another active batch tick while paused, append more entries, then resume
	// BEFORE the tick fires: resume catches up immediately and the tick completes cleanly.
	appendSequentialEntries(st, 16, 3) // Seq 16..18 (+9 after pause)
	next, tickCmd3 := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.BatchPending() || tickCmd3 == nil || m.PausedNew() != 9 {
		t.Fatalf("second paused tick: pending=%v new=%d, want true/9", m.BatchPending(), m.PausedNew())
	}

	appendSequentialEntries(st, 19, 2) // Seq 19..20 (buffered during in-flight tick)
	next, _ = m.Update(spaceKeyMsg())  // resume while tickCmd3 is pending
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 20 || m.Table().SelectedSeq() != 20 {
		t.Fatalf("resume during active tick: paused=%v new=%d rows=%d seq=%d, want false/0/20/20",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Late quiet tickCmd3 drains cleanly without re-pausing or altering rows.
	next, rearmCmd2 := m.Update(tickCmd3())
	m = next.(Model)
	if m.BatchPending() || rearmCmd2 == nil || m.Paused() || m.Table().TotalRows() != 20 {
		t.Fatalf("after post-resume quiet tick: pending=%v paused=%v rows=%d",
			m.BatchPending(), m.Paused(), m.Table().TotalRows())
	}
}

func TestModelPauseMonotonicNewCountAndEvictionHandling(t *testing.T) {
	// Ring buffer capacity 30 so we test both partial and full eviction while paused.
	st := store.New(store.Config{MaxEntries: 30})
	appendSequentialEntries(st, 1, 30) // Seq 1..30

	m := NewModel(Config{Store: st, Mode: ModeStdin, BatchInterval: time.Millisecond})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m = next.(Model)

	// Scroll up to Seq 25 (cursor 24), then pause at Seq 30.
	for range 5 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
	}
	if m.Table().SelectedSeq() != 25 {
		t.Fatalf("pre-pause SelectedSeq = %d, want 25", m.Table().SelectedSeq())
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)

	prevNew := m.PausedNew()
	if prevNew != 0 {
		t.Fatalf("initial PausedNew = %d, want 0", prevNew)
	}

	// Partial eviction: append 10 entries (Seq 31..40). OldestSeq becomes 11.
	// Pre-pause live rows shrink to 20 (Seq 11..30), SelectedSeq stays 25, +N = 10.
	appendSequentialEntries(st, 31, 10)
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.PausedNew() < prevNew || m.PausedNew() != 10 {
		t.Fatalf("PausedNew after +10 = %d (prev %d), want 10", m.PausedNew(), prevNew)
	}
	prevNew = m.PausedNew()
	if m.Table().TotalRows() != 20 || m.Table().SelectedSeq() != 25 || m.Table().Cursor() != 14 {
		t.Fatalf("partial eviction while paused: rows=%d seq=%d cursor=%d, want 20/25/14",
			m.Table().TotalRows(), m.Table().SelectedSeq(), m.Table().Cursor())
	}

	// Append 15 more (Seq 41..55): OldestSeq becomes 26 (> SelectedSeq 25, <= pausedAtSeq 30).
	// Pre-pause live rows shrink to 5 (Seq 26..30); selection clamps to Seq 26 (cursor 0); +N = 25.
	appendSequentialEntries(st, 41, 15)
	next, tickCmd = m.Update(tickCmd())
	m = next.(Model)
	if m.PausedNew() < prevNew || m.PausedNew() != 25 {
		t.Fatalf("PausedNew after +25 = %d (prev %d), want 25", m.PausedNew(), prevNew)
	}
	prevNew = m.PausedNew()
	if m.Table().TotalRows() != 5 || m.Table().SelectedSeq() != 26 || m.Table().Cursor() != 0 {
		t.Fatalf("eviction past selection while paused: rows=%d seq=%d cursor=%d, want 5/26/0",
			m.Table().TotalRows(), m.Table().SelectedSeq(), m.Table().Cursor())
	}

	// Full eviction: append 50 more entries (Seq 56..105). OldestSeq becomes 76 (> pausedAtSeq 30).
	// All pre-pause entries evicted AND some post-pause entries (31..75) also evicted:
	// +N still counts all 75 ingested entries monotonically (including ones later evicted).
	appendSequentialEntries(st, 56, 50)
	next, _ = m.Update(tickCmd())
	m = next.(Model)
	if m.PausedNew() < prevNew || m.PausedNew() != 75 {
		t.Fatalf("PausedNew after full eviction = %d (prev %d), want 75", m.PausedNew(), prevNew)
	}
	if m.Table().TotalRows() != 0 {
		t.Fatalf("full eviction TotalRows = %d, want 0", m.Table().TotalRows())
	}
	plainEvicted := ingest.StripControl(m.View().Content)
	if !strings.Contains(plainEvicted, "[PAUSED] +75 new") || !strings.Contains(plainEvicted, "evicted:75") {
		t.Errorf("full eviction status missing +75 new or evicted:75:\n%s", plainEvicted)
	}
	if !strings.Contains(plainEvicted, "Pre-pause entries evicted from buffer") {
		t.Errorf("full eviction empty text missing guidance:\n%s", plainEvicted)
	}

	// Resume recovers cleanly to the live buffer without panicking and clears +N.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 30 {
		t.Fatalf("after resume from full eviction: paused=%v new=%d rows=%d, want false/0/30",
			m.Paused(), m.PausedNew(), m.Table().TotalRows())
	}
}

func TestModelPauseFromEmptyAndEOFInteractions(t *testing.T) {
	// 1. Pause while store is empty, ingest entries, then receive EOF while still paused.
	st := store.New(store.Config{MaxEntries: 100})
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 0 {
		t.Fatalf("empty pause: paused=%v new=%d rows=%d, want true/0/0", m.Paused(), m.PausedNew(), m.Table().TotalRows())
	}

	appendSequentialEntries(st, 1, 7)
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.PausedNew() != 7 || m.Table().TotalRows() != 0 {
		t.Fatalf("empty pause +7: new=%d rows=%d, want 7/0", m.PausedNew(), m.Table().TotalRows())
	}
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "[PAUSED] +7 new") {
		t.Errorf("empty pause view missing '[PAUSED] +7 new':\n%s", plain)
	}

	// EOF arrives while paused: stays [PAUSED] with final +10 count and frozen table.
	appendSequentialEntries(st, 8, 3)
	next, cmd := m.Update(IngestDoneMsg{Err: nil})
	if cmd != nil {
		t.Fatalf("IngestDoneMsg returned cmd %v, want nil", cmd)
	}
	m = next.(Model)
	if !m.EOF() || !m.Paused() || m.PausedNew() != 10 || m.Table().TotalRows() != 0 {
		t.Fatalf("EOF while paused: eof=%v paused=%v new=%d rows=%d, want true/true/10/0",
			m.EOF(), m.Paused(), m.PausedNew(), m.Table().TotalRows())
	}
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "[PAUSED] +10 new") {
		t.Errorf("EOF while paused view missing '[PAUSED] +10 new':\n%s", plain)
	}

	// Resume after EOF: reveals all 10 entries, clears badge, transitions to [EOF].
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || !m.EOF() || m.Table().TotalRows() != 10 || m.Table().SelectedSeq() != 10 {
		t.Fatalf("resume after EOF: paused=%v new=%d eof=%v rows=%d seq=%d",
			m.Paused(), m.PausedNew(), m.EOF(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	resumedPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(resumedPlain, "[EOF]") || strings.Contains(resumedPlain, "[PAUSED]") || strings.Contains(resumedPlain, "+10 new") {
		t.Errorf("resume after EOF view unexpected:\n%s", resumedPlain)
	}

	// Toggle pause and resume after EOF: [EOF] -> [PAUSED] -> [EOF].
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || !strings.Contains(ingest.StripControl(m.View().Content), "[PAUSED]") {
		t.Fatalf("pause after EOF failed: paused=%v", m.Paused())
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || !strings.Contains(ingest.StripControl(m.View().Content), "[EOF]") {
		t.Fatalf("resume after post-EOF pause failed: paused=%v", m.Paused())
	}
}

func TestModelPauseStatusBarWidthsThemesNilStoreAndQuit(t *testing.T) {
	// Nil store: space toggle must not panic.
	nilModel := NewModel(Config{})
	next, _ := nilModel.Update(spaceKeyMsg())
	nilModel = next.(Model)
	if !nilModel.Paused() || nilModel.PausedNew() != 0 {
		t.Fatalf("nil store pause: paused=%v new=%d, want true/0", nilModel.Paused(), nilModel.PausedNew())
	}
	_ = nilModel.View()
	next, _ = nilModel.Update(spaceKeyMsg())
	nilModel = next.(Model)
	if nilModel.Paused() {
		t.Fatal("nil store resume failed")
	}

	// Status bar stays strictly single-line with exact terminal width across narrow & wide sizes
	// and both dark and light themes while paused with a +N badge.
	st := store.New(store.Config{MaxEntries: 100})
	appendSequentialEntries(st, 1, 5)
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	appendSequentialEntries(st, 6, 42)
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)

	for _, isDark := range []bool{true, false} {
		bg := color.Color(color.Black)
		if !isDark {
			bg = color.White
		}
		next, _ = m.Update(tea.BackgroundColorMsg{Color: bg})
		m = next.(Model)

		for _, w := range []int{10, 20, 40, 80, 120, 180} {
			next, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 12})
			m = next.(Model)
			bar := m.renderStatusBar()
			if strings.Contains(bar, "\n") {
				t.Errorf("isDark=%v width=%d: status bar wrapped to multiple lines: %q", isDark, w, bar)
			}
			if gotW := lipgloss.Width(bar); gotW != w {
				t.Errorf("isDark=%v width=%d: status bar width = %d, want %d (plain=%q)",
					isDark, w, gotW, w, ingest.StripControl(bar))
			}
		}
	}

	// Space after quit is ignored.
	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	if quitCmd == nil {
		t.Fatal("expected tea.Quit")
	}
	m = next.(Model)
	wasPaused := m.Paused()
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() != wasPaused {
		t.Fatalf("space after quit mutated Paused() from %v to %v", wasPaused, m.Paused())
	}
}

// assertLineHasExplicitBackgroundEveryCell parses ANSI CSI SGR sequences across
// line and fails if line has no explicit background SGR or emits any visible
// character (including spaces/padding) while no background color is active.
func assertLineHasExplicitBackgroundEveryCell(t *testing.T, label, line string, wantWidth int) {
	t.Helper()

	if gotW := lipgloss.Width(line); gotW != wantWidth {
		t.Errorf("%s: visual width = %d, want %d (plain=%q)", label, gotW, wantWidth, ingest.StripControl(line))
	}
	if !strings.Contains(line, "48;2;") {
		t.Errorf("%s: missing explicit 24-bit background SGR (48;2;...): %q", label, line)
	}

	bgActive := false
	seenCell := false
	i := 0
	for i < len(line) {
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			// Parse CSI sequence ending in a final byte 0x40..0x7E.
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j >= len(line) {
				break
			}
			if line[j] == 'm' {
				params := line[i+2 : j]
				bgActive = applySGRBackgroundState(bgActive, params)
			}
			i = j + 1
			continue
		}

		seenCell = true
		if !bgActive {
			t.Errorf("%s: unstyled cell %q at byte %d outside active background SGR in %q",
				label, line[i], i, line)
			return
		}
		i++
	}
	if !seenCell && wantWidth > 0 {
		t.Errorf("%s: rendered line had no printable cells", label)
	}
}

func applySGRBackgroundState(bgActive bool, params string) bool {
	if params == "" {
		return false
	}
	parts := strings.Split(params, ";")
	for k := 0; k < len(parts); k++ {
		p := parts[k]
		switch p {
		case "", "0", "49":
			bgActive = false
		case "48":
			// Extended background: 48;2;R;G;B or 48;5;N.
			if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
				bgActive = true
				k += 4
			} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
				bgActive = true
				k += 2
			}
		case "38":
			// Skip extended foreground parameters so their RGB values cannot
			// be misinterpreted as background or reset codes (e.g. R/G/B == 0).
			if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
				k += 4
			} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
				k += 2
			}
		default:
			if len(p) == 2 && p[0] == '4' && p[1] >= '0' && p[1] <= '7' {
				bgActive = true
			} else if len(p) == 3 && p[0] == '1' && p[1] == '0' && p[2] >= '0' && p[2] <= '7' {
				bgActive = true
			}
		}
	}
	return bgActive
}

func TestModelRenderExplicitBackgroundsAndNoUnstyledPadding(t *testing.T) {
	themes := []struct {
		name           string
		isDark         bool
		bgColor        color.Color
		wantBgBase     string
		wantBgLeast    string
		wantPrimaryBG  string
		wantOnPrimaryF string
	}{
		{
			name:           "dark-charmtone-panther",
			isDark:         true,
			bgColor:        color.Black,
			wantBgBase:     "48;2;32;31;38",    // #201F26
			wantBgLeast:    "48;2;45;44;54",    // #2D2C36
			wantPrimaryBG:  "48;2;107;80;255",  // #6B50FF
			wantOnPrimaryF: "38;2;255;250;241", // #FFFAF1
		},
		{
			name:           "light-rose-pine-dawn",
			isDark:         false,
			bgColor:        color.White,
			wantBgBase:     "48;2;250;244;237", // #FAF4ED
			wantBgLeast:    "48;2;242;233;225", // #F2E9E1
			wantPrimaryBG:  "48;2;144;122;169", // #907AA9
			wantOnPrimaryF: "38;2;22;18;25",    // #161219
		},
	}

	dims := []struct {
		name string
		w, h int
	}{
		{"80x24", 80, 24},
		{"narrow-32x12", 32, 12},
		{"very-narrow-16x8", 16, 8},
	}

	for _, th := range themes {
		t.Run(th.name, func(t *testing.T) {
			for _, d := range dims {
				t.Run(d.name, func(t *testing.T) {
					// Scenario A: Populated stream with sources, ingest error, paused +N badge,
					// and short entry list so blank body padding rows are also rendered.
					st := store.New(store.Config{MaxEntries: 100})
					appendSequentialEntries(st, 1, 3)

					m := NewModel(Config{
						Store:   st,
						Mode:    ModeFiles,
						Sources: []string{"app.log", "worker.log"},
					})
					next, _ := m.Update(tea.BackgroundColorMsg{Color: th.bgColor})
					m = next.(Model)
					next, _ = m.Update(tea.WindowSizeMsg{Width: d.w, Height: d.h})
					m = next.(Model)
					next, _ = m.Update(spaceKeyMsg())
					m = next.(Model)
					appendSequentialEntries(st, 4, 5)
					next, _ = m.Update(IngestDoneMsg{Err: errors.New("partial read failure")})
					m = next.(Model)

					v := m.View()
					if !v.AltScreen {
						t.Fatal("expected AltScreen == true")
					}
					lines := strings.Split(v.Content, "\n")
					if len(lines) != d.h {
						t.Fatalf("populated view rendered %d lines, want %d", len(lines), d.h)
					}
					for idx, line := range lines {
						assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("populated[%d]", idx), line, d.w)
					}
					// Status bar uses bgLeastVisible (and primary/+N badge when wide enough to fit it).
					if !strings.Contains(lines[0], th.wantBgLeast) {
						t.Errorf("status bar missing bgLeastVisible %q: %q", th.wantBgLeast, lines[0])
					}
					if d.w >= 40 {
						if !strings.Contains(lines[0], th.wantPrimaryBG) || !strings.Contains(lines[0], th.wantOnPrimaryF) {
							t.Errorf("paused +N badge missing primary/onPrimary (%q/%q): %q",
								th.wantPrimaryBG, th.wantOnPrimaryF, lines[0])
						}
					}
					// Footer uses bgBase.
					if !strings.Contains(lines[len(lines)-1], th.wantBgBase) {
						t.Errorf("footer missing bgBase %q: %q", th.wantBgBase, lines[len(lines)-1])
					}

					// Scenario B: Empty store (renders empty-state message + blank body rows).
					emptyM := NewModel(Config{Store: store.New(store.Config{}), Mode: ModeStdin})
					next, _ = emptyM.Update(tea.BackgroundColorMsg{Color: th.bgColor})
					emptyM = next.(Model)
					next, _ = emptyM.Update(tea.WindowSizeMsg{Width: d.w, Height: d.h})
					emptyM = next.(Model)

					ev := emptyM.View()
					if !ev.AltScreen {
						t.Fatal("expected AltScreen == true on empty view")
					}
					emptyLines := strings.Split(ev.Content, "\n")
					if len(emptyLines) != d.h {
						t.Fatalf("empty view rendered %d lines, want %d", len(emptyLines), d.h)
					}
					for idx, line := range emptyLines {
						assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("empty[%d]", idx), line, d.w)
					}
				})
			}
		})
	}
}
