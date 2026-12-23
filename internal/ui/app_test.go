package ui

import (
	"context"
	"errors"
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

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
	m := NewModel(Config{
		Store:   store.New(store.Config{}),
		Mode:    ModeFiles,
		Sources: []string{"\x1b[31mapp.log\x1b[0m", "evil\x1b]0;title\x07.log"},
	})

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
	if strings.Contains(view.Content, "\x1b") || strings.Contains(view.Content, "\x07") {
		t.Fatalf("View() leaked control sequences: %q", view.Content)
	}
	if !strings.Contains(view.Content, "app.log") || !strings.Contains(view.Content, "evil.log") {
		t.Errorf("View() missing sanitized source names:\n%s", view.Content)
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
