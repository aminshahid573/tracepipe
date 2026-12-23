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
