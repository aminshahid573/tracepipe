package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"reflect"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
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
	t.Run("q opens confirmation then y quits", func(t *testing.T) {
		m := NewModel(Config{Store: store.New(store.Config{})})

		next, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		got := next.(Model)
		if got.Quitting() || cmd != nil {
			t.Fatalf("q alone should open confirmation, not quit: quitting=%v cmd=%v", got.Quitting(), cmd != nil)
		}
		if !got.QuitOpen() || got.QuitSelectedYes() {
			t.Fatalf("after q: quitOpen=%v selectedYes=%v, want true/false", got.QuitOpen(), got.QuitSelectedYes())
		}

		next, cmd = got.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
		got = next.(Model)
		if !got.Quitting() || got.QuitOpen() {
			t.Fatalf("after y: quitting=%v quitOpen=%v, want true/false", got.Quitting(), got.QuitOpen())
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

	t.Run("first ctrl+c opens confirmation and second ctrl+c force-quits", func(t *testing.T) {
		m := NewModel(Config{Store: store.New(store.Config{})})

		next, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		got := next.(Model)
		if got.Quitting() || cmd != nil || !got.QuitOpen() || got.QuitSelectedYes() {
			t.Fatalf("after first ctrl+c: quitting=%v quitOpen=%v selectedYes=%v cmd=%v, want false/true/false/nil",
				got.Quitting(), got.QuitOpen(), got.QuitSelectedYes(), cmd != nil)
		}

		next, cmd = got.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		got = next.(Model)
		if !got.Quitting() || got.QuitOpen() {
			t.Fatalf("after second ctrl+c: quitting=%v quitOpen=%v, want true/false", got.Quitting(), got.QuitOpen())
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
	if !strings.Contains(view.Content, "LIVE") || strings.Contains(view.Content, "[LIVE]") || !strings.Contains(view.Content, "entries:2") {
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
	if !strings.Contains(eofView.Content, "EOF") || strings.Contains(eofView.Content, "[EOF]") || !strings.Contains(eofView.Content, "entries:3") {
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

	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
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
	// Height 16: 2 outer margins + 1 header + 1 separator rule + 1 footer = 5 -> tableHeight = 11 -> 1 header + 10 body rows.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 16})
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
	updated, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = updated.(Model)
	updated, quitCmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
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
	// Height 15: top margin (Y=0), header (Y=1), rule (Y=2), table (Y=3..12: header Y=3, 9 body rows Y=4..12), footer (Y=13), bottom margin (Y=14).
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 15})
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

	// Left-click mapping with top margin (Y=0) + header (Y=1) + rule (Y=2) + error (Y=3) + sources (Y=4) -> table starts at Y=5:
	//   Y=5: table header (ignored)
	//   Y=6: body row 0
	//   Y=7: body row 1
	//   Y=8: body row 2
	//   Y=9..12: blank padding (only 3 entries in store)
	//   Y=13: footer (ignored)
	//   Y=14: bottom margin (ignored)
	shortSt := store.New(store.Config{MaxEntries: 100})
	appendSequentialEntries(shortSt, 1, 3)
	mf := NewModel(Config{
		Store:   shortSt,
		Mode:    ModeFiles,
		Sources: []string{"app.log"},
	})
	next, _ = mf.Update(tea.WindowSizeMsg{Width: 80, Height: 15})
	mf = next.(Model)
	next, _ = mf.Update(IngestDoneMsg{Err: errors.New("partial read")})
	mf = next.(Model)

	lay := mf.currentLayout()
	if lay.marginX != 1 || lay.marginY != 1 || !lay.showHeaderRule || !lay.showSources || !lay.showError || lay.tableY != 5 || lay.tableHeight != 8 {
		t.Fatalf("unexpected layout = %+v, want margins=1 showHeaderRule/showSources/showError=true tableY=5 tableHeight=8", lay)
	}

	// Clicks outside valid body rows (including the 1-cell outer margin) must leave selection/follow untouched.
	ignoredClicks := []tea.MouseClickMsg{
		{X: 5, Y: 0, Button: tea.MouseLeft},  // top outer margin
		{X: 5, Y: 1, Button: tea.MouseLeft},  // header bar
		{X: 5, Y: 2, Button: tea.MouseLeft},  // header separator rule
		{X: 5, Y: 3, Button: tea.MouseLeft},  // error line
		{X: 5, Y: 4, Button: tea.MouseLeft},  // sources line
		{X: 5, Y: 5, Button: tea.MouseLeft},  // table header
		{X: 5, Y: 9, Button: tea.MouseLeft},  // blank padding below 3 rows
		{X: 5, Y: 12, Button: tea.MouseLeft}, // last blank padding line
		{X: 5, Y: 13, Button: tea.MouseLeft}, // footer
		{X: 5, Y: 14, Button: tea.MouseLeft}, // bottom outer margin
		{X: 0, Y: 6, Button: tea.MouseLeft},  // left outer margin
		{X: 79, Y: 6, Button: tea.MouseLeft}, // right outer margin
		{X: -1, Y: 6, Button: tea.MouseLeft}, // negative X
		{X: 80, Y: 6, Button: tea.MouseLeft}, // X == width (out of bounds)
		{X: 5, Y: 6, Button: tea.MouseRight}, // right click ignored
	}
	for _, click := range ignoredClicks {
		next, _ = mf.Update(click)
		mf = next.(Model)
		if !mf.Table().Follow() || mf.Table().Cursor() != 2 || mf.Table().SelectedSeq() != 3 {
			t.Fatalf("click %+v mutated state: follow=%v cursor=%d seq=%d",
				click, mf.Table().Follow(), mf.Table().Cursor(), mf.Table().SelectedSeq())
		}
	}

	// Click Y=6 -> body row 0 (Seq 1), disables follow.
	next, _ = mf.Update(tea.MouseClickMsg{X: 10, Y: 6, Button: tea.MouseLeft})
	mf = next.(Model)
	if mf.Table().Follow() || mf.Table().Cursor() != 0 || mf.Table().SelectedSeq() != 1 {
		t.Fatalf("click Y=6: follow=%v cursor=%d seq=%d, want false/0/1",
			mf.Table().Follow(), mf.Table().Cursor(), mf.Table().SelectedSeq())
	}

	// Click Y=7 -> body row 1 (Seq 2).
	next, _ = mf.Update(tea.MouseClickMsg{X: 10, Y: 7, Button: tea.MouseLeft})
	mf = next.(Model)
	if mf.Table().Follow() || mf.Table().Cursor() != 1 || mf.Table().SelectedSeq() != 2 {
		t.Fatalf("click Y=7: follow=%v cursor=%d seq=%d, want false/1/2",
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
	// Height 15: 2 outer margins + 1 header + 1 separator rule + 1 footer -> tableHeight = 10 -> 1 header + 9 body rows.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 15})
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
	if !strings.Contains(pausedZeroPlain, "PAUSED") || strings.Contains(pausedZeroPlain, "[PAUSED]") || strings.Contains(pausedZeroPlain, "new") {
		t.Errorf("paused with 0 new should show PAUSED pill without +N badge:\n%s", pausedZeroPlain)
	}
	if !strings.Contains(pausedZeroPlain, "space resume") {
		t.Errorf("paused footer missing 'space resume':\n%s", pausedZeroPlain)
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
	if !strings.Contains(plain12, "PAUSED") || !strings.Contains(plain12, "+12 new") {
		t.Errorf("view missing PAUSED pill or '+12 new':\n%s", plain12)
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
	if !strings.Contains(plain500, "PAUSED") || !strings.Contains(plain500, "+500 new") {
		t.Errorf("view missing PAUSED pill or '+500 new':\n%s", plain500)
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
	if !strings.Contains(resumedPlain, "LIVE") || strings.Contains(resumedPlain, "PAUSED") || strings.Contains(resumedPlain, "+500 new") {
		t.Errorf("badge did not clear on resume:\n%s", resumedPlain)
	}
	if !strings.Contains(resumedPlain, "msg-525") || !strings.Contains(resumedPlain, "space pause") {
		t.Errorf("resumed view missing msg-525 or 'space pause':\n%s", resumedPlain)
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
	if content := m.View().Content; !strings.Contains(content, "PAUSED +5 new") {
		t.Errorf("compact fallback missing 'PAUSED +5 new':\n%s", content)
	}

	// First resume -> badge clears completely.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 {
		t.Fatalf("first resume: paused=%v new=%d, want false/0", m.Paused(), m.PausedNew())
	}
	if content := m.View().Content; strings.Contains(content, "+5 new") || strings.Contains(content, "PAUSED") {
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
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "PAUSED") || !strings.Contains(plain, "+3 new") {
		t.Errorf("second pause view missing PAUSED or '+3 new':\n%s", plain)
	}

	// Immediate double-toggle (resume then pause again with no new entries in between):
	// resume clears badge & catches up to 18; pause freezes at 18 with PausedNew == 0.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 18 || m.Table().SelectedSeq() != 18 {
		t.Fatalf("second resume: paused=%v new=%d rows=%d seq=%d, want false/0/18/18",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if plain := ingest.StripControl(m.View().Content); strings.Contains(plain, "+3 new") || !strings.Contains(plain, "LIVE") {
		t.Errorf("second resume did not clear badge:\n%s", plain)
	}

	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 18 || m.Table().SelectedSeq() != 18 {
		t.Fatalf("third pause: paused=%v new=%d rows=%d seq=%d, want true/0/18/18",
			m.Paused(), m.PausedNew(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "PAUSED") || strings.Contains(plain, "new") {
		t.Errorf("third pause should show PAUSED pill without stale badge:\n%s", plain)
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
	if !strings.Contains(plainEvicted, "PAUSED") || !strings.Contains(plainEvicted, "+75 new") || !strings.Contains(plainEvicted, "evicted:75") {
		t.Errorf("full eviction status missing PAUSED, +75 new, or evicted:75:\n%s", plainEvicted)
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
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "PAUSED") || !strings.Contains(plain, "+7 new") {
		t.Errorf("empty pause view missing PAUSED or '+7 new':\n%s", plain)
	}

	// EOF arrives while paused: stays PAUSED with final +10 count and frozen table.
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
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "PAUSED") || !strings.Contains(plain, "+10 new") {
		t.Errorf("EOF while paused view missing PAUSED or '+10 new':\n%s", plain)
	}

	// Resume after EOF: reveals all 10 entries, clears badge, transitions to EOF.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || !m.EOF() || m.Table().TotalRows() != 10 || m.Table().SelectedSeq() != 10 {
		t.Fatalf("resume after EOF: paused=%v new=%d eof=%v rows=%d seq=%d",
			m.Paused(), m.PausedNew(), m.EOF(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	resumedPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(resumedPlain, "EOF") || strings.Contains(resumedPlain, "PAUSED") || strings.Contains(resumedPlain, "+10 new") {
		t.Errorf("resume after EOF view unexpected:\n%s", resumedPlain)
	}

	// Toggle pause and resume after EOF: EOF -> PAUSED -> EOF.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() || !strings.Contains(ingest.StripControl(m.View().Content), "PAUSED") {
		t.Fatalf("pause after EOF failed: paused=%v", m.Paused())
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || !strings.Contains(ingest.StripControl(m.View().Content), "EOF") {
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
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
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
			name:           "dark-tracepipe-conduit",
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
					// Row 0 & Row h-1 are 1-cell bgBase outer margins.
					if !strings.Contains(lines[0], th.wantBgBase) || !strings.Contains(lines[len(lines)-1], th.wantBgBase) {
						t.Errorf("outer top/bottom margins missing bgBase %q", th.wantBgBase)
					}
					// Row 1 header sits on bgBase (no grey bar background) with primary/+N badge when wide enough.
					if !strings.Contains(lines[1], th.wantBgBase) || strings.Contains(lines[1], th.wantBgLeast) {
						t.Errorf("header should use bgBase (%q) without bgLeastVisible (%q): %q", th.wantBgBase, th.wantBgLeast, lines[1])
					}
					if d.w >= 40 {
						if !strings.Contains(lines[1], th.wantPrimaryBG) || !strings.Contains(lines[1], th.wantOnPrimaryF) {
							t.Errorf("paused +N badge missing primary/onPrimary (%q/%q): %q",
								th.wantPrimaryBG, th.wantOnPrimaryF, lines[1])
						}
					}
					// Row 2 separator rule uses bgBase.
					if !strings.Contains(lines[2], th.wantBgBase) {
						t.Errorf("header rule missing bgBase %q: %q", th.wantBgBase, lines[2])
					}
					// Footer (row h-2 when visible at width >= minFooterWidth) uses bgBase.
					if d.w >= minFooterWidth && !strings.Contains(lines[len(lines)-2], th.wantBgBase) {
						t.Errorf("footer missing bgBase %q: %q", th.wantBgBase, lines[len(lines)-2])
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

func runFilterCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	switch v := msg.(type) {
	case nil:
		return m
	case tea.BatchMsg:
		for _, sub := range v {
			m = runFilterCmd(t, m, sub)
		}
		return m
	default:
		next, nextCmd := m.Update(v)
		return runFilterCmd(t, next.(Model), nextCmd)
	}
}

func typeString(t *testing.T, m Model, s string, applyAsync bool) (Model, tea.Cmd) {
	t.Helper()
	var lastCmd tea.Cmd
	for _, r := range s {
		var msg tea.KeyPressMsg
		if r == ' ' {
			msg = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		} else {
			msg = tea.KeyPressMsg{Code: r, Text: string(r)}
		}
		next, cmd := m.Update(msg)
		m = next.(Model)
		lastCmd = cmd
		if applyAsync && cmd != nil {
			m = runFilterCmd(t, m, cmd)
			lastCmd = nil
		}
	}
	return m, lastCmd
}

func appendSearchFixtureEntries(st *store.Store) {
	base := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	entries := []parser.Entry{
		{
			Time: base, HasTime: true, Level: parser.LevelInfo, Service: "gateway",
			Message: "request accepted", TraceID: "tr-1",
			Raw: `{"level":"info","service":"gateway","msg":"request accepted","trace_id":"tr-1","http_status":200}`,
		},
		{
			Time: base.Add(10 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments",
			Message: "charge failed", TraceID: "tr-1",
			Raw: `{"level":"error","service":"payments","msg":"charge failed","trace_id":"tr-1","http_status":502,"provider":"stripe"}`,
		},
		{
			Time: base.Add(20 * time.Millisecond), HasTime: true, Level: parser.LevelWarn, Service: "auth",
			Message: "token expiring soon", TraceID: "tr-2",
			Raw: `{"level":"warn","service":"auth","msg":"token expiring soon","trace_id":"tr-2","user_id":"usr_42"}`,
		},
		{
			Time: base.Add(30 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments",
			Message: "CHARGE FAILED retry", TraceID: "tr-3",
			Raw: "\x1b[31m" + `{"level":"error","service":"payments","msg":"CHARGE FAILED retry","trace_id":"tr-3","http_status":503}` + "\x1b[0m",
		},
		{
			Time: base.Add(40 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "orders",
			Message: "order queued", TraceID: "tr-4",
			Raw: `{"level":"info","service":"orders","msg":"order queued","trace_id":"tr-4","queue_name":"q-main"}`,
		},
	}
	st.AppendBatch(entries)
}

func TestModelSearchInputKeyRoutingAndCursor(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendSearchFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	// Cursor is hidden when search is closed.
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor when search is closed, got %+v", v.Cursor)
	}

	// '/' opens search bar and exposes Bubble Tea v2 real cursor on searchY.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	if !m.SearchOpen() {
		t.Fatal("expected SearchOpen() == true after '/'")
	}
	v := m.View()
	lay := m.currentLayout()
	if lay.marginX != 1 || lay.marginY != 1 || !lay.showHeaderRule || !lay.showSearch || lay.searchY != 3 || lay.tableY != 4 {
		t.Fatalf("unexpected search layout: %+v", lay)
	}
	if v.Cursor == nil || v.Cursor.Y != lay.searchY || v.Cursor.X != 4 {
		t.Fatalf("unexpected search cursor = %+v, want X=4 Y=%d", v.Cursor, lay.searchY)
	}
	// Verify search bar sits directly under the ─ header rule and directly above the table header.
	viewLines := strings.Split(v.Content, "\n")
	if !strings.Contains(ingest.StripControl(viewLines[lay.searchY-1]), "───") {
		t.Errorf("expected header rule directly above search bar, got %q", ingest.StripControl(viewLines[lay.searchY-1]))
	}
	if !strings.Contains(ingest.StripControl(viewLines[lay.searchY+1]), "TIME") {
		t.Errorf("expected table header directly below search bar, got %q", ingest.StripControl(viewLines[lay.searchY+1]))
	}

	// While search is open, 'q', 'space', 'j', 'k' type into input instead of quitting/pausing/scrolling.
	m, _ = typeString(t, m, "q j k", true)
	if m.Quitting() {
		t.Fatal("'q' while search open must not quit")
	}
	if m.Paused() {
		t.Fatal("'space' while search open must not pause")
	}
	if m.SearchQuery() != "q j k" {
		t.Fatalf("SearchQuery = %q, want %q", m.SearchQuery(), "q j k")
	}

	// Bracketed paste inserts text and triggers incremental search.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}) // clear line in textinput
	m = next.(Model)
	next, pasteCmd := m.Update(tea.PasteMsg{Content: "stripe"})
	m = runFilterCmd(t, next.(Model), pasteCmd)
	if m.SearchQuery() != "stripe" || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("after paste 'stripe': query=%q rows=%d seq=%d, want stripe/1/2",
			m.SearchQuery(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// First ctrl+c while search bar is open opens quit confirmation and hides cursor;
	// second ctrl+c force-quits and keeps cursor nil.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() {
		t.Fatalf("first ctrl+c while search bar open should open quit confirmation: quitOpen=%v quitting=%v",
			m.QuitOpen(), m.Quitting())
	}
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor while quit dialog is open, got %+v", v.Cursor)
	}
	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.Quitting() || quitCmd == nil {
		t.Fatal("second ctrl+c must quit while search bar is open")
	}
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor when quitting, got %+v", v.Cursor)
	}
}

func TestModelSearchPlainRegexToggleAndInvalidRegexKeepsLastValid(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendSearchFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	m = next.(Model)

	// Open search and type plain case-insensitive query matching both Seq 2 and Seq 4 (ANSI-stripped Raw).
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "charge failed", true)
	if m.Table().TotalRows() != 2 {
		t.Fatalf("plain 'charge failed' rows = %d, want 2", m.Table().TotalRows())
	}
	plainView := ingest.StripControl(m.View().Content)
	plainHeader := strings.Split(plainView, "\n")[1]
	if !strings.Contains(plainView, "[TEXT]") || !strings.Contains(plainHeader, "matches:2/5") {
		t.Errorf("plain search view missing expected indicators:\n%s", plainView)
	}
	if strings.Contains(plainHeader, "charge failed") || strings.Contains(plainHeader, "filtered") || strings.Contains(plainHeader, "FLT") {
		t.Errorf("header must not display search query or filter indicator: %q", plainHeader)
	}

	// Search also matches unrendered JSON fields present in sanitized Raw (not shown in table columns).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = typeString(t, m, "usr_42", true)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 3 {
		t.Fatalf("unrendered field 'usr_42': rows=%d seq=%d, want 1/3", m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Toggle regex via ctrl+r -> case-sensitive default: "charge failed" matches only Seq 2 (lowercase).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = typeString(t, m, "charge failed", true)
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	m = runFilterCmd(t, next.(Model), cmd)
	if !m.SearchRegex() || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 2 {
		t.Fatalf("regex 'charge failed': regex=%v rows=%d seq=%d, want true/1/2",
			m.SearchRegex(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	regexView := ingest.StripControl(m.View().Content)
	regexHeader := strings.Split(regexView, "\n")[1]
	if !strings.Contains(regexView, "[REGEX]") || !strings.Contains(regexHeader, "matches:1/5") {
		t.Errorf("regex view missing [REGEX] or matches:\n%s", regexView)
	}
	if strings.Contains(regexHeader, "charge failed") || strings.Contains(regexHeader, "filtered") || strings.Contains(regexHeader, "FLT") {
		t.Errorf("header must not display regex query or filter indicator: %q", regexHeader)
	}

	// Regex with (?i) matches both lowercase and uppercase.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = typeString(t, m, `(?i)charge failed`, true)
	if m.Table().TotalRows() != 2 {
		t.Fatalf("regex '(?i)charge failed' rows = %d, want 2", m.Table().TotalRows())
	}

	// Typing an invalid regex shows an error AND keeps the last valid filter active (still 2 rows!).
	m, _ = typeString(t, m, "(", true)
	if m.SearchErr() == "" {
		t.Fatal("expected non-empty SearchErr for unclosed regex group")
	}
	if m.ActiveSearch().Query() != `(?i)charge failed` || m.Table().TotalRows() != 2 {
		t.Fatalf("invalid regex must keep last valid filter: active=%q rows=%d, want '(?i)charge failed'/2",
			m.ActiveSearch().Query(), m.Table().TotalRows())
	}
	errView := ingest.StripControl(m.View().Content)
	if !strings.Contains(errView, "err:") {
		t.Errorf("invalid regex view missing 'err:' indicator:\n%s", errView)
	}

	// Pressing enter while regex is invalid keeps search bar open.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.SearchOpen() || m.SearchErr() == "" {
		t.Fatal("enter on invalid regex must keep search bar open")
	}

	// Closing the group fixes the regex, clears error, and updates matches.
	m, _ = typeString(t, m, " retry)", true)
	if m.SearchErr() != "" || m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 4 {
		t.Fatalf("after fixing regex: err=%q rows=%d seq=%d, want ''/1/4",
			m.SearchErr(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Confirming with enter closes search bar, hides cursor, keeps filter active, and restores normal keys.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.SearchOpen() || !m.ActiveSearch().Active() || m.Table().TotalRows() != 1 {
		t.Fatalf("after enter confirm: open=%v active=%v rows=%d", m.SearchOpen(), m.ActiveSearch().Active(), m.Table().TotalRows())
	}
	if v := m.View(); v.Cursor != nil {
		t.Fatalf("expected nil Cursor after closing search bar, got %+v", v.Cursor)
	}
}

func TestModelSearchAsyncGenerationRuleAndStaleTickAfterQueryChange(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{MaxEntries: 100})
	st.AppendBatch([]parser.Entry{
		{Message: "alpha-1", Raw: `{"msg":"alpha-1"}`},
		{Message: "beta-1", Raw: `{"msg":"beta-1"}`},
		{Message: "alpha-2", Raw: `{"msg":"alpha-2"}`},
	})

	m := NewModel(Config{
		Ctx:           ctx,
		Store:         st,
		Mode:          ModeStdin,
		BatchInterval: time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	// 1. Start a live batch tick while searching "alpha" (Gen 1).
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "alpha", true)
	genAlpha := m.FilterGen()
	if m.Table().TotalRows() != 2 {
		t.Fatalf("alpha rows = %d, want 2", m.Table().TotalRows())
	}

	// Trigger an in-flight batch tick (batchGen = 1).
	st.Append(parser.Entry{Message: "alpha-3", Raw: `{"msg":"alpha-3"}`})
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.BatchPending() || tickCmd == nil || m.Table().TotalRows() != 3 {
		t.Fatalf("after live append during alpha: pending=%v rows=%d, want true/3", m.BatchPending(), m.Table().TotalRows())
	}
	inFlightTick := tickCmd()

	// 2. Before inFlightTick is delivered, change query from "alpha" to "beta" WITHOUT applying beta's async result yet.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	m, betaDebounceCmd := typeString(t, m, "beta", false)
	if betaDebounceCmd == nil || !m.FilterPending() || !m.FilterDebouncePending() {
		t.Fatalf("expected pending debounced scan for 'beta': pending=%v debounce=%v cmd=%v",
			m.FilterPending(), m.FilterDebouncePending(), betaDebounceCmd)
	}
	// Advance the debounce stage to start the async full-buffer scan, then capture
	// the in-flight FilterResultMsg now (before more entries arrive).
	next, betaScanCmd := m.Update(betaDebounceCmd())
	m = next.(Model)
	if betaScanCmd == nil || !m.FilterPending() || m.FilterDebouncePending() {
		t.Fatalf("expected in-flight async scan after debounce tick: pending=%v debounce=%v cmd=%v",
			m.FilterPending(), m.FilterDebouncePending(), betaScanCmd)
	}
	genBeta := m.FilterGen()
	if genBeta <= genAlpha {
		t.Fatalf("FilterGen did not advance: alpha=%d beta=%d", genAlpha, genBeta)
	}
	betaResult := betaScanCmd()

	// 3. New entries arrive while beta scan is still pending (both alpha-4 and beta-2).
	st.AppendBatch([]parser.Entry{
		{Message: "alpha-4", Raw: `{"msg":"alpha-4"}`},
		{Message: "beta-2", Raw: `{"msg":"beta-2"}`},
	})

	// 4. Stale FilterResultMsg (old genAlpha) arrives -> MUST be ignored.
	next, _ = m.Update(FilterResultMsg{Gen: genAlpha, Seqs: []uint64{1}, UpToSeq: 1})
	m = next.(Model)
	if !m.FilterPending() {
		t.Fatal("stale FilterResultMsg cleared FilterPending")
	}

	// 5. The in-flight BatchTickMsg (started before the query change) arrives while beta is still pending:
	//    - It must refresh Stats (6 live entries) and continue the batch loop cleanly,
	//    - It must NOT mix incremental beta matches into alpha's cached seqs or clear FilterPending!
	next, nextTickCmd := m.Update(inFlightTick)
	m = next.(Model)
	if !m.FilterPending() {
		t.Fatal("BatchTickMsg during pending filter scan cleared FilterPending")
	}
	if m.Stats().LiveEntries != 6 {
		t.Fatalf("Stats.LiveEntries = %d, want 6", m.Stats().LiveEntries)
	}
	if nextTickCmd == nil {
		t.Fatal("expected continued batch tick cmd")
	}
	// Also verify a stale-batchGen tick is ignored.
	next, staleTickCmd := m.Update(inFlightTick)
	m = next.(Model)
	if staleTickCmd != nil {
		t.Fatalf("stale BatchTickMsg returned cmd %v, want nil", staleTickCmd)
	}

	// 6. Now deliver beta's matching FilterResultMsg (genBeta):
	//    - FilterPending clears,
	//    - Old alpha matches are replaced with beta's scan result (Seq 2),
	//    - syncFromStore immediately catches up entries ingested after betaResult.UpToSeq (picking up beta-2 = Seq 6, ignoring alpha-4 = Seq 5)!
	next, _ = m.Update(betaResult)
	m = next.(Model)
	if m.FilterPending() {
		t.Fatal("matching FilterResultMsg did not clear FilterPending")
	}
	if m.Table().TotalRows() != 2 {
		t.Fatalf("after beta result + catch-up: rows = %d, want 2 (beta-1 & beta-2)", m.Table().TotalRows())
	}
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "beta-1") || !strings.Contains(plain, "beta-2") || strings.Contains(plain, "alpha-4") {
		t.Errorf("unexpected beta view after catch-up:\n%s", plain)
	}

	// 7. Clearing search invalidates any late FilterResultMsg from earlier generation.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.ActiveSearch().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("after clearing input: active=%v rows=%d, want false/6", m.ActiveSearch().Active(), m.Table().TotalRows())
	}
	next, _ = m.Update(betaResult)
	m = next.(Model)
	if m.ActiveSearch().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("late FilterResultMsg mutated cleared search: active=%v rows=%d", m.ActiveSearch().Active(), m.Table().TotalRows())
	}
}

func TestModelSearchEscRestoresFiltersAndScrollPosition(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 23, 21, 0, 0, 0, time.UTC)
	for i := 1; i <= 40; i++ {
		msg := fmt.Sprintf("info-%d", i)
		if i%5 == 0 {
			msg = fmt.Sprintf("error-hit-%d", i)
		}
		st.Append(parser.Entry{
			Time: base.Add(time.Duration(i) * time.Millisecond), HasTime: true,
			Level: parser.LevelInfo, Service: "api", Message: msg,
			Raw: fmt.Sprintf(`{"msg":%q}`, msg),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	// Scroll up to anchor on Seq 20 (cursor 19, follow=false).
	for m.Table().SelectedSeq() > 20 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
	}
	origSeq := m.Table().SelectedSeq()
	origOffset := m.Table().Offset()
	if m.Table().Follow() || origSeq != 20 {
		t.Fatalf("setup anchor: follow=%v seq=%d, want false/20", m.Table().Follow(), origSeq)
	}

	// Flow A: '/' -> type "error-hit" -> esc cancels and restores unfiltered view + Seq 20!
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "error-hit", true)
	if m.Table().TotalRows() != 8 {
		t.Fatalf("error-hit rows = %d, want 8", m.Table().TotalRows())
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = runFilterCmd(t, next.(Model), cmd)
	if m.SearchOpen() || m.ActiveSearch().Active() || m.Table().TotalRows() != 40 ||
		m.Table().Follow() || m.Table().SelectedSeq() != origSeq || m.Table().Offset() != origOffset {
		t.Fatalf("Flow A esc restore failed: open=%v active=%v rows=%d follow=%v seq=%d offset=%d (want false/false/40/false/%d/%d)",
			m.SearchOpen(), m.ActiveSearch().Active(), m.Table().TotalRows(), m.Table().Follow(), m.Table().SelectedSeq(), m.Table().Offset(), origSeq, origOffset)
	}

	// Flow B + C: '/' -> "error-hit" -> enter -> navigate to top (Seq 5) -> '/' -> refine to "error-hit-35" -> esc restores "error-hit" & Seq 5 -> second esc restores unfiltered & Seq 20!
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "error-hit", true)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.Table().SelectedSeq() != 5 || m.Table().Cursor() != 0 {
		t.Fatalf("after g in filtered view: seq=%d cursor=%d, want 5/0", m.Table().SelectedSeq(), m.Table().Cursor())
	}

	// Refine search then cancel edit with esc -> restores "error-hit" at Seq 5.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "-35", true)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 35 {
		t.Fatalf("refined 'error-hit-35': rows=%d seq=%d, want 1/35", m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = runFilterCmd(t, next.(Model), cmd)
	if m.SearchOpen() || m.ActiveSearch().Query() != "error-hit" || m.Table().TotalRows() != 8 || m.Table().SelectedSeq() != 5 {
		t.Fatalf("Flow C cancel refine failed: open=%v query=%q rows=%d seq=%d, want false/'error-hit'/8/5",
			m.SearchOpen(), m.ActiveSearch().Query(), m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Second esc while search bar is closed -> clears active search and restores original Seq 20!
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.ActiveSearch().Active() || m.Table().TotalRows() != 40 || m.Table().Follow() || m.Table().SelectedSeq() != origSeq {
		t.Fatalf("Flow B clear search esc failed: active=%v rows=%d follow=%v seq=%d, want false/40/false/%d",
			m.ActiveSearch().Active(), m.Table().TotalRows(), m.Table().Follow(), m.Table().SelectedSeq(), origSeq)
	}
}

func TestModelSearchLiveEvictionsClickAndPauseInterop(t *testing.T) {
	// Ring capacity 30 so we test filtered anchoring across live evictions + clicks + pause.
	st := store.New(store.Config{MaxEntries: 30})
	base := time.Date(2026, 12, 23, 22, 0, 0, 0, time.UTC)
	pushEntries := func(start, count int) {
		for i := start; i < start+count; i++ {
			msg := fmt.Sprintf("ok-%d", i)
			if i%2 == 0 {
				msg = fmt.Sprintf("needle-%d", i)
			}
			st.Append(parser.Entry{
				Time: base.Add(time.Duration(i) * time.Millisecond), HasTime: true,
				Level: parser.LevelInfo, Service: "api", Message: msg,
				Raw: fmt.Sprintf(`{"msg":%q}`, msg),
			})
		}
	}
	pushEntries(1, 20) // Seq 1..20 -> 10 even "needle" matches: 2,4,6,8,10,12,14,16,18,20.

	m := NewModel(Config{Store: st, Mode: ModeStdin, BatchInterval: time.Millisecond})
	// Height 15:
	//   search open:   margin(Y=0)+header(Y=1)+rule(Y=2)+search(Y=3)+table(Y=4..12: header+8 body)+footer(Y=13)+margin(Y=14)
	//   search closed: margin(Y=0)+header(Y=1)+rule(Y=2)+table(Y=3..12: header+9 body)+footer(Y=13)+margin(Y=14)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 15})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "needle", true)
	if m.Table().TotalRows() != 10 {
		t.Fatalf("initial needle rows = %d, want 10", m.Table().TotalRows())
	}

	// Click body row 2 while search bar is open (Y = tableY + 1 + 2 = 4 + 3 = 7).
	// Offset is 2 (showing indices 2..9 = Seqs 6,8,10,12,14,16,18,20), so body row 2 = Seq 10!
	lay := m.currentLayout()
	if !lay.showHeaderRule || !lay.showSearch || lay.searchY != 3 || lay.tableY != 4 {
		t.Fatalf("layout with search open = %+v, want showHeaderRule/showSearch=true searchY=3 tableY=4", lay)
	}
	next, _ = m.Update(tea.MouseClickMsg{X: 10, Y: lay.tableY + 3, Button: tea.MouseLeft})
	m = next.(Model)
	if m.Table().Follow() || m.Table().SelectedSeq() != 10 {
		t.Fatalf("click with search open: follow=%v seq=%d, want false/10", m.Table().Follow(), m.Table().SelectedSeq())
	}

	// Confirm search so we can test live eviction anchoring and pause/resume.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	// Select Seq 16 (index 7, offset 1 -> relRow = 6) so enough rows stay above it
	// after partial eviction to preserve the exact relative visual row.
	for m.Table().SelectedSeq() < 16 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	if m.Table().SelectedSeq() != 16 || m.Table().Follow() {
		t.Fatalf("expected anchored Seq 16, got seq=%d follow=%v", m.Table().SelectedSeq(), m.Table().Follow())
	}
	relRow := m.Table().Cursor() - m.Table().Offset()

	// Push 12 more entries (Seq 21..32): ring (cap 30) evicts Seq 1..2 (OldestSeq=3).
	// Remaining needle matches: 4,6,...,32 (15 rows). Seq 16 moves from index 7 -> 6,
	// with 6 rows still above it, so it stays anchored at the exact same relative row!
	pushEntries(21, 12)
	next, tickCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.Table().TotalRows() != 15 || m.Table().SelectedSeq() != 16 || m.Table().Follow() {
		t.Fatalf("after partial eviction during filtered stream: rows=%d seq=%d follow=%v, want 15/16/false",
			m.Table().TotalRows(), m.Table().SelectedSeq(), m.Table().Follow())
	}
	if gotRel := m.Table().Cursor() - m.Table().Offset(); gotRel != relRow {
		t.Fatalf("filtered visual row jumped from %d to %d after eviction", relRow, gotRel)
	}

	// Push 4 more entries (Seq 33..36): ring evicts Seq 3..6 (OldestSeq=7, 15 needles 8..36).
	pushEntries(33, 4)
	next, tickCmd = m.Update(tickCmd())
	m = next.(Model)
	if m.Table().TotalRows() != 15 || m.Table().SelectedSeq() != 16 {
		t.Fatalf("after second eviction: rows=%d seq=%d, want 15/16", m.Table().TotalRows(), m.Table().SelectedSeq())
	}

	// Pause while filtered -> push 4 more entries (Seq 37..40, 2 needles):
	// table stays frozen at 15 matches <= 36 (minus evicted Seq 8,10 -> wait: OldestSeq=11 evicts Seq 8 & 10 -> 13 rows!),
	// +4 new badge shows, and post-pause needles (38, 40) do NOT appear until resume.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	pushEntries(37, 4) // Seq 37..40 -> OldestSeq becomes 11
	next, _ = m.Update(tickCmd())
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 4 || m.Table().TotalRows() != 13 {
		t.Fatalf("paused+filtered: paused=%v new=%d rows=%d, want true/4/13",
			m.Paused(), m.PausedNew(), m.Table().TotalRows())
	}
	if strings.Contains(ingest.StripControl(m.View().Content), "needle-38") {
		t.Fatal("paused+filtered leaked post-pause match needle-38")
	}

	// Resume while filtered -> immediately catches up post-pause matches (38, 40 -> 15 rows)!
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.PausedNew() != 0 || m.Table().TotalRows() != 15 {
		t.Fatalf("resumed+filtered: paused=%v new=%d rows=%d, want false/0/15",
			m.Paused(), m.PausedNew(), m.Table().TotalRows())
	}

	// Also verify pause-then-search: pause at Seq 40, append Seq 41..44 (needle-42, needle-44),
	// open search for "needle-4" -> must only show matches <= 40 (needle-40), not 42/44 until resume!
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	pushEntries(41, 4) // Seq 41..44
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = typeString(t, m, "needle-4", true)
	if m.Table().TotalRows() != 1 || m.Table().SelectedSeq() != 40 {
		t.Fatalf("pause-then-search 'needle-4': rows=%d seq=%d, want 1/40",
			m.Table().TotalRows(), m.Table().SelectedSeq())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	next, _ = m.Update(spaceKeyMsg()) // resume -> reveals needle-40, needle-42, needle-44
	m = next.(Model)
	if m.Table().TotalRows() != 3 {
		t.Fatalf("after resume from pause-then-search: rows=%d, want 3", m.Table().TotalRows())
	}
}

func TestModelSearchBarExplicitBackgroundsAndNarrowWidths(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendSearchFixtureEntries(st)

	themes := []struct {
		name    string
		bgColor color.Color
	}{
		{"dark", color.Black},
		{"light", color.White},
	}
	dims := []struct {
		w, h int
	}{
		{80, 24},
		{32, 12},
		{16, 8},
		{10, 6},
	}

	for _, th := range themes {
		t.Run(th.name, func(t *testing.T) {
			for _, d := range dims {
				t.Run(fmt.Sprintf("%dx%d", d.w, d.h), func(t *testing.T) {
					m := NewModel(Config{Store: st, Mode: ModeStdin})
					next, _ := m.Update(tea.BackgroundColorMsg{Color: th.bgColor})
					m = next.(Model)
					next, _ = m.Update(tea.WindowSizeMsg{Width: d.w, Height: d.h})
					m = next.(Model)

					// 1. Open search bar with empty placeholder.
					next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
					m = next.(Model)
					for _, state := range []struct {
						label string
						prep  func()
					}{
						{"empty-placeholder", func() {}},
						{"plain-active", func() {
							m, _ = typeString(t, m, "charge", true)
						}},
						{"regex-error", func() {
							next, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
							m = runFilterCmd(t, next.(Model), cmd)
							m, _ = typeString(t, m, "([bad", true)
						}},
					} {
						state.prep()
						v := m.View()
						lines := strings.Split(v.Content, "\n")
						if len(lines) != d.h {
							t.Fatalf("%s: rendered %d lines, want %d", state.label, len(lines), d.h)
						}
						for idx, line := range lines {
							assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s[%d]", state.label, idx), line, d.w)
						}
						if v.Cursor != nil {
							if v.Cursor.X < 0 || v.Cursor.X >= d.w || v.Cursor.Y < 0 || v.Cursor.Y >= d.h {
								t.Fatalf("%s: cursor out of bounds %+v for %dx%d", state.label, v.Cursor, d.w, d.h)
							}
						}
					}
				})
			}
		})
	}

	// Nil store search safety (must not panic).
	nilM := NewModel(Config{})
	next, _ := nilM.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	nilM = next.(Model)
	nilM, _ = typeString(t, nilM, "abc", true)
	_ = nilM.View()
}

func appendLevelFixtureEntries(st *store.Store) {
	base := time.Date(2026, 12, 23, 21, 0, 0, 0, time.UTC)
	entries := []parser.Entry{
		{
			Time: base, HasTime: true, Level: parser.LevelDebug, Service: "gateway",
			Message: "debug-1 trace detail", Raw: `{"level":"debug","service":"gateway","msg":"debug-1 trace detail"}`,
		},
		{
			Time: base.Add(10 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "orders",
			Message: "info-2 order created", Raw: `{"level":"info","service":"orders","msg":"info-2 order created"}`,
		},
		{
			Time: base.Add(20 * time.Millisecond), HasTime: true, Level: parser.LevelWarn, Service: "auth",
			Message: "warn-3 token retry", Raw: `{"level":"warn","service":"auth","msg":"warn-3 token retry"}`,
		},
		{
			Time: base.Add(30 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments",
			Message: "error-4 charge retry failed", Raw: `{"level":"error","service":"payments","msg":"error-4 charge retry failed"}`,
		},
		{
			Time: base.Add(40 * time.Millisecond), HasTime: true, Level: parser.LevelUnknown, Service: "",
			Message: "raw-5 unleveled stdout retry", Raw: `raw-5 unleveled stdout retry`,
		},
		{
			Time: base.Add(50 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments",
			Message: "error-6 gateway timeout", Raw: `{"level":"error","service":"payments","msg":"error-6 gateway timeout"}`,
		},
	}
	st.AppendBatch(entries)
}

func pressChar(t *testing.T, m Model, r rune, apply bool) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	m = next.(Model)
	if apply {
		m = runFilterCmd(t, m, cmd)
	}
	return m, cmd
}

func TestModelLevelTogglesAllOffAndUnknownExclusion(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendLevelFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	m = next.(Model)

	// Default: all 4 levels enabled, inactive, all 6 entries (including LevelUnknown) visible.
	if m.ActiveLevels().Active() || m.ErrorsOnly() || m.Table().TotalRows() != 6 {
		t.Fatalf("default state: active=%v errorsOnly=%v rows=%d, want false/false/6",
			m.ActiveLevels().Active(), m.ErrorsOnly(), m.Table().TotalRows())
	}

	// Press '1' (toggle DEBUG off): DEBUG (Seq 1) and LevelUnknown (Seq 5) are excluded -> 4 rows (Seq 2,3,4,6).
	m, _ = pressChar(t, m, '1', true)
	if !m.ActiveLevels().Active() || m.ActiveLevels().Enabled(parser.LevelDebug) || m.Table().TotalRows() != 4 {
		t.Fatalf("after '1': active=%v dbg=%v rows=%d, want true/false/4",
			m.ActiveLevels().Active(), m.ActiveLevels().Enabled(parser.LevelDebug), m.Table().TotalRows())
	}
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "lvl:INF,WRN,ERR") {
		t.Errorf("status bar missing lvl:INF,WRN,ERR chip:\n%s", plain)
	}
	if strings.Contains(plain, "debug-1") || strings.Contains(plain, "raw-5") {
		t.Errorf("view should exclude DEBUG and LevelUnknown entries:\n%s", plain)
	}
	if !strings.Contains(plain, "info-2") || !strings.Contains(plain, "warn-3") || !strings.Contains(plain, "error-4") {
		t.Errorf("view missing expected INF/WRN/ERR entries:\n%s", plain)
	}

	// Press '2' (INFO off) and '3' (WARN off) -> ERROR-only (Seq 4, 6).
	m, _ = pressChar(t, m, '2', true)
	if m.Table().TotalRows() != 3 {
		t.Fatalf("after '2': rows=%d, want 3", m.Table().TotalRows())
	}
	m, _ = pressChar(t, m, '3', true)
	if !m.ErrorsOnly() || m.Table().TotalRows() != 2 {
		t.Fatalf("after '3': errorsOnly=%v rows=%d, want true/2", m.ErrorsOnly(), m.Table().TotalRows())
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "ERR ONLY") {
		t.Errorf("expected ERR ONLY chip when only ERROR enabled:\n%s", ingest.StripControl(m.View().Content))
	}

	// Press '4' (ERROR off too) -> all 4 disabled -> 0 matches and explicit empty-state message noting unleveled lines hidden.
	m, _ = pressChar(t, m, '4', true)
	if !m.ActiveLevels().NoneEnabled() || m.Table().TotalRows() != 0 {
		t.Fatalf("after '4' (all off): none=%v rows=%d, want true/0", m.ActiveLevels().NoneEnabled(), m.Table().TotalRows())
	}
	noneView := ingest.StripControl(m.View().Content)
	if !strings.Contains(noneView, "lvl:NONE") || !strings.Contains(noneView, "unleveled lines hidden") {
		t.Errorf("all-off view missing lvl:NONE or unleveled notice:\n%s", noneView)
	}

	// Re-enable all 4 levels via 1,2,3,4 -> returns to unfiltered (all 6 entries including LevelUnknown).
	m, _ = pressChar(t, m, '1', true)
	m, _ = pressChar(t, m, '2', true)
	m, _ = pressChar(t, m, '3', true)
	m, _ = pressChar(t, m, '4', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("after re-enabling all 4: active=%v rows=%d, want false/6", m.ActiveLevels().Active(), m.Table().TotalRows())
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "raw-5") {
		t.Errorf("re-enabling all levels must restore LevelUnknown entries:\n%s", ingest.StripControl(m.View().Content))
	}

	// Empty-state text when a store has ONLY LevelUnknown entries and a level filter is active.
	rawOnly := store.New(store.Config{MaxEntries: 10})
	rawOnly.Append(parser.Entry{Level: parser.LevelUnknown, Message: "plain stdout line", Raw: "plain stdout line"})
	rm := NewModel(Config{Store: rawOnly, Mode: ModeStdin})
	next, _ = rm.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	rm = next.(Model)
	rm, _ = pressChar(t, rm, 'e', true)
	if rm.Table().TotalRows() != 0 {
		t.Fatalf("raw-only store with errors-only: rows=%d, want 0", rm.Table().TotalRows())
	}
	emptyView := ingest.StripControl(rm.View().Content)
	if !strings.Contains(emptyView, "ERR ONLY") || !strings.Contains(emptyView, "unleveled lines hidden") {
		t.Errorf("raw-only errors-only empty state missing notice:\n%s", emptyView)
	}
}

func TestModelErrorsOnlyRestoreAndManualErrorOnlyVia4(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendLevelFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 14})
	m = next.(Model)

	// Flow 1: All levels -> 'e' -> ERR ONLY (2 rows) -> 'e' -> restores All levels (6 rows).
	m, _ = pressChar(t, m, 'e', true)
	if !m.ErrorsOnly() || m.Table().TotalRows() != 2 {
		t.Fatalf("all -> e: errorsOnly=%v rows=%d, want true/2", m.ErrorsOnly(), m.Table().TotalRows())
	}
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("e -> e: active=%v rows=%d, want false/6", m.ActiveLevels().Active(), m.Table().TotalRows())
	}

	// Flow 2: Subset (INF,WRN,ERR via '1') -> 'e' -> ERR ONLY -> 'e' -> restores INF,WRN,ERR (4 rows).
	m, _ = pressChar(t, m, '1', true)
	if m.ActiveLevels().String() != "lvl:INF,WRN,ERR" {
		t.Fatalf("setup subset = %q, want lvl:INF,WRN,ERR", m.ActiveLevels().String())
	}
	m, _ = pressChar(t, m, 'e', true)
	if !m.ErrorsOnly() || m.Table().TotalRows() != 2 {
		t.Fatalf("subset -> e: errorsOnly=%v rows=%d, want true/2", m.ErrorsOnly(), m.Table().TotalRows())
	}
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().String() != "lvl:INF,WRN,ERR" || m.Table().TotalRows() != 4 {
		t.Fatalf("subset -> e -> e: levels=%q rows=%d, want lvl:INF,WRN,ERR / 4", m.ActiveLevels().String(), m.Table().TotalRows())
	}

	// Flow 3: Reach ERROR-only manually via '4' from all-disabled (1,2,3,4 -> 4) -> pressing 'e' exits to All levels!
	m, _ = pressChar(t, m, '2', true)
	m, _ = pressChar(t, m, '3', true)
	m, _ = pressChar(t, m, '4', true) // all 4 disabled
	if !m.ActiveLevels().NoneEnabled() {
		t.Fatalf("expected NoneEnabled, got %q", m.ActiveLevels().String())
	}
	m, _ = pressChar(t, m, '4', true) // enable ONLY ERROR via '4'
	if !m.ErrorsOnly() || m.Table().TotalRows() != 2 {
		t.Fatalf("all-off -> 4: errorsOnly=%v rows=%d, want true/2", m.ErrorsOnly(), m.Table().TotalRows())
	}
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("ERROR-only via '4' -> e: active=%v rows=%d, want false/6 (AllLevels)",
			m.ActiveLevels().Active(), m.Table().TotalRows())
	}

	// Flow 4: Subset (INF,WRN,ERR) -> 'e' (saves subset) -> '4' (all off, clears saved snapshot) -> '4' (ERROR-only via 4) -> 'e' -> restores AllLevels.
	m, _ = pressChar(t, m, '1', true)
	m, _ = pressChar(t, m, 'e', true)
	m, _ = pressChar(t, m, '4', true)
	m, _ = pressChar(t, m, '4', true)
	if !m.ErrorsOnly() {
		t.Fatalf("expected ErrorsOnly after 4->4, got %q", m.ActiveLevels().String())
	}
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("e -> 4 -> 4 -> e: active=%v rows=%d, want false/6 (AllLevels)",
			m.ActiveLevels().Active(), m.Table().TotalRows())
	}

	// Flow 5: Manual ERROR-only via 1,2,3 -> 'e' restores AllLevels.
	m, _ = pressChar(t, m, '1', true)
	m, _ = pressChar(t, m, '2', true)
	m, _ = pressChar(t, m, '3', true)
	if !m.ErrorsOnly() {
		t.Fatalf("expected ErrorsOnly after 1,2,3, got %q", m.ActiveLevels().String())
	}
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("1,2,3 -> e: active=%v rows=%d, want false/6 (AllLevels)",
			m.ActiveLevels().Active(), m.Table().TotalRows())
	}

	// Flow 6: All-off -> 'e' enters ERR ONLY -> 'e' restores AllLevels (not blank all-off).
	m, _ = pressChar(t, m, '1', true)
	m, _ = pressChar(t, m, '2', true)
	m, _ = pressChar(t, m, '3', true)
	m, _ = pressChar(t, m, '4', true)
	m, _ = pressChar(t, m, 'e', true)
	if !m.ErrorsOnly() || m.Table().TotalRows() != 2 {
		t.Fatalf("all-off -> e: errorsOnly=%v rows=%d, want true/2", m.ErrorsOnly(), m.Table().TotalRows())
	}
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("all-off -> e -> e: active=%v rows=%d, want false/6", m.ActiveLevels().Active(), m.Table().TotalRows())
	}
}

func TestModelLevelAndSearchCompositionAndPreFilterScrollPreservation(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 23, 21, 30, 0, 0, time.UTC)
	for i := 1; i <= 40; i++ {
		lvl := parser.LevelInfo
		msg := fmt.Sprintf("info-%d", i)
		switch {
		case i%10 == 0:
			lvl = parser.LevelError
			msg = fmt.Sprintf("error-timeout-%d", i)
		case i%5 == 0:
			lvl = parser.LevelError
			msg = fmt.Sprintf("error-other-%d", i)
		case i%4 == 0:
			lvl = parser.LevelWarn
			msg = fmt.Sprintf("warn-timeout-%d", i)
		case i%3 == 0:
			lvl = parser.LevelDebug
			msg = fmt.Sprintf("debug-%d", i)
		}
		st.Append(parser.Entry{
			Time: base.Add(time.Duration(i) * time.Millisecond), HasTime: true,
			Level: lvl, Service: "api", Message: msg,
			Raw: fmt.Sprintf(`{"level":%q,"msg":%q}`, lvl.String(), msg),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	m = next.(Model)

	// Anchor unfiltered view at Seq 22 (follow=false).
	for m.Table().SelectedSeq() > 22 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
	}
	origSeq := m.Table().SelectedSeq()
	origOffset := m.Table().Offset()
	if m.Table().Follow() || origSeq != 22 {
		t.Fatalf("setup anchor: follow=%v seq=%d, want false/22", m.Table().Follow(), origSeq)
	}

	// 1. Toggle DEBUG off ('1'): unfiltered -> filtered captures preFilterScroll (Seq 22).
	m, _ = pressChar(t, m, '1', true)
	if !m.ActiveLevels().Active() {
		t.Fatal("expected level filter active after '1'")
	}

	// Move cursor to top in filtered view (must NOT overwrite preFilterScroll on subsequent toggles/search).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.Table().SelectedSeq() == origSeq {
		t.Fatal("expected cursor to move away from origSeq")
	}

	// 2. Press 'e' (already filtered!) -> must NOT overwrite preFilterScroll!
	// Errors are Seq 5,10,15,20,25,30,35,40 (8 rows).
	m, _ = pressChar(t, m, 'e', true)
	if !m.ErrorsOnly() || m.Table().TotalRows() != 8 {
		t.Fatalf("after 'e': errorsOnly=%v rows=%d, want true/8", m.ErrorsOnly(), m.Table().TotalRows())
	}

	// 3. Open search while level filter is active -> typing '1','2','3','4','e' types into input, NOT toggling levels!
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "e1234", true)
	if !m.ErrorsOnly() || m.SearchQuery() != "e1234" {
		t.Fatalf("typing 1-4/e while search open mutated levels: errorsOnly=%v query=%q",
			m.ErrorsOnly(), m.SearchQuery())
	}

	// Cancel search edit with esc -> restores empty search while keeping ERR ONLY active!
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = runFilterCmd(t, next.(Model), cmd)
	if m.SearchOpen() || m.ActiveSearch().Active() || !m.ErrorsOnly() || m.Table().TotalRows() != 8 {
		t.Fatalf("esc during search edit should keep ERR ONLY: open=%v search=%v errOnly=%v rows=%d",
			m.SearchOpen(), m.ActiveSearch().Active(), m.ErrorsOnly(), m.Table().TotalRows())
	}

	// 4. Open search again, filter "timeout" + enter -> composes ERR ONLY AND "timeout" (Seq 10,20,30,40 = 4 rows).
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "timeout", true)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.ErrorsOnly() || m.ActiveSearch().Query() != "timeout" || m.Table().TotalRows() != 4 {
		t.Fatalf("ERR ONLY + timeout: errOnly=%v query=%q rows=%d, want true/timeout/4",
			m.ErrorsOnly(), m.ActiveSearch().Query(), m.Table().TotalRows())
	}
	plain := ingest.StripControl(m.View().Content)
	headerLine := strings.Split(plain, "\n")[1]
	if !strings.Contains(headerLine, "ERR ONLY") || !strings.Contains(headerLine, "matches:4/40") {
		t.Errorf("combined status bar missing level chip or matches:\n%s", plain)
	}
	if strings.Contains(headerLine, "timeout") || strings.Contains(headerLine, "filtered") || strings.Contains(headerLine, "FLT") {
		t.Errorf("header must not display search query or filter indicator: %q", headerLine)
	}

	// 5. Press esc with search bar closed -> clears BOTH search and level filter, and restores ORIGINAL preFilterScroll (Seq 22, origOffset)!
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m = next.(Model)
	if m.ActiveLevels().Active() || m.ActiveSearch().Active() || m.Table().TotalRows() != 40 ||
		m.Table().Follow() || m.Table().SelectedSeq() != origSeq || m.Table().Offset() != origOffset {
		t.Fatalf("esc restore failed: levels=%v search=%v rows=%d follow=%v seq=%d offset=%d (want false/false/40/false/%d/%d)",
			m.ActiveLevels().Active(), m.ActiveSearch().Active(), m.Table().TotalRows(),
			m.Table().Follow(), m.Table().SelectedSeq(), m.Table().Offset(), origSeq, origOffset)
	}
}

func TestModelLevelToggleGenerationBumpsAndStaleFilterResultIgnored(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendLevelFixtureEntries(st)

	m := NewModel(Config{Store: st, Mode: ModeStdin, BatchInterval: time.Millisecond})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	gen0 := m.FilterGen()

	// 1. Toggle '1' (DEBUG off) -> bumps FilterGen and starts async scan without applying yet.
	m, cmd1 := pressChar(t, m, '1', false)
	gen1 := m.FilterGen()
	if cmd1 == nil || !m.FilterPending() || gen1 <= gen0 {
		t.Fatalf("after '1': cmd=%v pending=%v gen=%d (prev %d)", cmd1, m.FilterPending(), gen1, gen0)
	}
	res1 := cmd1()

	// 2. Before res1 is delivered, press 'e' (ERR ONLY) -> bumps FilterGen again and starts new scan.
	m, cmd2 := pressChar(t, m, 'e', false)
	gen2 := m.FilterGen()
	if cmd2 == nil || !m.FilterPending() || gen2 <= gen1 {
		t.Fatalf("after 'e': cmd=%v pending=%v gen=%d (prev %d)", cmd2, m.FilterPending(), gen2, gen1)
	}
	res2 := cmd2()

	// Append a new ERROR entry while scan 2 is in flight (Seq 7).
	st.Append(parser.Entry{Level: parser.LevelError, Service: "payments", Message: "error-7 live", Raw: `{"level":"error","msg":"error-7 live"}`})

	// 3. Deliver stale res1 (gen1) -> MUST be ignored; FilterPending stays true!
	next, _ = m.Update(res1)
	m = next.(Model)
	if !m.FilterPending() {
		t.Fatal("stale FilterResultMsg from earlier level toggle cleared FilterPending")
	}

	// 4. Deliver matching res2 (gen2) -> applies ERR ONLY (Seq 4, 6) AND catches up Seq 7 -> 3 rows!
	next, _ = m.Update(res2)
	m = next.(Model)
	if m.FilterPending() || m.Table().TotalRows() != 3 {
		t.Fatalf("after gen2 result + catchup: pending=%v rows=%d, want false/3", m.FilterPending(), m.Table().TotalRows())
	}

	// 5. Toggle '4' (all levels off -> NoneEnabled) ALSO bumps gen and starts a scan; stale gen2 ignored.
	m, cmd3 := pressChar(t, m, '4', false)
	gen3 := m.FilterGen()
	if cmd3 == nil || !m.FilterPending() || gen3 <= gen2 {
		t.Fatalf("after '4' (all off): cmd=%v pending=%v gen=%d (prev %d)", cmd3, m.FilterPending(), gen3, gen2)
	}
	next, _ = m.Update(res2) // stale gen2
	m = next.(Model)
	if !m.FilterPending() {
		t.Fatal("stale gen2 result cleared FilterPending after toggling to all-off")
	}
	m = runFilterCmd(t, m, cmd3)
	if m.FilterPending() || m.Table().TotalRows() != 0 {
		t.Fatalf("after gen3 all-off result: pending=%v rows=%d, want false/0", m.FilterPending(), m.Table().TotalRows())
	}

	// 6. Clearing back to unfiltered via 'e' -> 'e' bumps gen so any late res3 is ignored.
	m, _ = pressChar(t, m, 'e', true)
	m, _ = pressChar(t, m, 'e', true)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 7 {
		t.Fatalf("after clearing back to unfiltered: active=%v rows=%d, want false/7", m.ActiveLevels().Active(), m.Table().TotalRows())
	}
	next, _ = m.Update(res2)
	m = next.(Model)
	if m.ActiveLevels().Active() || m.Table().TotalRows() != 7 {
		t.Fatalf("late FilterResultMsg mutated unfiltered view: active=%v rows=%d", m.ActiveLevels().Active(), m.Table().TotalRows())
	}
}

func TestModelLevelFilterLivePauseEvictionInterop(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 20})
	base := time.Date(2026, 12, 23, 22, 0, 0, 0, time.UTC)
	push := func(start, count int) {
		for i := start; i < start+count; i++ {
			lvl := parser.LevelInfo
			msg := fmt.Sprintf("info-%d", i)
			if i%2 == 0 {
				lvl = parser.LevelError
				msg = fmt.Sprintf("err-%d", i)
			}
			st.Append(parser.Entry{
				Time: base.Add(time.Duration(i) * time.Millisecond), HasTime: true,
				Level: lvl, Service: "api", Message: msg,
				Raw: fmt.Sprintf(`{"level":%q,"msg":%q}`, lvl.String(), msg),
			})
		}
	}
	push(1, 16) // Seq 1..16 -> 8 errors: 2,4,6,8,10,12,14,16.

	m := NewModel(Config{Store: st, Mode: ModeStdin, BatchInterval: time.Millisecond})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 12})
	m = next.(Model)

	// Enable errors-only, then pause at Seq 16.
	m, _ = pressChar(t, m, 'e', true)
	if m.Table().TotalRows() != 8 {
		t.Fatalf("initial errors = %d, want 8", m.Table().TotalRows())
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)

	// Push Seq 17..24 (8 new entries, 4 new errors): ring cap 20 evicts Seq 1..4 (OldestSeq=5).
	// Pre-pause errors remaining in ring: 6,8,10,12,14,16 (6 rows). Post-pause errors (18,20,22,24) stay hidden!
	push(17, 8)
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if !m.Paused() || m.PausedNew() != 8 || m.Table().TotalRows() != 6 {
		t.Fatalf("paused+errors-only: paused=%v new=%d rows=%d, want true/8/6",
			m.Paused(), m.PausedNew(), m.Table().TotalRows())
	}
	if strings.Contains(ingest.StripControl(m.View().Content), "err-18") {
		t.Fatal("paused+errors-only leaked post-pause error err-18")
	}

	// Resume -> catches up post-pause errors (6..24 even = 10 rows).
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if m.Paused() || m.Table().TotalRows() != 10 {
		t.Fatalf("resumed+errors-only: paused=%v rows=%d, want false/10", m.Paused(), m.Table().TotalRows())
	}
}

func TestModelLevelChipNarrowWidthsExplicitBackgroundsAndNilStore(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendLevelFixtureEntries(st)

	themes := []struct {
		name    string
		bgColor color.Color
	}{
		{"dark", color.Black},
		{"light", color.White},
	}

	// Verify readability of level chips at wide and narrow widths, plus explicit backgrounds on every cell.
	cases := []struct {
		name      string
		keys      []rune
		wantByWid map[int]string
	}{
		{
			name: "errors-only",
			keys: []rune{'e'},
			wantByWid: map[int]string{
				80: "ERR ONLY",
				32: "ERR ONLY",
				16: "ERR",
				10: "ERR",
			},
		},
		{
			name: "subset-inf-wrn-err",
			keys: []rune{'1'},
			wantByWid: map[int]string{
				80: "lvl:INF,WRN,ERR",
				32: "lvl:I,W,E",
				16: "I,W,E",
				10: "IWE",
			},
		},
		{
			name: "all-disabled",
			keys: []rune{'1', '2', '3', '4'},
			wantByWid: map[int]string{
				80: "lvl:NONE",
				32: "lvl:NONE",
				16: "NONE",
			},
		},
	}

	for _, th := range themes {
		t.Run(th.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					m := NewModel(Config{Store: st, Mode: ModeStdin})
					next, _ := m.Update(tea.BackgroundColorMsg{Color: th.bgColor})
					m = next.(Model)
					next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
					m = next.(Model)
					for _, r := range tc.keys {
						m, _ = pressChar(t, m, r, true)
					}

					for _, d := range []struct{ w, h int }{{80, 24}, {32, 12}, {16, 8}, {10, 6}} {
						next, _ = m.Update(tea.WindowSizeMsg{Width: d.w, Height: d.h})
						m = next.(Model)
						v := m.View()
						lines := strings.Split(v.Content, "\n")
						if len(lines) != d.h {
							t.Fatalf("%dx%d: rendered %d lines, want %d", d.w, d.h, len(lines), d.h)
						}
						for idx, line := range lines {
							assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s-%dx%d[%d]", tc.name, d.w, d.h, idx), line, d.w)
						}
						if want, ok := tc.wantByWid[d.w]; ok {
							statusPlain := ingest.StripControl(lines[m.currentLayout().marginY])
							if !strings.Contains(statusPlain, want) {
								t.Errorf("%dx%d: status bar %q missing readable level chip %q", d.w, d.h, statusPlain, want)
							}
						}
					}
				})
			}
		})
	}

	// Nil store + zero-size fallback safety (must not panic and plainStatusLine reflects level chip).
	nilM := NewModel(Config{})
	nilM, _ = pressChar(t, nilM, 'e', true)
	if !nilM.ErrorsOnly() {
		t.Fatal("nil store errors-only toggle failed")
	}
	if !strings.Contains(nilM.View().Content, "ERR ONLY") {
		t.Errorf("zero-size fallback view missing ERR ONLY:\n%s", nilM.View().Content)
	}

	// Level keys after quit are ignored.
	next, _ := nilM.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	nilM = next.(Model)
	next, _ = nilM.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	nilM = next.(Model)
	nilM, _ = pressChar(t, nilM, 'e', false)
	if !nilM.ErrorsOnly() {
		t.Fatal("level key after quit mutated ErrorsOnly()")
	}
}

func TestKeyMapHelpSectionsNeverStale(t *testing.T) {
	km := DefaultKeyMap()
	sections := km.HelpSections()
	if len(sections) == 0 {
		t.Fatal("HelpSections() returned no sections")
	}

	// Index every (key, desc) pair emitted by HelpSections.
	present := make(map[string]string)
	for _, sec := range sections {
		for _, it := range sec.Items {
			present[it.Key] = it.Desc
		}
	}

	// Verify every key.Binding field in KeyMap (except ForceQuit, whose ctrl+c
	// is already documented in Quit) appears in HelpSections with identical help text.
	v := reflect.ValueOf(km)
	typ := v.Type()
	bindingType := reflect.TypeOf(key.Binding{})
	for i := 0; i < v.NumField(); i++ {
		field := typ.Field(i)
		if field.Type != bindingType || field.Name == "ForceQuit" {
			continue
		}
		b := v.Field(i).Interface().(key.Binding)
		h := b.Help()
		gotDesc, ok := present[h.Key]
		if !ok {
			t.Errorf("KeyMap.%s (%q / %q) missing from HelpSections()", field.Name, h.Key, h.Desc)
			continue
		}
		if gotDesc != h.Desc {
			t.Errorf("KeyMap.%s desc = %q in HelpSections(), want %q", field.Name, gotDesc, h.Desc)
		}
	}

	// Disabling a binding dynamically omits it from HelpSections().
	km.ErrorsOnly.SetEnabled(false)
	for _, sec := range km.HelpSections() {
		for _, it := range sec.Items {
			if it.Key == km.ErrorsOnly.Help().Key && it.Desc == km.ErrorsOnly.Help().Desc {
				t.Fatal("disabled ErrorsOnly binding still appeared in HelpSections()")
			}
		}
	}
}

func TestModelStatusBarPrioritizationDroppedEvictedAndWideSearch(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 10})
	appendSequentialEntries(st, 1, 25) // 10 live, 15 evicted
	st.RecordDropped(7)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = next.(Model)

	// Activate search with wide/grapheme query (ZWJ family + flags + skin tone + combining + CJK).
	wideQuery := "👨‍👩‍👧‍👦🇺🇸👍🏽Cafe\u0301日本語"
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, pasteCmd := m.Update(tea.PasteMsg{Content: wideQuery})
	m = runFilterCmd(t, next.(Model), pasteCmd)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	// At 180 cols: all prioritized metrics including LIVE pill, matches, entries, dropped, evicted, traces, total, mode appear.
	wideBar := m.renderStatusBar()
	widePlain := ingest.StripControl(wideBar)
	if strings.Contains(widePlain, "[LIVE]") {
		t.Errorf("status bar should use LIVE pill without brackets: %q", widePlain)
	}
	for _, want := range []string{" LIVE ", "matches:0/10", "entries:10", "dropped:7", "evicted:15", "traces:0", "total:25", "mode:stdin"} {
		if !strings.Contains(widePlain, want) {
			t.Errorf("180-col status bar missing %q: %q", want, widePlain)
		}
	}

	// Across narrow and wide widths in both dark and light modes:
	// status bar stays strictly 1 line, exact width, explicit background on every cell,
	// and never splits whole metric tokens mid-word.
	for _, bg := range []color.Color{color.Black, color.White} {
		next, _ = m.Update(tea.BackgroundColorMsg{Color: bg})
		m = next.(Model)
		for _, w := range []int{1, 4, 10, 16, 20, 32, 48, 64, 80, 120, 180} {
			next, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 12})
			m = next.(Model)
			bar := m.renderStatusBar()
			if strings.Contains(bar, "\n") {
				t.Fatalf("width=%d: status bar wrapped to multiple lines: %q", w, bar)
			}
			assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("status-w%d", w), bar, w)

			// Verify no metric token is partially clipped at moderate/wide widths.
			plain := ingest.StripControl(bar)
			if w >= 64 {
				if !strings.Contains(plain, "matches:0/10") || !strings.Contains(plain, "entries:10") {
					t.Errorf("width=%d: high-priority metrics missing from %q", w, plain)
				}
			}
			for _, partial := range []string{"entr ", "drop ", "evic ", "trac ", "tota ", "mode "} {
				if strings.Contains(plain, partial) {
					t.Errorf("width=%d: status bar clipped metric mid-word (%q) in %q", w, partial, plain)
				}
			}
		}
	}

	// Verify truncateInline preserves grapheme clusters cleanly.
	if got := truncateInline("👨‍👩‍👧‍👦ok", 3); got != "👨‍👩‍👧‍👦…" {
		t.Errorf("truncateInline(family, 3) = %q, want %q", got, "👨‍👩‍👧‍👦…")
	}
	if got := truncateInline("🇺🇸🇯🇵🇫🇷", 4); got != "🇺🇸…" {
		t.Errorf("truncateInline(flags, 4) = %q, want %q", got, "🇺🇸…")
	}
	if got := truncateInline("👍🏽👋🏿", 3); got != "👍🏽…" {
		t.Errorf("truncateInline(skin tone, 3) = %q, want %q", got, "👍🏽…")
	}
	if got := truncateInline("e\u0301xy", 2); got != "e\u0301…" {
		t.Errorf("truncateInline(combining, 2) = %q, want %q", got, "e\u0301…")
	}
}

func TestModelContextFooterAndNarrowHideRecomputesLayout(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendSequentialEntries(st, 1, 20)

	// Narrow width (< minFooterWidth=20) hides footer and gives +1 row to tableHeight,
	// while keeping 1-cell outer margins and tableY accurate (below margin + header + rule).
	narrowLay := computeLayout(19, 12, false, false, false)
	wideLay := computeLayout(20, 12, false, false, false)
	if narrowLay.marginX != 1 || narrowLay.marginY != 1 || wideLay.marginX != 1 || wideLay.marginY != 1 {
		t.Fatalf("expected 1-cell outer margins at 19x12 and 20x12: narrow=%+v wide=%+v", narrowLay, wideLay)
	}
	if !narrowLay.showHeaderRule || !wideLay.showHeaderRule {
		t.Fatal("expected showHeaderRule == true at height 12")
	}
	if narrowLay.showFooter {
		t.Fatal("expected showFooter == false at width 19")
	}
	if !wideLay.showFooter {
		t.Fatal("expected showFooter == true at width 20")
	}
	if narrowLay.tableY != 3 || wideLay.tableY != 3 {
		t.Fatalf("tableY: narrow=%d wide=%d, want 3/3", narrowLay.tableY, wideLay.tableY)
	}
	if narrowLay.tableHeight != wideLay.tableHeight+1 || narrowLay.tableHeight != 8 {
		t.Fatalf("tableHeight: narrow=%d wide=%d, want 8/7", narrowLay.tableHeight, wideLay.tableHeight)
	}

	// With search + error open at narrow width: search sits directly under header rule; tableY and tableHeight recompute cleanly.
	narrowSearchLay := computeLayout(18, 10, true, false, true)
	if !narrowSearchLay.showHeaderRule || !narrowSearchLay.showSearch || narrowSearchLay.showFooter || narrowSearchLay.searchY != 3 || narrowSearchLay.tableY != 5 || narrowSearchLay.tableHeight != 4 {
		t.Fatalf("narrow search+error layout = %+v, want showHeaderRule/showSearch=true showFooter=false searchY=3 tableY=5 tableHeight=4", narrowSearchLay)
	}

	// Very short heights (1 and 2) omit margins, separator rule, and footer.
	h1 := computeLayout(80, 1, false, false, false)
	if h1.marginY != 0 || h1.showHeaderRule || h1.showFooter || h1.tableHeight != 0 {
		t.Fatalf("80x1 layout = %+v, want marginY=0 showHeaderRule=false showFooter=false tableHeight=0", h1)
	}
	h2 := computeLayout(80, 2, false, false, false)
	if h2.marginY != 0 || h2.showHeaderRule || h2.showFooter || h2.tableY != 1 || h2.tableHeight != 1 {
		t.Fatalf("80x2 layout = %+v, want marginY=0 showHeaderRule=false showFooter=false tableY=1 tableHeight=1", h2)
	}

	// Verify live model table height gains +1 row when shrinking below minFooterWidth,
	// and clicking the new bottom body row works using recomputed tableY/tableHeight.
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	m = next.(Model)
	if m.Table().Height() != 7 {
		t.Fatalf("80x12 table height = %d, want 7", m.Table().Height())
	}
	defaultFooter := ingest.StripControl(strings.Split(m.View().Content, "\n")[10])
	for _, want := range []string{"j/k move", "/ search", "space pause", "? help", "q quit", "•"} {
		if !strings.Contains(defaultFooter, want) {
			t.Errorf("default 80-col footer missing %q: %q", want, defaultFooter)
		}
	}
	if strings.Contains(defaultFooter, "…") {
		t.Errorf("80-col footer should fit whole items without ellipsis: %q", defaultFooter)
	}

	// Narrow to 18x12 -> footer hidden, table height becomes 8 (1 header + 7 body rows),
	// and every line has explicit background.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 18, Height: 12})
	m = next.(Model)
	if m.Table().Height() != 8 {
		t.Fatalf("18x12 table height = %d, want 8 (recomputed without footer)", m.Table().Height())
	}
	narrowLines := strings.Split(m.View().Content, "\n")
	if len(narrowLines) != 12 {
		t.Fatalf("18x12 rendered %d lines, want 12", len(narrowLines))
	}
	for i, line := range narrowLines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("18x12[%d]", i), line, 18)
	}
	if strings.Contains(ingest.StripControl(narrowLines[10]), "help") {
		t.Errorf("18x12 row 10 should be table row, not footer: %q", ingest.StripControl(narrowLines[10]))
	}
	// Clicking row at Y=10 (tableY=3 + header + 6 = last body row) selects the bottom row (disabling follow).
	next, _ = m.Update(tea.MouseClickMsg{X: 2, Y: 10, Button: tea.MouseLeft})
	m = next.(Model)
	if m.Table().Follow() || m.Table().SelectedSeq() != 20 {
		t.Fatalf("click on reclaimed row Y=11: follow=%v seq=%d, want false/20",
			m.Table().Follow(), m.Table().SelectedSeq())
	}

	// Check all footer contexts at 80 cols (no mid-word truncation).
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	// Paused context:
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	pausedFoot := ingest.StripControl(m.renderFooter(80))
	if !strings.Contains(pausedFoot, "space resume") || !strings.Contains(pausedFoot, "? help") {
		t.Errorf("paused footer missing expected hints: %q", pausedFoot)
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)

	// Search open context:
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	searchFoot := ingest.StripControl(m.renderFooter(80))
	for _, want := range []string{"enter apply", "ctrl+r toggle regex", "esc cancel", "ctrl+c quit"} {
		if !strings.Contains(searchFoot, want) {
			t.Errorf("search footer missing %q: %q", want, searchFoot)
		}
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// Filtered context (levels only):
	m, _ = pressChar(t, m, 'e', true)
	lvlFoot := ingest.StripControl(m.renderFooter(80))
	if !strings.Contains(lvlFoot, "esc clear levels") || !strings.Contains(lvlFoot, "? help") {
		t.Errorf("level-filtered footer missing hints: %q", lvlFoot)
	}

	// Narrow visible footer (width=24) drops overflowing items cleanly without ellipsis.
	foot24 := m.renderFooter(24)
	assertLineHasExplicitBackgroundEveryCell(t, "footer-24", foot24, 24)
	if strings.Contains(ingest.StripControl(foot24), "…") {
		t.Errorf("24-col footer truncated mid-item instead of dropping whole items: %q", ingest.StripControl(foot24))
	}
}

func TestModelHelpOverlayOverActiveSearchAndCursorState(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 23, 21, 30, 0, 0, time.UTC)
	for i := 1; i <= 30; i++ {
		msg := fmt.Sprintf("ok-%d", i)
		if i%3 == 0 {
			msg = fmt.Sprintf("charge failed #%d", i)
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * time.Millisecond),
			HasTime: true,
			Level:   parser.LevelError,
			Service: "payments",
			Message: msg,
			Raw:     fmt.Sprintf(`{"level":"error","service":"payments","msg":%q}`, msg),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Open search bar: typing '?' while search bar is open must type '?' into search
	// (e.g. for regex queries) and must NOT open the help overlay.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = pressChar(t, m, '?', true)
	if m.HelpOpen() {
		t.Fatal("typing '?' while search input is open must not open help")
	}
	if m.SearchQuery() != "?" {
		t.Fatalf("SearchQuery = %q, want %q", m.SearchQuery(), "?")
	}

	// Replace query with "charge failed" and confirm with Enter -> 10 matching rows (Seq 3,6,...,30).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = typeString(t, m, "charge failed", true)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.SearchOpen() || !m.ActiveSearch().Active() || m.Table().TotalRows() != 10 {
		t.Fatalf("active search setup failed: open=%v active=%v rows=%d",
			m.SearchOpen(), m.ActiveSearch().Active(), m.Table().TotalRows())
	}

	// Move cursor off the bottom so we have an active unfollowed cursor state (Seq 24, cursor 7).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	savedCursor := m.Table().Cursor()
	savedSeq := m.Table().SelectedSeq()
	if m.Table().Follow() || savedCursor != 7 || savedSeq != 24 {
		t.Fatalf("pre-help cursor state: follow=%v cursor=%d seq=%d, want false/7/24",
			m.Table().Follow(), savedCursor, savedSeq)
	}

	// Open help overlay with '?'.
	next, cmd := m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	if cmd != nil {
		t.Fatalf("'?' returned unexpected cmd: %v", cmd)
	}
	m = next.(Model)
	if !m.HelpOpen() {
		t.Fatal("expected HelpOpen() == true after '?'")
	}

	// Verify composited View() at 80x24 and 180x50 in dark and light themes:
	// exact dimensions, nil Cursor, explicit background on every cell, and help content visible.
	for _, bg := range []color.Color{color.Black, color.White} {
		next, _ = m.Update(tea.BackgroundColorMsg{Color: bg})
		m = next.(Model)
		for _, sz := range [][2]int{{80, 24}, {180, 50}, {40, 12}, {16, 6}} {
			next, _ = m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			m = next.(Model)
			v := m.View()
			if v.Cursor != nil {
				t.Fatalf("%dx%d: expected nil Cursor while help open, got %+v", sz[0], sz[1], v.Cursor)
			}
			lines := strings.Split(v.Content, "\n")
			if len(lines) != sz[1] {
				t.Fatalf("%dx%d: composited help view rendered %d lines, want %d", sz[0], sz[1], len(lines), sz[1])
			}
			for idx, line := range lines {
				assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("help-%dx%d[%d]", sz[0], sz[1], idx), line, sz[0])
			}
			if sz[0] >= 80 {
				plain := ingest.StripControl(v.Content)
				if !strings.Contains(plain, "Help ╱") || !strings.Contains(plain, "Navigation ─") || !strings.Contains(plain, "Stream & Filters ─") {
					t.Errorf("%dx%d: help overlay missing expected Crush headings:\n%s", sz[0], sz[1], plain)
				}
				// Underlying header (row 1, below top outer margin) shows match count without query text or filter chip.
				headerLine := ingest.StripControl(lines[1])
				if !strings.Contains(headerLine, "matches:10/30") || strings.Contains(headerLine, "charge failed") || strings.Contains(headerLine, "filtered") || strings.Contains(headerLine, "FLT") {
					t.Errorf("%dx%d: header behind help unexpected: %q", sz[0], sz[1], headerLine)
				}
			}
		}
	}

	// Resize to short 80x12 where help overflows vertically.
	next, _ = m.Update(tea.BackgroundColorMsg{Color: color.Black})
	m = next.(Model)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 12})
	m = next.(Model)
	preWheelOffset := m.Table().Offset()

	// 1. Clicks anywhere are blocked while help is open (must not mutate underlying table cursor/selection).
	for _, clickY := range []int{0, 1, 2, 3, 5, 8, 11} {
		next, _ = m.Update(tea.MouseClickMsg{X: 10, Y: clickY, Button: tea.MouseLeft})
		m = next.(Model)
		if m.Table().Cursor() != savedCursor || m.Table().Offset() != preWheelOffset || m.Table().SelectedSeq() != savedSeq {
			t.Fatalf("click at Y=%d mutated table behind help: cursor=%d offset=%d seq=%d (want %d/%d/%d)",
				clickY, m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq(), savedCursor, preWheelOffset, savedSeq)
		}
	}

	// 2. Mouse wheel scrolls the help overlay, NOT the underlying table.
	if m.HelpOffset() != 0 {
		t.Fatalf("initial HelpOffset = %d, want 0", m.HelpOffset())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(Model)
	if m.HelpOffset() == 0 {
		t.Fatal("MouseWheelDown did not scroll help overlay")
	}
	if m.Table().Cursor() != savedCursor || m.Table().Offset() != preWheelOffset || m.Table().SelectedSeq() != savedSeq {
		t.Fatalf("MouseWheelDown mutated table behind help: cursor=%d offset=%d seq=%d (want %d/%d/%d)",
			m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq(), savedCursor, preWheelOffset, savedSeq)
	}
	scrolledOff := m.HelpOffset()
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if m.HelpOffset() >= scrolledOff {
		t.Fatalf("MouseWheelUp did not scroll help back up: offset=%d (was %d)", m.HelpOffset(), scrolledOff)
	}
	if m.Table().Cursor() != savedCursor || m.Table().Offset() != preWheelOffset || m.Table().SelectedSeq() != savedSeq {
		t.Fatalf("MouseWheelUp mutated table behind help: cursor=%d offset=%d seq=%d",
			m.Table().Cursor(), m.Table().Offset(), m.Table().SelectedSeq())
	}

	// Keyboard nav (j/k/G/g) also scrolls help, leaving table untouched.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	if m.HelpOffset() == 0 {
		t.Fatal("'G' did not jump help to bottom")
	}
	if m.Table().SelectedSeq() != savedSeq {
		t.Fatalf("'G' while help open mutated table SelectedSeq to %d, want %d", m.Table().SelectedSeq(), savedSeq)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.HelpOffset() != 0 {
		t.Fatalf("'g' did not jump help to top: offset=%d", m.HelpOffset())
	}

	// 3. '?' closes help while preserving active search filter and exact cursor state.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	if m.HelpOpen() {
		t.Fatal("second '?' did not close help")
	}
	if m.ActiveSearch().Query() != "charge failed" || m.Table().Cursor() != savedCursor || m.Table().SelectedSeq() != savedSeq {
		t.Fatalf("closing help with '?' lost search/cursor: query=%q cursor=%d seq=%d",
			m.ActiveSearch().Query(), m.Table().Cursor(), m.Table().SelectedSeq())
	}

	// 4. Re-open with '?' then close with 'esc' -> closes help ONLY, preserving active search & cursor.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	if !m.HelpOpen() {
		t.Fatal("expected HelpOpen() == true")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.HelpOpen() {
		t.Fatal("'esc' did not close help")
	}
	if m.ActiveSearch().Query() != "charge failed" || m.Table().SelectedSeq() != savedSeq {
		t.Fatalf("closing help with 'esc' cleared filter or moved cursor: query=%q seq=%d",
			m.ActiveSearch().Query(), m.Table().SelectedSeq())
	}

	// Pressing 'esc' again (now that help is closed) clears the active search filter.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.ActiveSearch().Active() || m.Table().TotalRows() != 30 {
		t.Fatalf("second 'esc' did not clear active search: active=%v rows=%d",
			m.ActiveSearch().Active(), m.Table().TotalRows())
	}

	// 5. 'q' while help is open is ignored; ctrl+c opens quit confirmation and second ctrl+c quits.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	next, quitCmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if m.Quitting() || m.QuitOpen() || !m.HelpOpen() || quitCmd != nil {
		t.Fatalf("'q' while help open must be ignored: quitting=%v quitOpen=%v helpOpen=%v cmd=%v",
			m.Quitting(), m.QuitOpen(), m.HelpOpen(), quitCmd != nil)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() {
		t.Fatalf("first ctrl+c while help open should open quit dialog: quitOpen=%v quitting=%v", m.QuitOpen(), m.Quitting())
	}
	next, forceCmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.Quitting() || forceCmd == nil {
		t.Fatal("second ctrl+c while help open must force-quit")
	}
	if _, ok := forceCmd().(tea.QuitMsg); !ok {
		t.Fatalf("second ctrl+c while help open cmd() = %T, want tea.QuitMsg", forceCmd())
	}

	// Zero-size fallback renders help plain text safely and ctrl+c ctrl+c quits.
	zeroM := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ = zeroM.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	zeroM = next.(Model)
	if !strings.Contains(zeroM.View().Content, "Help\n") {
		t.Errorf("zero-size help view missing title:\n%s", zeroM.View().Content)
	}
	next, _ = zeroM.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	zeroM = next.(Model)
	if !zeroM.QuitOpen() || !strings.Contains(zeroM.View().Content, "Are you sure you want to quit?") {
		t.Fatalf("zero-size first ctrl+c should show quit prompt:\n%s", zeroM.View().Content)
	}
	next, quitCmd2 := zeroM.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	zeroM = next.(Model)
	if !zeroM.Quitting() || quitCmd2 == nil {
		t.Fatal("second ctrl+c while help open must quit")
	}
}

func TestModelResizeTransitionsAndWideCharsAt80x24And180x50(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 200})
	base := time.Date(2026, 12, 23, 22, 0, 0, 0, time.UTC)
	for i := 1; i <= 60; i++ {
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 15 * time.Millisecond),
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "日本語-api",
			TraceID: fmt.Sprintf("a94f000000000000000000000000%04x", i),
			Message: fmt.Sprintf("entry-%d 👨‍👩‍👧‍👦 🇺🇸 👍🏽 Cafe\u0301 日本語ログ", i),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	// Start at 180x50, scroll up to anchor Seq 40 (unfollowed).
	next, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = next.(Model)
	for i := 0; i < 20; i++ {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
	}
	if m.Table().Follow() || m.Table().SelectedSeq() != 40 {
		t.Fatalf("anchored seq = %d follow=%v, want 40/false", m.Table().SelectedSeq(), m.Table().Follow())
	}

	// Shrink all the way down to 1x1 and 0x0, then expand back to 80x24 and 180x50.
	sequence := [][2]int{
		{180, 50},
		{80, 24},
		{40, 12},
		{19, 8},
		{10, 4},
		{1, 1},
		{0, 0},
		{80, 24},
		{180, 50},
	}
	for _, sz := range sequence {
		next, _ = m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		m = next.(Model)
		v := m.View()
		if sz[0] > 0 && sz[1] > 0 {
			lines := strings.Split(v.Content, "\n")
			if len(lines) != sz[1] {
				t.Fatalf("%dx%d: rendered %d lines, want %d", sz[0], sz[1], len(lines), sz[1])
			}
			for i, line := range lines {
				assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("resize-%dx%d[%d]", sz[0], sz[1], i), line, sz[0])
			}
		}
	}

	// Anchored selection must survive the full shrink/grow cycle!
	if m.Table().Follow() || m.Table().SelectedSeq() != 40 {
		t.Fatalf("after full resize cycle: follow=%v seq=%d, want false/40",
			m.Table().Follow(), m.Table().SelectedSeq())
	}
}

func TestModelNoColorEnvAndExplicitThemeEmitZeroANSI(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 23, 22, 30, 0, 0, time.UTC)
	st.Append(parser.Entry{
		Time:    base,
		HasTime: true,
		Level:   parser.LevelInfo,
		Service: "gateway",
		TraceID: "a94f1234567890c2",
		Message: "request started",
	})
	st.Append(parser.Entry{
		Time:    base.Add(620 * time.Millisecond),
		HasTime: true,
		Level:   parser.LevelError,
		Service: "payments",
		TraceID: "a94f1234567890c2",
		Message: "charge failed",
	})

	t.Setenv("NO_COLOR", "1")
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	if !m.Theme().IsNoColor() {
		t.Fatal("expected NO_COLOR=1 to select NoColor theme")
	}

	// BackgroundColorMsg must not re-enable colors when NO_COLOR is active.
	next, _ := m.Update(tea.BackgroundColorMsg{Color: color.Black})
	m = next.(Model)
	if !m.Theme().IsNoColor() {
		t.Fatal("BackgroundColorMsg overwrote NO_COLOR theme")
	}

	checkNoANSI := func(label string, v tea.View) {
		t.Helper()
		if strings.Contains(v.Content, "\x1b") {
			t.Fatalf("%s emitted ANSI escape sequence under NO_COLOR: %q", label, v.Content)
		}
	}

	// Zero-size fallback.
	checkNoANSI("zero-size", m.View())

	// Normal 80x24.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	checkNoANSI("normal-80x24", m.View())

	// Paused + new entries.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	st.Append(parser.Entry{Time: base.Add(time.Second), HasTime: true, Level: parser.LevelWarn, Service: "auth", Message: "late"})
	m.syncFromStore()
	checkNoANSI("paused-80x24", m.View())

	// Errors only.
	m, _ = pressChar(t, m, 'e', true)
	checkNoANSI("errors-only-80x24", m.View())

	// Search open with regex error.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = typeString(t, m, "[bad", false)
	checkNoANSI("search-err-80x24", m.View())
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// Help overlay open.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	checkNoANSI("help-80x24", m.View())

	// Explicit named theme stays pinned across BackgroundColorMsg.
	gruv, err := theme.ByName("gruvbox-dark")
	if err != nil {
		t.Fatalf("theme.ByName(gruvbox-dark): %v", err)
	}
	m2 := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &gruv})
	next, _ = m2.Update(tea.BackgroundColorMsg{Color: color.White})
	m2 = next.(Model)
	if m2.Theme().Name() != "gruvbox-dark" {
		t.Fatalf("explicit theme overwritten to %q", m2.Theme().Name())
	}
}

func TestModelCrushHeaderWordmarkDiagonalsRuleAndNarrowDrop(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 100})
	appendSequentialEntries(st, 1, 15)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	lines := strings.Split(m.View().Content, "\n")
	if len(lines) != 24 {
		t.Fatalf("80x24 rendered %d lines, want 24", len(lines))
	}
	for i, l := range lines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("header-80x24[%d]", i), l, 80)
	}

	// Row 0 & Row 23: 1-cell outer bgBase margins.
	if ingest.StripControl(lines[0]) != strings.Repeat(" ", 80) {
		t.Errorf("row 0 should be 80-cell blank top margin, got: %q", ingest.StripControl(lines[0]))
	}
	if ingest.StripControl(lines[23]) != strings.Repeat(" ", 80) {
		t.Errorf("row 23 should be 80-cell blank bottom margin, got: %q", ingest.StripControl(lines[23]))
	}

	// Row 1: 1-cell outer margin + 1-cell inner inset, LIVE pill, bold gradient wordmark, >=3 ╱ diagonals, right-aligned metrics.
	headerPlain := ingest.StripControl(lines[1])
	if !strings.HasPrefix(headerPlain, "   LIVE  tracepipe ") || !strings.HasSuffix(headerPlain, "mode:stdin  ") {
		t.Errorf("unexpected 80-col header layout: %q", headerPlain)
	}
	if !strings.Contains(headerPlain, "╱╱╱") {
		t.Errorf("80-col header missing >=3 diagonal filler glyphs: %q", headerPlain)
	}
	// Verify diagonal filler renders with Primary -> Secondary gradient foreground stops on bgBase (no grey bgLeastVisible).
	if !strings.Contains(lines[1], "38;2;107;80;255") || !strings.Contains(lines[1], "38;2;255;96;255") {
		t.Errorf("80-col header missing Primary->Secondary gradient foreground stops: %q", lines[1])
	}
	if strings.Contains(lines[1], "48;2;45;44;54") {
		t.Errorf("80-col header should sit on bgBase with no grey bgLeastVisible fill: %q", lines[1])
	}
	// Level chip sits AFTER tracepipe and the ╱ diagonal filler.
	m, _ = pressChar(t, m, '1', true)
	lvlHeader := ingest.StripControl(m.renderStatusBar())
	wmIdx := strings.Index(lvlHeader, "tracepipe")
	diagIdx := strings.Index(lvlHeader, "╱╱╱")
	lvlIdx := strings.Index(lvlHeader, "lvl:INF,WRN,ERR")
	if wmIdx < 0 || diagIdx < 0 || lvlIdx < 0 || !(wmIdx < diagIdx && diagIdx < lvlIdx) {
		t.Errorf("expected level chip after tracepipe and diagonals (wm=%d diag=%d lvl=%d): %q",
			wmIdx, diagIdx, lvlIdx, lvlHeader)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)

	// When paused with new entries, +N new appears BEFORE tracepipe and the ╱ diagonals.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	appendSequentialEntries(st, 16, 4)
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	pausedHeader := ingest.StripControl(m.renderStatusBar())
	pIdx := strings.Index(pausedHeader, "PAUSED")
	bIdx := strings.Index(pausedHeader, "+4 new")
	wIdx := strings.Index(pausedHeader, "tracepipe")
	dIdx := strings.Index(pausedHeader, "╱╱╱")
	if pIdx < 0 || bIdx < 0 || wIdx < 0 || dIdx < 0 || !(pIdx < bIdx && bIdx < wIdx && wIdx < dIdx) {
		t.Errorf("expected PAUSED < +4 new < tracepipe < ╱╱╱ (p=%d b=%d w=%d d=%d): %q",
			pIdx, bIdx, wIdx, dIdx, pausedHeader)
	}
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)

	// Confirming a search with Enter keeps the search bar visible in a non-editable
	// (read-only) state with nil cursor so the user sees what is filtering; Esc clears and hides it.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	m, _ = typeString(t, m, "msg-10", true)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.SearchOpen() || !m.ActiveSearch().Active() {
		t.Fatalf("after enter confirm: open=%v active=%v, want false/true", m.SearchOpen(), m.ActiveSearch().Active())
	}
	lockedLay := m.currentLayout()
	if !lockedLay.showSearch || lockedLay.searchY != 3 {
		t.Fatalf("expected locked search bar visible at Y=3, got layout %+v", lockedLay)
	}
	lockedView := m.View()
	if lockedView.Cursor != nil {
		t.Fatalf("locked search bar must not expose a text cursor, got %+v", lockedView.Cursor)
	}
	lockedLines := strings.Split(lockedView.Content, "\n")
	for i, l := range lockedLines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("locked-search[%d]", i), l, 80)
	}
	lockedBarPlain := ingest.StripControl(lockedLines[lockedLay.searchY])
	if !strings.Contains(lockedBarPlain, "/ msg-10") || !strings.Contains(lockedBarPlain, "[TEXT]") {
		t.Errorf("locked search bar missing query or mode badge: %q", lockedBarPlain)
	}
	// Typing an unbound key while locked does not edit the filter query.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	m = next.(Model)
	if m.ActiveSearch().Query() != "msg-10" || m.SearchOpen() {
		t.Fatalf("keystroke mutated locked search bar: query=%q open=%v", m.ActiveSearch().Query(), m.SearchOpen())
	}
	// Esc clears the filter and hides the search bar again.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.ActiveSearch().Active() || m.currentLayout().showSearch {
		t.Fatalf("esc should clear filter and hide search bar: active=%v showSearch=%v",
			m.ActiveSearch().Active(), m.currentLayout().showSearch)
	}
	// Row 2: 1-cell outer margin + 78-cell ─ separator rule + 1-cell outer margin; Row 3: table column header.
	rulePlain := ingest.StripControl(lines[2])
	if rulePlain != " "+strings.Repeat("─", 78)+" " {
		t.Errorf("row 2 should be 78-cell ─ rule inside 1-cell outer margins, got: %q", rulePlain)
	}
	if !strings.Contains(ingest.StripControl(lines[3]), "TIME") || !strings.Contains(ingest.StripControl(lines[3]), "MESSAGE") {
		t.Errorf("row 3 should be table header below separator rule, got: %q", ingest.StripControl(lines[3]))
	}

	// Very narrow width (14 cols): wordmark drops before the LIVE state pill.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 14, Height: 10})
	m = next.(Model)
	narrowHeader := ingest.StripControl(m.renderStatusBar())
	if !strings.Contains(narrowHeader, "LIVE") || strings.Contains(narrowHeader, "tracepipe") {
		t.Errorf("14-col header should drop wordmark before LIVE pill: %q", narrowHeader)
	}
	if strings.Contains(narrowHeader, "╱") {
		t.Errorf("14-col header should not show diagonal filler when no room: %q", narrowHeader)
	}

	// Never emit fewer than 3 diagonal glyphs at any width.
	for w := 1; w <= 120; w++ {
		next, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 10})
		m = next.(Model)
		plain := ingest.StripControl(m.renderStatusBar())
		diags := strings.Count(plain, "╱")
		if diags > 0 && diags < minHeaderDiags {
			t.Errorf("width=%d: emitted %d diagonal glyphs (< %d): %q", w, diags, minHeaderDiags, plain)
		}
	}
}

func TestModelInspectorOpenCloseAndEscLayering(t *testing.T) {
	// Empty table: pressing enter is a safe no-op.
	emptyStore := store.New(store.Config{MaxEntries: 10})
	emptyM := NewModel(Config{Store: emptyStore, Mode: ModeStdin})
	next, _ := emptyM.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	emptyM = next.(Model)
	next, _ = emptyM.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	emptyM = next.(Model)
	if emptyM.InspectorOpen() {
		t.Fatal("enter on empty table should not open inspector")
	}

	// Populated table with mixed levels and JSON entries.
	st := store.New(store.Config{MaxEntries: 100})
	for i := 1; i <= 25; i++ {
		lvl := "INFO"
		if i%2 == 0 {
			lvl = "ERROR"
		}
		raw := fmt.Sprintf(
			`{"time":"2026-12-23T15:45:%02d.125+05:45","level":%q,"service":"orders","msg":"order-%02d","trace_id":"tr-%02d","amount":%d}`,
			i, lvl, i, i, i*10,
		)
		st.Append(parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: int64(i)}))
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Scroll to row 5 before filtering so we can verify full pre-filter scroll restore on final esc.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	for range 4 {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	preFilterSeq := m.Table().SelectedSeq()
	preFilterCursor := m.Table().Cursor()
	preFilterOffset := m.Table().Offset()

	// Apply errors-only filter and move to a specific filtered row.
	m, _ = pressChar(t, m, 'e', true)
	if !m.ErrorsOnly() {
		t.Fatal("expected errors-only filter active")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	filteredSeq := m.Table().SelectedSeq()
	filteredCursor := m.Table().Cursor()
	filteredOffset := m.Table().Offset()

	// Layer 1: enter opens JSON inspector on the selected row.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || m.HelpOpen() {
		t.Fatalf("after enter: inspector=%v help=%v, want true/false", m.InspectorOpen(), m.HelpOpen())
	}
	if m.Inspector().Entry().Seq != filteredSeq {
		t.Fatalf("inspector entry seq = %d, want %d", m.Inspector().Entry().Seq, filteredSeq)
	}
	inspView := m.View()
	if inspView.Cursor != nil {
		t.Fatalf("inspector view should not expose text cursor, got %+v", inspView.Cursor)
	}
	inspLines := strings.Split(inspView.Content, "\n")
	if len(inspLines) != 24 {
		t.Fatalf("inspector view height = %d, want 24", len(inspLines))
	}
	for i, line := range inspLines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("inspector[%d]", i), line, 80)
	}
	inspPlain := ingest.StripControl(inspView.Content)
	for _, want := range []string{"Inspector", "[JSON]", "+05:45", fmt.Sprintf("order-%02d", filteredSeq)} {
		if !strings.Contains(inspPlain, want) {
			t.Errorf("inspector view missing %q:\n%s", want, inspPlain)
		}
	}

	// Layer 2: '?' opens Help on top of Inspector.
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	if !m.HelpOpen() || !m.InspectorOpen() {
		t.Fatalf("after '?' over inspector: help=%v inspector=%v, want true/true", m.HelpOpen(), m.InspectorOpen())
	}
	layeredPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(layeredPlain, "Help ╱") {
		t.Errorf("layered view missing Help overlay:\n%s", layeredPlain)
	}

	// Unwind Esc #1: help -> inspector (only help closes).
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.HelpOpen() || !m.InspectorOpen() || !m.ErrorsOnly() {
		t.Fatalf("esc #1 (help->inspector): help=%v inspector=%v errorsOnly=%v, want false/true/true",
			m.HelpOpen(), m.InspectorOpen(), m.ErrorsOnly())
	}

	// Unwind Esc #2: inspector -> table (only inspector closes; filter & scroll stay intact).
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.InspectorOpen() || !m.ErrorsOnly() {
		t.Fatalf("esc #2 (inspector->table): inspector=%v errorsOnly=%v, want false/true",
			m.InspectorOpen(), m.ErrorsOnly())
	}
	if m.Table().SelectedSeq() != filteredSeq || m.Table().Cursor() != filteredCursor || m.Table().Offset() != filteredOffset {
		t.Fatalf("table state mutated across inspector open/close: got seq=%d cur=%d off=%d, want %d/%d/%d",
			m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(),
			filteredSeq, filteredCursor, filteredOffset)
	}

	// Unwind Esc #3: table filter -> unfiltered table with pre-filter scroll restored.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.ErrorsOnly() {
		t.Fatal("esc #3 should clear active level filter")
	}
	if m.Table().SelectedSeq() != preFilterSeq || m.Table().Cursor() != preFilterCursor || m.Table().Offset() != preFilterOffset {
		t.Fatalf("esc #3 scroll restore: got seq=%d cur=%d off=%d, want %d/%d/%d",
			m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(),
			preFilterSeq, preFilterCursor, preFilterOffset)
	}
}

func TestModelInspectorBlocksTableClicksAndRoutesKeysAndWheel(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 50})
	// Build a tall JSON object with a long raw line so both vertical and horizontal scroll move.
	var sb strings.Builder
	sb.WriteString(`{"time":"2026-12-23T10:00:00Z","level":"INFO","service":"api","msg":"` + strings.Repeat("long-segment-", 12) + `"`)
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&sb, `,"f%02d":"val-%02d"`, i, i)
	}
	sb.WriteByte('}')
	longJSON := sb.String()

	for i := 1; i <= 15; i++ {
		st.Append(parser.ParseLine(ingest.Line{Text: longJSON, Raw: longJSON, LineNum: int64(i)}))
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 18})
	m = next.(Model)

	// Select row 3 (non-follow).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	wantSeq := m.Table().SelectedSeq()
	wantCursor := m.Table().Cursor()
	wantOffset := m.Table().Offset()
	wantFollow := m.Table().Follow()

	// Open inspector.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() {
		t.Fatal("expected inspector open")
	}

	// Table clicks must be blocked while inspector is open.
	lay := m.currentLayout()
	next, _ = m.Update(tea.MouseClickMsg{X: lay.marginX + 2, Y: lay.tableY + 1, Button: tea.MouseLeft})
	m = next.(Model)
	next, _ = m.Update(tea.MouseClickMsg{X: lay.marginX + 2, Y: lay.tableY + 5, Button: tea.MouseLeft})
	m = next.(Model)

	// Non-inspector keys (space, /, 1-4, e, paste) must be swallowed without mutating app state.
	for _, msg := range []tea.Msg{
		spaceKeyMsg(),
		tea.KeyPressMsg{Code: '/', Text: "/"},
		tea.KeyPressMsg{Code: '1', Text: "1"},
		tea.KeyPressMsg{Code: '2', Text: "2"},
		tea.KeyPressMsg{Code: '3', Text: "3"},
		tea.KeyPressMsg{Code: '4', Text: "4"},
		tea.KeyPressMsg{Code: 'e', Text: "e"},
		tea.PasteMsg{Content: "ignored"},
	} {
		next, _ = m.Update(msg)
		m = next.(Model)
	}
	if m.Paused() || m.SearchOpen() || m.ActiveLevels().Active() || m.ActiveSearch().Active() {
		t.Fatalf("swallowed keys mutated root state: paused=%v searchOpen=%v levels=%v search=%v",
			m.Paused(), m.SearchOpen(), m.ActiveLevels().Active(), m.ActiveSearch().Active())
	}

	// Vertical keys and mouse wheel scroll the inspector, NOT the table.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	if m.Inspector().Offset() != 1 {
		t.Fatalf("after j in inspector: offset=%d, want 1", m.Inspector().Offset())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	m = next.(Model)
	if m.Inspector().Offset() != 4 {
		t.Fatalf("after wheel down in inspector: offset=%d, want 4", m.Inspector().Offset())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	m = next.(Model)
	if m.Inspector().Offset() != 1 {
		t.Fatalf("after wheel up in inspector: offset=%d, want 1", m.Inspector().Offset())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	m = next.(Model)
	if m.Inspector().Offset() <= 1 {
		t.Fatalf("after G in inspector: offset=%d, want > 1", m.Inspector().Offset())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.Inspector().Offset() != 0 {
		t.Fatalf("after g in inspector: offset=%d, want 0", m.Inspector().Offset())
	}

	// Toggle raw mode via 'r' and scroll horizontally via keys & wheel.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = next.(Model)
	if m.Inspector().Mode().String() != "RAW" {
		t.Fatalf("after r: mode=%s, want RAW", m.Inspector().Mode())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	m = next.(Model)
	if m.Inspector().HorizOffset() <= 0 {
		t.Fatalf("after l in raw mode: hOffset=%d, want > 0", m.Inspector().HorizOffset())
	}
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelRight})
	m = next.(Model)
	afterWheelR := m.Inspector().HorizOffset()
	next, _ = m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelLeft})
	m = next.(Model)
	if m.Inspector().HorizOffset() >= afterWheelR {
		t.Fatalf("wheel left did not scroll left: before=%d after=%d", afterWheelR, m.Inspector().HorizOffset())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: '$', Text: "$"})
	m = next.(Model)
	if m.Inspector().HorizOffset() == 0 {
		t.Fatal("expected $ to scroll to right edge of long raw line")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: '0', Text: "0"})
	m = next.(Model)
	if m.Inspector().HorizOffset() != 0 {
		t.Fatalf("after 0: hOffset=%d, want 0", m.Inspector().HorizOffset())
	}
	// Tab toggles back to JSON mode.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m = next.(Model)
	if m.Inspector().Mode().String() != "JSON" {
		t.Fatalf("after tab: mode=%s, want JSON", m.Inspector().Mode())
	}

	// Verify table selection & scroll were completely untouched throughout.
	if m.Table().SelectedSeq() != wantSeq || m.Table().Cursor() != wantCursor ||
		m.Table().Offset() != wantOffset || m.Table().Follow() != wantFollow {
		t.Fatalf("table mutated while inspector was open: got seq=%d cur=%d off=%d follow=%v, want %d/%d/%d/%v",
			m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Table().Follow(),
			wantSeq, wantCursor, wantOffset, wantFollow)
	}

	// q inside inspector is ignored (does not quit or open another dialog);
	// ctrl+c opens quit confirmation and second ctrl+c force-quits.
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if m.Quitting() || m.QuitOpen() || !m.InspectorOpen() || cmd != nil {
		t.Fatalf("q inside inspector should be ignored: quitting=%v quitOpen=%v inspector=%v cmd=%v",
			m.Quitting(), m.QuitOpen(), m.InspectorOpen(), cmd != nil)
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.Quitting() || !m.QuitOpen() || cmd != nil {
		t.Fatalf("first ctrl+c inside inspector should open quit dialog: quitting=%v quitOpen=%v cmd=%v",
			m.Quitting(), m.QuitOpen(), cmd != nil)
	}
	next, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	if !m.Quitting() || cmd == nil {
		t.Fatalf("second ctrl+c inside inspector did not force-quit cleanly: quitting=%v cmd=%v", m.Quitting(), cmd != nil)
	}
}

func TestModelInspectorSnapshotSurvivesRingEviction(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 5})
	for i := 1; i <= 5; i++ {
		raw := fmt.Sprintf(`{"time":"2026-12-23T10:00:%02dZ","level":"INFO","service":"auth","msg":"entry-%02d","seq_tag":"keep-me-%02d"}`, i, i, i)
		st.Append(parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: int64(i)}))
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Select seq 1 and open inspector.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.Table().SelectedSeq() != 1 {
		t.Fatalf("selected seq = %d, want 1", m.Table().SelectedSeq())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || m.Inspector().Entry().Seq != 1 {
		t.Fatalf("inspector not opened on seq 1: open=%v seq=%d", m.InspectorOpen(), m.Inspector().Entry().Seq)
	}

	// Flood ring buffer so seq 1 is completely evicted.
	for i := 6; i <= 30; i++ {
		raw := fmt.Sprintf(`{"time":"2026-12-23T10:00:%02dZ","level":"INFO","service":"auth","msg":"entry-%02d"}`, i, i)
		st.Append(parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: int64(i)}))
	}
	if _, live := st.Get(1); live {
		t.Fatal("expected seq 1 to be evicted from ring buffer")
	}

	// Pump store update + batch tick so root model syncs live table while inspector remains open.
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	next, _ = m.Update(BatchTickMsg{Gen: m.batchGen})
	m = next.(Model)

	if !m.InspectorOpen() {
		t.Fatal("inspector closed unexpectedly on ring eviction")
	}
	// Formatted view still renders seq 1's snapshot cleanly.
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "keep-me-01") || !strings.Contains(plain, "entry-01") {
		t.Errorf("inspector lost evicted entry snapshot in formatted view:\n%s", plain)
	}

	// Resize + toggle to RAW mode after eviction still renders seq 1's raw line cleanly.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 28})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	m = next.(Model)
	rawPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(rawPlain, "entry-01") || !strings.Contains(rawPlain, "[RAW]") {
		t.Errorf("inspector lost evicted entry snapshot in raw view after resize:\n%s", rawPlain)
	}
	// Horizontal scroll to line end reveals the tail of seq 1's raw line.
	next, _ = m.Update(tea.KeyPressMsg{Code: '$', Text: "$"})
	m = next.(Model)
	rawEndPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(rawEndPlain, "keep-me-01") {
		t.Errorf("inspector lost evicted entry raw tail after horizontal scroll:\n%s", rawEndPlain)
	}
}

func TestModelInspectorThemesNoColorAndZeroSizeFallback(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 10})
	raw := `{"time":"2026-12-23T10:00:00Z","level":"WARN","service":"edge","msg":"slow upstream"}`
	st.Append(parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: 1}))

	// Zero-size fallback before WindowSizeMsg.
	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	zeroView := m.View().Content
	if !strings.Contains(zeroView, "Inspector [JSON]") || !strings.Contains(zeroView, "slow upstream") {
		t.Fatalf("unexpected zero-size inspector fallback:\n%s", zeroView)
	}

	// Dark & light BackgroundColorMsg propagation.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	next, _ = m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#FAF4ED")})
	m = next.(Model)
	if m.IsDark() {
		t.Fatal("expected light mode after light BackgroundColorMsg")
	}
	lightLines := strings.Split(m.View().Content, "\n")
	for i, line := range lightLines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("light-inspector[%d]", i), line, 80)
	}

	// NO_COLOR emits zero ANSI escape sequences.
	nc := theme.NoColor()
	ncM := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc})
	next, _ = ncM.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	ncM = next.(Model)
	next, _ = ncM.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	ncM = next.(Model)
	ncView := ncM.View().Content
	if strings.Contains(ncView, "\x1b") {
		t.Fatalf("NO_COLOR inspector view emitted ANSI: %q", ncView)
	}
}

func TestModelQuitConfirmationDialogFlowAndCancel(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 50})
	appendSequentialEntries(st, 1, 20)

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Set a distinct non-default state (filtered + paused + moved cursor) to verify cancel preserves it.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	wantSeq := m.Table().SelectedSeq()
	wantCursor := m.Table().Cursor()
	wantOffset := m.Table().Offset()
	wantPaused := m.Paused()

	// Press q -> opens centered Crush-style Quit dialog with Nope selected by default.
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() || cmd != nil || m.QuitSelectedYes() {
		t.Fatalf("after q: quitOpen=%v quitting=%v cmd=%v selectedYes=%v",
			m.QuitOpen(), m.Quitting(), cmd != nil, m.QuitSelectedYes())
	}

	view := m.View()
	if view.Cursor != nil {
		t.Fatalf("quit dialog should not expose cursor, got %+v", view.Cursor)
	}
	lines := strings.Split(view.Content, "\n")
	if len(lines) != 24 {
		t.Fatalf("quit view height = %d, want 24", len(lines))
	}
	for i, line := range lines {
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("quit-80x24[%d]", i), line, 80)
	}
	plain := ingest.StripControl(view.Content)
	for _, want := range []string{
		"Are you sure you want to quit?",
		"Yep!",
		"Nope",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("quit dialog view missing %q:\n%s", want, plain)
		}
	}

	// q, unrelated keys, mouse clicks, and mouse wheel are ignored while quit dialog is open.
	lay := m.currentLayout()
	for _, msg := range []tea.Msg{
		tea.KeyPressMsg{Code: 'q', Text: "q"},
		tea.KeyPressMsg{Code: 'j', Text: "j"},
		tea.KeyPressMsg{Code: '/', Text: "/"},
		tea.KeyPressMsg{Code: '?', Text: "?"},
		tea.KeyPressMsg{Code: 'e', Text: "e"},
		tea.MouseClickMsg{X: lay.marginX + 2, Y: lay.tableY + 2, Button: tea.MouseLeft},
		tea.MouseWheelMsg{Button: tea.MouseWheelDown},
	} {
		next, cmd = m.Update(msg)
		m = next.(Model)
		if !m.QuitOpen() || m.Quitting() || cmd != nil || m.HelpOpen() || m.SearchOpen() {
			t.Fatalf("event %T disrupted quit dialog: quitOpen=%v quitting=%v help=%v search=%v",
				msg, m.QuitOpen(), m.Quitting(), m.HelpOpen(), m.SearchOpen())
		}
	}

	// Switch buttons with left, right, tab, shift+tab.
	for _, tc := range []struct {
		key     tea.KeyPressMsg
		wantYes bool
	}{
		{tea.KeyPressMsg{Code: tea.KeyLeft}, true},
		{tea.KeyPressMsg{Code: tea.KeyRight}, false},
		{tea.KeyPressMsg{Code: tea.KeyTab}, true},
		{tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, false},
	} {
		next, _ = m.Update(tc.key)
		m = next.(Model)
		if m.QuitSelectedYes() != tc.wantYes {
			t.Fatalf("after %q: selectedYes=%v, want %v", tc.key.String(), m.QuitSelectedYes(), tc.wantYes)
		}
	}

	// Cancel paths: enter on Nope, space on Nope, n, N, esc (after switching to Yep!).
	cancelKeys := []struct {
		name      string
		selectYes bool
		msg       tea.KeyPressMsg
	}{
		{"enter on Nope", false, tea.KeyPressMsg{Code: tea.KeyEnter}},
		{"space on Nope", false, spaceKeyMsg()},
		{"n", true, tea.KeyPressMsg{Code: 'n', Text: "n"}},
		{"N", true, tea.KeyPressMsg{Code: 'N', Text: "N"}},
		{"esc", true, tea.KeyPressMsg{Code: tea.KeyEscape}},
	}
	for _, tc := range cancelKeys {
		if !m.QuitOpen() {
			next, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
			m = next.(Model)
			// Reopening must reset selection back to Nope.
			if m.QuitSelectedYes() {
				t.Fatalf("reopening quit dialog before %s did not reset selection to Nope", tc.name)
			}
		}
		if tc.selectYes {
			next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			m = next.(Model)
		}
		next, cmd = m.Update(tc.msg)
		m = next.(Model)
		if m.QuitOpen() || m.Quitting() || cmd != nil {
			t.Fatalf("cancel via %s failed: quitOpen=%v quitting=%v cmd=%v", tc.name, m.QuitOpen(), m.Quitting(), cmd != nil)
		}
		if m.Table().SelectedSeq() != wantSeq || m.Table().Cursor() != wantCursor ||
			m.Table().Offset() != wantOffset || m.Paused() != wantPaused {
			t.Fatalf("cancel via %s mutated prior state: seq=%d cur=%d off=%d paused=%v, want %d/%d/%d/%v",
				tc.name, m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Paused(),
				wantSeq, wantCursor, wantOffset, wantPaused)
		}
	}

	// Confirm paths: y, Y, left+enter, tab+space.
	confirmCases := []struct {
		name  string
		steps []tea.KeyPressMsg
	}{
		{"y", []tea.KeyPressMsg{{Code: 'y', Text: "y"}}},
		{"Y", []tea.KeyPressMsg{{Code: 'Y', Text: "Y"}}},
		{"left+enter", []tea.KeyPressMsg{{Code: tea.KeyLeft}, {Code: tea.KeyEnter}}},
		{"tab+space", []tea.KeyPressMsg{{Code: tea.KeyTab}, spaceKeyMsg()}},
	}
	for _, tc := range confirmCases {
		t.Run("confirm_"+tc.name, func(t *testing.T) {
			cm := NewModel(Config{Store: st, Mode: ModeStdin})
			n, _ := cm.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			cm = n.(Model)
			n, _ = cm.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
			cm = n.(Model)
			var lastCmd tea.Cmd
			for _, k := range tc.steps {
				n, lastCmd = cm.Update(k)
				cm = n.(Model)
			}
			if !cm.Quitting() || cm.QuitOpen() || lastCmd == nil {
				t.Fatalf("confirm %s did not quit: quitting=%v quitOpen=%v cmd=%v",
					tc.name, cm.Quitting(), cm.QuitOpen(), lastCmd != nil)
			}
			if _, ok := lastCmd().(tea.QuitMsg); !ok {
				t.Fatalf("confirm %s cmd() = %T, want tea.QuitMsg", tc.name, lastCmd())
			}
		})
	}
}

func TestModelQIgnoredInEveryDialogAndCtrlCForceQuits(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 20})
	raw := `{"time":"2026-12-23T10:00:00Z","level":"INFO","service":"api","msg":"hello"}`
	st.Append(parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: 1}))

	newSized := func() Model {
		m := NewModel(Config{Store: st, Mode: ModeStdin})
		n, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		return n.(Model)
	}

	t.Run("help overlay", func(t *testing.T) {
		m := newSized()
		n, _ := m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
		m = n.(Model)
		n, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		m = n.(Model)
		if m.Quitting() || m.QuitOpen() || !m.HelpOpen() || cmd != nil {
			t.Fatalf("q in help should be ignored: quitting=%v quitOpen=%v help=%v cmd=%v",
				m.Quitting(), m.QuitOpen(), m.HelpOpen(), cmd != nil)
		}
		n, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if m.Quitting() || !m.QuitOpen() || cmd != nil {
			t.Fatal("first ctrl+c in help must open quit confirmation")
		}
		n, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if !m.Quitting() || cmd == nil {
			t.Fatal("second ctrl+c must force-quit")
		}
	})

	t.Run("inspector overlay", func(t *testing.T) {
		m := newSized()
		n, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = n.(Model)
		n, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		m = n.(Model)
		if m.Quitting() || m.QuitOpen() || !m.InspectorOpen() || cmd != nil {
			t.Fatalf("q in inspector should be ignored: quitting=%v quitOpen=%v inspector=%v cmd=%v",
				m.Quitting(), m.QuitOpen(), m.InspectorOpen(), cmd != nil)
		}
		n, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if m.Quitting() || !m.QuitOpen() || cmd != nil {
			t.Fatal("first ctrl+c in inspector must open quit confirmation")
		}
		// Cancelling returns directly to inspector.
		n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		m = n.(Model)
		if m.QuitOpen() || !m.InspectorOpen() {
			t.Fatalf("esc from quit dialog over inspector: quitOpen=%v inspector=%v, want false/true",
				m.QuitOpen(), m.InspectorOpen())
		}
		n, _ = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		n, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if !m.Quitting() || cmd == nil {
			t.Fatal("second ctrl+c must force-quit")
		}
	})

	t.Run("search input", func(t *testing.T) {
		m := newSized()
		n, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		m = n.(Model)
		n, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		m = n.(Model)
		if m.Quitting() || m.QuitOpen() || !m.SearchOpen() || m.SearchQuery() != "q" {
			t.Fatalf("q in search should type 'q': quitting=%v quitOpen=%v searchOpen=%v query=%q",
				m.Quitting(), m.QuitOpen(), m.SearchOpen(), m.SearchQuery())
		}
		n, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if m.Quitting() || !m.QuitOpen() || cmd != nil {
			t.Fatal("first ctrl+c in search must open quit confirmation")
		}
		n, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if !m.Quitting() || cmd == nil {
			t.Fatal("second ctrl+c must force-quit")
		}
	})

	t.Run("quit dialog", func(t *testing.T) {
		m := newSized()
		n, _ := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		m = n.(Model)
		n, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
		m = n.(Model)
		if m.Quitting() || !m.QuitOpen() || m.QuitSelectedYes() || cmd != nil {
			t.Fatalf("q in quit dialog should be ignored: quitting=%v quitOpen=%v selectedYes=%v cmd=%v",
				m.Quitting(), m.QuitOpen(), m.QuitSelectedYes(), cmd != nil)
		}
		n, cmd = m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		m = n.(Model)
		if !m.Quitting() || m.QuitOpen() || cmd == nil {
			t.Fatal("ctrl+c in quit dialog must force-quit")
		}
	})
}

func TestModelASCIIFallbackOrthogonalToNoColorAndPreservedAcrossThemeSwitches(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{MaxEntries: 100})
	st.Append(parser.Entry{
		Time: base, HasTime: true, Level: parser.LevelInfo, Service: "gateway",
		TraceID: "a94f1234567890abcdef1234567890c2", SpanID: "sp-1", Duration: 100 * time.Millisecond, HasDuration: true,
		Message: "incoming request from client with long payload for truncation check",
		IsJSON:  true, Fields: map[string]any{"msg": "incoming", "service": "gateway"}, Raw: `{"msg":"incoming"}`,
	})
	st.Append(parser.Entry{
		Time: base.Add(25 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments",
		TraceID: "a94f1234567890abcdef1234567890c2", SpanID: "sp-2", ParentSpanID: "sp-1", Duration: 60 * time.Millisecond, HasDuration: true,
		Message: "charge failed",
		IsJSON:  true, Fields: map[string]any{"msg": "charge failed", "service": "payments"}, Raw: `{"msg":"charge failed"}`,
	})

	assertPureASCIIView := func(t *testing.T, label, content string, noColor bool) {
		t.Helper()
		if noColor && strings.Contains(content, "\x1b") {
			t.Fatalf("%s emitted ANSI under NO_COLOR: %q", label, content)
		}
		if !noColor && !strings.Contains(content, "\x1b") {
			t.Fatalf("%s expected ANSI in colored mode", label)
		}
		plain := ingest.StripControl(content)
		for i := 0; i < len(plain); i++ {
			if plain[i] > 0x7e {
				t.Fatalf("%s emitted non-ASCII byte 0x%02x in:\n%s", label, plain[i], plain)
			}
		}
	}

	noColorTheme := theme.NoColor()
	for _, tc := range []struct {
		name    string
		cfg     Config
		noColor bool
	}{
		{"color_ascii", Config{Store: st, Mode: ModeStdin, ASCII: true}, false},
		{"nocolor_ascii", Config{Store: st, Mode: ModeStdin, Theme: &noColorTheme, ASCII: true}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, sz := range [][2]int{{80, 24}, {180, 50}} {
				m := NewModel(tc.cfg)
				if !m.Theme().IsASCII() {
					t.Fatal("expected model Theme().IsASCII() == true")
				}
				// Zero-size fallback is also pure ASCII.
				zeroPlain := m.View().Content
				for i := 0; i < len(zeroPlain); i++ {
					if zeroPlain[i] > 0x7e {
						t.Fatalf("%s zero-size view emitted non-ASCII byte 0x%02x:\n%s", tc.name, zeroPlain[i], zeroPlain)
					}
				}

				n, _ := m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
				m = n.(Model)

				// Main table view
				mainOut := m.View().Content
				assertPureASCIIView(t, fmt.Sprintf("main-%dx%d", sz[0], sz[1]), mainOut, tc.noColor)
				if !strings.Contains(ingest.StripControl(mainOut), "///") || !strings.Contains(ingest.StripControl(mainOut), "---") {
					t.Errorf("main view missing ASCII header rule/diags:\n%s", ingest.StripControl(mainOut))
				}

				// Help overlay
				n, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
				m = n.(Model)
				assertPureASCIIView(t, fmt.Sprintf("help-%dx%d", sz[0], sz[1]), m.View().Content, tc.noColor)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)

				// Inspector overlay
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				m = n.(Model)
				assertPureASCIIView(t, fmt.Sprintf("inspector-%dx%d", sz[0], sz[1]), m.View().Content, tc.noColor)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)

				// Service picker overlay
				n, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
				m = n.(Model)
				assertPureASCIIView(t, fmt.Sprintf("service-picker-%dx%d", sz[0], sz[1]), m.View().Content, tc.noColor)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)

				// Context view (+/-5)
				n, _ = m.Update(tea.KeyPressMsg{Code: 'c', Text: "c"})
				m = n.(Model)
				ctxOut := m.View().Content
				assertPureASCIIView(t, fmt.Sprintf("context-%dx%d", sz[0], sz[1]), ctxOut, tc.noColor)
				if !strings.Contains(ingest.StripControl(ctxOut), "+/-5") {
					t.Errorf("context bar missing '+/-5':\n%s", ingest.StripControl(ctxOut))
				}
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)

				// Trace + Waterfall view
				n, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
				m = n.(Model)
				assertPureASCIIView(t, fmt.Sprintf("trace-%dx%d", sz[0], sz[1]), m.View().Content, tc.noColor)
				n, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
				m = n.(Model)
				assertPureASCIIView(t, fmt.Sprintf("waterfall-%dx%d", sz[0], sz[1]), m.View().Content, tc.noColor)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)

				// Quit dialog
				n, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
				m = n.(Model)
				assertPureASCIIView(t, fmt.Sprintf("quit-%dx%d", sz[0], sz[1]), m.View().Content, tc.noColor)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
				m = n.(Model)
			}

			// ASCII mode survives BackgroundColorMsg light/dark switches and ThemePicker confirm/cancel.
			if !tc.noColor {
				m := NewModel(tc.cfg)
				n, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
				m = n.(Model)
				n, _ = m.Update(tea.BackgroundColorMsg{Color: lipgloss.Color("#FFFFFF")})
				m = n.(Model)
				if !m.Theme().IsASCII() || m.Theme().Name() != "rose-pine-dawn" {
					t.Fatalf("after light BackgroundColorMsg: name=%q ascii=%v", m.Theme().Name(), m.Theme().IsASCII())
				}
				m.OpenThemePicker()
				assertPureASCIIView(t, "theme-picker-80x24", m.View().Content, false)
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
				m = n.(Model)
				if !m.Theme().IsASCII() {
					t.Fatal("theme picker preview dropped ASCII mode")
				}
				n, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				m = n.(Model)
				if !m.Theme().IsASCII() {
					t.Fatal("theme picker confirm dropped ASCII mode")
				}
			}
		})
	}
}

func collectDebounceMsgs(cmd tea.Cmd) []FilterDebounceMsg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch v := msg.(type) {
	case FilterDebounceMsg:
		return []FilterDebounceMsg{v}
	case tea.BatchMsg:
		var out []FilterDebounceMsg
		for _, sub := range v {
			out = append(out, collectDebounceMsgs(sub)...)
		}
		return out
	default:
		return nil
	}
}

func collectFilterResultMsgs(cmd tea.Cmd) []FilterResultMsg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch v := msg.(type) {
	case FilterResultMsg:
		return []FilterResultMsg{v}
	case tea.BatchMsg:
		var out []FilterResultMsg
		for _, sub := range v {
			out = append(out, collectFilterResultMsgs(sub)...)
		}
		return out
	default:
		return nil
	}
}

func TestModelFilterDebounceCoalescingFlushCancelAndPaused(t *testing.T) {
	t.Run("rapid typing coalesces to one scan across plain, regex, and expression modes", func(t *testing.T) {
		modes := []struct {
			name      string
			open      func(Model) Model
			input     string
			wantRows  int
			wantQuery func(Model) string
		}{
			{
				name: "plain search",
				open: func(m Model) Model {
					n, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
					return n.(Model)
				},
				input:    "charge failed",
				wantRows: 2,
				wantQuery: func(m Model) string {
					return m.ActiveSearch().Query()
				},
			},
			{
				name: "regex search",
				open: func(m Model) Model {
					n, _ := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
					m = n.(Model)
					n, _ = m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
					return n.(Model)
				},
				input:    "charge.*failed",
				wantRows: 1,
				wantQuery: func(m Model) string {
					return m.ActiveSearch().Query()
				},
			},
			{
				name: "filter expression",
				open: func(m Model) Model {
					n, _ := m.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
					return n.(Model)
				},
				input:    "service:payments",
				wantRows: 2,
				wantQuery: func(m Model) string {
					return m.ActiveExpr().Raw()
				},
			},
		}

		for _, tc := range modes {
			t.Run(tc.name, func(t *testing.T) {
				st := store.New(store.Config{MaxEntries: 100})
				appendSearchFixtureEntries(st)

				m := NewModel(Config{
					Store:          st,
					Mode:           ModeStdin,
					FilterDebounce: time.Millisecond,
				})
				next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
				m = tc.open(next.(Model))

				var debounceCmds []tea.Cmd
				for _, r := range tc.input {
					var kp tea.KeyPressMsg
					if r == ' ' {
						kp = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
					} else {
						kp = tea.KeyPressMsg{Code: r, Text: string(r)}
					}
					next, cmd := m.Update(kp)
					m = next.(Model)
					if cmd != nil {
						debounceCmds = append(debounceCmds, cmd)
					}
				}

				if len(debounceCmds) < 2 {
					t.Fatalf("expected multiple keystroke cmds for %q, got %d", tc.input, len(debounceCmds))
				}
				if !m.FilterDebouncePending() || !m.FilterPending() {
					t.Fatalf("expected debouncePending=true pending=true after rapid typing, got %v/%v",
						m.FilterDebouncePending(), m.FilterPending())
				}

				// Execute every keystroke's debounce timer command and deliver all ticks:
				// only the latest generation must start a full-buffer filterStoreCmd scan.
				scansStarted := 0
				var finalScanCmd tea.Cmd
				for _, dcmd := range debounceCmds {
					for _, tick := range collectDebounceMsgs(dcmd) {
						next, scanCmd := m.Update(tick)
						m = next.(Model)
						if scanCmd != nil {
							scansStarted++
							finalScanCmd = scanCmd
						}
					}
				}
				if scansStarted != 1 {
					t.Fatalf("%s: rapid typing of %d chars started %d scans, want exactly 1",
						tc.name, len(tc.input), scansStarted)
				}
				if m.FilterDebouncePending() || !m.FilterPending() {
					t.Fatalf("%s: after final debounce tick expected debouncePending=false pending=true, got %v/%v",
						tc.name, m.FilterDebouncePending(), m.FilterPending())
				}

				// Delivering a duplicate/stale debounce tick after the scan started is ignored.
				next, dupCmd := m.Update(FilterDebounceMsg{Gen: m.FilterGen() - 1})
				m = next.(Model)
				if dupCmd != nil {
					t.Fatalf("%s: stale FilterDebounceMsg started unexpected cmd", tc.name)
				}

				// Deliver a stale FilterResultMsg (older gen) -> ignored.
				staleGen := m.FilterGen() - 1
				next, _ = m.Update(FilterResultMsg{Gen: staleGen, Seqs: []uint64{1, 2, 3}, UpToSeq: 3})
				m = next.(Model)
				if !m.FilterPending() {
					t.Fatalf("%s: stale FilterResultMsg cleared FilterPending", tc.name)
				}

				// Deliver the single coalesced scan result.
				results := collectFilterResultMsgs(finalScanCmd)
				if len(results) != 1 {
					t.Fatalf("%s: expected 1 FilterResultMsg, got %d", tc.name, len(results))
				}
				next, _ = m.Update(results[0])
				m = next.(Model)
				if m.FilterPending() || m.FilterDebouncePending() {
					t.Fatalf("%s: expected pending=false debounce=false after result", tc.name)
				}
				if m.Table().TotalRows() != tc.wantRows || tc.wantQuery(m) != tc.input {
					t.Fatalf("%s: got rows=%d query=%q, want %d/%q",
						tc.name, m.Table().TotalRows(), tc.wantQuery(m), tc.wantRows, tc.input)
				}
			})
		}
	})

	t.Run("enter flushes pending debounced scan immediately for search and expression", func(t *testing.T) {
		// Plain search enter flush
		st := store.New(store.Config{MaxEntries: 100})
		appendSearchFixtureEntries(st)
		m := NewModel(Config{Store: st, Mode: ModeStdin, FilterDebounce: time.Hour})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m = next.(Model)

		next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		m = next.(Model)
		m, _ = typeString(t, m, "charge failed", false)
		if !m.FilterDebouncePending() {
			t.Fatal("expected pending debounce before enter in search")
		}
		staleDebounceGen := m.FilterGen()

		next, flushCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if m.SearchOpen() || m.FilterDebouncePending() {
			t.Fatalf("enter should close search and clear debouncePending: open=%v debounce=%v",
				m.SearchOpen(), m.FilterDebouncePending())
		}
		if flushCmd == nil {
			t.Fatal("enter with pending debounce must flush immediately via filterStoreCmd")
		}
		// Late tick from the pre-enter debounce must be ignored.
		next, lateCmd := m.Update(FilterDebounceMsg{Gen: staleDebounceGen})
		m = next.(Model)
		if lateCmd != nil {
			t.Fatal("stale pre-enter FilterDebounceMsg must be ignored")
		}
		results := collectFilterResultMsgs(flushCmd)
		if len(results) != 1 {
			t.Fatalf("enter flush must directly emit FilterResultMsg (not debounce), got %d", len(results))
		}
		next, _ = m.Update(results[0])
		m = next.(Model)
		if m.Table().TotalRows() != 2 {
			t.Fatalf("committed search rows = %d, want 2", m.Table().TotalRows())
		}

		// Filter expression enter flush
		m2 := NewModel(Config{Store: st, Mode: ModeStdin, FilterDebounce: time.Hour})
		next, _ = m2.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m2 = next.(Model)
		next, _ = m2.Update(tea.KeyPressMsg{Code: 'f', Text: "f"})
		m2 = next.(Model)
		m2, _ = typeString(t, m2, "service:payments", false)
		if !m2.FilterDebouncePending() {
			t.Fatal("expected pending debounce before enter in expr")
		}
		next, flushCmd2 := m2.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m2 = next.(Model)
		if m2.ExprOpen() || m2.FilterDebouncePending() || flushCmd2 == nil {
			t.Fatalf("expr enter flush: open=%v debounce=%v cmd=%v", m2.ExprOpen(), m2.FilterDebouncePending(), flushCmd2 != nil)
		}
		results2 := collectFilterResultMsgs(flushCmd2)
		if len(results2) != 1 {
			t.Fatalf("expr enter flush must directly emit FilterResultMsg, got %d", len(results2))
		}
		next, _ = m2.Update(results2[0])
		m2 = next.(Model)
		if m2.Table().TotalRows() != 2 {
			t.Fatalf("committed expr rows = %d, want 2", m2.Table().TotalRows())
		}
	})

	t.Run("esc cancels pending debounce and restores filter and scroll", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		appendSearchFixtureEntries(st)
		m := NewModel(Config{Store: st, Mode: ModeStdin, FilterDebounce: time.Hour})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m = next.(Model)

		// Move cursor up so pre-open scroll is non-follow.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
		m = next.(Model)
		origSeq := m.Table().SelectedSeq()

		next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		m = next.(Model)
		m, _ = typeString(t, m, "charge", false)
		pendingGen := m.FilterGen()
		if !m.FilterDebouncePending() {
			t.Fatal("expected pending debounce before esc")
		}

		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		m = next.(Model)
		if m.SearchOpen() || m.FilterDebouncePending() || m.ActiveSearch().Active() || m.Table().SelectedSeq() != origSeq {
			t.Fatalf("esc did not cancel debounce and restore scroll: open=%v debounce=%v active=%v seq=%d (want %d)",
				m.SearchOpen(), m.FilterDebouncePending(), m.ActiveSearch().Active(), m.Table().SelectedSeq(), origSeq)
		}
		next, lateCmd := m.Update(FilterDebounceMsg{Gen: pendingGen})
		m = next.(Model)
		if lateCmd != nil || m.ActiveSearch().Active() {
			t.Fatal("late FilterDebounceMsg after esc must be ignored")
		}
	})

	t.Run("invalid syntax keeps last valid filter and shows inline error", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		appendSearchFixtureEntries(st)
		m := NewModel(Config{Store: st, Mode: ModeStdin, FilterDebounce: time.Millisecond})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m = next.(Model)

		// Regex mode: apply valid "charge", then type invalid "(".
		next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
		m = next.(Model)
		m, _ = typeString(t, m, "charge", true)
		if m.Table().TotalRows() != 1 || m.SearchErr() != "" {
			t.Fatalf("valid regex: rows=%d err=%q", m.Table().TotalRows(), m.SearchErr())
		}
		next, badCmd := m.Update(tea.KeyPressMsg{Code: '(', Text: "("})
		m = next.(Model)
		if m.SearchErr() == "" || m.ActiveSearch().Query() != "charge" || m.Table().TotalRows() != 1 || m.FilterDebouncePending() {
			t.Fatalf("invalid regex: err=%q query=%q rows=%d debounce=%v",
				m.SearchErr(), m.ActiveSearch().Query(), m.Table().TotalRows(), m.FilterDebouncePending())
		}
		if len(collectDebounceMsgs(badCmd)) != 0 {
			t.Fatal("invalid regex must not schedule a debounce tick")
		}
	})

	t.Run("discrete toggles stay immediate and paused buffer upperSeq is respected", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		st := store.New(store.Config{MaxEntries: 100})
		appendSearchFixtureEntries(st)

		m := NewModel(Config{
			Ctx:            ctx,
			Store:          st,
			Mode:           ModeStdin,
			FilterDebounce: time.Millisecond,
		})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 16})
		m = next.(Model)

		// Discrete level toggle ('e') is immediate (no debounce).
		next, errCmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
		m = next.(Model)
		if m.FilterDebouncePending() || !m.FilterPending() {
			t.Fatalf("discrete 'e' toggle must not debounce: debounce=%v pending=%v", m.FilterDebouncePending(), m.FilterPending())
		}
		if len(collectFilterResultMsgs(errCmd)) != 1 {
			t.Fatal("discrete 'e' toggle must directly return FilterResultMsg")
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
		m = next.(Model)

		// Pause stream, append a matching entry after pause, then type a debounced search.
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeySpace})
		m = next.(Model)
		st.Append(parser.Entry{
			Level:   parser.LevelError,
			Service: "payments",
			Message: "charge failed after pause",
			Raw:     `{"msg":"charge failed after pause"}`,
		})

		next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		m = next.(Model)
		m, debCmd := typeString(t, m, "charge failed", false)
		m = runFilterCmd(t, m, debCmd)
		if m.Table().TotalRows() != 2 {
			t.Fatalf("paused debounced search must exclude post-pause entry: rows=%d, want 2", m.Table().TotalRows())
		}

		// ForceQuit / context cancel cleanly cancels pending debounce timer with no leaked goroutines.
		m, pendingCmd := typeString(t, m, "x", false)
		if !m.FilterDebouncePending() || pendingCmd == nil {
			t.Fatal("expected pending debounce cmd before cancel")
		}
		cancel()
		if msg := pendingCmd(); msg != nil {
			// Wait: pendingCmd may be a tea.BatchMsg containing textinput cursor cmd + filterDebounceCmd.
			if len(collectDebounceMsgs(pendingCmd)) != 0 {
				t.Fatalf("cancelled ctx filterDebounceCmd emitted tick: %#v", msg)
			}
		}
		next, quitCmd := m.initiateQuit()
		m = next.(Model)
		if !m.Quitting() || m.FilterDebouncePending() || m.FilterPending() || quitCmd == nil {
			t.Fatalf("initiateQuit state: quitting=%v debounce=%v pending=%v",
				m.Quitting(), m.FilterDebouncePending(), m.FilterPending())
		}
	})
}
