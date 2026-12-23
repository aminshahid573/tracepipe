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
