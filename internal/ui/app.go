package ui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
)

// SourceMode identifies where log entries are ingested from.
type SourceMode uint8

const (
	// ModeStdin reads log lines from piped standard input.
	ModeStdin SourceMode = iota
	// ModeFiles reads and merges log entries from one or more files to EOF.
	ModeFiles
)

// String returns a human-readable label for m.
func (m SourceMode) String() string {
	switch m {
	case ModeFiles:
		return "files"
	default:
		return "stdin"
	}
}

// Config configures the root Bubble Tea model.
type Config struct {
	// Ctx cancels background Tea commands waiting on store or ingest signals
	// when the application shuts down. Defaults to context.Background().
	Ctx context.Context

	// Store provides log entries and stats snapshots.
	Store *store.Store

	// Mode indicates whether ingestion is reading from stdin or files.
	Mode SourceMode

	// Sources lists input file paths in file mode (untrusted; sanitized on init).
	Sources []string

	// IngestDone optionally receives one error (or nil on clean EOF) when the
	// ingestion goroutine finishes.
	IngestDone <-chan error
}

// StoreUpdatedMsg signals that new data or counters are available in Store.
type StoreUpdatedMsg struct{}

// IngestDoneMsg signals that the input stream reached EOF or failed with Err.
type IngestDoneMsg struct {
	Err error
}

// Model is the root Bubble Tea v2 model coordinating TracePipe's TUI.
type Model struct {
	ctx       context.Context
	store     *store.Store
	mode      SourceMode
	sources   []string
	doneCh    <-chan error
	keys      KeyMap
	width     int
	height    int
	isDark    bool
	eof       bool
	ingestErr string
	stats     store.Stats
	quitting  bool
}

// NewModel constructs a root Model wired to cfg.
func NewModel(cfg Config) Model {
	ctx := cfg.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	var sources []string
	if len(cfg.Sources) > 0 {
		sources = make([]string, len(cfg.Sources))
		for i, src := range cfg.Sources {
			sources[i] = ingest.StripControl(src)
		}
	}

	var stats store.Stats
	if cfg.Store != nil {
		stats = cfg.Store.Stats()
	}

	return Model{
		ctx:     ctx,
		store:   cfg.Store,
		mode:    cfg.Mode,
		sources: sources,
		doneCh:  cfg.IngestDone,
		keys:    DefaultKeyMap(),
		isDark:  true,
		stats:   stats,
	}
}

// Init implements tea.Model. It queries the terminal background color once and
// starts listening for store notifications and ingestion completion.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor}
	if m.store != nil {
		cmds = append(cmds, waitStoreUpdateCmd(m.ctx, m.store.Notify()))
	}
	if m.doneCh != nil {
		cmds = append(cmds, waitIngestDoneCmd(m.ctx, m.doneCh))
	}
	return tea.Batch(cmds...)
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		if key.Matches(msg, m.keys.Quit) {
			m.quitting = true
			return m, tea.Quit
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

	case tea.BackgroundColorMsg:
		m.isDark = msg.IsDark()

	case StoreUpdatedMsg:
		if m.store != nil {
			m.stats = m.store.Stats()
			return m, waitStoreUpdateCmd(m.ctx, m.store.Notify())
		}

	case IngestDoneMsg:
		m.eof = true
		if m.store != nil {
			m.stats = m.store.Stats()
		}
		if msg.Err != nil {
			m.ingestErr = ingest.StripControl(msg.Err.Error())
		}
	}

	return m, nil
}

// View implements tea.Model. It performs no I/O or heavy computation and renders
// solely from cached model state.
func (m Model) View() tea.View {
	v := tea.NewView("")
	v.AltScreen = true

	if m.quitting {
		return v
	}

	state := "LIVE"
	if m.eof {
		state = "EOF"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "tracepipe [%s]  mode:%s  entries:%d  total:%d  traces:%d",
		state, m.mode.String(), m.stats.LiveEntries, m.stats.TotalIngested, m.stats.ActiveTraces)
	if evicted := m.stats.EvictedByCount + m.stats.EvictedByBytes; evicted > 0 {
		fmt.Fprintf(&b, "  evicted:%d", evicted)
	}
	if m.stats.Dropped > 0 {
		fmt.Fprintf(&b, "  dropped:%d", m.stats.Dropped)
	}
	b.WriteByte('\n')

	if m.mode == ModeFiles && len(m.sources) > 0 {
		fmt.Fprintf(&b, "sources: %s\n", strings.Join(m.sources, ", "))
	}

	if m.ingestErr != "" {
		fmt.Fprintf(&b, "ingest error: %s\n", m.ingestErr)
	}

	b.WriteByte('\n')
	if m.stats.LiveEntries == 0 {
		if m.eof {
			b.WriteString("Stream ended with no log entries.\n")
		} else {
			b.WriteString("Waiting for log entries...\n")
		}
	} else if m.eof {
		fmt.Fprintf(&b, "Loaded %d entries (EOF reached).\n", m.stats.LiveEntries)
	} else {
		fmt.Fprintf(&b, "Streaming (%d entries buffered)...\n", m.stats.LiveEntries)
	}

	b.WriteString("\nq / ctrl+c: quit")

	v.SetContent(b.String())
	return v
}

// Stats returns the model's cached store statistics snapshot.
func (m Model) Stats() store.Stats { return m.stats }

// Store returns the backing store wired into the model.
func (m Model) Store() *store.Store { return m.store }

// EOF reports whether the input stream has reached EOF or terminated.
func (m Model) EOF() bool { return m.eof }

// IngestErr returns the sanitized ingestion error string, if any.
func (m Model) IngestErr() string { return m.ingestErr }

// IsDark reports whether the terminal background is dark.
func (m Model) IsDark() bool { return m.isDark }

// Width returns the last reported terminal width.
func (m Model) Width() int { return m.width }

// Height returns the last reported terminal height.
func (m Model) Height() int { return m.height }

// Quitting reports whether the model has initiated a quit.
func (m Model) Quitting() bool { return m.quitting }

func waitStoreUpdateCmd(ctx context.Context, notify <-chan struct{}) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-notify:
			if !ok {
				return nil
			}
			return StoreUpdatedMsg{}
		}
	}
}

func waitIngestDoneCmd(ctx context.Context, done <-chan error) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case err, ok := <-done:
			if !ok {
				return IngestDoneMsg{}
			}
			return IngestDoneMsg{Err: err}
		}
	}
}
