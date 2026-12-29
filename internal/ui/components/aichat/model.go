package aichat

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// DefaultWheelLines is the number of chat lines scrolled per mouse wheel tick.
	DefaultWheelLines = 3

	promptCharLimit          = 4096
	promptMaxContentLines    = 64 // allow scrolling multiline prompts beyond MaxHeight viewport
	promptWidthCols          = 4  // Crush-style "  > " / "::: "
	editorMinHeightSplit     = 1
	editorMaxHeightSplit     = 2 // compact 2-line max in split sidebar
	editorMinHeightFull      = 3 // Crush TextareaMinHeight
	editorMaxHeightFull      = 6
	crushSidebarWidth        = 32 // Crush right sidebar width in fullscreen
	crushSidebarMinTotalCols = 100
)

// HeaderMeta holds the precomputed status header fields rendered at the top of
// the AI sidebar.
type HeaderMeta struct {
	Configured bool
	Provider   string
	Model      string
	Locality   string // "local" or "cloud"
	Local      bool
	Redacted   bool
	Streaming  bool
	EstTokens  int
}

// ContextChip describes the active (or pinned) TracePipe view context attached
// to the AI sidebar, rendered as a rounded pill on Header Line 2.
type ContextChip struct {
	Kind      string // "waterfall", "log", "diff", "burst"
	Target    string // e.g. "22:01:51", "#76f3cc…b0", "#a1b2 vs #c3d4"
	ErrCount  uint64 // cached bucket/view error count (0 if omitted)
	WarnCount uint64 // cached bucket/view warn count (0 if omitted)
	HasCounts bool   // true when ErrCount/WarnCount should display in pill
	Pinned    bool
}

// Model is the Crush-style AI sidebar / full-screen overlay chat component.
//
// All Markdown rendering and cache maintenance run in Update / mutator methods
// (via SyncRender) so View() stays strictly O(visible lines) with zero I/O or
// heavy computation.
type Model struct {
	width      int
	height     int
	overlay    bool
	fullscreen bool
	focused    bool

	theme   theme.Theme
	styles  Styles
	timeLoc *time.Location

	header HeaderMeta
	chip   ContextChip

	engine *MarkdownEngine
	items  []*MessageItem
	// prefixSums has length len(items)+1 where prefixSums[i] is the starting
	// virtual line offset of item i (including 1 blank separator line between
	// consecutive items).
	prefixSums []int
	totalLines int

	offset int
	follow bool

	spinFrame int
	nextID    int

	input textarea.Model
}

// NewWithTheme constructs an AI chat component styled with t. It performs zero
// glamour or provider initialization.
func NewWithTheme(t theme.Theme) Model {
	ta := textarea.New()
	ta.Placeholder = "Ask about logs or traces..."
	ta.ShowLineNumbers = false
	ta.EndOfBufferCharacter = ' '
	ta.CharLimit = promptCharLimit
	ta.SetVirtualCursor(false)
	ta.DynamicHeight = true
	ta.MinHeight = editorMinHeightSplit
	ta.MaxHeight = editorMaxHeightSplit
	ta.MaxContentHeight = promptMaxContentLines
	ta.SetHeight(editorMinHeightSplit)
	// Bare enter submits in AI chat; shift+enter, alt+enter, ctrl+j insert newlines.
	ta.KeyMap.InsertNewline = key.NewBinding(
		key.WithKeys("shift+enter", "alt+enter", "ctrl+j"),
		key.WithHelp("shift+enter", "newline"),
	)
	ta.KeyMap.LineStart = key.NewBinding(
		key.WithKeys("home", "ctrl+a"),
		key.WithHelp("home", "line start"),
	)
	ta.KeyMap.SelectAll = key.NewBinding(
		key.WithKeys("ctrl+shift+a"),
		key.WithHelp("ctrl+shift+a", "select all"),
	)

	m := Model{
		theme:   t,
		styles:  StylesFromTheme(t),
		timeLoc: time.Local,
		engine:  NewMarkdownEngine(),
		follow:  true,
		input:   ta,
	}
	m.applyInputStyles()
	return m
}

func (m *Model) applyInputStyles() {
	st := m.styles
	m.input.SetStyles(st.Input)
	m.input.SetPromptFunc(promptWidthCols, func(info textarea.PromptInfo) string {
		if info.LineNumber == 0 {
			if info.Focused {
				return st.PromptIconFocused.Render("  > ")
			}
			return st.PromptIconBlurred.Render("  > ")
		}
		if info.Focused {
			return st.PromptContFocused.Render("::: ")
		}
		return st.PromptContBlurred.Render("::: ")
	})
}

// SetTimeZone configures the time zone used for Crush-style response footer
// timestamps in fullscreen view.
func (m *Model) SetTimeZone(loc *time.Location) {
	if loc == nil {
		loc = time.Local
	}
	if m.timeLoc == loc {
		return
	}
	m.timeLoc = loc
	for _, it := range m.items {
		if it.Kind == KindAssistant {
			it.version++
		}
	}
	m.SyncRender()
}

// SetTheme updates cached styles and marks items to re-render lazily on the
// next SyncRender call.
func (m *Model) SetTheme(t theme.Theme) {
	m.theme = t
	m.styles = StylesFromTheme(t)
	m.applyInputStyles()
	m.syncInputGeometry()
	m.SyncRender()
}

// SetSize updates the component outer dimensions and refreshes cached wraps.
func (m *Model) SetSize(width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	if m.width == width && m.height == height {
		return
	}
	m.width = width
	m.height = height
	m.syncInputGeometry()
	m.SyncRender()
}

// SetOverlay records whether the component is rendering as a full-workspace
// overlay (width < 110 or user-toggled fullscreen) rather than a right-side
// split column.
func (m *Model) SetOverlay(overlay bool) {
	if m.overlay == overlay {
		return
	}
	m.overlay = overlay
	m.syncInputGeometry()
	m.SyncRender()
}

// Overlay reports whether the component is in full-workspace overlay mode.
func (m Model) Overlay() bool { return m.overlay }

// SetFullscreen records whether the user explicitly toggled fullscreen AI mode.
func (m *Model) SetFullscreen(fullscreen bool) {
	if m.fullscreen == fullscreen {
		return
	}
	m.fullscreen = fullscreen
	m.syncInputGeometry()
	m.SyncRender()
}

// Fullscreen reports whether user-toggled fullscreen AI mode is active.
func (m Model) Fullscreen() bool { return m.fullscreen }

// ShowingCrushSidebar reports whether the wide fullscreen Crush-style right
// sidebar is active alongside the chat column.
func (m Model) ShowingCrushSidebar() bool {
	return m.computeLayout().crushSidebar
}

// SetFocused focuses or blurs the chat prompt input.
func (m *Model) SetFocused(focused bool) tea.Cmd {
	m.focused = focused
	if focused {
		return m.input.Focus()
	}
	m.input.Blur()
	return nil
}

// Focused reports whether the chat sidebar currently owns keyboard focus.
func (m Model) Focused() bool { return m.focused }

// SetHeader updates the header provider/model/locality/redaction/token metadata.
func (m *Model) SetHeader(meta HeaderMeta) {
	m.header = meta
	m.updatePlaceholder()
}

// Header returns the current header metadata.
func (m Model) Header() HeaderMeta { return m.header }

// SetContextChip updates the active context chip display and placeholder.
func (m *Model) SetContextChip(chip ContextChip) {
	m.chip = chip
	m.updatePlaceholder()
}

func (m *Model) updatePlaceholder() {
	if !m.header.Configured {
		m.input.Placeholder = "Press enter or ctrl+o to set up..."
		return
	}
	switch m.chip.Kind {
	case "burst":
		m.input.Placeholder = "Ask about this burst..."
	case "waterfall":
		m.input.Placeholder = "Ask about this waterfall..."
	case "diff":
		m.input.Placeholder = "Ask about this diff..."
	default:
		m.input.Placeholder = "Ask about logs or traces..."
	}
}

// ContextChip returns the active context chip.
func (m Model) ContextChip() ContextChip { return m.chip }

// InputValue returns the current prompt input value.
func (m Model) InputValue() string { return m.input.Value() }

// InputHeight returns the current visible height (in rows) of the multiline
// prompt textarea.
func (m Model) InputHeight() int { return m.input.Height() }

// InputLineCount returns the number of logical lines in the prompt textarea.
func (m Model) InputLineCount() int { return m.input.LineCount() }

// SetInputValue sets the prompt input text and moves the cursor to the end.
func (m *Model) SetInputValue(val string) {
	prevH := m.input.Height()
	m.input.SetValue(val)
	m.input.MoveToEnd()
	m.syncInputGeometry()
	if m.input.Height() != prevH {
		m.SyncRender()
	}
}

// ClearInput resets the prompt input to empty and restores minimum height.
func (m *Model) ClearInput() {
	prevH := m.input.Height()
	m.input.Reset()
	m.syncInputGeometry()
	if m.input.Height() != prevH {
		m.SyncRender()
	}
}

// UpdateInput forwards a Bubble Tea message (KeyPressMsg or PasteMsg) to the
// multiline prompt textarea and refreshes viewport bounds if its dynamic height
// changed.
func (m *Model) UpdateInput(msg tea.Msg) tea.Cmd {
	prevH := m.input.Height()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	if m.input.Height() != prevH {
		m.SyncRender()
	}
	return cmd
}

func (m *Model) syncInputGeometry() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	crushSide := (m.overlay || m.fullscreen) && m.width >= crushSidebarMinTotalCols && m.height >= 10

	var contentW int
	if crushSide {
		leftW := m.width - crushSidebarWidth - 1
		padX := 0
		if leftW >= 16 {
			padX = 1
		}
		contentW = leftW - 2*padX
	} else {
		innerW := m.width
		if !m.overlay && m.width >= 8 {
			innerW = m.width - 1
		}
		padX := 0
		if innerW >= 16 {
			padX = 1
		}
		contentW = innerW - 2*padX
	}
	if contentW < promptWidthCols+2 {
		contentW = promptWidthCols + 2
	}

	minH := editorMinHeightSplit
	maxH := editorMaxHeightSplit
	if m.overlay || m.fullscreen {
		maxH = editorMaxHeightFull
		if crushSide && m.height >= 16 {
			minH = editorMinHeightFull
		}
	}
	// Reserve enough rows for chrome + at least 3 visible chat lines.
	chromeReserve := 5
	if crushSide {
		chromeReserve = 4
	}
	if avail := m.height - chromeReserve; avail < maxH {
		maxH = avail
	}
	if maxH < 1 {
		maxH = 1
	}
	if minH > maxH {
		minH = maxH
	}

	m.input.MinHeight = minH
	m.input.MaxHeight = maxH
	m.input.SetWidth(contentW)
	// Clamp or grow current height into [minH, maxH] without losing text.
	curH := m.input.Height()
	if curH < minH {
		m.input.SetHeight(minH)
	} else if curH > maxH {
		m.input.SetHeight(maxH)
	} else if m.input.Value() == "" {
		m.input.SetHeight(minH)
	}
}

// EngineInitialized reports whether the lazy glamour renderer has been created.
func (m Model) EngineInitialized() bool {
	return m.engine != nil && m.engine.Initialized()
}

// EngineRenderCalls returns total glamour.Render calls performed so far.
func (m Model) EngineRenderCalls() int {
	if m.engine == nil {
		return 0
	}
	return m.engine.RenderCalls()
}

// Items returns the current slice of chat timeline items.
func (m Model) Items() []*MessageItem { return m.items }

// TotalLines returns the total virtualized rendered line count across all items.
func (m Model) TotalLines() int { return m.totalLines }

// Offset returns the current top visible line offset of the virtualized list.
func (m Model) Offset() int { return m.offset }

// Follow reports whether the chat viewport auto-scrolls to the bottom as
// streaming tokens arrive.
func (m Model) Follow() bool { return m.follow }

// HasSpinning reports whether any item currently animates on the single clock.
func (m Model) HasSpinning() bool {
	for _, it := range m.items {
		if it.Spinning() {
			return true
		}
	}
	return false
}

// AdvanceSpinner advances the single shared animation clock by one frame and
// refreshes only currently spinning items.
func (m *Model) AdvanceSpinner() bool {
	if !m.HasSpinning() {
		return false
	}
	m.spinFrame++
	m.SyncRender()
	return true
}

// AppendUser appends a user prompt item and scrolls to bottom.
func (m *Model) AppendUser(text string) *MessageItem {
	m.nextID++
	it := &MessageItem{
		ID:      fmt.Sprintf("user-%d", m.nextID),
		Kind:    KindUser,
		Content: text,
		version: 1,
	}
	m.items = append(m.items, it)
	m.follow = true
	m.SyncRender()
	return it
}

// BeginAssistant appends an empty streaming assistant item using the current
// header provider/model metadata and current wall-clock start time.
func (m *Model) BeginAssistant() *MessageItem {
	return m.BeginAssistantWithMeta(providerDisplayName(m.header.Provider), m.header.Model, time.Now())
}

// BeginAssistantWithMeta appends an empty streaming assistant item with
// explicit provider display name, model name, and start time.
func (m *Model) BeginAssistantWithMeta(providerName, modelName string, startedAt time.Time) *MessageItem {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	m.nextID++
	it := &MessageItem{
		ID:           fmt.Sprintf("assistant-%d", m.nextID),
		Kind:         KindAssistant,
		Streaming:    true,
		ModelName:    modelName,
		ProviderName: providerName,
		StartedAt:    startedAt,
		version:      1,
	}
	m.items = append(m.items, it)
	m.follow = true
	m.SyncRender()
	return it
}

// BeginAssistantThinking marks the active streaming assistant item as actively
// streaming reasoning/thinking tokens.
func (m *Model) BeginAssistantThinking() {
	it := m.activeAssistantItem()
	if it == nil {
		it = m.BeginAssistant()
	}
	if !it.ThinkingActive {
		it.ThinkingActive = true
		if it.ThinkingStartedAt.IsZero() {
			it.ThinkingStartedAt = time.Now()
		}
		it.version++
		m.SyncRender()
	}
}

// AppendAssistantThinking appends streamed reasoning/thinking text to the
// active streaming assistant item.
func (m *Model) AppendAssistantThinking(delta string) {
	if delta == "" {
		return
	}
	it := m.activeAssistantItem()
	if it == nil {
		it = m.BeginAssistant()
	}
	if !it.ThinkingActive {
		it.ThinkingActive = true
		if it.ThinkingStartedAt.IsZero() {
			it.ThinkingStartedAt = time.Now()
		}
	}
	it.Thinking += delta
	it.version++
	m.SyncRender()
}

// FinishAssistantThinking concludes the active thinking block and records its
// elapsed reasoning duration for Crush's "Thought for <duration>" footer.
func (m *Model) FinishAssistantThinking() {
	it := m.activeAssistantItem()
	if it == nil || !it.ThinkingActive {
		return
	}
	it.ThinkingActive = false
	if !it.ThinkingStartedAt.IsZero() && it.ThinkingDuration == 0 {
		it.ThinkingDuration = time.Since(it.ThinkingStartedAt)
	}
	it.version++
	m.SyncRender()
}

// AppendAssistantDelta appends streamed text delta to the active streaming
// assistant item and incrementally updates its stable-prefix Markdown cache.
func (m *Model) AppendAssistantDelta(delta string) {
	if delta == "" {
		return
	}
	it := m.activeAssistantItem()
	if it == nil {
		it = m.BeginAssistant()
	}
	if it.ThinkingActive {
		it.ThinkingActive = false
		if !it.ThinkingStartedAt.IsZero() && it.ThinkingDuration == 0 {
			it.ThinkingDuration = time.Since(it.ThinkingStartedAt)
		}
	}
	it.Content += delta
	it.version++
	m.SyncRender()
}

// FinishAssistant marks the active streaming assistant item complete,
// optionally setting a compact redacted error card (with raw provider details
// redacted, control-stripped, and hidden until expanded).
func (m *Model) FinishAssistant(finalText, rawErr string) {
	m.FinishAssistantAt(finalText, rawErr, time.Now())
}

// FinishAssistantAt marks the active streaming assistant item complete at an
// explicit completion timestamp (used for deterministic response time/clock
// footer tests).
func (m *Model) FinishAssistantAt(finalText, rawErr string, completedAt time.Time) {
	if completedAt.IsZero() {
		completedAt = time.Now()
	}
	it := m.activeAssistantItem()
	if it == nil {
		if finalText == "" && strings.TrimSpace(rawErr) == "" {
			return
		}
		it = m.BeginAssistant()
	}
	// If a mid-turn pill opened a fresh continuation placeholder that never
	// received any text, thinking, or error, drop the empty placeholder and
	// restore the completion footer on the preceding commentary segment.
	if it.isContinuation && strings.TrimSpace(it.Content) == "" && strings.TrimSpace(it.Thinking) == "" && strings.TrimSpace(rawErr) == "" {
		m.removeItem(it)
		for i := len(m.items) - 1; i >= 0; i-- {
			prev := m.items[i]
			if prev.Kind == KindUser {
				break
			}
			if prev.Kind == KindAssistant && (strings.TrimSpace(prev.Content) != "" || strings.TrimSpace(prev.Thinking) != "") {
				prev.SuppressFooter = false
				prev.CompletedAt = completedAt
				if !prev.StartedAt.IsZero() {
					if d := completedAt.Sub(prev.StartedAt); d >= 0 {
						prev.Duration = d
					}
				}
				if prev.ModelName == "" {
					prev.ModelName = m.header.Model
				}
				if prev.ProviderName == "" {
					prev.ProviderName = providerDisplayName(m.header.Provider)
				}
				prev.version++
				break
			}
		}
		m.SyncRender()
		return
	}
	if !it.isContinuation && it.Content == "" && finalText != "" {
		it.Content = finalText
	}
	if it.ThinkingActive {
		it.ThinkingActive = false
		if !it.ThinkingStartedAt.IsZero() && it.ThinkingDuration == 0 {
			it.ThinkingDuration = completedAt.Sub(it.ThinkingStartedAt)
		}
	}
	it.Streaming = false
	it.SuppressFooter = false
	it.CompletedAt = completedAt
	if !it.StartedAt.IsZero() {
		if d := completedAt.Sub(it.StartedAt); d >= 0 {
			it.Duration = d
		}
	}
	if it.ModelName == "" {
		it.ModelName = m.header.Model
	}
	if it.ProviderName == "" {
		it.ProviderName = providerDisplayName(m.header.Provider)
	}
	if strings.TrimSpace(rawErr) != "" {
		summary, detail := SummarizeError(rawErr, m.theme.IsASCII())
		it.ErrText = summary
		it.ErrDetail = detail
		it.ErrExpanded = false
	} else {
		it.ErrText = ""
		it.ErrDetail = ""
		it.ErrExpanded = false
	}
	it.version++
	m.SyncRender()
}

// CancelAssistant stops the active streaming assistant item and marks the
// partial answer with the cancelled marker (`… cancelled` / `... cancelled`).
func (m *Model) CancelAssistant() {
	it := m.activeAssistantItem()
	if it == nil {
		return
	}
	it.Streaming = false
	it.ThinkingActive = false
	it.Cancelled = true
	it.CompletedAt = time.Now()
	if !it.StartedAt.IsZero() {
		if d := it.CompletedAt.Sub(it.StartedAt); d >= 0 {
			it.Duration = d
		}
	}
	it.version++
	m.SyncRender()
}

// ToggleLatestErrorDetails expands or collapses the most recent assistant
// error card's redacted detail block, reporting whether an error card was toggled.
func (m *Model) ToggleLatestErrorDetails() bool {
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].HasExpandableError() {
			m.items[i].ToggleExpanded()
			m.SyncRender()
			return true
		}
	}
	return false
}

// ToggleLatestExpandable expands or collapses the most recent expandable
// assistant error card or thinking block.
func (m *Model) ToggleLatestExpandable() bool {
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].HasExpandableError() || m.items[i].HasExpandableThinking() {
			m.items[i].ToggleExpanded()
			m.SyncRender()
			return true
		}
	}
	return false
}

func providerDisplayName(raw string) string {
	if spec, ok := ai.LookupProvider(raw); ok {
		return spec.DisplayName
	}
	return strings.TrimSpace(raw)
}

// AppendToolBadge appends a compact tool-call pill.
func (m *Model) AppendToolBadge(name, args string, running bool) *MessageItem {
	return m.AppendToolBadgeWithID("", name, args, "", running)
}

// AppendToolBadgeWithMeta appends a compact tool-call pill with an optional
// right-side metadata summary (e.g. "11 logs").
func (m *Model) AppendToolBadgeWithMeta(name, args, meta string, running bool) *MessageItem {
	return m.AppendToolBadgeWithID("", name, args, meta, running)
}

// AppendToolBadgeWithID appends a compact tool-call pill using an explicit
// tool call ID (falling back to an auto-generated ID when empty), maintaining
// strict chronological placement relative to streaming assistant commentary.
func (m *Model) AppendToolBadgeWithID(id, name, args, meta string, running bool) *MessageItem {
	m.nextID++
	if strings.TrimSpace(id) == "" {
		id = fmt.Sprintf("tool-%d", m.nextID)
	}
	it := &MessageItem{
		ID:       id,
		Kind:     KindTool,
		ToolName: name,
		ToolArgs: args,
		ToolMeta: meta,
		Running:  running,
		version:  1,
	}
	m.insertChronologicalPill(it)
	m.SyncRender()
	return it
}

// UpdateToolBadge marks an existing tool pill completed or failed with
// optional expandable detail text.
func (m *Model) UpdateToolBadge(id string, failed bool, detail string) {
	m.UpdateToolBadgeWithMeta(id, failed, "", detail)
}

// UpdateToolBadgeWithMeta updates an existing tool pill's completion state,
// inline meta label (e.g. "11 logs"), and expandable detail text.
func (m *Model) UpdateToolBadgeWithMeta(id string, failed bool, meta, detail string) {
	for i := len(m.items) - 1; i >= 0; i-- {
		it := m.items[i]
		if it.Kind == KindTool && it.ID == id {
			it.Running = false
			it.Failed = failed
			if meta != "" {
				it.ToolMeta = meta
			}
			it.Content = detail
			it.version++
			m.SyncRender()
			return
		}
	}
}

// AppendActionPill appends a compact UI action pill (e.g.
// "opened waterfall #76f3cc…b0").
func (m *Model) AppendActionPill(text string) *MessageItem {
	return m.AppendActionPillWithKind("", text)
}

// AppendActionPillWithKind appends a compact UI action pill tagged with its
// whitelisted action kind, placed chronologically relative to streaming
// assistant commentary.
func (m *Model) AppendActionPillWithKind(kind, text string) *MessageItem {
	m.nextID++
	it := &MessageItem{
		ID:         fmt.Sprintf("action-%d", m.nextID),
		Kind:       KindAction,
		ActionKind: kind,
		ActionText: text,
		version:    1,
	}
	m.insertChronologicalPill(it)
	m.SyncRender()
	return it
}

// MarkActionUndone marks an existing UI action pill as undone after the user
// steps back with esc.
func (m *Model) MarkActionUndone(id string) bool {
	if id == "" {
		return false
	}
	for i := len(m.items) - 1; i >= 0; i-- {
		it := m.items[i]
		if it.Kind == KindAction && it.ID == id {
			if !it.ActionUndone {
				it.ActionUndone = true
				it.version++
				m.SyncRender()
			}
			return true
		}
	}
	return false
}

// insertChronologicalPill inserts a tool or action pill in exact chronological
// order relative to an active streaming assistant turn:
//   - If the active streaming assistant item is still empty, insert the pill
//     directly before that empty placeholder so subsequent text streams below.
//   - If the active streaming assistant item already has commentary/thinking,
//     finalize that commentary segment (suppressing its premature footer),
//     append the pill after it, and begin a new active streaming assistant
//     placeholder beneath the pill so follow-up text renders below the pill.
//   - If no assistant stream is active, append the pill at the end.
func (m *Model) insertChronologicalPill(it *MessageItem) {
	active := m.activeAssistantItem()
	if active == nil {
		m.items = append(m.items, it)
		return
	}

	isEmpty := strings.TrimSpace(active.Content) == "" && strings.TrimSpace(active.Thinking) == ""
	if isEmpty {
		idx := m.indexOfItem(active)
		if idx >= 0 {
			m.items = append(m.items, nil)
			copy(m.items[idx+1:], m.items[idx:])
			m.items[idx] = it
			return
		}
		m.items = append(m.items, it)
		return
	}

	// Finalize commentary segment before inserting the pill and start a new
	// streaming assistant continuation below the pill.
	if active.ThinkingActive {
		active.ThinkingActive = false
		if !active.ThinkingStartedAt.IsZero() && active.ThinkingDuration == 0 {
			active.ThinkingDuration = time.Since(active.ThinkingStartedAt)
		}
	}
	active.Streaming = false
	active.SuppressFooter = true
	active.version++

	m.items = append(m.items, it)

	m.nextID++
	startedAt := active.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	cont := &MessageItem{
		ID:             fmt.Sprintf("assistant-%d", m.nextID),
		Kind:           KindAssistant,
		Streaming:      true,
		ModelName:      active.ModelName,
		ProviderName:   active.ProviderName,
		StartedAt:      startedAt,
		isContinuation: true,
		version:        1,
	}
	m.items = append(m.items, cont)
}

func (m *Model) indexOfItem(target *MessageItem) int {
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i] == target {
			return i
		}
	}
	return -1
}

func (m *Model) removeItem(target *MessageItem) {
	idx := m.indexOfItem(target)
	if idx < 0 {
		return
	}
	m.items = append(m.items[:idx], m.items[idx+1:]...)
}

// ClearMessages clears the conversation history.
func (m *Model) ClearMessages() {
	m.items = nil
	m.prefixSums = nil
	m.totalLines = 0
	m.offset = 0
	m.follow = true
}

func (m *Model) activeAssistantItem() *MessageItem {
	for i := len(m.items) - 1; i >= 0; i-- {
		if m.items[i].Kind == KindAssistant && m.items[i].Streaming {
			return m.items[i]
		}
	}
	return nil
}

// ScrollUp scrolls the virtualized message list upward by n lines and disables
// auto-follow.
func (m *Model) ScrollUp(n int) {
	if n <= 0 {
		return
	}
	m.follow = false
	m.offset -= n
	if m.offset < 0 {
		m.offset = 0
	}
}

// ScrollDown scrolls the virtualized message list downward by n lines,
// re-enabling auto-follow when reaching the bottom.
func (m *Model) ScrollDown(n int) {
	if n <= 0 {
		return
	}
	maxOff := m.maxOffset()
	m.offset += n
	if m.offset >= maxOff {
		m.offset = maxOff
		m.follow = true
	}
}

// PageUp scrolls up by one viewport page.
func (m *Model) PageUp() {
	lay := m.computeLayout()
	step := lay.bodyH - 1
	if step < 1 {
		step = 1
	}
	m.ScrollUp(step)
}

// PageDown scrolls down by one viewport page.
func (m *Model) PageDown() {
	lay := m.computeLayout()
	step := lay.bodyH - 1
	if step < 1 {
		step = 1
	}
	m.ScrollDown(step)
}

// HalfPageUp scrolls up by half a viewport page.
func (m *Model) HalfPageUp() {
	lay := m.computeLayout()
	step := lay.bodyH / 2
	if step < 1 {
		step = 1
	}
	m.ScrollUp(step)
}

// HalfPageDown scrolls down by half a viewport page.
func (m *Model) HalfPageDown() {
	lay := m.computeLayout()
	step := lay.bodyH / 2
	if step < 1 {
		step = 1
	}
	m.ScrollDown(step)
}

// SyncRender refreshes cached rendered lines for any modified items and
// recalculates virtualized line prefix sums. Called strictly from Update/mutators,
// never from View().
func (m *Model) SyncRender() {
	lay := m.computeLayout()
	contentW := lay.bodyW
	if contentW <= 0 || len(m.items) == 0 {
		m.prefixSums = nil
		m.totalLines = 0
		m.offset = 0
		return
	}

	renderW := contentW
	m.syncItemsAtWidth(renderW)
	if m.totalLines > lay.bodyH && contentW >= 6 {
		renderW = contentW - 1
		m.syncItemsAtWidth(renderW)
	}

	maxOff := m.maxOffset()
	if m.follow {
		m.offset = maxOff
	} else if m.offset > maxOff {
		m.offset = maxOff
	}
	if m.offset < 0 {
		m.offset = 0
	}
}

func (m *Model) syncItemsAtWidth(renderW int) {
	if cap(m.prefixSums) < len(m.items)+1 {
		m.prefixSums = make([]int, len(m.items)+1)
	} else {
		m.prefixSums = m.prefixSums[:len(m.items)+1]
	}
	total := 0
	fullFooter := m.overlay || m.fullscreen
	for i, it := range m.items {
		if i > 0 {
			total++ // 1-line spacer between items
		}
		m.prefixSums[i] = total
		it.SyncRender(renderW, fullFooter, m.timeLoc, m.theme, m.styles, m.engine, m.spinFrame)
		total += len(it.cachedLines)
	}
	m.prefixSums[len(m.items)] = total
	m.totalLines = total
}

func (m Model) maxOffset() int {
	lay := m.computeLayout()
	if m.totalLines <= lay.bodyH || lay.bodyH <= 0 {
		return 0
	}
	return m.totalLines - lay.bodyH
}
