package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/aichat"
	"github.com/aminshahid573/tracepipe/internal/ui/components/diff"
	"github.com/aminshahid573/tracepipe/internal/ui/components/inspector"
	"github.com/aminshahid573/tracepipe/internal/ui/components/sparkline"
	"github.com/aminshahid573/tracepipe/internal/ui/components/table"
	"github.com/aminshahid573/tracepipe/internal/ui/components/waterfall"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

// DefaultBatchInterval is the default UI batching interval for live store updates.
const DefaultBatchInterval = 50 * time.Millisecond

// DefaultSparklineInterval is the default decay tick cadence for the 60-second
// header sparkline while live/paused streams are idle.
const DefaultSparklineInterval = time.Second

// DefaultFilterDebounce is the default debounce window for coalescing rapid
// text-input-driven live filter scans (plain search, regex search, and filter
// expressions).
const DefaultFilterDebounce = 60 * time.Millisecond

const (
	filterScanChunkSize = 4096
	maxSearchChipWidth  = 24
	maxSearchCharLimit  = 256

	sparklineMinWidth    = 70
	sparklineMedWidth    = 100
	sparklineWideWidth   = 140
	sparklineCompactBars = 10
	sparklineMedBars     = 15
	sparklineWideBars    = 20
)

// SourceMode identifies where log entries are ingested from.
type SourceMode uint8

const (
	// ModeStdin reads log lines from piped standard input.
	ModeStdin SourceMode = iota
	// ModeFiles reads and merges log entries from one or more files to EOF.
	ModeFiles
	// ModeDemo streams synthetic mixed-service logs from the built-in demo generator.
	ModeDemo
)

// String returns a human-readable label for m.
func (m SourceMode) String() string {
	switch m {
	case ModeFiles:
		return "files"
	case ModeDemo:
		return "demo"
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

	// SparklineInterval controls the idle decay refresh cadence for the 60 s
	// header sparkline. Values <= 0 default to DefaultSparklineInterval (1s).
	SparklineInterval time.Duration

	// NoticeDuration controls how long transient copy notices stay visible in
	// the footer before auto-dismissing. Values <= 0 default to
	// DefaultNoticeDuration (3s).
	NoticeDuration time.Duration

	// FilterDebounce controls the debounce window for text-input-driven live
	// filter scans (plain search, regex search, and filter expressions).
	// Values <= 0 default to DefaultFilterDebounce (60ms).
	FilterDebounce time.Duration

	// Now returns the current wall-clock time used for default export
	// filenames. When nil, time.Now is used.
	Now func() time.Time

	// Theme optionally pins an explicit theme (for example theme.NoColor() or
	// a named built-in palette). When nil, NewModel respects NO_COLOR and
	// otherwise tracks light/dark terminal background changes automatically.
	Theme *theme.Theme

	// ASCII enables pure-ASCII icon and border fallback across all chrome,
	// components, and overlays. It is orthogonal to color / NO_COLOR mode.
	ASCII bool

	// ConfigPath overrides the destination config.toml path for persistence
	// (primarily used by CLI wiring and tests). When empty, saves resolve
	// config.DefaultPath() inside the async save tea.Cmd.
	ConfigPath string

	// SavedTheme records the canonical theme ID persisted in config.toml so
	// committing other Preferences preserves it even when --theme overrides
	// the active theme for a single run.
	SavedTheme string

	// ContextRadius sets the initial ±N line radius for context view. Values
	// outside [1, 25] fall back to config.DefaultContextRadius (5).
	ContextRadius int

	// TimeZone sets the initial table time display zone ("local" or "utc").
	// Empty or invalid values fall back to config.TimeZoneLocal.
	TimeZone config.TimeZone

	// Transparent disables background color SGR fills across chrome,
	// components, and overlays so the terminal's background shows through.
	Transparent bool

	// AI holds optional persisted [ai] settings loaded from config.toml.
	// Stored lazily; startup never constructs fantasy or glamour instances.
	AI config.AIConfig

	// AIConfig optionally overrides AI provider settings directly (for tests).
	AIConfig *ai.Config

	// AIClient optionally injects a pre-built ai.Client (primarily for tests
	// using stub fantasy.LanguageModel implementations).
	AIClient *ai.Client

	// AIGetenv overrides os.Getenv for AI API key template lookups.
	AIGetenv func(string) string

	// AISpinnerInterval overrides the single shared AI spinner tick interval.
	AISpinnerInterval time.Duration

	// ThemesDir overrides the directory for user custom theme *.toml files
	// (primarily used by CLI wiring and tests). When empty, saves and deletes
	// resolve config.DefaultThemesDir() inside async tea.Cmds.
	ThemesDir string

	// CustomThemes supplies custom user themes loaded at startup so they appear
	// in the ThemePicker "User" section without performing I/O in NewModel.
	CustomThemes []theme.Theme
}

// StoreUpdatedMsg signals that new data or counters are available in Store.
type StoreUpdatedMsg struct{}

// BatchTickMsg triggers a single coalesced UI refresh from Store for generation Gen.
type BatchTickMsg struct {
	Gen uint64
}

// SparklineTickMsg triggers a single-flight 60 s sparkline decay refresh for
// generation Gen while a live or paused stream is idle.
type SparklineTickMsg struct {
	Gen uint64
}

// IngestDoneMsg signals that the input stream reached EOF or failed with Err.
type IngestDoneMsg struct {
	Err error
}

// FilterDebounceMsg triggers a debounced full-buffer filter scan when Gen
// matches the model's current pending debounce generation.
type FilterDebounceMsg struct {
	Gen uint64
}

// FilterResultMsg delivers the matching sequence IDs computed by an async
// full-buffer filter scan for generation Gen.
//
// Generation rule:
//   - Every full-buffer filter dispatch, filter clear, or cancel/restore
//     increments filter.gen.
//   - FilterResultMsg is applied only when !quitting, msg.Gen == filter.gen,
//     and a filter is still active; stale results are discarded.
//   - While an async filter scan is in flight (filter.pending == true), an
//     arriving BatchTickMsg (whose batchGen matches) still refreshes Stats and
//     pausedNew and prunes evicted prefixes from the displayed rows, but does
//     not mix new-predicate incremental matches into the previous filter's
//     cached sequence slice. When the matching FilterResultMsg arrives,
//     filter.pending clears and syncFromStore catches up incrementally on any
//     entries ingested after msg.UpToSeq.
type FilterResultMsg struct {
	Gen     uint64
	Seqs    []uint64
	UpToSeq uint64
}

// filterState is the single filtered-sequence seam feeding the table when any
// filter is active (search, structured filter expressions, level toggles, and
// service picker compose into this same seam).
type filterState struct {
	search          filter.Search
	expr            filter.Expression
	levels          filter.LevelFilter
	services        filter.ServiceFilter
	seqs            []uint64
	upToSeq         uint64
	gen             uint64
	debouncePending bool
	pending         bool
	hasCachedSeqs   bool
}

type scrollSnapshot struct {
	follow      bool
	selectedSeq uint64
	cursor      int
	offset      int
}

type searchEditSnapshot struct {
	search filter.Search
	scroll scrollSnapshot
}

// Model is the root Bubble Tea v2 model coordinating TracePipe's TUI.
type Model struct {
	ctx                  context.Context
	store                *store.Store
	mode                 SourceMode
	sources              []string
	doneCh               <-chan error
	keys                 KeyMap
	width                int
	height               int
	isDark               bool
	ascii                bool
	theme                theme.Theme
	explicitTheme        bool
	eof                  bool
	ingestErr            string
	stats                store.Stats
	table                table.Model
	waterfall            waterfall.Model
	diffView             diff.Model
	sparkline            sparkline.Model
	heatmap              heatmapState
	aiSidebarOpen        bool
	ai                   aiState
	batchInterval        time.Duration
	batchPending         bool
	batchGen             uint64
	sparklineInterval    time.Duration
	sparklineTickPending bool
	sparklineGen         uint64
	paused               bool
	// pausedAtSeq is the newest Seq displayed in the table when pause began
	// (0 if no live entries were present at pause time).
	pausedAtSeq uint64
	// pausedTotalIngest is Store.Stats().TotalIngested at pause time.
	// pausedNew counts all entries ingested since pausing, including ones
	// later evicted by ring-buffer count or byte limits.
	pausedTotalIngest       uint64
	pausedBeforeFollow      bool
	pausedNew               uint64
	searchOpen              bool
	searchRegex             bool
	searchErr               string
	searchInput             textinput.Model
	exprOpen                bool
	exprErr                 string
	exprInput               textinput.Model
	filter                  filterState
	preErrorsLevels         filter.LevelFilter
	hasPreErrorsLevels      bool
	preFilterScroll         *scrollSnapshot
	editCancel              *searchEditSnapshot
	exprCancel              *exprEditSnapshot
	trace                   *traceState
	context                 *contextState
	markA                   string
	markB                   string
	diff                    *diffState
	notice                  string
	noticeDuration          time.Duration
	noticeGen               uint64
	filterDebounce          time.Duration
	nowFn                   func() time.Time
	inspectorOpen           bool
	inspector               inspector.Model
	servicePickerOpen       bool
	servicePicker           overlays.ServicePicker
	fieldPickerOpen         bool
	fieldPicker             overlays.FieldPicker
	themePickerOpen         bool
	themePicker             overlays.ThemePicker
	themePrev               theme.Theme
	themePrevExplicit       bool
	themesDir               string
	customThemes            []theme.Theme
	themeEditorOpen         bool
	themeEditor             overlays.ThemeEditor
	themeEditorPrev         theme.Theme
	themeEditorPrevExplicit bool
	themeEditorFromPicker   bool
	themeOpGen              uint64
	configPath              string
	savedTheme              string
	contextRadius           int
	timeZone                config.TimeZone
	transparent             bool
	preferencesOpen         bool
	preferences             overlays.Preferences
	prefPrevRadius          int
	prefPrevTimeZone        config.TimeZone
	prefPrevTransparent     bool
	configSaveGen           uint64
	exportOpen              bool
	export                  overlays.Export
	exportSource            exportSource
	exportGen               uint64
	exportCancel            context.CancelFunc
	nlFilterOpen            bool
	nlFilter                overlays.NLFilter
	nlFilterGen             uint64
	nlFilterCancel          context.CancelFunc
	commandPaletteOpen      bool
	commandPalette          overlays.CommandPalette
	helpOpen                bool
	help                    overlays.Help
	quitOpen                bool
	quit                    overlays.Quit
	quitting                bool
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

	sparklineInterval := cfg.SparklineInterval
	if sparklineInterval <= 0 {
		sparklineInterval = DefaultSparklineInterval
	}

	noticeDuration := cfg.NoticeDuration
	if noticeDuration <= 0 {
		noticeDuration = DefaultNoticeDuration
	}

	filterDebounce := cfg.FilterDebounce
	if filterDebounce <= 0 {
		filterDebounce = DefaultFilterDebounce
	}

	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var sources []string
	if len(cfg.Sources) > 0 {
		sources = make([]string, len(cfg.Sources))
		for i, src := range cfg.Sources {
			sources[i] = ingest.StripControl(src)
		}
	}

	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "type to filter..."
	ti.CharLimit = maxSearchCharLimit
	ti.SetVirtualCursor(false)

	var th theme.Theme
	explicitTheme := false
	isDark := true
	switch {
	case cfg.Theme != nil:
		th = *cfg.Theme
		explicitTheme = true
		isDark = th.IsDark()
	case theme.EnvNoColor():
		th = theme.NoColor()
		explicitTheme = true
		isDark = true
	default:
		th = theme.Default(true)
	}
	ascii := cfg.ASCII || th.IsASCII()
	transparent := cfg.Transparent || th.IsTransparent()
	th = th.WithASCII(ascii).WithTransparent(transparent)

	keys := DefaultKeyMap()
	contextRadius := config.DefaultContextRadius
	if cfg.ContextRadius >= config.MinContextRadius && cfg.ContextRadius <= config.MaxContextRadius {
		contextRadius = cfg.ContextRadius
	}
	tz, ok := config.ParseTimeZone(string(cfg.TimeZone))
	if !ok {
		tz = config.TimeZoneLocal
	}
	keys.Context.SetHelp("c", fmt.Sprintf("context (±%d)", contextRadius))

	tbl := table.NewWithTheme(th)
	tbl.SetLocation(tz.Location())

	var customThemes []theme.Theme
	if len(cfg.CustomThemes) > 0 {
		customThemes = make([]theme.Theme, 0, len(cfg.CustomThemes))
		for _, ct := range cfg.CustomThemes {
			if ct.IsCustom() && !ct.IsNoColor() {
				customThemes = append(customThemes, ct)
			}
		}
	}
	tp := overlays.NewThemePickerWithTheme(th)
	if len(customThemes) > 0 {
		tp.SetCustomThemes(customThemes)
	}

	m := Model{
		ctx:               ctx,
		store:             cfg.Store,
		mode:              cfg.Mode,
		sources:           sources,
		doneCh:            cfg.IngestDone,
		keys:              keys,
		isDark:            isDark,
		ascii:             ascii,
		theme:             th,
		explicitTheme:     explicitTheme,
		themesDir:         strings.TrimSpace(cfg.ThemesDir),
		customThemes:      customThemes,
		configPath:        strings.TrimSpace(cfg.ConfigPath),
		savedTheme:        strings.TrimSpace(ingest.StripControl(cfg.SavedTheme)),
		contextRadius:     contextRadius,
		timeZone:          tz,
		transparent:       transparent,
		table:             tbl,
		waterfall:         waterfall.NewWithTheme(th),
		diffView:          diff.NewWithTheme(th),
		sparkline:         sparkline.NewWithTheme(th),
		heatmap:           newHeatmapState(th, tz.Location()),
		ai:                newAIState(cfg, th),
		batchInterval:     batchInterval,
		sparklineInterval: sparklineInterval,
		noticeDuration:    noticeDuration,
		filterDebounce:    filterDebounce,
		nowFn:             nowFn,
		searchInput:       ti,
		exprInput:         newExprInput(),
		inspector:         inspector.NewWithTheme(th),
		servicePicker:     overlays.NewServicePickerWithTheme(th),
		fieldPicker:       overlays.NewFieldPickerWithTheme(th),
		themePicker:       tp,
		themeEditor:       overlays.NewThemeEditorWithTheme(th),
		preferences:       overlays.NewPreferencesWithTheme(th),
		export:            overlays.NewExportWithTheme(th),
		nlFilter:          overlays.NewNLFilterWithTheme(th),
		commandPalette:    overlays.NewCommandPaletteWithTheme(th),
		help:              overlays.NewHelpWithTheme(th, keys.HelpSectionsForIcons(th.Icons)),
		quit:              overlays.NewQuitWithTheme(th),
	}
	m.applySearchInputStyles()
	m.applyExprInputStyles()
	m.syncFromStore()
	return m
}

// Init implements tea.Model. It queries the terminal background color once and
// starts listening for store notifications and ingestion completion.
func (m Model) Init() tea.Cmd {
	cmds := []tea.Cmd{tea.RequestBackgroundColor}
	if m.store != nil {
		cmds = append(cmds, waitStoreOrSparklineCmd(
			m.ctx,
			m.store.Notify(),
			m.sparklineInterval,
			m.sparklineGen,
			!m.eof && m.sparkline.HasActivity(),
		))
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
		if m.quitting {
			return m, nil
		}
		m.clearNotice()
		if m.quitOpen {
			return m.updateQuitKey(msg)
		}
		if key.Matches(msg, m.keys.ForceQuit) {
			return m.openQuitDialog()
		}
		if m.helpOpen {
			return m.updateHelpKey(msg)
		}
		if m.commandPaletteOpen {
			return m.updateCommandPaletteKey(msg)
		}
		if m.preferencesOpen {
			return m.updatePreferencesKey(msg)
		}
		if m.ai.setupOpen {
			return m.updateAISetupKey(msg)
		}
		if m.ai.modelOpen {
			return m.updateAIModelPickerKey(msg)
		}
		if m.nlFilterOpen {
			return m.updateNLFilterKey(msg)
		}
		if m.themeEditorOpen {
			return m.updateThemeEditorKey(msg)
		}
		if m.themePickerOpen {
			return m.updateThemePickerKey(msg)
		}
		if m.exportOpen {
			return m.updateExportKey(msg)
		}
		if m.fieldPickerOpen {
			return m.updateFieldPickerKey(msg)
		}
		if m.inspectorOpen {
			if key.Matches(msg, m.keys.CommandPalette) {
				return m, m.openCommandPalette()
			}
			return m.updateInspectorKey(msg)
		}
		if m.servicePickerOpen {
			return m.updateServicePickerKey(msg)
		}
		if m.searchOpen {
			if key.Matches(msg, m.keys.CommandPalette) {
				return m, m.openCommandPalette()
			}
			return m.updateSearchKey(msg)
		}
		if m.exprOpen {
			if key.Matches(msg, m.keys.CommandPalette) {
				return m, m.openCommandPalette()
			}
			return m.updateExprKey(msg)
		}
		if key.Matches(msg, m.keys.CommandPalette) {
			return m, m.openCommandPalette()
		}
		if m.aiSidebarOpen && m.ai.focused {
			return m.updateAISidebarKey(msg)
		}
		if m.diffActive() {
			return m.updateDiffKey(msg)
		}
		if m.contextActive() {
			return m.updateContextKey(msg)
		}
		if m.waterfallActive() {
			return m.updateWaterfallKey(msg)
		}
		if key.Matches(msg, m.keys.Quit) {
			return m.openQuitDialog()
		}
		if key.Matches(msg, m.keys.Help) {
			m.helpOpen = true
			m.help.SetSize(m.width, m.height)
			m.help.ResetScroll()
			return m, nil
		}
		if key.Matches(msg, m.keys.Confirm) {
			if m.heatmapCanInteract() && m.heatmap.selectedBucket >= 0 && !m.heatmap.jumped {
				return m, m.jumpToSelectedHeatmapBucket()
			}
			if entry, ok := m.table.SelectedEntry(); ok {
				m.inspectorOpen = true
				m.inspector.SetSize(m.width, m.height)
				m.inspector.SetEntry(entry)
			}
			return m, nil
		}
		if key.Matches(msg, m.keys.TracePivot) {
			return m, m.pivotToSelectedTrace()
		}
		if key.Matches(msg, m.keys.Waterfall) {
			m.openWaterfall()
			return m, nil
		}
		if key.Matches(msg, m.keys.ToggleHeatmap) {
			return m, m.toggleHeatmap()
		}
		if key.Matches(msg, m.keys.ToggleAI) {
			return m, m.openAIEntry()
		}
		if m.aiSidebarOpen {
			switch msg.String() {
			case "M", "shift+m":
				return m, m.openAIModelPicker()
			case "ctrl+f":
				return m, m.ToggleAIFullscreen()
			case "tab":
				if m.currentLayout().aiSplit {
					return m, m.setAIFocused(true)
				}
			}
		}
		if key.Matches(msg, m.keys.Context) {
			return m, m.openContext()
		}
		if key.Matches(msg, m.keys.CopyLine) {
			return m, m.copySelectedLine()
		}
		if key.Matches(msg, m.keys.CopyTrace) {
			return m, m.copySelectedTrace()
		}
		if key.Matches(msg, m.keys.Export) {
			return m, m.openExportDialog()
		}
		if key.Matches(msg, m.keys.PinField) {
			return m, m.openFieldPicker()
		}
		if key.Matches(msg, m.keys.MarkTrace) {
			return m, m.markSelectedTrace()
		}
		if key.Matches(msg, m.keys.DiffTraces) {
			return m, m.openDiff()
		}
		if key.Matches(msg, m.keys.NextError) {
			m.jumpError(true)
			return m, nil
		}
		if key.Matches(msg, m.keys.PrevError) {
			m.jumpError(false)
			return m, nil
		}
		if key.Matches(msg, m.keys.ServicePicker) {
			cmd := m.openServicePicker()
			return m, cmd
		}
		if key.Matches(msg, m.keys.Search) {
			cmd := m.openSearch()
			return m, cmd
		}
		if key.Matches(msg, m.keys.FilterExpr) {
			cmd := m.openExpr()
			return m, cmd
		}
		if key.Matches(msg, m.keys.Back) {
			if !m.ai.streaming && m.hasAIUndo() {
				return m, m.undoLastAIAction()
			}
			if m.heatmapCanInteract() && m.heatmap.selectedBucket >= 0 {
				m.clearHeatmapSelection(true)
				return m, nil
			}
			if m.filterActive() {
				return m, m.clearFiltersAndRestore()
			}
			if m.traceActive() {
				cmd := m.exitTraceView()
				return m, cmd
			}
			if m.heatmapCanInteract() {
				m.closeHeatmap()
				return m, nil
			}
			if m.aiSidebarOpen {
				return m, m.SetAISidebarOpen(false)
			}
			return m, nil
		}
		if key.Matches(msg, m.keys.ScrubLeft) {
			if m.heatmapCanInteract() {
				m.scrubHeatmapLeft()
				return m, nil
			}
		}
		if key.Matches(msg, m.keys.ScrubRight) {
			if m.heatmapCanInteract() {
				m.scrubHeatmapRight()
				return m, nil
			}
		}
		if cmd, handled := m.handleLevelKey(msg); handled {
			return m, cmd
		}
		if key.Matches(msg, m.keys.Pause) {
			return m, m.togglePause()
		}
		if m.handleNavKey(msg) {
			m.syncFromStore()
		}

	case overlays.PaletteCloseMsg:
		if m.quitting || !m.commandPaletteOpen {
			return m, nil
		}
		m.closeCommandPalette()
		return m, nil

	case overlays.PaletteActionMsg:
		if m.quitting || !m.commandPaletteOpen {
			return m, nil
		}
		return m.executePaletteCommand(msg.ID)

	case tea.PasteMsg:
		if m.quitting || m.quitOpen || m.helpOpen {
			return m, nil
		}
		if m.commandPaletteOpen {
			var cmd tea.Cmd
			m.commandPalette, cmd = m.commandPalette.Update(msg)
			return m, cmd
		}
		if m.preferencesOpen {
			return m, nil
		}
		if m.ai.setupOpen {
			return m, m.ai.setup.UpdateInput(msg)
		}
		if m.ai.modelOpen {
			return m, m.ai.modelPicker.UpdateInput(msg)
		}
		if m.nlFilterOpen {
			return m, m.nlFilter.UpdateInput(msg)
		}
		if m.aiSidebarOpen && m.ai.focused {
			return m, m.ai.chat.UpdateInput(msg)
		}
		if m.themeEditorOpen {
			switch m.themeEditor.Stage() {
			case overlays.ThemeEditorStageName:
				return m, m.themeEditor.UpdateNameInput(msg)
			case overlays.ThemeEditorStageEdit:
				changed, cmd := m.themeEditor.UpdateHexInput(msg)
				if changed {
					m.setTheme(m.themeEditor.PreviewTheme())
				}
				return m, cmd
			default:
				return m, nil
			}
		}
		if m.themePickerOpen {
			cmd := m.themePicker.UpdateInput(msg)
			m.previewSelectedTheme()
			return m, cmd
		}
		if m.exportOpen {
			cmd := m.export.UpdateInput(msg)
			return m, cmd
		}
		if m.fieldPickerOpen {
			cmd := m.fieldPicker.UpdateInput(msg)
			return m, cmd
		}
		if m.inspectorOpen {
			return m, nil
		}
		if m.servicePickerOpen {
			cmd := m.servicePicker.UpdateInput(msg)
			return m, cmd
		}
		if m.searchOpen {
			return m.updateSearchInput(msg)
		}
		if m.exprOpen {
			return m.updateExprInput(msg)
		}
		return m, nil

	case tea.MouseWheelMsg:
		if m.quitting || m.quitOpen {
			return m, nil
		}
		if m.helpOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.help.ScrollUp(overlays.DefaultWheelLines)
			case tea.MouseWheelDown:
				m.help.ScrollDown(overlays.DefaultWheelLines)
			}
			return m, nil
		}
		if m.commandPaletteOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.commandPalette.MoveUp(1)
			case tea.MouseWheelDown:
				m.commandPalette.MoveDown(1)
			}
			return m, nil
		}
		if m.preferencesOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.preferences.MoveUp()
			case tea.MouseWheelDown:
				m.preferences.MoveDown()
			}
			return m, nil
		}
		if m.ai.setupOpen {
			return m, nil
		}
		if m.ai.modelOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.ai.modelPicker.MoveUp()
			case tea.MouseWheelDown:
				m.ai.modelPicker.MoveDown()
			}
			return m, nil
		}
		if m.nlFilterOpen {
			return m, nil
		}
		if m.themeEditorOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.themeEditor.MoveUp(1)
			case tea.MouseWheelDown:
				m.themeEditor.MoveDown(1)
			}
			return m, nil
		}
		if m.themePickerOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				if m.themePicker.MoveUp(1) {
					m.previewSelectedTheme()
				}
			case tea.MouseWheelDown:
				if m.themePicker.MoveDown(1) {
					m.previewSelectedTheme()
				}
			}
			return m, nil
		}
		if m.exportOpen {
			return m, nil
		}
		if m.fieldPickerOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.fieldPicker.MoveUp(1)
			case tea.MouseWheelDown:
				m.fieldPicker.MoveDown(1)
			}
			return m, nil
		}
		if m.inspectorOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.inspector.ScrollUp(inspector.DefaultWheelLines)
			case tea.MouseWheelDown:
				m.inspector.ScrollDown(inspector.DefaultWheelLines)
			case tea.MouseWheelLeft:
				m.inspector.ScrollLeft(inspector.DefaultHorizStep)
			case tea.MouseWheelRight:
				m.inspector.ScrollRight(inspector.DefaultHorizStep)
			}
			return m, nil
		}
		if m.servicePickerOpen {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.servicePicker.MoveUp(1)
			case tea.MouseWheelDown:
				m.servicePicker.MoveDown(1)
			}
			return m, nil
		}
		if m.aiSidebarOpen {
			lay := m.currentLayout()
			inSidebar := lay.aiOverlay || (lay.aiSplit && msg.X >= lay.aiSidebarX && msg.X < lay.aiSidebarX+lay.aiSidebarW)
			if inSidebar {
				switch msg.Button {
				case tea.MouseWheelUp:
					m.ai.chat.ScrollUp(aichat.DefaultWheelLines)
				case tea.MouseWheelDown:
					m.ai.chat.ScrollDown(aichat.DefaultWheelLines)
				}
				return m, nil
			}
		}
		if m.diffActive() {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.diffView.ScrollUp(diff.DefaultWheelLines)
			case tea.MouseWheelDown:
				m.diffView.ScrollDown(diff.DefaultWheelLines)
			}
			return m, nil
		}
		if m.waterfallActive() {
			switch msg.Button {
			case tea.MouseWheelUp:
				m.waterfall.ScrollUp(waterfall.DefaultWheelLines)
			case tea.MouseWheelDown:
				m.waterfall.ScrollDown(waterfall.DefaultWheelLines)
			}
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
		if m.quitting || m.quitOpen || m.helpOpen || m.commandPaletteOpen || m.preferencesOpen || m.ai.setupOpen || m.ai.modelOpen || m.nlFilterOpen || m.inspectorOpen || m.servicePickerOpen || m.fieldPickerOpen || m.themeEditorOpen || m.themePickerOpen || m.exportOpen || msg.Button != tea.MouseLeft {
			return m, nil
		}
		lay := m.currentLayout()
		if m.aiSidebarOpen {
			inSidebar := msg.X >= lay.aiSidebarX && msg.X < lay.aiSidebarX+lay.aiSidebarW &&
				msg.Y >= lay.aiSidebarY && msg.Y < lay.aiSidebarY+lay.aiSidebarH
			if inSidebar {
				cmd := m.setAIFocused(true)
				if m.ai.chat.ContextChipHit(msg.X-lay.aiSidebarX, msg.Y-lay.aiSidebarY) {
					m.ToggleAIContextPin()
				}
				return m, cmd
			}
			if lay.aiOverlay {
				return m, nil
			}
			if m.ai.focused {
				m.setAIFocused(false)
			}
		}
		if lay.showHeatmap && m.heatmapCanInteract() && !m.searchOpen && !m.exprOpen &&
			msg.X >= lay.marginX && msg.X < lay.marginX+lay.mainW &&
			msg.Y >= lay.heatmapY && msg.Y < lay.heatmapY+lay.heatmapHeight {
			localX := msg.X - lay.marginX
			localY := msg.Y - lay.heatmapY
			if m.heatmap.comp.ExplainBurstAt(localX, localY) {
				return m, m.openAIForBurst(true)
			}
			if idx, ok := m.heatmap.comp.BucketAt(localX, localY); ok {
				m.selectHeatmapBucket(idx)
			}
			return m, nil
		}
		if lay.tableHeight > 0 &&
			msg.X >= lay.marginX && msg.X < lay.marginX+lay.mainW &&
			msg.Y >= lay.tableY && msg.Y < lay.tableY+lay.tableHeight {
			if m.diffActive() {
				m.diffView.ClickRow(msg.Y - lay.tableY)
				return m, nil
			}
			if m.waterfallActive() {
				m.waterfall.ClickRow(msg.Y - lay.tableY)
				return m, nil
			}
			if m.table.ClickRow(msg.Y - lay.tableY) {
				m.syncFromStore()
			}
		}

	case tea.WindowSizeMsg:
		if m.quitting {
			return m, nil
		}
		wasHeatmapVisible := m.heatmapVisible()
		m.width = msg.Width
		m.height = msg.Height
		m.quit.SetSize(m.width, m.height)
		m.inspector.SetSize(m.width, m.height)
		m.servicePicker.SetSize(m.width, m.height)
		m.fieldPicker.SetSize(m.width, m.height)
		m.themePicker.SetSize(m.width, m.height)
		m.themeEditor.SetSize(m.width, m.height)
		m.preferences.SetSize(m.width, m.height)
		m.ai.setup.SetSize(m.width, m.height)
		m.ai.modelPicker.SetSize(m.width, m.height)
		m.nlFilter.SetSize(m.width, m.height)
		m.export.SetSize(m.width, m.height)
		m.commandPalette, _ = m.commandPalette.Update(msg)
		m.help.SetSize(m.width, m.height)
		m.resizeSparkline()
		m.resizeTable()
		m.syncFromStore()
		nowHeatmapVisible := m.heatmapVisible()
		if !wasHeatmapVisible && nowHeatmapVisible {
			return m, m.startHeatmapScan()
		}
		if wasHeatmapVisible && !nowHeatmapVisible {
			m.invalidateHeatmap()
		}

	case tea.BackgroundColorMsg:
		m.isDark = msg.IsDark()
		if m.themeEditorOpen || m.themePickerOpen {
			if m.themePickerOpen && !m.themePrevExplicit {
				m.themePrev = theme.Default(m.isDark).WithASCII(m.ascii).WithTransparent(m.transparent)
			}
			if m.themeEditorOpen && !m.themeEditorPrevExplicit {
				m.themeEditorPrev = theme.Default(m.isDark).WithASCII(m.ascii).WithTransparent(m.transparent)
			}
			return m, nil
		}
		if !m.explicitTheme {
			m.setTheme(theme.Default(m.isDark).WithASCII(m.ascii).WithTransparent(m.transparent))
		}

	case FilterDebounceMsg:
		if m.quitting || m.contextActive() || m.traceActive() || !m.filter.debouncePending || msg.Gen != m.filter.gen || !m.filterActive() {
			return m, nil
		}
		return m, m.startFilterScan()

	case FilterResultMsg:
		if m.quitting || m.contextActive() || m.traceActive() || msg.Gen != m.filter.gen || !m.filterActive() {
			return m, nil
		}
		seqs := msg.Seqs
		upTo := msg.UpToSeq
		if m.paused {
			seqs = truncateSeqsAbove(seqs, m.pausedAtSeq)
			if upTo > m.pausedAtSeq {
				upTo = m.pausedAtSeq
			}
		}
		m.filter.pending = false
		m.filter.hasCachedSeqs = true
		m.filter.seqs = seqs
		m.filter.upToSeq = upTo
		if m.exprOpen && m.exprCancel != nil {
			m.exprCancel.settled = m.filter.expr
		}
		m.syncFromStore()
		m.updateEmptyText()
		return m, m.startHeatmapScan()

	case HeatmapResultMsg:
		if m.quitting || !m.heatmapVisible() || msg.Gen != m.heatmap.gen {
			return m, nil
		}
		m.applyHeatmapResult(msg.Snapshot)
		return m, nil

	case StoreUpdatedMsg:
		if m.quitting || m.store == nil {
			return m, nil
		}
		// Single-flight: if a batch tick is already scheduled, coalesce into it.
		if m.batchPending {
			return m, nil
		}
		m.sparklineTickPending = false
		m.sparklineGen++
		prevOldest := m.stats.OldestSeq
		m.syncFromStore()
		var hmCmd tea.Cmd
		if m.heatmapVisible() && (!m.paused || (m.pausedAtSeq > 0 && m.stats.OldestSeq > prevOldest && prevOldest <= m.pausedAtSeq)) {
			hmCmd = m.startHeatmapScan()
		}
		m.batchPending = true
		m.batchGen++
		return m, batchCmds(batchTickCmd(m.ctx, m.batchInterval, m.batchGen), hmCmd)

	case BatchTickMsg:
		if m.quitting || !m.batchPending || msg.Gen != m.batchGen || m.store == nil {
			return m, nil
		}
		prevOldest := m.stats.OldestSeq
		changed := m.syncFromStore()
		var hmCmd tea.Cmd
		if m.heatmapVisible() && (!m.paused || (m.pausedAtSeq > 0 && m.stats.OldestSeq > prevOldest && prevOldest <= m.pausedAtSeq)) {
			hmCmd = m.startHeatmapScan()
		}
		if changed {
			m.batchGen++
			return m, batchCmds(batchTickCmd(m.ctx, m.batchInterval, m.batchGen), hmCmd)
		}
		m.batchPending = false
		if m.eof {
			return m, hmCmd
		}
		decayActive := m.sparkline.HasActivity() || (m.heatmapVisible() && !m.paused && m.heatmapResolution() == store.HeatmapResolution60s && m.heatmap.comp.HasActivity())
		m.sparklineTickPending = decayActive
		m.sparklineGen++
		return m, batchCmds(waitStoreOrSparklineCmd(m.ctx, m.store.Notify(), m.sparklineInterval, m.sparklineGen, decayActive), hmCmd)

	case SparklineTickMsg:
		if m.quitting || m.eof || m.batchPending || m.store == nil || msg.Gen != m.sparklineGen {
			return m, nil
		}
		m.syncSparkline()
		var hmCmd tea.Cmd
		if m.heatmapVisible() && !m.paused && m.heatmapResolution() == store.HeatmapResolution60s {
			hmCmd = m.startHeatmapScan()
		}
		decayActive := m.sparkline.HasActivity() || (m.heatmapVisible() && !m.paused && m.heatmapResolution() == store.HeatmapResolution60s && m.heatmap.comp.HasActivity())
		m.sparklineTickPending = decayActive
		m.sparklineGen++
		return m, batchCmds(waitStoreOrSparklineCmd(m.ctx, m.store.Notify(), m.sparklineInterval, m.sparklineGen, decayActive), hmCmd)

	case ExportResultMsg:
		return m.handleExportResult(msg)

	case NLFilterResultMsg:
		return m.handleNLFilterResult(msg)

	case ConfigSavedMsg:
		return m.handleConfigSaved(msg)

	case CustomThemeSavedMsg:
		return m.handleCustomThemeSaved(msg)

	case CustomThemeDeletedMsg:
		return m.handleCustomThemeDeleted(msg)

	case AIStreamEventsMsg:
		return m.handleAIStreamEvents(msg)

	case AIActionMsg:
		return m.handleAIAction(msg)

	case AISpinnerTickMsg:
		return m.handleAISpinnerTick(msg)

	case NoticeClearMsg:
		if !m.quitting && msg.Gen == m.noticeGen {
			m.notice = ""
		}

	case IngestDoneMsg:
		if m.quitting {
			return m, nil
		}
		// Capture the final 60 s sparkline snapshot and heatmap window end before freezing at EOF.
		if m.store != nil {
			m.syncSparkline()
		}
		m.heatmap.eofEnd = m.heatmapNow()
		m.heatmap.hasEOFEnd = true
		m.eof = true
		m.batchPending = false
		m.batchGen++
		m.sparklineTickPending = false
		m.sparklineGen++
		if msg.Err != nil {
			m.ingestErr = ingest.StripControl(msg.Err.Error())
		}
		m.resizeTable()
		m.syncFromStore()
		m.updateEmptyText()
		if m.heatmapVisible() {
			return m, m.startHeatmapScan()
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
	v.MouseMode = tea.MouseModeCellMotion

	hasSources := m.mode == ModeFiles && len(m.sources) > 0
	hasErr := m.ingestErr != ""
	lay := m.currentLayout()

	// Compact fallback before the initial WindowSizeMsg arrives.
	if m.width <= 0 || m.height <= 0 {
		if m.quitOpen {
			v.SetContent(m.quit.PlainText())
			return v
		}
		if m.helpOpen {
			v.SetContent(m.help.PlainText())
			return v
		}
		if m.commandPaletteOpen {
			v.SetContent(m.commandPalette.PlainText())
			return v
		}
		if m.preferencesOpen {
			v.SetContent(m.preferences.PlainText())
			return v
		}
		if m.ai.setupOpen {
			v.SetContent(m.ai.setup.PlainText())
			return v
		}
		if m.ai.modelOpen {
			v.SetContent(m.ai.modelPicker.PlainText())
			return v
		}
		if m.nlFilterOpen {
			v.SetContent(m.nlFilter.PlainText())
			return v
		}
		if m.aiSidebarOpen {
			v.SetContent(m.ai.chat.PlainText())
			return v
		}
		if m.themeEditorOpen {
			v.SetContent(m.themeEditor.PlainText())
			return v
		}
		if m.themePickerOpen {
			v.SetContent(m.themePicker.PlainText())
			return v
		}
		if m.exportOpen {
			v.SetContent(m.export.PlainText())
			return v
		}
		if m.fieldPickerOpen {
			v.SetContent(m.fieldPicker.PlainText())
			return v
		}
		if m.inspectorOpen {
			txt := m.inspector.PlainText()
			if m.notice != "" {
				txt += "\nnotice: " + sanitizeInline(m.notice)
			}
			v.SetContent(txt)
			return v
		}
		if m.servicePickerOpen {
			v.SetContent(m.servicePicker.PlainText())
			return v
		}
		ic := m.theme.Icons
		if m.diffActive() {
			var b strings.Builder
			b.WriteString(m.plainStatusLine())
			b.WriteString("\n\n")
			b.WriteString(m.diffView.PlainText())
			if m.notice != "" {
				fmt.Fprintf(&b, "\nnotice: %s", sanitizeInline(m.notice))
			}
			b.WriteString("\n\nesc back" + ic.Sep + "enter inspect" + ic.Sep + "tab side A/B" + ic.Sep + "y copy" + ic.Sep + "? help" + ic.Sep + "q/ctrl+c quit")
			v.SetContent(b.String())
			return v
		}
		if m.waterfallActive() {
			var b strings.Builder
			b.WriteString(m.plainStatusLine())
			b.WriteString("\n\n")
			b.WriteString(m.waterfall.PlainText())
			if m.notice != "" {
				fmt.Fprintf(&b, "\nnotice: %s", sanitizeInline(m.notice))
			}
			b.WriteString("\n\nesc back" + ic.Sep + "enter inspect" + ic.Sep + "y copy" + ic.Sep + "t trace" + ic.Sep + "? help" + ic.Sep + "q/ctrl+c quit")
			v.SetContent(b.String())
			return v
		}
		var b strings.Builder
		b.WriteString(m.plainStatusLine())
		b.WriteByte('\n')
		if m.contextActive() {
			fmt.Fprintf(&b, "CONTEXT %s (%d lines, %s%d)\n", m.contextScopeLabel(), len(m.context.entries), ic.PlusMinus, m.ContextRadius())
		} else if m.traceActive() {
			slowSuffix := ""
			if m.trace.slow {
				slowSuffix = fmt.Sprintf(" [SLOW >p95:%s]", formatTraceSpan(m.trace.slowP95))
			}
			if m.filterActive() {
				fmt.Fprintf(&b, "trace #%s%s (%d/%d events)\n", sanitizeInline(m.trace.id), slowSuffix, len(m.trace.filtered), len(m.trace.entries))
			} else {
				fmt.Fprintf(&b, "trace #%s%s (%d events)\n", sanitizeInline(m.trace.id), slowSuffix, len(m.trace.entries))
			}
		}
		if m.searchOpen || m.filter.search.Active() {
			isRegex := m.searchRegex
			query := m.searchInput.Value()
			if !m.searchOpen {
				isRegex = m.filter.search.Regex()
				query = m.filter.search.Query()
			}
			modeTag := "[TEXT]"
			if isRegex {
				modeTag = "[REGEX]"
			}
			fmt.Fprintf(&b, "search %s: %s", modeTag, sanitizeInline(query))
			if m.searchOpen && m.searchErr != "" {
				fmt.Fprintf(&b, " (err: %s)", sanitizeInline(m.searchErr))
			}
			b.WriteByte('\n')
		}
		if m.exprOpen || m.filter.expr.Active() {
			query := m.exprInput.Value()
			if !m.exprOpen {
				query = m.filter.expr.Raw()
			}
			fmt.Fprintf(&b, "filter [EXPR]: %s", sanitizeInline(query))
			if m.exprOpen && m.exprErr != "" {
				fmt.Fprintf(&b, " (err: %s)", sanitizeInline(m.exprErr))
			}
			b.WriteByte('\n')
		}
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
		if m.notice != "" {
			fmt.Fprintf(&b, "notice: %s\n", sanitizeInline(m.notice))
		}
		if m.searchOpen {
			b.WriteString("\nenter apply" + ic.Sep + "ctrl+r toggle regex" + ic.Sep + "esc cancel" + ic.Sep + "ctrl+c quit")
		} else if m.exprOpen {
			b.WriteString("\nenter apply" + ic.Sep + "esc cancel" + ic.Sep + "ctrl+c quit")
		} else if m.contextActive() {
			b.WriteString("\nesc back" + ic.Sep + "n/N error" + ic.Sep + "enter inspect" + ic.Sep + "t trace" + ic.Sep + "w waterfall" + ic.Sep + "? help" + ic.Sep + "q/ctrl+c quit")
		} else if m.traceActive() {
			b.WriteString("\nesc back" + ic.Sep + "/ search" + ic.Sep + "1-4/e levels" + ic.Sep + "? help" + ic.Sep + "q/ctrl+c quit")
		} else if m.paused {
			b.WriteString("\n/ search" + ic.Sep + "1-4/e levels" + ic.Sep + "space resume" + ic.Sep + "? help" + ic.Sep + "q/ctrl+c quit")
		} else {
			b.WriteString("\n/ search" + ic.Sep + "1-4/e levels" + ic.Sep + "space pause" + ic.Sep + "? help" + ic.Sep + "q/ctrl+c quit")
		}
		v.SetContent(b.String())
		return v
	}

	mutedStyle := m.theme.Chrome.Muted
	errStyle := m.theme.Chrome.Error
	blankBgLine := m.theme.Chrome.BaseBG.Render(strings.Repeat(" ", m.width))
	sidePad := ""
	if lay.marginX > 0 {
		sidePad = m.theme.Chrome.BaseBG.Render(strings.Repeat(" ", lay.marginX))
	}
	frameRow := func(row string) string {
		if lay.marginX <= 0 {
			return row
		}
		return sidePad + row + sidePad
	}

	mainW := lay.mainW
	if mainW <= 0 {
		mainW = lay.contentW
	}
	blankMainLine := m.theme.Chrome.BaseBG.Render(strings.Repeat(" ", mainW))

	// Top header + separator rule always span the full contentW, even above
	// the AI sidebar.
	topRows := make([]string, 0, 2)
	topRows = append(topRows, m.renderHeader(lay.contentW))
	if lay.showHeaderRule {
		topRows = append(topRows, m.renderHeaderRule(lay.contentW))
	}

	workH := lay.contentH - len(topRows)
	if workH < 0 {
		workH = 0
	}
	workRows := make([]string, 0, workH)
	if lay.showHeatmap {
		workRows = append(workRows, strings.Split(m.heatmap.comp.View(), "\n")...)
	}
	if lay.showTrace {
		if m.diffActive() {
			workRows = append(workRows, m.renderDiffBar(mainW))
		} else if m.contextActive() {
			workRows = append(workRows, m.renderContextBar(mainW))
		} else {
			workRows = append(workRows, m.renderTraceBar(mainW))
		}
	}
	modalBlocksInput := m.helpOpen || m.commandPaletteOpen || m.preferencesOpen || m.ai.setupOpen || m.ai.modelOpen || m.nlFilterOpen || m.inspectorOpen || m.servicePickerOpen || m.fieldPickerOpen || m.themeEditorOpen || m.themePickerOpen || m.exportOpen || m.quitOpen
	if lay.showSearch {
		bar, cursor := m.renderSearchBar(mainW, lay.marginX, lay.searchY)
		workRows = append(workRows, bar)
		if m.searchOpen && cursor != nil && !modalBlocksInput && !m.AIFocused() {
			v.Cursor = cursor
		}
	}
	if lay.showExpr {
		bar, cursor := m.renderExprBar(mainW, lay.marginX, lay.exprY)
		workRows = append(workRows, bar)
		if m.exprOpen && cursor != nil && !modalBlocksInput && !m.AIFocused() {
			v.Cursor = cursor
		}
	}
	if lay.showError {
		workRows = append(workRows, renderSingleLineWithIcons("ingest error: "+m.ingestErr, mainW, errStyle, m.theme.Icons))
	}
	if lay.showSources {
		workRows = append(workRows, renderSingleLineWithIcons("sources: "+strings.Join(m.sources, ", "), mainW, mutedStyle, m.theme.Icons))
	}
	if lay.tableHeight > 0 {
		var body string
		if m.diffActive() {
			body = m.diffView.View()
		} else if m.waterfallActive() {
			body = m.waterfall.View()
		} else {
			body = m.table.View()
		}
		if body != "" {
			workRows = append(workRows, strings.Split(body, "\n")...)
		}
	}
	if lay.showFooter {
		workRows = append(workRows, m.renderFooter(mainW))
	}
	for len(workRows) < workH {
		workRows = append(workRows, blankMainLine)
	}
	if len(workRows) > workH {
		workRows = workRows[:workH]
	}

	var aiOverlayBox string
	var aiCursor *tea.Cursor
	if lay.aiSplit {
		sidebarBox, cur := m.ai.chat.RenderWithCursor(lay.aiSidebarX, lay.aiSidebarY)
		sidebarLines := strings.Split(sidebarBox, "\n")
		blankSidebarLine := m.theme.Chrome.BaseBG.Render(strings.Repeat(" ", lay.aiSidebarW))
		gapStr := m.theme.Chrome.BaseBG.Render(strings.Repeat(" ", aiSidebarGap))
		for i := 0; i < workH; i++ {
			sb := blankSidebarLine
			if i < len(sidebarLines) {
				sb = sidebarLines[i]
			}
			workRows[i] = workRows[i] + gapStr + sb
		}
		if m.AIFocused() && cur != nil && !modalBlocksInput {
			v.Cursor = cur
		}
	} else if lay.aiOverlay {
		aiOverlayBox, aiCursor = m.ai.chat.RenderWithCursor(lay.aiSidebarX, lay.aiSidebarY)
	}

	sections := make([]string, 0, m.height)
	if lay.marginY > 0 {
		sections = append(sections, blankBgLine)
	}
	for _, row := range topRows {
		sections = append(sections, frameRow(row))
	}
	for _, row := range workRows {
		sections = append(sections, frameRow(row))
	}
	for len(sections) < m.height {
		sections = append(sections, blankBgLine)
	}

	baseContent := strings.Join(sections, "\n")
	if lay.aiOverlay || m.inspectorOpen || m.servicePickerOpen || m.fieldPickerOpen || m.themeEditorOpen || m.themePickerOpen || m.preferencesOpen || m.ai.setupOpen || m.ai.modelOpen || m.nlFilterOpen || m.exportOpen || m.commandPaletteOpen || m.helpOpen || m.quitOpen {
		v.Cursor = nil
		layers := []*lipgloss.Layer{
			lipgloss.NewLayer(baseContent).X(0).Y(0).Z(0),
		}
		if lay.aiOverlay && aiOverlayBox != "" {
			layers = append(layers, lipgloss.NewLayer(aiOverlayBox).X(lay.aiSidebarX).Y(lay.aiSidebarY).Z(1))
			if m.AIFocused() && aiCursor != nil && !modalBlocksInput {
				v.Cursor = aiCursor
			}
		}
		if m.inspectorOpen {
			if box, ix, iy := m.inspector.Render(); box != "" {
				layers = append(layers, lipgloss.NewLayer(box).X(ix).Y(iy).Z(1))
			}
		}
		if m.servicePickerOpen {
			if pickerBox, px, py, pCur := m.servicePicker.Render(); pickerBox != "" {
				layers = append(layers, lipgloss.NewLayer(pickerBox).X(px).Y(py).Z(1))
				if !m.fieldPickerOpen && !m.themeEditorOpen && !m.themePickerOpen && !m.preferencesOpen && !m.ai.setupOpen && !m.ai.modelOpen && !m.nlFilterOpen && !m.exportOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && pCur != nil {
					v.Cursor = pCur
				}
			}
		}
		if m.fieldPickerOpen {
			if pickerBox, px, py, pCur := m.fieldPicker.Render(); pickerBox != "" {
				layers = append(layers, lipgloss.NewLayer(pickerBox).X(px).Y(py).Z(2))
				if !m.themeEditorOpen && !m.themePickerOpen && !m.preferencesOpen && !m.ai.setupOpen && !m.ai.modelOpen && !m.nlFilterOpen && !m.exportOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && pCur != nil {
					v.Cursor = pCur
				}
			}
		}
		if m.exportOpen {
			if exportBox, ex, ey, eCur := m.export.Render(); exportBox != "" {
				layers = append(layers, lipgloss.NewLayer(exportBox).X(ex).Y(ey).Z(2))
				if !m.themeEditorOpen && !m.themePickerOpen && !m.preferencesOpen && !m.ai.setupOpen && !m.ai.modelOpen && !m.nlFilterOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && eCur != nil {
					v.Cursor = eCur
				}
			}
		}
		if m.themePickerOpen {
			if pickerBox, px, py, pCur := m.themePicker.Render(); pickerBox != "" {
				layers = append(layers, lipgloss.NewLayer(pickerBox).X(px).Y(py).Z(2))
				if !m.themeEditorOpen && !m.preferencesOpen && !m.ai.setupOpen && !m.ai.modelOpen && !m.nlFilterOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && pCur != nil {
					v.Cursor = pCur
				}
			}
		}
		if m.themeEditorOpen {
			if edBox, ex, ey, eCur := m.themeEditor.Render(); edBox != "" {
				layers = append(layers, lipgloss.NewLayer(edBox).X(ex).Y(ey).Z(3))
				if !m.preferencesOpen && !m.ai.setupOpen && !m.ai.modelOpen && !m.nlFilterOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && eCur != nil {
					v.Cursor = eCur
				}
			}
		}
		if m.preferencesOpen {
			if prefBox, px, py := m.preferences.Render(); prefBox != "" {
				layers = append(layers, lipgloss.NewLayer(prefBox).X(px).Y(py).Z(3))
			}
		}
		if m.ai.setupOpen {
			if setupBox, sx, sy, sCur := m.ai.setup.Render(); setupBox != "" {
				layers = append(layers, lipgloss.NewLayer(setupBox).X(sx).Y(sy).Z(3))
				if !m.ai.modelOpen && !m.nlFilterOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && sCur != nil {
					v.Cursor = sCur
				}
			}
		}
		if m.ai.modelOpen {
			if modBox, mx, my, mCur := m.ai.modelPicker.Render(); modBox != "" {
				layers = append(layers, lipgloss.NewLayer(modBox).X(mx).Y(my).Z(3))
				if !m.nlFilterOpen && !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && mCur != nil {
					v.Cursor = mCur
				}
			}
		}
		if m.nlFilterOpen {
			if nlBox, nx, ny, nCur := m.nlFilter.Render(); nlBox != "" {
				layers = append(layers, lipgloss.NewLayer(nlBox).X(nx).Y(ny).Z(3))
				if !m.commandPaletteOpen && !m.helpOpen && !m.quitOpen && nCur != nil {
					v.Cursor = nCur
				}
			}
		}
		if m.commandPaletteOpen {
			if palBox, px, py, pCur := m.commandPalette.Render(); palBox != "" {
				layers = append(layers, lipgloss.NewLayer(palBox).X(px).Y(py).Z(4))
				if !m.helpOpen && !m.quitOpen && pCur != nil {
					v.Cursor = pCur
				}
			}
		}
		if m.helpOpen {
			if helpBox, hx, hy := m.help.Render(); helpBox != "" {
				layers = append(layers, lipgloss.NewLayer(helpBox).X(hx).Y(hy).Z(5))
			}
		}
		if m.quitOpen {
			if quitBox, qx, qy := m.quit.Render(); quitBox != "" {
				layers = append(layers, lipgloss.NewLayer(quitBox).X(qx).Y(qy).Z(6))
			}
		}
		if len(layers) > 1 {
			comp := lipgloss.NewCompositor(layers...)
			v.SetContent(comp.Render())
			return v
		}
	}

	v.SetContent(baseContent)
	return v
}

func sanitizeInline(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

func truncateInline(s string, maxW int) string {
	return truncateInlineWithIcons(s, maxW, theme.UnicodeIcons())
}

func truncateInlineWithIcons(s string, maxW int, ic theme.Icons) string {
	return ic.Truncate(s, maxW)
}

func renderSingleLine(text string, width int, style lipgloss.Style) string {
	return renderSingleLineWithIcons(text, width, style, theme.UnicodeIcons())
}

func renderSingleLineWithIcons(text string, width int, style lipgloss.Style, ic theme.Icons) string {
	if width <= 0 {
		return ""
	}
	text = sanitizeInline(text)
	text = truncateInlineWithIcons(text, width, ic)
	if w := lipgloss.Width(text); w < width {
		text += strings.Repeat(" ", width-w)
	}
	return style.Render(text)
}

type footerHint struct {
	key  string
	desc string
}

func (m Model) footerHints() []footerHint {
	ic := m.theme.Icons
	if m.quitOpen {
		return []footerHint{
			{key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", desc: "switch"},
			{key: "enter", desc: "select"},
			{key: "y/n", desc: "confirm"},
			{key: "esc", desc: "cancel"},
			{key: "ctrl+c", desc: "force quit"},
		}
	}
	if m.helpOpen {
		return []footerHint{
			{key: "j/k", desc: "scroll"},
			{key: "g/G", desc: "top/bottom"},
			{key: "?/esc", desc: "close"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.commandPaletteOpen {
		return []footerHint{
			{key: "enter", desc: "confirm"},
			{key: "esc", desc: "exit"},
			{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "choose"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.preferencesOpen {
		return []footerHint{
			{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "move"},
			{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "change"},
			{key: "enter", desc: "apply"},
			{key: "esc", desc: "cancel"},
			{key: "?", desc: "help"},
			{key: "q", desc: "quit"},
		}
	}
	if m.ai.setupOpen {
		return []footerHint{
			{key: ic.ArrowUp + "/" + ic.ArrowDown + "/tab", desc: "field"},
			{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "select"},
			{key: "enter", desc: "apply"},
			{key: "esc", desc: "cancel"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.ai.modelOpen {
		return []footerHint{
			{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "choose"},
			{key: "enter", desc: "switch"},
			{key: "esc", desc: "cancel"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.nlFilterOpen {
		switch m.nlFilter.Stage() {
		case overlays.NLFilterStageTranslating:
			return []footerHint{
				{key: "esc", desc: "cancel"},
				{key: "ctrl+c", desc: "quit"},
			}
		case overlays.NLFilterStageConfirm:
			return []footerHint{
				{key: "enter", desc: "apply"},
				{key: "tab", desc: "edit prompt"},
				{key: "esc", desc: "cancel"},
				{key: "ctrl+c", desc: "quit"},
			}
		default:
			return []footerHint{
				{key: "enter", desc: "translate"},
				{key: "esc", desc: "cancel"},
				{key: "ctrl+c", desc: "quit"},
			}
		}
	}
	if m.themeEditorOpen {
		switch m.themeEditor.Stage() {
		case overlays.ThemeEditorStageName:
			return []footerHint{
				{key: "enter", desc: "create"},
				{key: "esc", desc: "cancel"},
				{key: "?", desc: "help"},
				{key: "ctrl+c", desc: "quit"},
			}
		case overlays.ThemeEditorStageConfirmDelete:
			return []footerHint{
				{key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", desc: "switch"},
				{key: "enter", desc: "select"},
				{key: "y/n", desc: "confirm"},
				{key: "esc", desc: "back"},
				{key: "ctrl+c", desc: "quit"},
			}
		default:
			hints := []footerHint{
				{key: "ctrl+s", desc: "save"},
				{key: "esc", desc: "cancel"},
				{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "move"},
			}
			if !m.themeEditor.IsNew() {
				hints = append(hints, footerHint{key: "ctrl+x", desc: "delete"})
			}
			hints = append(hints, footerHint{key: "ctrl+c", desc: "quit"})
			return hints
		}
	}
	if m.themePickerOpen {
		if m.themePicker.ConfirmingDelete() {
			return []footerHint{
				{key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", desc: "switch"},
				{key: "enter", desc: "select"},
				{key: "y/n", desc: "confirm"},
				{key: "esc", desc: "cancel"},
				{key: "ctrl+c", desc: "quit"},
			}
		}
		hints := []footerHint{
			{key: "enter", desc: "confirm"},
			{key: "esc", desc: "exit"},
			{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "choose"},
		}
		if m.themePicker.SelectedIsCustom() {
			hints = append(hints,
				footerHint{key: "ctrl+e", desc: "edit"},
				footerHint{key: "ctrl+x", desc: "delete"},
			)
		}
		hints = append(hints,
			footerHint{key: "?", desc: "help"},
			footerHint{key: "ctrl+c", desc: "quit"},
		)
		return hints
	}
	if m.exportOpen {
		if m.export.Stage() == overlays.ExportStageConfirmOverwrite {
			return []footerHint{
				{key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", desc: "switch"},
				{key: "enter", desc: "select"},
				{key: "y/n", desc: "confirm"},
				{key: "esc", desc: "back"},
				{key: "ctrl+c", desc: "quit"},
			}
		}
		return []footerHint{
			{key: "enter", desc: "export"},
			{key: "esc", desc: "cancel"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.fieldPickerOpen {
		return []footerHint{
			{key: "enter", desc: "confirm"},
			{key: "tab", desc: "toggle"},
			{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "move"},
			{key: "esc", desc: "cancel"},
			{key: "?", desc: "help"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.inspectorOpen {
		if m.inspector.Mode() == inspector.ModeRaw {
			return []footerHint{
				{key: "h/l", desc: "horiz"},
				{key: "0/$", desc: "start/end"},
				{key: "j/k", desc: "scroll"},
				{key: "r", desc: "json"},
				{key: "y", desc: "copy"},
				{key: "esc", desc: "close"},
				{key: "?", desc: "help"},
				{key: "ctrl+c", desc: "quit"},
				{key: m.keys.PinField.Help().Key, desc: "pin"},
				{key: "Y", desc: "copy trace"},
			}
		}
		return []footerHint{
			{key: "j/k", desc: "scroll"},
			{key: "g/G", desc: "top/bottom"},
			{key: "r", desc: "raw"},
			{key: "y", desc: "copy"},
			{key: "esc", desc: "close"},
			{key: "?", desc: "help"},
			{key: "ctrl+c", desc: "quit"},
			{key: m.keys.PinField.Help().Key, desc: "pin"},
			{key: "Y", desc: "copy trace"},
		}
	}
	if m.servicePickerOpen {
		return []footerHint{
			{key: "enter", desc: "apply"},
			{key: "tab", desc: "toggle"},
			{key: ic.ArrowUp + "/" + ic.ArrowDown, desc: "move"},
			{key: "esc", desc: "cancel"},
			{key: "?", desc: "help"},
			{key: "ctrl+c", desc: "quit"},
		}
	}
	if m.searchOpen {
		return []footerHint{
			{key: m.keys.Confirm.Help().Key, desc: "apply"},
			{key: m.keys.ToggleRegex.Help().Key, desc: m.keys.ToggleRegex.Help().Desc},
			{key: m.keys.Back.Help().Key, desc: "cancel"},
			{key: m.keys.ForceQuit.Help().Key, desc: m.keys.ForceQuit.Help().Desc},
		}
	}
	if m.exprOpen {
		return []footerHint{
			{key: m.keys.Confirm.Help().Key, desc: "apply"},
			{key: m.keys.Back.Help().Key, desc: "cancel"},
			{key: m.keys.ForceQuit.Help().Key, desc: m.keys.ForceQuit.Help().Desc},
		}
	}

	pauseDesc := "pause"
	if m.paused {
		pauseDesc = "resume"
	}

	if m.heatmapCanInteract() && m.heatmap.selectedBucket >= 0 {
		enterDesc := "jump"
		if m.heatmap.jumped {
			enterDesc = "inspect"
		}
		return []footerHint{
			{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "scrub"},
			{key: m.keys.Confirm.Help().Key, desc: enterDesc},
			{key: m.keys.ToggleAI.Help().Key, desc: "explain burst"},
			{key: m.keys.Back.Help().Key, desc: "clear bucket"},
			{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
			{key: "j/k", desc: "move"},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
		}
	}

	if m.diffActive() {
		return []footerHint{
			{key: m.keys.Back.Help().Key, desc: "back"},
			{key: "j/k", desc: "move"},
			{key: "n/N", desc: "error"},
			{key: m.keys.Confirm.Help().Key, desc: "inspect"},
			{key: m.keys.ToggleAI.Help().Key, desc: "explain diff"},
			{key: "tab", desc: "side A/B"},
			{key: m.keys.CopyLine.Help().Key, desc: "copy"},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
			{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
		}
	}

	if m.contextActive() {
		return []footerHint{
			{key: m.keys.Back.Help().Key, desc: "back"},
			{key: "j/k", desc: "move"},
			{key: "n/N", desc: "error"},
			{key: m.keys.Confirm.Help().Key, desc: "inspect"},
			{key: m.keys.CopyLine.Help().Key, desc: "copy"},
			{key: m.keys.TracePivot.Help().Key, desc: "trace"},
			{key: m.keys.Waterfall.Help().Key, desc: "waterfall"},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
			{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
			{key: m.keys.Export.Help().Key, desc: "export"},
			{key: m.keys.PinField.Help().Key, desc: "pin"},
			{key: m.keys.MarkTrace.Help().Key, desc: "mark"},
			{key: m.keys.DiffTraces.Help().Key, desc: "diff"},
		}
	}

	if m.waterfallActive() {
		return []footerHint{
			{key: m.keys.Back.Help().Key, desc: "back"},
			{key: "j/k", desc: "move"},
			{key: "n/N", desc: "error"},
			{key: m.keys.Context.Help().Key, desc: "context"},
			{key: m.keys.Confirm.Help().Key, desc: "inspect"},
			{key: m.keys.CopyLine.Help().Key, desc: "copy"},
			{key: m.keys.TracePivot.Help().Key, desc: "trace"},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
			{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
			{key: m.keys.Export.Help().Key, desc: "export"},
			{key: m.keys.MarkTrace.Help().Key, desc: "mark"},
			{key: m.keys.DiffTraces.Help().Key, desc: "diff"},
		}
	}

	if m.traceActive() {
		if m.filterActive() {
			hints := []footerHint{
				{key: m.keys.Back.Help().Key, desc: m.clearFilterDesc()},
				{key: "j/k", desc: "move"},
				{key: m.keys.Waterfall.Help().Key, desc: "waterfall"},
				{key: m.keys.Search.Help().Key, desc: m.keys.Search.Help().Desc},
				{key: "1-4/e", desc: "levels"},
				{key: m.keys.ServicePicker.Help().Key, desc: "services"},
				{key: m.keys.Pause.Help().Key, desc: pauseDesc},
				{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
				{key: "q", desc: "quit"},
				{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
			}
			if m.heatmapCanInteract() {
				hints = append(hints, footerHint{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "scrub"})
			}
			return append(hints,
				footerHint{key: m.keys.CopyLine.Help().Key, desc: "copy"},
				footerHint{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
				footerHint{key: m.keys.Export.Help().Key, desc: "export"},
				footerHint{key: m.keys.FilterExpr.Help().Key, desc: "filter"},
				footerHint{key: m.keys.PinField.Help().Key, desc: "pin"},
				footerHint{key: m.keys.Context.Help().Key, desc: "context"},
				footerHint{key: "n/N", desc: "error"},
				footerHint{key: m.keys.Confirm.Help().Key, desc: "inspect"},
				footerHint{key: m.keys.MarkTrace.Help().Key, desc: "mark"},
				footerHint{key: m.keys.DiffTraces.Help().Key, desc: "diff"},
			)
		}
		hints := []footerHint{
			{key: m.keys.Back.Help().Key, desc: "back"},
			{key: "j/k", desc: "move"},
			{key: m.keys.Waterfall.Help().Key, desc: "waterfall"},
			{key: m.keys.Confirm.Help().Key, desc: "inspect"},
			{key: m.keys.Search.Help().Key, desc: m.keys.Search.Help().Desc},
			{key: "1-4/e", desc: "levels"},
			{key: m.keys.ServicePicker.Help().Key, desc: "services"},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
			{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
		}
		if m.heatmapCanInteract() {
			hints = append(hints, footerHint{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "scrub"})
		}
		return append(hints,
			footerHint{key: m.keys.CopyLine.Help().Key, desc: "copy"},
			footerHint{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
			footerHint{key: m.keys.Export.Help().Key, desc: "export"},
			footerHint{key: m.keys.FilterExpr.Help().Key, desc: "filter"},
			footerHint{key: m.keys.PinField.Help().Key, desc: "pin"},
			footerHint{key: m.keys.Context.Help().Key, desc: "context"},
			footerHint{key: "n/N", desc: "error"},
			footerHint{key: m.keys.MarkTrace.Help().Key, desc: "mark"},
			footerHint{key: m.keys.DiffTraces.Help().Key, desc: "diff"},
		)
	}

	if m.filterActive() {
		hints := []footerHint{
			{key: m.keys.Back.Help().Key, desc: m.clearFilterDesc()},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Search.Help().Key, desc: m.keys.Search.Help().Desc},
			{key: "1-4/e", desc: "levels"},
			{key: "j/k", desc: "move"},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
			{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
		}
		if m.heatmapCanInteract() {
			hints = append(hints, footerHint{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "scrub"})
		}
		return append(hints,
			footerHint{key: m.keys.CopyLine.Help().Key, desc: "copy"},
			footerHint{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
			footerHint{key: m.keys.Export.Help().Key, desc: "export"},
			footerHint{key: m.keys.FilterExpr.Help().Key, desc: "filter"},
			footerHint{key: m.keys.PinField.Help().Key, desc: "pin"},
			footerHint{key: "n/N", desc: "error"},
			footerHint{key: m.keys.Context.Help().Key, desc: "context"},
			footerHint{key: m.keys.ServicePicker.Help().Key, desc: "services"},
			footerHint{key: m.keys.TracePivot.Help().Key, desc: "trace"},
			footerHint{key: m.keys.Waterfall.Help().Key, desc: "waterfall"},
			footerHint{key: m.keys.Confirm.Help().Key, desc: "inspect"},
		)
	}

	if m.heatmapCanInteract() {
		return []footerHint{
			{key: ic.ArrowLeft + "/" + ic.ArrowRight, desc: "scrub"},
			{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
			{key: "j/k", desc: "move"},
			{key: m.keys.Search.Help().Key, desc: m.keys.Search.Help().Desc},
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: m.keys.Back.Help().Key, desc: "close"},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
		}
	}

	if m.paused {
		return []footerHint{
			{key: m.keys.Pause.Help().Key, desc: pauseDesc},
			{key: "j/k", desc: "move"},
			{key: m.keys.Search.Help().Key, desc: m.keys.Search.Help().Desc},
			{key: "1-4/e", desc: "levels"},
			{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
			{key: "q", desc: "quit"},
			{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
			{key: m.keys.CopyLine.Help().Key, desc: "copy"},
			{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
			{key: m.keys.Export.Help().Key, desc: "export"},
			{key: m.keys.FilterExpr.Help().Key, desc: "filter"},
			{key: m.keys.PinField.Help().Key, desc: "pin"},
			{key: "n/N", desc: "error"},
			{key: m.keys.Context.Help().Key, desc: "context"},
			{key: m.keys.ServicePicker.Help().Key, desc: "services"},
			{key: m.keys.TracePivot.Help().Key, desc: "trace"},
			{key: m.keys.Waterfall.Help().Key, desc: "waterfall"},
			{key: m.keys.Confirm.Help().Key, desc: "inspect"},
		}
	}

	return []footerHint{
		{key: "j/k", desc: "move"},
		{key: m.keys.Search.Help().Key, desc: m.keys.Search.Help().Desc},
		{key: "1-4/e", desc: "levels"},
		{key: m.keys.Pause.Help().Key, desc: pauseDesc},
		{key: m.keys.Help.Help().Key, desc: m.keys.Help.Help().Desc},
		{key: "q", desc: "quit"},
		{key: m.keys.ToggleHeatmap.Help().Key, desc: "heatmap"},
		{key: m.keys.CopyLine.Help().Key, desc: "copy"},
		{key: m.keys.CopyTrace.Help().Key, desc: "copy trace"},
		{key: m.keys.Export.Help().Key, desc: "export"},
		{key: m.keys.FilterExpr.Help().Key, desc: "filter"},
		{key: m.keys.PinField.Help().Key, desc: "pin"},
		{key: "n/N", desc: "error"},
		{key: m.keys.Context.Help().Key, desc: "context"},
		{key: m.keys.ServicePicker.Help().Key, desc: "services"},
		{key: m.keys.TracePivot.Help().Key, desc: "trace"},
		{key: m.keys.Waterfall.Help().Key, desc: "waterfall"},
		{key: m.keys.Confirm.Help().Key, desc: "inspect"},
		{key: m.keys.MarkTrace.Help().Key, desc: "mark"},
		{key: m.keys.DiffTraces.Help().Key, desc: "diff"},
		{key: "g/G", desc: "top/bottom"},
		{key: "ctrl+u/d", desc: ic.Half + " page"},
	}
}

func (m Model) clearFilterDesc() string {
	activeKinds := 0
	if m.filter.search.Active() {
		activeKinds++
	}
	if m.filter.expr.Active() {
		activeKinds++
	}
	if m.filter.levels.Active() {
		activeKinds++
	}
	if m.filter.services.Active() {
		activeKinds++
	}
	if activeKinds > 1 {
		return "clear filters"
	}
	switch {
	case m.filter.search.Active():
		return "clear search"
	case m.filter.expr.Active():
		return "clear filter"
	case m.filter.levels.Active():
		return "clear levels"
	case m.filter.services.Active():
		return "clear service"
	default:
		return "clear filters"
	}
}

func (m Model) renderFooter(width int) string {
	if width <= 0 {
		return ""
	}
	fs := m.theme.Footer
	baseStyle := fs.Base
	keyStyle := fs.Key
	descStyle := fs.Desc
	sepStyle := fs.Sep

	sepText := m.theme.Icons.Sep
	if sepText == "" {
		sepText = " | "
	}
	sep := sepStyle.Render(sepText)
	sepW := lipgloss.Width(sepText)
	space := baseStyle.Render(" ")

	if !m.quitOpen && !m.helpOpen && !m.commandPaletteOpen && !m.preferencesOpen && !m.ai.setupOpen && !m.ai.modelOpen && !m.servicePickerOpen && !m.fieldPickerOpen && !m.themeEditorOpen && !m.themePickerOpen && !m.exportOpen && !m.searchOpen && !m.exprOpen && m.notice != "" {
		pad := ""
		avail := width
		if width >= 24 {
			pad = space
			avail = width - 1
		}
		txt := truncateInlineWithIcons(sanitizeInline(m.notice), avail, m.theme.Icons)
		out := pad + fs.Notice.Render(txt)
		if rem := width - lipgloss.Width(out); rem > 0 {
			out += baseStyle.Render(strings.Repeat(" ", rem))
		}
		return out
	}

	var b strings.Builder
	usedW := 0
	if width >= 24 {
		b.WriteString(space)
		usedW = 1
	}

	count := 0
	for _, h := range m.footerHints() {
		itemW := lipgloss.Width(h.key) + 1 + lipgloss.Width(h.desc) // "<key> <desc>"
		needed := itemW
		if count > 0 {
			needed += sepW
		}
		if usedW+needed > width {
			continue
		}
		if count > 0 {
			b.WriteString(sep)
			usedW += sepW
		}
		b.WriteString(keyStyle.Render(h.key))
		b.WriteString(space)
		b.WriteString(descStyle.Render(h.desc))
		usedW += itemW
		count++
	}

	if usedW < width {
		b.WriteString(baseStyle.Render(strings.Repeat(" ", width-usedW)))
	}
	return b.String()
}

func (m Model) levelChipLabel() string {
	return m.filter.levels.String()
}

func (m Model) serviceChipLabel() string {
	return sanitizeInline(m.filter.services.String())
}

func (m Model) searchChipLabel() string {
	return m.searchChipLabelCapped(maxSearchChipWidth)
}

func (m Model) searchChipLabelCapped(maxQueryW int) string {
	if !m.filter.search.Active() {
		return ""
	}
	q := sanitizeInline(m.filter.search.Query())
	if m.filter.search.Regex() {
		return "r/" + truncateInlineWithIcons(q, maxQueryW, m.theme.Icons) + "/"
	}
	return "/" + truncateInlineWithIcons(q, maxQueryW, m.theme.Icons)
}

func (m Model) activeFilterSummary() string {
	parts := make([]string, 0, 4)
	if lvl := m.levelChipLabel(); lvl != "" {
		parts = append(parts, lvl)
	}
	if svc := m.serviceChipLabel(); svc != "" {
		parts = append(parts, svc)
	}
	if expr := m.exprChipLabel(); expr != "" {
		parts = append(parts, expr)
	}
	if srch := m.searchChipLabel(); srch != "" {
		parts = append(parts, srch)
	}
	return strings.Join(parts, " + ")
}

func (m Model) visibleSourceCount() int {
	if m.traceActive() {
		return len(m.trace.entries)
	}
	if m.paused {
		return pausedRowCount(m.stats, m.pausedAtSeq)
	}
	return m.stats.LiveEntries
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
	fmt.Fprintf(&b, "  mode:%s  entries:%d", m.mode.String(), m.stats.LiveEntries)
	if m.filterActive() {
		fmt.Fprintf(&b, "  matches:%d/%d", m.table.TotalRows(), m.visibleSourceCount())
	}
	fmt.Fprintf(&b, "  total:%d  traces:%d", m.stats.TotalIngested, m.stats.ActiveTraces)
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
	b.WriteString(m.stateLabel())
	if m.paused && m.pausedNew > 0 {
		fmt.Fprintf(&b, " +%d new", m.pausedNew)
	}
	b.WriteString("  tracepipe")
	if chip := m.levelChipLabel(); chip != "" {
		fmt.Fprintf(&b, " %s", chip)
	}
	if chip := m.serviceChipLabel(); chip != "" {
		fmt.Fprintf(&b, " %s", chip)
	}
	if chip := m.markChipPlain(); chip != "" {
		fmt.Fprintf(&b, " %s", chip)
	}
	b.WriteString(m.statusMetrics())
	return b.String()
}

func (m Model) renderServiceChip(barWidth int) string {
	if !m.filter.services.Active() {
		return ""
	}
	padStyle := m.theme.Status.ServiceChipPad
	svcStyle := m.theme.Status.ServiceChip

	svcs := m.filter.services.Services()
	var val string
	if len(svcs) == 1 {
		maxName := 18
		if barWidth < 44 {
			maxName = 10
		}
		val = truncateInlineWithIcons(sanitizeInline(svcs[0]), maxName, m.theme.Icons)
	} else {
		if barWidth < 44 {
			val = fmt.Sprintf("%d", len(svcs))
		} else {
			first := truncateInlineWithIcons(sanitizeInline(svcs[0]), 12, m.theme.Icons)
			val = fmt.Sprintf("%s,+%d", first, len(svcs)-1)
		}
	}
	if barWidth < 24 {
		return svcStyle.Render(val)
	}
	return padStyle.Render("svc:") + svcStyle.Render(val)
}

func (m Model) renderLevelChip(barWidth int) string {
	if !m.filter.levels.Active() {
		return ""
	}
	padStyle := m.theme.Status.LevelChipPad
	errStyle := m.theme.Status.LevelChipError

	if m.filter.levels.IsErrorsOnly() {
		label := "ERR ONLY"
		if barWidth < 24 {
			label = "ERR"
		}
		return errStyle.Render(label)
	}
	if m.filter.levels.NoneEnabled() {
		label := "lvl:NONE"
		if barWidth < 24 {
			label = "NONE"
		}
		return errStyle.Render(label)
	}

	useSingleLetter := barWidth < 44
	showPrefix := barWidth >= 24
	showCommas := barWidth >= 14

	var b strings.Builder
	if showPrefix {
		b.WriteString(padStyle.Render("lvl:"))
	}
	enabled := m.filter.levels.EnabledLevels()
	for i, lvl := range enabled {
		if i > 0 && showCommas {
			b.WriteString(padStyle.Render(","))
		}
		var st lipgloss.Style
		var tok string
		switch lvl {
		case parser.LevelDebug:
			st = m.theme.Status.LevelChipDebug
			tok = "DBG"
			if useSingleLetter {
				tok = "D"
			}
		case parser.LevelInfo:
			st = m.theme.Status.LevelChipInfo
			tok = "INF"
			if useSingleLetter {
				tok = "I"
			}
		case parser.LevelWarn:
			st = m.theme.Status.LevelChipWarn
			tok = "WRN"
			if useSingleLetter {
				tok = "W"
			}
		case parser.LevelError:
			st = errStyle
			tok = "ERR"
			if useSingleLetter {
				tok = "E"
			}
		}
		b.WriteString(st.Render(tok))
	}
	return b.String()
}

const (
	headerDiagGlyph = "╱"
	headerRuleGlyph = "─"
	minHeaderDiags  = 3
)

func (m Model) renderHeaderRule(width int) string {
	if width <= 0 {
		return ""
	}
	glyph := m.theme.Icons.HeaderRule
	if glyph == "" {
		glyph = headerRuleGlyph
	}
	return m.theme.Status.HeaderRule.Render(strings.Repeat(glyph, width))
}

func (m Model) renderStatusBar() string {
	if m.width <= 0 {
		return ""
	}
	lay := m.currentLayout()
	inner := m.renderHeader(lay.contentW)
	if lay.marginX <= 0 {
		return inner
	}
	pad := m.theme.Chrome.BaseBG.Render(strings.Repeat(" ", lay.marginX))
	return pad + inner + pad
}

func (m Model) renderHeader(width int) string {
	if width <= 0 {
		return ""
	}
	st := m.theme.Status
	fillStyle := st.BarFill
	metricStyle := st.BarMetric
	evictedStyle := st.Evicted
	droppedStyle := st.Dropped

	var pillStyle lipgloss.Style
	switch {
	case m.paused:
		pillStyle = st.PausedPill
	case m.eof:
		pillStyle = st.EOFPill
	default:
		pillStyle = st.LivePill
	}

	insetW := 1
	if width < 10 {
		insetW = 0
	}
	innerW := width - 2*insetW
	if innerW < 0 {
		innerW = 0
	}
	space := fillStyle.Render(" ")

	// Build candidate left segments. State pill has highest priority; on narrow
	// widths the wordmark drops before the pill and before active chips/badges.
	pillLabel := m.stateLabel()
	if width >= 14 {
		pillLabel = " " + pillLabel + " "
	}
	pillRendered := pillStyle.Render(pillLabel)
	pillW := lipgloss.Width(pillRendered)
	if pillW > innerW {
		unpadded := pillStyle.Render(m.stateLabel())
		if lipgloss.Width(unpadded) <= innerW {
			pillRendered = unpadded
			pillW = lipgloss.Width(pillRendered)
		} else {
			pillRendered = pillStyle.Render(truncateInlineWithIcons(m.stateLabel(), innerW, m.theme.Icons))
			pillW = lipgloss.Width(pillRendered)
		}
	}

	var pausedBadge string
	pausedBadgeW := 0
	if m.paused && m.pausedNew > 0 {
		txt := fmt.Sprintf("+%d new", m.pausedNew)
		if width >= 24 {
			txt = " " + txt + " "
		}
		pausedBadge = st.PausedBadge.Render(txt)
		pausedBadgeW = lipgloss.Width(pausedBadge)
	}

	lvlChip := m.renderLevelChip(width)
	lvlChipW := lipgloss.Width(lvlChip)
	svcChip := m.renderServiceChip(width)
	svcChipW := lipgloss.Width(svcChip)
	markChip := m.renderMarkChip(width)
	markChipW := lipgloss.Width(markChip)

	wordmark := st.Wordmark
	wordmarkW := lipgloss.Width(wordmark)

	extrasW := 0
	if pausedBadgeW > 0 {
		extrasW += 1 + pausedBadgeW
	}
	chipReserve := 0
	if lvlChipW > 0 {
		chipReserve += 1 + lvlChipW
	}
	if svcChipW > 0 {
		chipReserve += 1 + svcChipW
	}
	if markChipW > 0 {
		chipReserve += 1 + markChipW
	}
	showWordmark := width >= 20 && pillW+1+wordmarkW+extrasW+chipReserve <= innerW

	var leftBuf strings.Builder
	leftBuf.WriteString(pillRendered)
	leftW := pillW

	appendLeft := func(seg string, segW int) {
		if segW <= 0 || leftW+1+segW > innerW {
			return
		}
		leftBuf.WriteString(space)
		leftBuf.WriteString(seg)
		leftW += 1 + segW
	}

	if pausedBadgeW > 0 {
		appendLeft(pausedBadge, pausedBadgeW)
	}
	if showWordmark {
		appendLeft(wordmark, wordmarkW)
	}
	leftStr := leftBuf.String()

	// Build right-side segments in display order (chips, sparkline, counts, mode)
	// while selecting them in inclusion priority order so the sparkline never
	// displaces active filter chips or core counts (matches, entries, dropped,
	// evicted) on tight widths.
	type headerItem struct {
		rendered string
		width    int
		priority int
	}
	items := make([]headerItem, 0, 11)
	if lvlChipW > 0 {
		items = append(items, headerItem{rendered: lvlChip, width: lvlChipW, priority: 1})
	}
	if svcChipW > 0 {
		items = append(items, headerItem{rendered: svcChip, width: svcChipW, priority: 2})
	}
	if markChipW > 0 {
		items = append(items, headerItem{rendered: markChip, width: markChipW, priority: 3})
	}
	if sparkW := m.sparkline.Width(); sparkW > 0 {
		items = append(items, headerItem{rendered: m.sparkline.View(), width: sparkW, priority: 8})
	}
	if m.filterActive() {
		txt := fmt.Sprintf("matches:%d/%d", m.table.TotalRows(), m.visibleSourceCount())
		items = append(items, headerItem{rendered: metricStyle.Render(txt), width: lipgloss.Width(txt), priority: 4})
	}
	{
		txt := fmt.Sprintf("entries:%d", m.stats.LiveEntries)
		items = append(items, headerItem{rendered: metricStyle.Render(txt), width: lipgloss.Width(txt), priority: 5})
	}
	if m.stats.Dropped > 0 {
		txt := fmt.Sprintf("dropped:%d", m.stats.Dropped)
		items = append(items, headerItem{rendered: droppedStyle.Render(txt), width: lipgloss.Width(txt), priority: 6})
	}
	if evicted := m.stats.EvictedByCount + m.stats.EvictedByBytes; evicted > 0 {
		txt := fmt.Sprintf("evicted:%d", evicted)
		items = append(items, headerItem{rendered: evictedStyle.Render(txt), width: lipgloss.Width(txt), priority: 7})
	}
	{
		txt := fmt.Sprintf("traces:%d", m.stats.ActiveTraces)
		items = append(items, headerItem{rendered: metricStyle.Render(txt), width: lipgloss.Width(txt), priority: 9})
	}
	{
		txt := fmt.Sprintf("total:%d", m.stats.TotalIngested)
		items = append(items, headerItem{rendered: metricStyle.Render(txt), width: lipgloss.Width(txt), priority: 10})
	}
	{
		txt := "mode:" + m.mode.String()
		items = append(items, headerItem{rendered: metricStyle.Render(txt), width: lipgloss.Width(txt), priority: 11})
	}

	// Pack items by priority while preserving at least a 1-cell gap after the
	// left section, then render accepted items in display order.
	availRight := innerW - leftW - 1
	var order [11]int
	for i := range items {
		order[i] = i
	}
	for i := 1; i < len(items); i++ {
		idx := order[i]
		j := i - 1
		for j >= 0 && items[order[j]].priority > items[idx].priority {
			order[j+1] = order[j]
			j--
		}
		order[j+1] = idx
	}

	var included [11]bool
	rightW := 0
	rightCount := 0
	for k := 0; k < len(items); k++ {
		idx := order[k]
		w := items[idx].width
		if w <= 0 {
			continue
		}
		needed := w
		if rightCount > 0 {
			needed += 2
		}
		if rightW+needed > availRight {
			continue
		}
		included[idx] = true
		rightW += needed
		rightCount++
	}

	metricSep := fillStyle.Render("  ")
	var rightBuf strings.Builder
	emitted := 0
	for i := range items {
		if !included[i] {
			continue
		}
		if emitted > 0 {
			rightBuf.WriteString(metricSep)
		}
		rightBuf.WriteString(items[i].rendered)
		emitted++
	}
	rightStr := rightBuf.String()

	// Middle filler: Primary -> Secondary gradient ╱ diagonal pattern on bgBase
	// (at least minHeaderDiags glyphs with 1-cell breathing room on each side).
	gapW := innerW - leftW - rightW
	var midStr string
	switch {
	case gapW <= 0:
		midStr = ""
	case rightW > 0 && gapW >= minHeaderDiags+2:
		p := m.theme.Palette
		diag := m.theme.Icons.HeaderDiag
		if diag == "" {
			diag = headerDiagGlyph
		}
		midStr = space + m.theme.RenderGradientRule(gapW-2, diag, p.Primary, p.Secondary, p.BgBase) + space
	default:
		midStr = fillStyle.Render(strings.Repeat(" ", gapW))
	}

	insetStr := ""
	if insetW > 0 {
		insetStr = space
	}
	line := insetStr + leftStr + midStr + rightStr + insetStr
	w := lipgloss.Width(line)
	if w > width {
		line = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(line)
		w = lipgloss.Width(line)
	}
	if w < width {
		line += fillStyle.Render(strings.Repeat(" ", width-w))
	}
	return line
}

func (m *Model) setTheme(t theme.Theme) {
	t = t.WithASCII(m.ascii).WithTransparent(m.transparent)
	m.theme = t
	m.table.SetTheme(t)
	m.waterfall.SetTheme(t)
	m.diffView.SetTheme(t)
	m.sparkline.SetTheme(t)
	m.heatmap.comp.SetTheme(t)
	m.inspector.SetTheme(t)
	m.servicePicker.SetTheme(t)
	m.fieldPicker.SetTheme(t)
	m.themePicker.SetTheme(t)
	m.themeEditor.SetTheme(t)
	m.preferences.SetTheme(t)
	m.ai.chat.SetTheme(t)
	m.ai.setup.SetTheme(t)
	m.ai.modelPicker.SetTheme(t)
	m.nlFilter.SetTheme(t)
	m.export.SetTheme(t)
	m.commandPalette.SetTheme(t)
	m.help.SetTheme(t)
	m.help.SetSections(m.keys.HelpSectionsForIcons(t.Icons))
	m.quit.SetTheme(t)
	m.applySearchInputStyles()
	m.applyExprInputStyles()
}

// Theme returns the cached theme currently used by the model.
func (m Model) Theme() theme.Theme {
	return m.theme
}

func (m *Model) applySearchInputStyles() {
	if m.searchRegex {
		m.searchInput.Prompt = "r/ "
	} else {
		m.searchInput.Prompt = "/ "
	}
	switch {
	case m.searchErr != "":
		m.searchInput.SetStyles(m.theme.Search.InputError)
	case m.searchRegex:
		m.searchInput.SetStyles(m.theme.Search.InputRegex)
	default:
		m.searchInput.SetStyles(m.theme.Search.InputNormal)
	}
}

func (m Model) renderSearchBar(width, marginX, searchY int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ss := m.theme.Search
	editing := m.searchOpen
	barStyle := ss.Bar
	mutedBarStyle := ss.Muted
	errBarStyle := ss.Error
	modeStyle := ss.ModeText
	isRegex := m.searchRegex
	if !editing {
		barStyle = ss.LockedBar
		mutedBarStyle = ss.LockedMuted
		modeStyle = ss.LockedMode
		isRegex = m.filter.search.Regex()
	} else if isRegex {
		modeStyle = ss.ModeRegex
	}

	insetW := 1
	if width < 12 {
		insetW = 0
	}
	innerW := width - 2*insetW
	if innerW < 0 {
		innerW = 0
	}

	// Build right-side badge + optional inline error or match count within a
	// bounded width budget so the input always retains usable columns.
	modeText := "[TEXT]"
	shortModeText := "[TX]"
	if isRegex {
		modeText = "[REGEX]"
		shortModeText = "[RE]"
	} else if editing && strings.HasPrefix(m.searchInput.Value(), "?") {
		modeText = "[AI FILTER]"
		shortModeText = "[AI]"
		modeStyle = ss.ModeExpr
	}

	var rightStr string
	rightW := 0

	if innerW >= 10 {
		badge := modeText
		if innerW < 22 {
			badge = shortModeText
		}
		badgeRendered := barStyle.Render(" ") + modeStyle.Render(badge)
		badgeW := lipgloss.Width(badgeRendered)

		var detailRendered string
		maxRight := innerW / 2
		if editing && m.searchErr != "" {
			// Give errors slightly more room on wide terminals so the reason is readable.
			if innerW >= 38 {
				maxRight = (innerW * 3) / 5
			}
			avail := maxRight - badgeW
			if avail >= 6 {
				errTxt := truncateInlineWithIcons(" err: "+sanitizeInline(m.searchErr), avail, m.theme.Icons)
				detailRendered = errBarStyle.Render(errTxt)
			}
		} else if m.filterActive() {
			avail := maxRight - badgeW
			if avail >= 4 {
				var countTxt string
				if m.filter.pending && !m.filter.hasCachedSeqs {
					countTxt = " searching" + m.theme.Icons.Ellipsis
				} else {
					countTxt = fmt.Sprintf(" %d/%d", m.table.TotalRows(), m.visibleSourceCount())
				}
				if lipgloss.Width(countTxt) <= avail {
					detailRendered = mutedBarStyle.Render(countTxt)
				}
			}
		}

		candidate := badgeRendered + detailRendered
		if cw := lipgloss.Width(candidate); cw < innerW-4 {
			rightStr = candidate
			rightW = cw
		} else if badgeW < innerW-4 {
			rightStr = badgeRendered
			rightW = badgeW
		}
	}

	leftW := innerW - rightW
	if leftW < 0 {
		leftW = 0
	}

	var leftStr string
	var cursor *tea.Cursor

	if !editing {
		prompt := "/ "
		if isRegex {
			prompt = "r/ "
		}
		query := sanitizeInline(m.filter.search.Query())
		promptW := lipgloss.Width(prompt)
		if leftW <= promptW {
			leftStr = renderSingleLineWithIcons(prompt+query, leftW, ss.LockedPrompt, m.theme.Icons)
		} else {
			leftStr = ss.LockedPrompt.Render(prompt) + renderSingleLineWithIcons(query, leftW-promptW, barStyle, m.theme.Icons)
		}
	} else {
		ti := m.searchInput
		promptW := lipgloss.Width(ti.Prompt)
		if leftW <= promptW+1 {
			leftStr = renderSingleLineWithIcons(ti.Prompt+sanitizeInline(ti.Value()), leftW, barStyle, m.theme.Icons)
		} else {
			// textinput renders Prompt + (Width + 1) cells; leave 1 cell for cursor slot.
			ti.SetWidth(leftW - promptW - 1)
			leftStr = ti.View()
			if gotW := lipgloss.Width(leftStr); gotW > leftW {
				leftStr = lipgloss.NewStyle().MaxWidth(leftW).Render(leftStr)
				gotW = lipgloss.Width(leftStr)
				if gotW < leftW {
					leftStr += barStyle.Render(strings.Repeat(" ", leftW-gotW))
				}
			} else if gotW < leftW {
				leftStr += barStyle.Render(strings.Repeat(" ", leftW-gotW))
			}
			if c := ti.Cursor(); c != nil {
				c.X += marginX + insetW
				c.Y += searchY
				if c.X >= marginX+insetW && c.X < marginX+insetW+leftW && c.Y >= 0 && c.Y < m.height {
					cursor = c
				}
			}
		}
	}

	insetStr := ""
	if insetW > 0 {
		insetStr = barStyle.Render(" ")
	}
	line := insetStr + leftStr + rightStr + insetStr
	if w := lipgloss.Width(line); w < width {
		line += barStyle.Render(strings.Repeat(" ", width-w))
	} else if w > width {
		line = lipgloss.NewStyle().MaxWidth(width).Render(line)
		if w2 := lipgloss.Width(line); w2 < width {
			line += barStyle.Render(strings.Repeat(" ", width-w2))
		}
	}
	return line, cursor
}

func (m *Model) captureScroll() scrollSnapshot {
	return scrollSnapshot{
		follow:      m.table.Follow(),
		selectedSeq: m.table.SelectedSeq(),
		cursor:      m.table.Cursor(),
		offset:      m.table.Offset(),
	}
}

func (m *Model) openSearch() tea.Cmd {
	snap := m.captureScroll()
	if !m.filterActive() {
		saved := snap
		m.preFilterScroll = &saved
	}
	m.editCancel = &searchEditSnapshot{
		search: m.filter.search,
		scroll: snap,
	}
	m.searchOpen = true
	m.searchRegex = m.filter.search.Regex()
	m.searchErr = ""
	m.searchInput.SetValue(m.filter.search.Query())
	m.searchInput.CursorEnd()
	cmd := m.searchInput.Focus()
	m.applySearchInputStyles()
	m.resizeTable()
	m.syncFromStore()
	return cmd
}

func (m Model) updateSearchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.ForceQuit):
		return m.initiateQuit()

	case key.Matches(msg, m.keys.Back):
		cmd := m.cancelSearchEdit()
		return m, cmd

	case key.Matches(msg, m.keys.Confirm):
		if !m.searchRegex && strings.HasPrefix(m.searchInput.Value(), "?") {
			desc := strings.TrimSpace(strings.TrimPrefix(m.searchInput.Value(), "?"))
			cancelCmd := m.cancelSearchEdit()
			openCmd := m.openNLFilter(desc)
			return m, batchCmds(cancelCmd, openCmd)
		}
		if m.searchErr != "" {
			// Keep search bar open on invalid regex so the user can fix it or press esc.
			return m, nil
		}
		m.searchOpen = false
		m.searchInput.Blur()
		m.editCancel = nil
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.resizeTable()
		cmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		m.updateEmptyText()
		return m, cmd

	case key.Matches(msg, m.keys.ToggleRegex):
		m.searchRegex = !m.searchRegex
		cmd := m.applySearchQuery(m.searchInput.Value(), m.searchRegex, false)
		m.applySearchInputStyles()
		return m, cmd
	}

	return m.updateSearchInput(msg)
}

func (m Model) updateSearchInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	prevVal := m.searchInput.Value()
	var inputCmd tea.Cmd
	m.searchInput, inputCmd = m.searchInput.Update(msg)
	newVal := m.searchInput.Value()

	var searchCmd tea.Cmd
	if newVal != prevVal {
		if !m.searchRegex && strings.HasPrefix(newVal, "?") {
			// Leading '?' in plain search selects natural-language filter mode
			// (`/?`); keep SearchQuery() intact and wait for Enter before
			// launching AI translation so we never run a bogus substring scan.
			m.searchErr = ""
		} else {
			searchCmd = m.applySearchQuery(newVal, m.searchRegex, true)
		}
		m.applySearchInputStyles()
	}

	if inputCmd != nil && searchCmd != nil {
		return m, tea.Batch(inputCmd, searchCmd)
	}
	if searchCmd != nil {
		return m, searchCmd
	}
	return m, inputCmd
}

func (m *Model) applySearchQuery(query string, isRegex, debounce bool) tea.Cmd {
	compiled, err := filter.CompileSearch(query, isRegex)
	if err != nil {
		// Invalid input shows an error and keeps the last valid filter active.
		m.searchErr = ingest.StripControl(err.Error())
		return nil
	}
	m.searchErr = ""
	if compiled.Equal(m.filter.search) {
		return nil
	}
	m.filter.search = compiled
	if m.traceActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		m.resetFilterCache()
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if debounce {
		return m.scheduleFilterScan()
	}
	return m.startFilterScan()
}

func (m *Model) cancelSearchEdit() tea.Cmd {
	m.searchOpen = false
	m.searchInput.Blur()
	m.searchErr = ""

	saved := m.editCancel
	m.editCancel = nil
	if saved == nil {
		m.resizeTable()
		cmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		return cmd
	}

	m.searchRegex = saved.search.Regex()
	m.searchInput.SetValue(saved.search.Query())
	m.applySearchInputStyles()
	m.resizeTable()

	if saved.search.Equal(m.filter.search) {
		m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		cmd := m.flushPendingFilterDebounce()
		m.syncFromStore()
		m.updateEmptyText()
		return cmd
	}

	m.filter.search = saved.search
	m.table.RestorePosition(saved.scroll.follow, saved.scroll.selectedSeq, saved.scroll.cursor, saved.scroll.offset)
	if m.traceActive() {
		m.resetFilterCache()
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		m.resetFilterCache()
		m.preFilterScroll = nil
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	return m.startFilterScan()
}

func (m *Model) handleLevelKey(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	switch {
	case key.Matches(msg, m.keys.ToggleDebug):
		return m.toggleLevel(parser.LevelDebug), true
	case key.Matches(msg, m.keys.ToggleInfo):
		return m.toggleLevel(parser.LevelInfo), true
	case key.Matches(msg, m.keys.ToggleWarn):
		return m.toggleLevel(parser.LevelWarn), true
	case key.Matches(msg, m.keys.ToggleError):
		return m.toggleLevel(parser.LevelError), true
	case key.Matches(msg, m.keys.ErrorsOnly):
		return m.toggleErrorsOnly(), true
	default:
		return nil, false
	}
}

func (m *Model) toggleLevel(lvl parser.Level) tea.Cmd {
	// Any manual 1-4 toggle supersedes a saved pre-errors-only snapshot.
	m.hasPreErrorsLevels = false
	m.preErrorsLevels = filter.AllLevels()
	return m.applyLevelFilter(m.filter.levels.Toggle(lvl))
}

// toggleErrorsOnly switches between ERROR-only and the previous level set.
//
// State transitions:
//   - If not currently ERROR-only: saves the current non-empty level set and
//     activates filter.ErrorsOnly().
//   - If already ERROR-only with a saved pre-'e' level set: restores that set.
//   - If already ERROR-only without a saved pre-'e' set (for example, reached
//     manually via 1/2/3 or via 4 from all-disabled, or entered from
//     all-disabled): restores filter.AllLevels() so pressing 'e' always exits
//     ERROR-only cleanly.
func (m *Model) toggleErrorsOnly() tea.Cmd {
	if m.filter.levels.IsErrorsOnly() {
		target := filter.AllLevels()
		if m.hasPreErrorsLevels && !m.preErrorsLevels.IsErrorsOnly() && !m.preErrorsLevels.NoneEnabled() {
			target = m.preErrorsLevels
		}
		m.hasPreErrorsLevels = false
		m.preErrorsLevels = filter.AllLevels()
		return m.applyLevelFilter(target)
	}

	if !m.filter.levels.NoneEnabled() {
		m.preErrorsLevels = m.filter.levels
		m.hasPreErrorsLevels = true
	} else {
		m.preErrorsLevels = filter.AllLevels()
		m.hasPreErrorsLevels = false
	}
	return m.applyLevelFilter(filter.ErrorsOnly())
}

func (m *Model) applyLevelFilter(next filter.LevelFilter) tea.Cmd {
	if next.Equal(m.filter.levels) {
		return nil
	}
	// Capture preFilterScroll only on the unfiltered -> filtered transition.
	if !m.filterActive() {
		snap := m.captureScroll()
		m.preFilterScroll = &snap
	}
	m.filter.levels = next
	if m.traceActive() {
		m.resetFilterCache()
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		m.resetFilterCache()
		m.preFilterScroll = nil
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	return m.startFilterScan()
}

func (m *Model) openServicePicker() tea.Cmd {
	m.servicePickerOpen = true
	m.servicePicker.SetSize(m.width, m.height)
	opts, emptyMsg := m.servicePickerOptions()
	return m.servicePicker.Open(opts, m.filter.services.Services(), emptyMsg)
}

func (m *Model) refreshServicePickerOptions() {
	if !m.servicePickerOpen {
		return
	}
	opts, _ := m.servicePickerOptions()
	m.servicePicker.Refresh(opts, m.filter.services.Services())
}

func (m Model) servicePickerOptions() ([]overlays.ServiceOption, string) {
	if m.traceActive() {
		counts := make(map[string]overlays.ServiceOption)
		for i := range m.trace.entries {
			e := m.trace.entries[i].Entry
			if e.Service == "" {
				continue
			}
			opt := counts[e.Service]
			opt.Name = e.Service
			opt.Count++
			if e.Level == parser.LevelError {
				opt.ErrorCount++
			}
			counts[e.Service] = opt
		}
		if len(counts) == 0 {
			return nil, "No services in this trace."
		}
		opts := make([]overlays.ServiceOption, 0, len(counts))
		for _, opt := range counts {
			opts = append(opts, opt)
		}
		return opts, "No services in this trace."
	}

	if m.store == nil {
		return nil, "No services found in live buffer."
	}
	summaries := m.store.Services()
	if len(summaries) == 0 {
		return nil, "No services found in live buffer."
	}
	opts := make([]overlays.ServiceOption, len(summaries))
	for i, s := range summaries {
		opts[i] = overlays.ServiceOption{
			Name:       s.Name,
			Count:      s.Count,
			ErrorCount: s.ErrorCount,
		}
	}
	return opts, "No services found in live buffer."
}

func (m Model) updateServicePickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		m.servicePickerOpen = false
		m.servicePicker.Close()
		return m, nil

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		selected, apply := m.servicePicker.Confirm()
		if !apply {
			return m, nil
		}
		m.servicePickerOpen = false
		m.servicePicker.Close()
		return m, m.applyServiceFilter(filter.NewServiceFilter(selected...))
	}

	// Note: ctrl+p is intentionally NOT bound here; it is reserved for the
	// command palette (M5.6).
	switch msg.String() {
	case "tab":
		m.servicePicker.ToggleSelected()
		return m, nil
	case "up", "ctrl+k":
		m.servicePicker.MoveUp(1)
		return m, nil
	case "down", "ctrl+j":
		m.servicePicker.MoveDown(1)
		return m, nil
	case "pgup":
		m.servicePicker.PageUp()
		return m, nil
	case "pgdown":
		m.servicePicker.PageDown()
		return m, nil
	case "home":
		m.servicePicker.GotoTop()
		return m, nil
	case "end":
		m.servicePicker.GotoBottom()
		return m, nil
	case "ctrl+p":
		return m, nil
	}

	cmd := m.servicePicker.UpdateInput(msg)
	return m, cmd
}

func (m *Model) applyServiceFilter(next filter.ServiceFilter) tea.Cmd {
	if next.Equal(m.filter.services) {
		return nil
	}
	// Capture preFilterScroll only on the unfiltered -> filtered transition so
	// switching or refining an active service filter never overwrites it.
	if !m.filterActive() {
		snap := m.captureScroll()
		m.preFilterScroll = &snap
	}
	m.filter.services = next
	if m.traceActive() {
		m.resetFilterCache()
		if !m.filterActive() {
			m.preFilterScroll = nil
		}
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	if !m.filterActive() {
		m.resetFilterCache()
		m.preFilterScroll = nil
		m.syncFromStore()
		m.updateEmptyText()
		return m.startHeatmapScan()
	}
	return m.startFilterScan()
}

func (m *Model) clearFiltersAndRestore() tea.Cmd {
	m.searchErr = ""
	m.searchRegex = false
	m.searchInput.SetValue("")
	m.exprErr = ""
	m.exprInput.SetValue("")
	m.filter.search = filter.Search{}
	m.filter.expr = filter.Expression{}
	m.filter.levels = filter.AllLevels()
	m.filter.services = filter.AllServices()
	m.preErrorsLevels = filter.AllLevels()
	m.hasPreErrorsLevels = false
	m.applySearchInputStyles()
	m.applyExprInputStyles()

	m.resetFilterCache()
	m.resizeTable()
	if m.preFilterScroll != nil {
		s := *m.preFilterScroll
		m.table.RestorePosition(s.follow, s.selectedSeq, s.cursor, s.offset)
		m.preFilterScroll = nil
	}
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

// filterActive reports whether any filter in the single filtered-sequence seam
// is active (search, structured expressions, level toggles, or service picker).
func (m Model) filterActive() bool {
	return m.filter.levels.Active() || m.filter.services.Active() || m.filter.expr.Active() || m.filter.search.Active()
}

// activeFilterMatcher returns the composed predicate for the single
// filtered-sequence seam in cheapest-first short-circuit order.
func (m Model) activeFilterMatcher() filter.Matcher {
	var matchers [4]filter.Matcher
	n := 0
	if m.filter.levels.Active() {
		matchers[n] = m.filter.levels
		n++
	}
	if m.filter.services.Active() {
		matchers[n] = m.filter.services
		n++
	}
	if m.filter.expr.Active() {
		matchers[n] = m.filter.expr
		n++
	}
	if m.filter.search.Active() {
		matchers[n] = m.filter.search
		n++
	}
	return filter.And(matchers[:n]...)
}

func (m *Model) resetFilterCache() {
	m.filter.gen++
	m.filter.debouncePending = false
	m.filter.pending = false
	m.filter.hasCachedSeqs = false
	m.filter.seqs = nil
	m.filter.upToSeq = 0
}

func (m *Model) scheduleFilterScan() tea.Cmd {
	m.filter.gen++
	if m.store == nil {
		m.filter.debouncePending = false
		m.filter.pending = false
		m.filter.hasCachedSeqs = true
		m.filter.seqs = nil
		m.filter.upToSeq = 0
		m.updateEmptyText()
		return nil
	}
	m.filter.debouncePending = true
	m.filter.pending = true
	m.updateEmptyText()
	return filterDebounceCmd(m.ctx, m.filterDebounce, m.filter.gen)
}

func (m *Model) flushPendingFilterDebounce() tea.Cmd {
	if !m.filter.debouncePending {
		return nil
	}
	if m.traceActive() || !m.filterActive() {
		m.filter.debouncePending = false
		return nil
	}
	return m.startFilterScan()
}

func (m *Model) startFilterScan() tea.Cmd {
	m.filter.gen++
	m.filter.debouncePending = false
	if m.store == nil {
		m.filter.pending = false
		m.filter.hasCachedSeqs = true
		m.filter.seqs = nil
		m.filter.upToSeq = 0
		m.updateEmptyText()
		return nil
	}
	m.filter.pending = true
	upperSeq := uint64(0)
	if m.paused {
		upperSeq = m.pausedAtSeq
	}
	m.updateEmptyText()
	return filterStoreCmd(m.ctx, m.store, m.activeFilterMatcher(), upperSeq, m.filter.gen)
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
	showBanner := m.diffActive() || m.contextActive() || m.traceActive()
	showSearchBar := !m.diffActive() && !m.waterfallActive() && !m.contextActive() && (m.searchOpen || m.filter.search.Active())
	showExprBar := !m.diffActive() && !m.waterfallActive() && !m.contextActive() && (m.exprOpen || m.filter.expr.Active())
	return computeScreenLayoutWithAIOptions(m.width, m.height, m.heatmapDesired(), m.aiSidebarOpen, m.ai.fullscreen, showBanner, showSearchBar, showExprBar, hasSources, hasErr)
}

func (m *Model) resizeTable() {
	lay := m.currentLayout()
	mainW := lay.mainW
	if mainW <= 0 {
		mainW = lay.contentW
	}
	m.heatmap.comp.SetHideSummary(lay.hideHeatmapSummary)
	m.heatmap.comp.SetWidth(mainW)
	m.table.SetSize(mainW, lay.tableHeight)
	m.waterfall.SetSize(mainW, lay.tableHeight)
	m.diffView.SetSize(mainW, lay.tableHeight)
	if m.aiSidebarOpen {
		m.ai.chat.SetOverlay(lay.aiOverlay)
		m.ai.chat.SetFullscreen(lay.aiFullscreen)
		m.ai.chat.SetSize(lay.aiSidebarW, lay.aiSidebarH)
	}
}

func (m *Model) togglePause() tea.Cmd {
	if !m.paused {
		// Sync from the store first so any buffered entries up to this instant
		// are reflected before freezing the upper sequence bound and counter.
		m.syncFromStore()
		m.paused = true
		m.pausedAtSeq = m.stats.NewestSeq
		m.pausedTotalIngest = m.stats.TotalIngested
		m.pausedBeforeFollow = m.table.Follow()
		m.pausedNew = 0
		m.heatmap.pausedEnd = m.heatmapNow()
		m.heatmap.hasPaused = true
		m.heatmap.comp.SetPaused(true)
		m.updateEmptyText()
		return m.startHeatmapScan()
	}

	if m.diffActive() {
		m.paused = false
		m.pausedAtSeq = 0
		m.pausedTotalIngest = 0
		m.pausedBeforeFollow = false
		m.pausedNew = 0
		m.heatmap.pausedEnd = time.Time{}
		m.heatmap.hasPaused = false
		m.heatmap.comp.SetPaused(false)
		m.syncFromStore()
		m.updateEmptyText()
		return nil
	}

	var frozenCount int
	if m.contextActive() {
		frozenCount = len(m.context.entries)
	} else if m.traceActive() {
		frozenCount = len(m.trace.filtered)
	} else if m.filterActive() {
		frozenCount = len(filterSeqBounds(m.filter.seqs, m.stats.OldestSeq, m.pausedAtSeq))
	} else {
		frozenCount = pausedRowCount(m.stats, m.pausedAtSeq)
	}
	atFrozenBottom := frozenCount > 0 && m.table.Cursor() == frozenCount-1
	resumeFollow := m.pausedBeforeFollow || atFrozenBottom

	m.paused = false
	m.pausedAtSeq = 0
	m.pausedTotalIngest = 0
	m.pausedBeforeFollow = false
	m.pausedNew = 0
	m.heatmap.pausedEnd = time.Time{}
	m.heatmap.hasPaused = false
	m.heatmap.comp.SetPaused(false)

	if resumeFollow {
		m.table.GotoBottom()
	} else {
		m.table.SetFollow(false)
	}
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

func (m *Model) updateEmptyText() {
	if m.diffActive() {
		m.updateDiffEmptyText()
		return
	}
	if m.contextActive() {
		if m.paused && m.pausedAtSeq > 0 && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
			m.table.SetEmptyText("Pre-pause entries evicted from buffer. Press space to resume or esc to go back.")
			return
		}
		if !m.context.anchorFound {
			m.table.SetEmptyText("Context anchor entry was evicted from buffer. Press esc to go back.")
			return
		}
		m.table.SetEmptyText("No context entries available. Press esc to go back.")
		return
	}
	if m.waterfallActive() {
		m.updateWaterfallEmptyText()
		return
	}
	if m.traceActive() {
		if m.paused {
			if m.pausedAtSeq > 0 && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
				m.table.SetEmptyText("Pre-pause entries evicted from buffer. Press space to resume or esc to go back.")
				return
			}
			if len(m.trace.entries) == 0 {
				m.table.SetEmptyText(fmt.Sprintf("No paused entries for trace #%s. Press space to resume or esc to go back.", sanitizeInline(m.trace.id)))
				return
			}
		} else if len(m.trace.entries) == 0 {
			m.table.SetEmptyText(fmt.Sprintf("Trace #%s has no live entries in buffer. Press esc to go back.", sanitizeInline(m.trace.id)))
			return
		}
		if m.filterActive() {
			if m.filter.levels.NoneEnabled() {
				m.table.SetEmptyText("No levels enabled (lvl:NONE; unleveled lines hidden). Press 1-4, e, or esc.")
				return
			}
			m.table.SetEmptyText(m.formatNoMatchText("trace entries"))
			return
		}
		return
	}
	if m.paused {
		if m.pausedAtSeq > 0 && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
			m.table.SetEmptyText("Pre-pause entries evicted from buffer. Press space to resume.")
			return
		}
		if m.filterActive() {
			if m.filter.pending && !m.filter.hasCachedSeqs {
				if m.filter.search.Active() {
					m.table.SetEmptyText("Searching...")
				} else {
					m.table.SetEmptyText("Filtering...")
				}
				return
			}
			if m.filter.levels.NoneEnabled() {
				m.table.SetEmptyText("No levels enabled (lvl:NONE; unleveled lines hidden). Press 1-4, e, or esc.")
				return
			}
			m.table.SetEmptyText(m.formatNoMatchText("paused entries"))
			return
		}
		if m.pausedNew > 0 {
			m.table.SetEmptyText(fmt.Sprintf("Paused (+%d new). Press space to resume.", m.pausedNew))
			return
		}
		m.table.SetEmptyText("Paused. Press space to resume.")
		return
	}
	if m.filterActive() {
		if m.filter.pending && !m.filter.hasCachedSeqs {
			if m.filter.search.Active() {
				m.table.SetEmptyText("Searching...")
			} else {
				m.table.SetEmptyText("Filtering...")
			}
			return
		}
		if m.filter.levels.NoneEnabled() {
			m.table.SetEmptyText("No levels enabled (lvl:NONE; unleveled lines hidden). Press 1-4, e, or esc.")
			return
		}
		m.table.SetEmptyText(m.formatNoMatchText("entries"))
		return
	}
	if m.eof {
		m.table.SetEmptyText("Stream ended with no log entries.")
		return
	}
	m.table.SetEmptyText("Waiting for log entries...")
}

func (m Model) formatNoMatchText(subject string) string {
	switch {
	case m.filter.levels.Active() && m.filter.services.Active():
		return fmt.Sprintf("No %s match %s (unleveled/untagged lines hidden).", subject, m.activeFilterSummary())
	case m.filter.levels.Active():
		return fmt.Sprintf("No %s match %s (unleveled lines hidden).", subject, m.activeFilterSummary())
	case m.filter.services.Active():
		return fmt.Sprintf("No %s match %s (untagged lines hidden).", subject, m.activeFilterSummary())
	default:
		return fmt.Sprintf("No %s match %s.", subject, m.activeFilterSummary())
	}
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

func sparklineLayoutForWidth(width int) (bars int, showLabel bool) {
	switch {
	case width >= sparklineWideWidth:
		return sparklineWideBars, true
	case width >= sparklineMedWidth:
		return sparklineMedBars, false
	case width >= sparklineMinWidth:
		return sparklineCompactBars, false
	default:
		return 0, false
	}
}

func (m *Model) resizeSparkline() {
	bars, showLabel := sparklineLayoutForWidth(m.width)
	m.sparkline.SetLayout(bars, showLabel)
}

func (m *Model) syncSparkline() {
	if m.store == nil {
		return
	}
	m.sparkline.SetSnapshot(m.store.Sparkline())
}

func (m *Model) syncFromStore() bool {
	if m.store == nil {
		if m.aiSidebarOpen {
			m.syncAIContext()
		}
		return false
	}
	if !m.eof {
		m.syncSparkline()
	}
	var changed bool
	switch {
	case m.diffActive():
		changed = m.syncDiffStore(false)
	case m.contextActive():
		changed = m.syncContextStore()
	case m.traceActive():
		changed = m.syncTraceStore()
	case m.filterActive():
		changed = m.syncFilteredStore()
	default:
		changed = m.syncUnfilteredStore()
	}
	if m.aiSidebarOpen {
		m.syncAIContext()
	}
	return changed
}

func (m *Model) syncUnfilteredStore() bool {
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
	m.updatePausedCounter(st)
	m.table.ApplySnapshot(totalRows, st.OldestSeq, fetchStart, windowStart, fetched)
	if m.servicePickerOpen {
		m.refreshServicePickerOptions()
	}
	return st != prev
}

func (m *Model) syncFilteredStore() bool {
	prev := m.stats

	// While an async full-buffer scan for a new query is in flight, avoid
	// mixing incremental matches from the new predicate into the previous
	// query's sequence slice. Still refresh stats, pausedNew, and prune any
	// evicted prefix from the currently displayed filtered rows.
	if m.filter.pending {
		if !m.filter.hasCachedSeqs {
			st := m.store.Stats()
			m.stats = st
			m.updatePausedCounter(st)
			if m.servicePickerOpen {
				m.refreshServicePickerOptions()
			}
			return st != prev
		}
		return m.snapshotFilteredViewport(prev)
	}

	if !m.paused {
		m.catchUpFilteredSeqs()
	}
	return m.snapshotFilteredViewport(prev)
}

func (m *Model) catchUpFilteredSeqs() {
	st := m.store.Stats()
	m.filter.seqs = pruneEvictedSeqs(m.filter.seqs, st.OldestSeq)
	if st.LiveEntries == 0 || st.NewestSeq <= m.filter.upToSeq {
		return
	}

	matcher := m.activeFilterMatcher()
	afterSeq := m.filter.upToSeq
	targetSeq := st.NewestSeq
	for afterSeq < targetSeq {
		chunk, _ := m.store.Since(afterSeq, filterScanChunkSize)
		if len(chunk) == 0 {
			break
		}
		for i := range chunk {
			e := chunk[i]
			if e.Seq > targetSeq {
				m.filter.upToSeq = targetSeq
				return
			}
			if matcher.MatchEntry(e.Entry) {
				m.filter.seqs = append(m.filter.seqs, e.Seq)
			}
			afterSeq = e.Seq
		}
	}
	if afterSeq > m.filter.upToSeq {
		m.filter.upToSeq = afterSeq
	}
}

func (m *Model) snapshotFilteredViewport(prev store.Stats) bool {
	var fetchStart, windowStart, totalRows, anchorIdx int
	st, fetched := m.store.SnapshotSeqs(func(s store.Stats) []uint64 {
		var upper uint64
		if m.paused {
			upper = m.pausedAtSeq
		}
		liveSeqs := filterSeqBounds(m.filter.seqs, s.OldestSeq, upper)
		totalRows = len(liveSeqs)
		anchorIdx = resolveFilteredAnchor(m.table, liveSeqs)
		var end int
		fetchStart, windowStart, end = m.table.FetchFilteredBounds(totalRows, anchorIdx)
		if fetchStart >= end {
			return nil
		}
		return liveSeqs[fetchStart:end]
	})
	m.stats = st
	m.filter.seqs = pruneEvictedSeqs(m.filter.seqs, st.OldestSeq)
	m.updatePausedCounter(st)
	m.table.ApplyFilteredSnapshot(totalRows, anchorIdx, fetchStart, windowStart, fetched)
	if m.servicePickerOpen {
		m.refreshServicePickerOptions()
	}
	m.updateEmptyText()
	return st != prev
}

func (m *Model) updatePausedCounter(st store.Stats) {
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
}

func filterSeqBounds(seqs []uint64, oldestSeq, pausedUpper uint64) []uint64 {
	if len(seqs) == 0 || oldestSeq == 0 {
		return nil
	}
	start := sort.Search(len(seqs), func(i int) bool {
		return seqs[i] >= oldestSeq
	})
	if start >= len(seqs) {
		return nil
	}
	sub := seqs[start:]
	if pausedUpper > 0 {
		end := sort.Search(len(sub), func(i int) bool {
			return sub[i] > pausedUpper
		})
		sub = sub[:end]
	}
	return sub
}

func truncateSeqsAbove(seqs []uint64, maxSeq uint64) []uint64 {
	if len(seqs) == 0 {
		return nil
	}
	if maxSeq == 0 {
		return nil
	}
	end := sort.Search(len(seqs), func(i int) bool {
		return seqs[i] > maxSeq
	})
	if end == 0 {
		return nil
	}
	return seqs[:end]
}

func pruneEvictedSeqs(seqs []uint64, oldestSeq uint64) []uint64 {
	if len(seqs) == 0 {
		return seqs
	}
	if oldestSeq == 0 {
		return seqs[:0]
	}
	start := sort.Search(len(seqs), func(i int) bool {
		return seqs[i] >= oldestSeq
	})
	if start == 0 {
		return seqs
	}
	if start >= len(seqs) {
		return seqs[:0]
	}
	// Compact backing array periodically so evicted prefixes never leak memory.
	if start > 1024 && start*2 >= cap(seqs) {
		compacted := make([]uint64, len(seqs)-start)
		copy(compacted, seqs[start:])
		return compacted
	}
	return seqs[start:]
}

func resolveFilteredAnchor(tbl table.Model, liveSeqs []uint64) int {
	if tbl.Follow() || len(liveSeqs) == 0 {
		return -1
	}
	selSeq := tbl.SelectedSeq()
	if selSeq == 0 {
		return -1
	}
	idx := sort.Search(len(liveSeqs), func(i int) bool {
		return liveSeqs[i] >= selSeq
	})
	if idx >= len(liveSeqs) {
		return len(liveSeqs) - 1
	}
	return idx
}

// Stats returns the model's cached store statistics snapshot.
func (m Model) Stats() store.Stats { return m.stats }

// Store returns the backing store wired into the model.
func (m Model) Store() *store.Store { return m.store }

// Mode returns the configured ingestion source mode.
func (m Model) Mode() SourceMode { return m.mode }

// Table returns a value copy of the table component model.
func (m Model) Table() table.Model { return m.table }

// Sparkline returns a value copy of the header 60-second sparkline component.
func (m Model) Sparkline() sparkline.Model { return m.sparkline }

// SparklineTickPending reports whether an idle 60 s sparkline decay tick is
// currently scheduled alongside the store notification wait.
func (m Model) SparklineTickPending() bool { return m.sparklineTickPending }

// BatchPending reports whether a single-flight batch tick is currently active.
func (m Model) BatchPending() bool { return m.batchPending }

// Paused reports whether table updates are currently paused while ingestion
// continues in the background.
func (m Model) Paused() bool { return m.paused }

// PausedNew returns the number of entries ingested since pause began,
// including entries later evicted by the ring buffer's count or byte limits.
// Returns 0 when not paused.
func (m Model) PausedNew() uint64 { return m.pausedNew }

// SearchOpen reports whether the incremental search input bar is open.
func (m Model) SearchOpen() bool { return m.searchOpen }

// SearchQuery returns the current search input text when the search bar is
// open, or the active compiled search query otherwise.
func (m Model) SearchQuery() string {
	if m.searchOpen {
		return m.searchInput.Value()
	}
	return m.filter.search.Query()
}

// SearchRegex reports whether regex search mode is currently toggled on.
func (m Model) SearchRegex() bool {
	if m.searchOpen {
		return m.searchRegex
	}
	return m.filter.search.Regex()
}

// SearchErr returns the sanitized regex compile error string, if any.
func (m Model) SearchErr() string { return m.searchErr }

// ActiveSearch returns the currently active compiled search matcher.
func (m Model) ActiveSearch() filter.Search { return m.filter.search }

// ActiveLevels returns the currently active level filter.
func (m Model) ActiveLevels() filter.LevelFilter { return m.filter.levels }

// ActiveServices returns the currently active service filter.
func (m Model) ActiveServices() filter.ServiceFilter { return m.filter.services }

// ServicePickerOpen reports whether the floating service picker modal is open.
func (m Model) ServicePickerOpen() bool { return m.servicePickerOpen }

// ServicePicker returns a value copy of the service picker overlay model.
func (m Model) ServicePicker() overlays.ServicePicker { return m.servicePicker }

// ThemePickerOpen reports whether the floating theme picker modal is open.
func (m Model) ThemePickerOpen() bool { return m.themePickerOpen }

// ThemePicker returns a value copy of the theme picker overlay model.
func (m Model) ThemePicker() overlays.ThemePicker { return m.themePicker }

// ErrorsOnly reports whether ERROR is currently the sole enabled level.
func (m Model) ErrorsOnly() bool { return m.filter.levels.IsErrorsOnly() }

// FilterPending reports whether an async full-buffer filter scan (or its
// pending debounce tick) is in flight.
func (m Model) FilterPending() bool { return m.filter.pending }

// FilterDebouncePending reports whether a debounced text-input filter tick is
// currently scheduled and waiting to trigger a full-buffer scan.
func (m Model) FilterDebouncePending() bool { return m.filter.debouncePending }

// FilterGen returns the current async filter generation counter.
func (m Model) FilterGen() uint64 { return m.filter.gen }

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

func (m Model) openQuitDialog() (tea.Model, tea.Cmd) {
	m.quitOpen = true
	m.quit.Reset()
	m.quit.SetSize(m.width, m.height)
	return m, nil
}

func (m Model) initiateQuit() (tea.Model, tea.Cmd) {
	m.quitting = true
	m.quitOpen = false
	m.cancelAIStream(false)
	m.closeNLFilter()
	m.closeExportDialog()
	m.clearNotice()
	m.batchPending = false
	m.batchGen++
	m.sparklineTickPending = false
	m.sparklineGen++
	m.filter.debouncePending = false
	m.filter.pending = false
	m.filter.gen++
	m.invalidateHeatmap()
	return m, tea.Quit
}

func (m Model) updateQuitKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, m.keys.ForceQuit) {
		return m.initiateQuit()
	}
	if key.Matches(msg, m.keys.Back) {
		m.quitOpen = false
		return m, nil
	}
	switch msg.String() {
	case "y", "Y", "shift+y":
		return m.initiateQuit()
	case "n", "N", "shift+n":
		m.quitOpen = false
		return m, nil
	case "left", "right", "tab", "shift+tab":
		m.quit.Toggle()
		return m, nil
	case "enter", "space":
		if m.quit.SelectedYes() {
			return m.initiateQuit()
		}
		m.quitOpen = false
		return m, nil
	}
	// Ignore all other keys (including 'q') while the quit confirmation is open.
	return m, nil
}

func (m Model) updateWaterfallKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Quit):
		return m.openQuitDialog()

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.ToggleAI):
		return m, m.openAIEntry()

	case key.Matches(msg, m.keys.Confirm):
		if entry, ok := m.waterfall.SelectedEntry(); ok {
			m.inspectorOpen = true
			m.inspector.SetSize(m.width, m.height)
			m.inspector.SetEntry(entry)
		}
		return m, nil

	case key.Matches(msg, m.keys.Back):
		if !m.ai.streaming && m.hasAIUndo() {
			return m, m.undoLastAIAction()
		}
		if m.trace != nil && m.trace.enteredViaWaterfall {
			cmd := m.exitTraceView()
			return m, cmd
		}
		return m, m.exitWaterfallToTrace()

	case key.Matches(msg, m.keys.TracePivot):
		return m, m.exitWaterfallToTrace()

	case key.Matches(msg, m.keys.Waterfall):
		return m, nil

	case key.Matches(msg, m.keys.Context):
		return m, m.openContextFromWaterfall()

	case key.Matches(msg, m.keys.CopyLine):
		return m, m.copySelectedLine()

	case key.Matches(msg, m.keys.CopyTrace):
		return m, m.copySelectedTrace()

	case key.Matches(msg, m.keys.Export):
		return m, m.openExportDialog()

	case key.Matches(msg, m.keys.MarkTrace):
		return m, m.markSelectedTrace()

	case key.Matches(msg, m.keys.DiffTraces):
		return m, m.openDiff()

	case key.Matches(msg, m.keys.NextError):
		m.jumpError(true)
		return m, nil

	case key.Matches(msg, m.keys.PrevError):
		m.jumpError(false)
		return m, nil

	case key.Matches(msg, m.keys.Pause):
		return m, m.togglePause()

	case key.Matches(msg, m.keys.Down):
		m.waterfall.MoveDown(1)
	case key.Matches(msg, m.keys.Up):
		m.waterfall.MoveUp(1)
	case key.Matches(msg, m.keys.HalfPageDown):
		m.waterfall.HalfPageDown()
	case key.Matches(msg, m.keys.HalfPageUp):
		m.waterfall.HalfPageUp()
	case key.Matches(msg, m.keys.PageDown):
		m.waterfall.PageDown()
	case key.Matches(msg, m.keys.PageUp):
		m.waterfall.PageUp()
	case key.Matches(msg, m.keys.GotoTop):
		m.waterfall.GotoTop()
	case key.Matches(msg, m.keys.GotoBottom):
		m.waterfall.GotoBottom()
	}
	return m, nil
}

func (m Model) updateInspectorKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.ForceQuit):
		return m.initiateQuit()

	case key.Matches(msg, m.keys.Back):
		m.inspectorOpen = false
		return m, nil

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.CopyLine):
		return m, m.copySelectedLine()

	case key.Matches(msg, m.keys.CopyTrace):
		return m, m.copySelectedTrace()

	case key.Matches(msg, m.keys.PinField):
		return m, m.openFieldPicker()

	case key.Matches(msg, m.keys.ToggleRaw):
		m.inspector.ToggleMode()
	case key.Matches(msg, m.keys.Down):
		m.inspector.ScrollDown(1)
	case key.Matches(msg, m.keys.Up):
		m.inspector.ScrollUp(1)
	case key.Matches(msg, m.keys.HalfPageDown):
		m.inspector.HalfPageDown()
	case key.Matches(msg, m.keys.HalfPageUp):
		m.inspector.HalfPageUp()
	case key.Matches(msg, m.keys.PageDown):
		m.inspector.PageDown()
	case key.Matches(msg, m.keys.PageUp):
		m.inspector.PageUp()
	case key.Matches(msg, m.keys.GotoTop):
		m.inspector.GotoTop()
	case key.Matches(msg, m.keys.GotoBottom):
		m.inspector.GotoBottom()
	case key.Matches(msg, m.keys.ScrollLeft):
		m.inspector.ScrollLeft(inspector.DefaultHorizStep)
	case key.Matches(msg, m.keys.ScrollRight):
		m.inspector.ScrollRight(inspector.DefaultHorizStep)
	case key.Matches(msg, m.keys.ScrollLineStart):
		m.inspector.ScrollLineStart()
	case key.Matches(msg, m.keys.ScrollLineEnd):
		m.inspector.ScrollLineEnd()
	}
	return m, nil
}

func (m Model) updateHelpKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.ForceQuit):
		return m.initiateQuit()

	case key.Matches(msg, m.keys.Help), key.Matches(msg, m.keys.Back):
		m.helpOpen = false
		return m, nil

	case key.Matches(msg, m.keys.Down):
		m.help.ScrollDown(1)
	case key.Matches(msg, m.keys.Up):
		m.help.ScrollUp(1)
	case key.Matches(msg, m.keys.HalfPageDown):
		m.help.HalfPageDown()
	case key.Matches(msg, m.keys.HalfPageUp):
		m.help.HalfPageUp()
	case key.Matches(msg, m.keys.PageDown):
		m.help.PageDown()
	case key.Matches(msg, m.keys.PageUp):
		m.help.PageUp()
	case key.Matches(msg, m.keys.GotoTop):
		m.help.GotoTop()
	case key.Matches(msg, m.keys.GotoBottom):
		m.help.GotoBottom()
	}
	return m, nil
}

// Quitting reports whether the model has initiated a quit.
func (m Model) Quitting() bool { return m.quitting }

// QuitOpen reports whether the quit confirmation dialog is currently visible.
func (m Model) QuitOpen() bool { return m.quitOpen }

// QuitSelectedYes reports whether "Yep!" is selected in the quit dialog.
func (m Model) QuitSelectedYes() bool { return m.quit.SelectedYes() }

// HelpOpen reports whether the floating help overlay is currently visible.
func (m Model) HelpOpen() bool { return m.helpOpen }

// HelpOffset returns the current vertical scroll offset of the help overlay.
func (m Model) HelpOffset() int { return m.help.Offset() }

// InspectorOpen reports whether the floating JSON inspector is currently visible.
func (m Model) InspectorOpen() bool { return m.inspectorOpen }

// Inspector returns a value copy of the inspector component model.
func (m Model) Inspector() inspector.Model { return m.inspector }

func filterDebounceCmd(ctx context.Context, d time.Duration, gen uint64) tea.Cmd {
	if d <= 0 {
		d = DefaultFilterDebounce
	}
	return func() tea.Msg {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return FilterDebounceMsg{Gen: gen}
		}
	}
}

func filterStoreCmd(
	ctx context.Context,
	st *store.Store,
	matcher filter.Matcher,
	upperSeq uint64,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		initial := st.Stats()
		scanEnd := initial.NewestSeq
		if upperSeq > 0 && upperSeq < scanEnd {
			scanEnd = upperSeq
		}
		if scanEnd == 0 || initial.LiveEntries == 0 || initial.OldestSeq > scanEnd {
			return FilterResultMsg{Gen: gen, UpToSeq: scanEnd}
		}

		var seqs []uint64
		afterSeq := uint64(0)
		lastSeq := uint64(0)
		for {
			if ctx.Err() != nil {
				return nil
			}
			chunk, _ := st.Since(afterSeq, filterScanChunkSize)
			if len(chunk) == 0 {
				break
			}
			done := false
			for i := range chunk {
				e := chunk[i]
				if e.Seq > scanEnd {
					done = true
					break
				}
				if matcher.MatchEntry(e.Entry) {
					seqs = append(seqs, e.Seq)
				}
				lastSeq = e.Seq
			}
			if done || lastSeq >= scanEnd {
				break
			}
			afterSeq = lastSeq
		}
		upTo := scanEnd
		if lastSeq > upTo {
			upTo = lastSeq
		}
		return FilterResultMsg{
			Gen:     gen,
			Seqs:    seqs,
			UpToSeq: upTo,
		}
	}
}

func waitStoreUpdateCmd(ctx context.Context, notify <-chan struct{}) tea.Cmd {
	return waitStoreOrSparklineCmd(ctx, notify, 0, 0, false)
}

func waitStoreOrSparklineCmd(
	ctx context.Context,
	notify <-chan struct{},
	sparkInterval time.Duration,
	sparkGen uint64,
	decayActive bool,
) tea.Cmd {
	return func() tea.Msg {
		if !decayActive {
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
		// Fast-path: deliver any already-pending store notification immediately.
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-notify:
			if !ok {
				return nil
			}
			return StoreUpdatedMsg{}
		default:
		}
		if sparkInterval <= 0 {
			sparkInterval = DefaultSparklineInterval
		}
		timer := time.NewTimer(sparkInterval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-notify:
			if !ok {
				return nil
			}
			return StoreUpdatedMsg{}
		case <-timer.C:
			return SparklineTickMsg{Gen: sparkGen}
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
