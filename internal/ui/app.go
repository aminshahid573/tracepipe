package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/ui/components/table"
)

// DefaultBatchInterval is the default UI batching interval for live store updates.
const DefaultBatchInterval = 50 * time.Millisecond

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
	// Ctx cancels background Tea commands waiting on store, ingest, or batch
	// tick signals when the application shuts down. Defaults to
	// context.Background().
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

	// BatchInterval controls the maximum UI refresh cadence during active
	// ingestion bursts. Values <= 0 default to DefaultBatchInterval (50ms).
	BatchInterval time.Duration
}

// StoreUpdatedMsg signals that new data or counters are available in Store.
type StoreUpdatedMsg struct{}

// BatchTickMsg triggers a single coalesced UI refresh from Store for generation Gen.
type BatchTickMsg struct {
	Gen uint64
}

// IngestDoneMsg signals that the input stream reached EOF or failed with Err.
type IngestDoneMsg struct {
	Err error
}

// Model is the root Bubble Tea v2 model coordinating TracePipe's TUI.
type Model struct {
	ctx           context.Context
	store         *store.Store
	mode          SourceMode
	sources       []string
	doneCh        <-chan error
	keys          KeyMap
	width         int
	height        int
	isDark        bool
	eof           bool
	ingestErr     string
	stats         store.Stats
	table         table.Model
	batchInterval time.Duration
	batchPending  bool
	batchGen      uint64
	paused        bool
	// pausedAtSeq is the newest Seq displayed in the table when pause began
	// (0 if no live entries were present at pause time).
	pausedAtSeq uint64
	// pausedTotalIngest is Store.Stats().TotalIngested at pause time.
	// pausedNew counts all entries ingested since pausing, including ones
	// later evicted by ring-buffer count or byte limits.
	pausedTotalIngest  uint64
	pausedBeforeFollow bool
	pausedNew          uint64
	quitting           bool
}

// NewModel constructs a root Model wired to cfg.
func NewModel(cfg Config) Model {
	ctx := cfg.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	batchInterval := cfg.BatchInterval
	if batchInterval <= 0 {
		batchInterval = DefaultBatchInterval
	}

	var sources []string
	if len(cfg.Sources) > 0 {
		sources = make([]string, len(cfg.Sources))
		for i, src := range cfg.Sources {
			sources[i] = ingest.StripControl(src)
		}
	}

	m := Model{
		ctx:           ctx,
		store:         cfg.Store,
		mode:          cfg.Mode,
		sources:       sources,
		doneCh:        cfg.IngestDone,
		keys:          DefaultKeyMap(),
		isDark:        true,
		table:         table.New(true),
		batchInterval: batchInterval,
	}
	m.syncFromStore()
	return m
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
			m.batchPending = false
			m.batchGen++
			return m, tea.Quit
		}
		if m.quitting {
			return m, nil
		}
		// Note (M2.5): when search/text-input mode is active, route key events
		// to the active input before Pause so space never toggles pause while
		// typing a query.
		if key.Matches(msg, m.keys.Pause) {
			m.togglePause()
			return m, nil
		}
		if m.handleNavKey(msg) {
			m.syncFromStore()
		}

	case tea.MouseWheelMsg:
		if m.quitting {
			return m, nil
		}
		switch msg.Button {
		case tea.MouseWheelUp:
			if m.table.ScrollUp(table.DefaultWheelLines) {
				m.syncFromStore()
			}
		case tea.MouseWheelDown:
			if m.table.ScrollDown(table.DefaultWheelLines) {
				m.syncFromStore()
			}
		}

	case tea.MouseClickMsg:
		if m.quitting || msg.Button != tea.MouseLeft {
			return m, nil
		}
		lay := m.currentLayout()
		if lay.tableHeight > 0 &&
			msg.X >= 0 && msg.X < lay.width &&
			msg.Y >= lay.tableY && msg.Y < lay.tableY+lay.tableHeight {
			if m.table.ClickRow(msg.Y - lay.tableY) {
				m.syncFromStore()
			}
		}

	case tea.WindowSizeMsg:
		if m.quitting {
			return m, nil
		}
		m.width = msg.Width
		m.height = msg.Height
		m.resizeTable()
		m.syncFromStore()

	case tea.BackgroundColorMsg:
		m.isDark = msg.IsDark()
		m.table.SetDark(m.isDark)

	case StoreUpdatedMsg:
		if m.quitting || m.store == nil {
			return m, nil
		}
		// Single-flight: if a batch tick is already scheduled, coalesce into it.
		if m.batchPending {
			return m, nil
		}
		m.syncFromStore()
		m.batchPending = true
		m.batchGen++
		return m, batchTickCmd(m.ctx, m.batchInterval, m.batchGen)

	case BatchTickMsg:
		if m.quitting || !m.batchPending || msg.Gen != m.batchGen || m.store == nil {
			return m, nil
		}
		changed := m.syncFromStore()
		if changed {
			m.batchGen++
			return m, batchTickCmd(m.ctx, m.batchInterval, m.batchGen)
		}
		m.batchPending = false
		if m.eof {
			return m, nil
		}
		return m, waitStoreUpdateCmd(m.ctx, m.store.Notify())

	case IngestDoneMsg:
		if m.quitting {
			return m, nil
		}
		m.eof = true
		m.batchPending = false
		m.batchGen++
		if msg.Err != nil {
			m.ingestErr = ingest.StripControl(msg.Err.Error())
		}
		m.resizeTable()
		m.syncFromStore()
		m.updateEmptyText()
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
	v.MouseMode = tea.MouseModeCellMotion

	hasSources := m.mode == ModeFiles && len(m.sources) > 0
	hasErr := m.ingestErr != ""
	lay := m.currentLayout()

	// Compact fallback before the initial WindowSizeMsg arrives.
	if m.width <= 0 || m.height <= 0 {
		var b strings.Builder
		b.WriteString(m.plainStatusLine())
		b.WriteByte('\n')
		if hasSources {
			fmt.Fprintf(&b, "sources: %s\n", strings.Join(m.sources, ", "))
		}
		if hasErr {
			fmt.Fprintf(&b, "ingest error: %s\n", m.ingestErr)
		}
		b.WriteByte('\n')
		if m.stats.LiveEntries == 0 {
			if m.eof {
				b.WriteString("Stream ended with no log entries.\n")
			} else {
				b.WriteString("Waiting for log entries...\n")
			}
		} else if m.paused {
			fmt.Fprintf(&b, "Paused (%d entries buffered", m.stats.LiveEntries)
			if m.pausedNew > 0 {
				fmt.Fprintf(&b, ", +%d new", m.pausedNew)
			}
			b.WriteString(").\n")
		} else if m.eof {
			fmt.Fprintf(&b, "Loaded %d entries (EOF reached).\n", m.stats.LiveEntries)
		} else {
			fmt.Fprintf(&b, "Streaming (%d entries buffered)...\n", m.stats.LiveEntries)
		}
		if m.paused {
			b.WriteString("\nspace: resume  q / ctrl+c: quit")
		} else {
			b.WriteString("\nspace: pause  q / ctrl+c: quit")
		}
		v.SetContent(b.String())
		return v
	}

	ld := lipgloss.LightDark(m.isDark)
	bgBase := ld(lipgloss.Color("#FAF4ED"), lipgloss.Color("#201F26"))
	fgMoreSubtle := ld(lipgloss.Color("#797593"), lipgloss.Color("#858392"))
	destructive := ld(lipgloss.Color("#B4637A"), lipgloss.Color("#FF577D"))

	mutedStyle := lipgloss.NewStyle().
		Foreground(fgMoreSubtle).
		Background(bgBase)
	errStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(destructive).
		Background(bgBase)
	blankBgLine := lipgloss.NewStyle().
		Background(bgBase).
		Render(strings.Repeat(" ", m.width))

	sections := make([]string, 0, 5)
	lineCount := 0
	sections = append(sections, m.renderStatusBar())
	lineCount++
	if lay.showSources {
		sections = append(sections, renderSingleLine("sources: "+strings.Join(m.sources, ", "), m.width, mutedStyle))
		lineCount++
	}
	if lay.showError {
		sections = append(sections, renderSingleLine("ingest error: "+m.ingestErr, m.width, errStyle))
		lineCount++
	}
	if lay.tableHeight > 0 {
		sections = append(sections, m.table.View())
		lineCount += lay.tableHeight
	}
	if lay.showFooter {
		footerText := "j/k: move  g/G: top/bottom  ctrl+u/d: ½ page  space: pause  q: quit"
		if m.paused {
			footerText = "j/k: move  g/G: top/bottom  ctrl+u/d: ½ page  space: resume  q: quit"
		}
		sections = append(sections, renderSingleLine(footerText, m.width, mutedStyle))
		lineCount++
	}
	for lineCount < m.height {
		sections = append(sections, blankBgLine)
		lineCount++
	}

	v.SetContent(strings.Join(sections, "\n"))
	return v
}

func renderSingleLine(text string, width int, style lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	if strings.ContainsAny(text, "\r\n\t") {
		text = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(text)
	}
	if lipgloss.Width(text) > width {
		if width == 1 {
			text = "…"
		} else {
			var b strings.Builder
			w := 0
			limit := width - 1
			for _, r := range text {
				rw := lipgloss.Width(string(r))
				if w+rw > limit {
					break
				}
				b.WriteRune(r)
				w += rw
			}
			b.WriteRune('…')
			text = b.String()
		}
	}
	if w := lipgloss.Width(text); w < width {
		text += strings.Repeat(" ", width-w)
	}
	return style.Render(text)
}

func (m Model) stateLabel() string {
	if m.paused {
		return "PAUSED"
	}
	if m.eof {
		return "EOF"
	}
	return "LIVE"
}

func (m Model) statusMetrics() string {
	var b strings.Builder
	fmt.Fprintf(&b, "  mode:%s  entries:%d  total:%d  traces:%d",
		m.mode.String(), m.stats.LiveEntries, m.stats.TotalIngested, m.stats.ActiveTraces)
	if evicted := m.stats.EvictedByCount + m.stats.EvictedByBytes; evicted > 0 {
		fmt.Fprintf(&b, "  evicted:%d", evicted)
	}
	if m.stats.Dropped > 0 {
		fmt.Fprintf(&b, "  dropped:%d", m.stats.Dropped)
	}
	return b.String()
}

func (m Model) plainStatusLine() string {
	var b strings.Builder
	fmt.Fprintf(&b, "tracepipe [%s]", m.stateLabel())
	if m.paused && m.pausedNew > 0 {
		fmt.Fprintf(&b, " +%d new", m.pausedNew)
	}
	b.WriteString(m.statusMetrics())
	return b.String()
}

func (m Model) renderStatusBar() string {
	ld := lipgloss.LightDark(m.isDark)
	primary := ld(lipgloss.Color("#907AA9"), lipgloss.Color("#6B50FF"))
	onPrimary := ld(lipgloss.Color("#161219"), lipgloss.Color("#FFFAF1"))
	fgBase := ld(lipgloss.Color("#464261"), lipgloss.Color("#ECEBF0"))
	fgMoreSubtle := ld(lipgloss.Color("#797593"), lipgloss.Color("#858392"))
	bgLeastVisible := ld(lipgloss.Color("#F2E9E1"), lipgloss.Color("#2D2C36"))
	warning := ld(lipgloss.Color("#EA9D34"), lipgloss.Color("#F5EF34"))
	success := ld(lipgloss.Color("#286983"), lipgloss.Color("#00FFB2"))

	baseStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(fgBase).
		Background(bgLeastVisible)

	var stateStyle lipgloss.Style
	switch {
	case m.paused:
		stateStyle = lipgloss.NewStyle().Bold(true).Foreground(warning).Background(bgLeastVisible)
	case m.eof:
		stateStyle = lipgloss.NewStyle().Bold(true).Foreground(fgMoreSubtle).Background(bgLeastVisible)
	default:
		stateStyle = lipgloss.NewStyle().Bold(true).Foreground(success).Background(bgLeastVisible)
	}

	var b strings.Builder
	b.WriteString(baseStyle.Render("tracepipe "))
	b.WriteString(stateStyle.Render("[" + m.stateLabel() + "]"))
	if m.paused && m.pausedNew > 0 {
		badgeStyle := lipgloss.NewStyle().
			Bold(true).
			Foreground(onPrimary).
			Background(primary)
		b.WriteString(baseStyle.Render(" "))
		b.WriteString(badgeStyle.Render(fmt.Sprintf("+%d new", m.pausedNew)))
	}
	b.WriteString(baseStyle.Render(m.statusMetrics()))

	line := b.String()
	w := lipgloss.Width(line)
	if w > m.width {
		line = lipgloss.NewStyle().MaxWidth(m.width).Render(line)
		w = lipgloss.Width(line)
	}
	if w < m.width {
		line += baseStyle.Render(strings.Repeat(" ", m.width-w))
	}
	return line
}

func (m *Model) handleNavKey(msg tea.KeyPressMsg) bool {
	switch {
	case key.Matches(msg, m.keys.Down):
		return m.table.MoveDown(1)
	case key.Matches(msg, m.keys.Up):
		return m.table.MoveUp(1)
	case key.Matches(msg, m.keys.HalfPageDown):
		return m.table.HalfPageDown()
	case key.Matches(msg, m.keys.HalfPageUp):
		return m.table.HalfPageUp()
	case key.Matches(msg, m.keys.PageDown):
		return m.table.PageDown()
	case key.Matches(msg, m.keys.PageUp):
		return m.table.PageUp()
	case key.Matches(msg, m.keys.GotoTop):
		return m.table.GotoTop()
	case key.Matches(msg, m.keys.GotoBottom):
		return m.table.GotoBottom()
	default:
		return false
	}
}

func (m Model) currentLayout() screenLayout {
	hasSources := m.mode == ModeFiles && len(m.sources) > 0
	hasErr := m.ingestErr != ""
	return computeLayout(m.width, m.height, hasSources, hasErr)
}

func (m *Model) resizeTable() {
	lay := m.currentLayout()
	m.table.SetSize(lay.width, lay.tableHeight)
}

func (m *Model) togglePause() {
	if !m.paused {
		// Sync from the store first so any buffered entries up to this instant
		// are reflected before freezing the upper sequence bound and counter.
		m.syncFromStore()
		m.paused = true
		m.pausedAtSeq = m.stats.NewestSeq
		m.pausedTotalIngest = m.stats.TotalIngested
		m.pausedBeforeFollow = m.table.Follow()
		m.pausedNew = 0
		m.updateEmptyText()
		return
	}

	frozenCount := pausedRowCount(m.stats, m.pausedAtSeq)
	atFrozenBottom := frozenCount > 0 && m.table.Cursor() == frozenCount-1
	resumeFollow := m.pausedBeforeFollow || atFrozenBottom

	m.paused = false
	m.pausedAtSeq = 0
	m.pausedTotalIngest = 0
	m.pausedBeforeFollow = false
	m.pausedNew = 0

	if resumeFollow {
		m.table.GotoBottom()
	} else {
		m.table.SetFollow(false)
	}
	m.syncFromStore()
	m.updateEmptyText()
}

func (m *Model) updateEmptyText() {
	if m.paused {
		if m.pausedAtSeq > 0 && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
			m.table.SetEmptyText("Pre-pause entries evicted from buffer. Press space to resume.")
			return
		}
		if m.pausedNew > 0 {
			m.table.SetEmptyText(fmt.Sprintf("Paused (+%d new). Press space to resume.", m.pausedNew))
			return
		}
		m.table.SetEmptyText("Paused. Press space to resume.")
		return
	}
	if m.eof {
		m.table.SetEmptyText("Stream ended with no log entries.")
		return
	}
	m.table.SetEmptyText("Waiting for log entries...")
}

func pausedRowCount(st store.Stats, pausedAtSeq uint64) int {
	if st.LiveEntries <= 0 || pausedAtSeq == 0 || st.OldestSeq == 0 {
		return 0
	}
	if st.OldestSeq > pausedAtSeq {
		return 0
	}
	if pausedAtSeq >= st.NewestSeq {
		return st.LiveEntries
	}
	n := int(pausedAtSeq - st.OldestSeq + 1)
	if n < 0 {
		return 0
	}
	if n > st.LiveEntries {
		return st.LiveEntries
	}
	return n
}

func (m *Model) syncFromStore() bool {
	if m.store == nil {
		return false
	}
	prev := m.stats
	var fetchStart, windowStart, totalRows int
	st, fetched := m.store.SnapshotWindow(func(s store.Stats) (int, int) {
		totalRows = s.LiveEntries
		if m.paused {
			totalRows = pausedRowCount(s, m.pausedAtSeq)
		}
		var end int
		fetchStart, windowStart, end = m.table.FetchBounds(totalRows, s.OldestSeq)
		return fetchStart, end
	})
	m.stats = st
	if m.paused {
		// +N counts all entries ingested since pausing, including ones later
		// evicted by the ring buffer's count or byte caps.
		if st.TotalIngested >= m.pausedTotalIngest {
			m.pausedNew = st.TotalIngested - m.pausedTotalIngest
		} else {
			m.pausedNew = st.TotalIngested
		}
		m.updateEmptyText()
	} else {
		m.pausedNew = 0
	}
	m.table.ApplySnapshot(totalRows, st.OldestSeq, fetchStart, windowStart, fetched)
	return st != prev
}

// Stats returns the model's cached store statistics snapshot.
func (m Model) Stats() store.Stats { return m.stats }

// Store returns the backing store wired into the model.
func (m Model) Store() *store.Store { return m.store }

// Table returns a value copy of the table component model.
func (m Model) Table() table.Model { return m.table }

// BatchPending reports whether a single-flight batch tick is currently active.
func (m Model) BatchPending() bool { return m.batchPending }

// Paused reports whether table updates are currently paused while ingestion
// continues in the background.
func (m Model) Paused() bool { return m.paused }

// PausedNew returns the number of entries ingested since pause began,
// including entries later evicted by the ring buffer's count or byte limits.
// Returns 0 when not paused.
func (m Model) PausedNew() uint64 { return m.pausedNew }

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

func batchTickCmd(ctx context.Context, d time.Duration, gen uint64) tea.Cmd {
	if d <= 0 {
		d = DefaultBatchInterval
	}
	return func() tea.Msg {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return BatchTickMsg{Gen: gen}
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
