package ui

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/fantasy"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/components/aichat"
	"github.com/aminshahid573/tracepipe/internal/ui/components/diff"
	"github.com/aminshahid573/tracepipe/internal/ui/components/waterfall"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	// DefaultAISpinnerInterval is the single shared animation clock cadence
	// while an AI response or tool badge is actively spinning.
	DefaultAISpinnerInterval = 100 * time.Millisecond

	aiStreamChanBuffer  = 64
	aiStreamMaxCoalesce = 32
)

type aiStreamEventKind uint8

const (
	aiEventReasoningStart aiStreamEventKind = iota
	aiEventReasoningDelta
	aiEventReasoningEnd
	aiEventTextDelta
	aiEventToolCall
	aiEventToolResult
	aiEventAction
	aiEventDone
)

type aiStreamEvent struct {
	kind     aiStreamEventKind
	delta    string
	toolID   string
	toolName string
	toolArgs string
	toolMeta string
	toolErr  bool
	toolOut  string
	action   ai.Action
	res      *ai.StreamResult
	err      error
}

// AIStreamEventsMsg delivers one or more coalesced streaming events from an
// in-flight AI request for generation Gen.
type AIStreamEventsMsg struct {
	Gen    uint64
	Events []aiStreamEvent
}

// AISpinnerTickMsg advances the single shared AI animation clock for
// generation Gen while at least one AI item is spinning.
type AISpinnerTickMsg struct {
	Gen uint64
}

type aiState struct {
	cfg            ai.Config
	persisted      bool
	getenv         func(string) string
	client         *ai.Client // strictly nil until first AI use (lazy init)
	injectedClient *ai.Client

	chat       aichat.Model
	focused    bool
	fullscreen bool

	setupOpen       bool
	setup           overlays.AISetup
	setupFromPicker bool
	modelOpen       bool
	modelPicker     overlays.AIModelPicker

	pinned             bool
	ctxChip            aichat.ContextChip
	ctxSource          string
	ctxText            string
	ctxEstTokens       int
	pinnedBurst        *HeatmapBucket
	pinnedBurstRes     store.HeatmapResolution
	pendingExplainKind string

	streaming    bool
	streamGen    uint64
	streamCancel context.CancelFunc
	streamCh     <-chan aiStreamEvent

	spinnerInterval time.Duration
	spinGen         uint64
	spinPending     bool

	undoStack []aiUndoEntry
}

func aiConfigFromPersisted(pc config.AIConfig) (ai.Config, bool) {
	n := pc.Normalize()
	if n.IsEmpty() {
		return ai.Config{}, false
	}
	cfg := ai.Config{
		Provider:  ai.ProviderID(n.Provider),
		Model:     n.Model,
		APIKeyEnv: n.APIKeyEnv,
		BaseURL:   n.BaseURL,
	}
	if n.RedactSet {
		v := n.Redact
		cfg.Redact = &v
	}
	return cfg, true
}

func persistedFromAIConfig(cfg ai.Config) config.AIConfig {
	out := config.AIConfig{
		Provider:  string(cfg.Provider),
		Model:     strings.TrimSpace(cfg.Model),
		APIKeyEnv: strings.TrimSpace(cfg.APIKeyEnv),
		BaseURL:   strings.TrimSpace(cfg.BaseURL),
	}
	if cfg.Redact != nil {
		out.RedactSet = true
		out.Redact = *cfg.Redact
	}
	return out.Normalize()
}

func newAIState(cfg Config, th theme.Theme) aiState {
	getenv := cfg.AIGetenv
	if getenv == nil {
		getenv = os.Getenv
	}
	spinInterval := cfg.AISpinnerInterval
	if spinInterval <= 0 {
		spinInterval = DefaultAISpinnerInterval
	}

	aiCfg, persisted := aiConfigFromPersisted(cfg.AI)
	if cfg.AIConfig != nil {
		aiCfg = *cfg.AIConfig
	}

	mp := overlays.NewAIModelPickerWithTheme(th)
	mp.SetGetenv(getenv)
	st := aiState{
		cfg:             aiCfg,
		persisted:       persisted,
		getenv:          getenv,
		injectedClient:  cfg.AIClient,
		chat:            aichat.NewWithTheme(th),
		setup:           overlays.NewAISetupWithTheme(th, getenv),
		modelPicker:     mp,
		spinnerInterval: spinInterval,
	}
	return st
}

// AIClientInitialized reports whether the lazy ai.Client has been constructed.
// Startup and non-AI workflows keep this false.
func (m Model) AIClientInitialized() bool {
	return m.ai.client != nil
}

// AIGlamourInitialized reports whether the lazy glamour renderer inside the AI
// chat component has been constructed.
func (m Model) AIGlamourInitialized() bool {
	return m.ai.chat.EngineInitialized()
}

// AIConfigured reports whether an AI provider is ready without triggering
// network I/O or fantasy initialization.
func (m Model) AIConfigured() bool {
	return m.aiConfigured()
}

// AIConfig returns the active AI provider configuration.
func (m Model) AIConfig() ai.Config {
	return m.ai.cfg
}

// AIFocused reports whether the AI sidebar currently holds keyboard focus.
func (m Model) AIFocused() bool {
	return m.aiSidebarOpen && m.ai.focused
}

// AIFullscreen reports whether the user has toggled the AI view into
// fullscreen mode.
func (m Model) AIFullscreen() bool {
	return m.aiSidebarOpen && m.ai.fullscreen
}

// SetAIFullscreen enables or disables user-toggled fullscreen AI mode.
func (m *Model) SetAIFullscreen(full bool) tea.Cmd {
	if !m.aiSidebarOpen {
		if !full {
			m.ai.fullscreen = false
			return nil
		}
		m.ai.fullscreen = true
		cmd := m.SetAISidebarOpen(true)
		focusCmd := m.setAIFocused(true)
		return batchCmds(cmd, focusCmd)
	}
	if m.ai.fullscreen == full {
		return nil
	}
	m.ai.fullscreen = full
	m.resizeTable()
	m.resizeSparkline()
	if full {
		return m.setAIFocused(true)
	}
	return nil
}

// ToggleAIFullscreen toggles fullscreen AI mode (opening the AI panel in
// fullscreen if it is currently closed).
func (m *Model) ToggleAIFullscreen() tea.Cmd {
	if !m.aiSidebarOpen {
		return m.SetAIFullscreen(true)
	}
	return m.SetAIFullscreen(!m.ai.fullscreen)
}

// AIStreaming reports whether an AI streaming request is currently in flight.
func (m Model) AIStreaming() bool {
	return m.ai.streaming
}

// AISetupOpen reports whether the compact AI Setup modal is open.
func (m Model) AISetupOpen() bool {
	return m.ai.setupOpen
}

// AISetup returns a value copy of the AI Setup overlay model.
func (m Model) AISetup() overlays.AISetup {
	return m.ai.setup
}

// AIModelPickerOpen reports whether the runtime AI model switcher modal is open.
func (m Model) AIModelPickerOpen() bool {
	return m.ai.modelOpen
}

// AIModelPicker returns a value copy of the AI model picker overlay model.
func (m Model) AIModelPicker() overlays.AIModelPicker {
	return m.ai.modelPicker
}

// AIChat returns a value copy of the AI chat sidebar component.
func (m Model) AIChat() aichat.Model {
	return m.ai.chat
}

// AIContextPinned reports whether the active AI context chip is pinned.
func (m Model) AIContextPinned() bool {
	return m.ai.pinned
}

// AIContextChip returns the currently displayed AI context chip.
func (m Model) AIContextChip() aichat.ContextChip {
	return m.ai.ctxChip
}

func (m Model) aiConfigured() bool {
	if m.ai.injectedClient != nil {
		return m.ai.injectedClient.IsConfigured()
	}
	if m.ai.client != nil {
		return m.ai.client.IsConfigured()
	}
	return m.ai.cfg.IsConfigured(m.ai.getenv)
}

func (m Model) aiMetadata() ai.Metadata {
	if m.ai.injectedClient != nil {
		return m.ai.injectedClient.Metadata()
	}
	if m.ai.client != nil {
		return m.ai.client.Metadata()
	}
	return m.ai.cfg.Metadata()
}

func (m *Model) ensureAIClient() *ai.Client {
	if m.ai.injectedClient != nil {
		return m.ai.injectedClient
	}
	if m.ai.client == nil {
		m.ai.client = ai.NewClient(m.ai.cfg, ai.WithGetenv(m.ai.getenv))
	}
	return m.ai.client
}

func (m Model) persistedAIConfig() config.AIConfig {
	if !m.ai.persisted {
		return config.AIConfig{}
	}
	return persistedFromAIConfig(m.ai.cfg)
}

// ToggleAISidebar toggles the AI sidebar open or closed (e.g. via ctrl+p).
func (m *Model) ToggleAISidebar() tea.Cmd {
	if m.aiSidebarOpen {
		return m.SetAISidebarOpen(false)
	}
	cmd := m.SetAISidebarOpen(true)
	focusCmd := m.setAIFocused(true)
	m.syncAIContext()
	m.syncAIHeader()
	return batchCmds(cmd, focusCmd)
}

// openAIEntry handles pressing 'a': when in DIFF view, pins the active diff
// context; when a heatmap bucket is selected, pins that burst bucket; in all
// other views, opens/focuses the AI sidebar (or model picker when unconfigured).
func (m *Model) openAIEntry() tea.Cmd {
	if m.diffActive() {
		return m.openAIForDiff()
	}
	if m.heatmapVisible() && m.heatmap.selectedBucket >= 0 {
		return m.openAIForBurst(false)
	}
	if !m.aiConfigured() {
		m.ai.pendingExplainKind = ""
		return m.openAIModelPicker()
	}
	if !m.aiSidebarOpen {
		cmd := m.SetAISidebarOpen(true)
		focusCmd := m.setAIFocused(true)
		m.syncAIContext()
		m.syncAIHeader()
		return batchCmds(cmd, focusCmd)
	}
	m.syncAIContext()
	m.syncAIHeader()
	return m.setAIFocused(true)
}

// openAIForDiff opens/focuses the AI sidebar (or model picker if unconfigured)
// and pins the active base/target trace IDs and diff summary so Explain Trace
// Diff runs with a focused regression-diagnosis instruction.
func (m *Model) openAIForDiff() tea.Cmd {
	if !m.aiConfigured() {
		m.ai.pendingExplainKind = "diff"
		return m.openAIModelPicker()
	}
	m.ai.pendingExplainKind = ""
	var openCmd tea.Cmd
	if !m.aiSidebarOpen {
		openCmd = m.SetAISidebarOpen(true)
	}
	m.pinDiffContext()
	focusCmd := m.setAIFocused(true)
	return batchCmds(openCmd, focusCmd)
}

// openAIForBurst attaches the currently selected heatmap bucket (or auto-selects
// the peak burst bucket when autoSelectPeak is true) as pinned AI context and
// opens/focuses the AI sidebar (or model picker if unconfigured).
func (m *Model) openAIForBurst(autoSelectPeak bool) tea.Cmd {
	if m.heatmapVisible() && m.heatmap.selectedBucket < 0 && autoSelectPeak {
		if peakIdx, ok := m.peakHeatmapBucketIndex(); ok {
			m.selectHeatmapBucket(peakIdx)
		}
	}

	// Capture SelectedBucket() BEFORE SetAISidebarOpen(true) because small
	// terminals auto-hide the heatmap (and clear selection) when AI opens.
	chip, source, text, bucket, res, hasBurst := m.snapshotSelectedBurstContext()

	if !m.aiConfigured() {
		if hasBurst {
			m.applyPinnedBurstSnapshot(chip, source, text, bucket, res)
			m.ai.pendingExplainKind = "burst"
		} else {
			m.ai.pendingExplainKind = ""
		}
		return m.openAIModelPicker()
	}

	m.ai.pendingExplainKind = ""
	if hasBurst {
		m.applyPinnedBurstSnapshot(chip, source, text, bucket, res)
	}
	var openCmd tea.Cmd
	if !m.aiSidebarOpen {
		openCmd = m.SetAISidebarOpen(true)
	}
	if hasBurst {
		m.applyPinnedBurstSnapshot(chip, source, text, bucket, res)
	} else {
		m.syncAIContext()
		m.syncAIHeader()
	}
	focusCmd := m.setAIFocused(true)
	return batchCmds(openCmd, focusCmd)
}

func (m *Model) pinDiffContext() {
	idA, idB := m.activeDiffIDs()
	chip := aichat.ContextChip{
		Kind:   "diff",
		Target: fmt.Sprintf("%s vs %s", m.shortTraceLabel(idA), m.shortTraceLabel(idB)),
		Pinned: true,
	}
	m.ai.pinned = true
	m.ai.pinnedBurst = nil
	m.ai.ctxChip = chip
	m.ai.ctxSource = fmt.Sprintf("diff:%s:%s", idA, idB)
	m.ai.ctxText = m.buildDiffContextText()
	m.ai.ctxEstTokens = ai.EstimateTokens(m.ai.ctxText)
	m.ai.chat.SetContextChip(chip)
	m.syncAIHeader()
}

func (m Model) activeDiffIDs() (string, string) {
	var idA, idB string
	if m.diff != nil {
		idA = m.diff.idA
		idB = m.diff.idB
	}
	if idA == "" {
		idA = m.markA
	}
	if idB == "" {
		idB = m.markB
	}
	return idA, idB
}

func (m Model) peakHeatmapBucketIndex() (int, bool) {
	snap := m.heatmap.comp.Snapshot()
	if !snap.HasActivity() {
		return -1, false
	}
	bestErrIdx := -1
	var bestErrCnt uint64
	var bestErrTotal uint64
	bestAnyIdx := -1
	var bestAnyTotal uint64
	for i := 0; i < store.HeatmapBuckets; i++ {
		errCnt := snap.Rows[store.HeatmapRowError].Counts[i]
		tot := snap.ColTotals[i]
		if errCnt > bestErrCnt || (errCnt > 0 && errCnt == bestErrCnt && tot >= bestErrTotal) {
			bestErrCnt = errCnt
			bestErrTotal = tot
			bestErrIdx = i
		}
		if tot > bestAnyTotal || (tot > 0 && tot == bestAnyTotal) {
			bestAnyTotal = tot
			bestAnyIdx = i
		}
	}
	if bestErrIdx >= 0 {
		return bestErrIdx, true
	}
	if bestAnyIdx >= 0 {
		return bestAnyIdx, true
	}
	return -1, false
}

func (m Model) snapshotSelectedBurstContext() (aichat.ContextChip, string, string, *HeatmapBucket, store.HeatmapResolution, bool) {
	if !m.heatmapVisible() || m.heatmap.selectedBucket < 0 {
		return aichat.ContextChip{}, "", "", nil, "", false
	}
	idx := m.heatmap.selectedBucket
	snap := m.heatmap.comp.Snapshot()
	res := snap.EffectiveResolution()

	chip := aichat.ContextChip{
		Kind:   "burst",
		Pinned: true,
	}
	var source string
	if start, _, ok := snap.BucketRange(idx); ok {
		tsFmt := "15:04:05"
		if res == store.HeatmapResolution60m {
			tsFmt = "15:04"
		}
		chip.Target = start.In(m.TimeZone().Location()).Format(tsFmt)
		source = "burst:" + chip.Target
	} else {
		chip.Target = fmt.Sprintf("bucket#%d", idx)
		source = "burst"
	}
	if idx >= 0 && idx < store.HeatmapBuckets {
		chip.ErrCount = snap.Rows[store.HeatmapRowError].Counts[idx]
		chip.WarnCount = snap.Rows[store.HeatmapRowWarn].Counts[idx]
		chip.HasCounts = true
	}

	bucket := m.SelectedBucket()
	var text string
	if bucket != nil {
		text = buildBurstContextText(bucket, m.HeatmapMode(), string(res))
	} else {
		text = fmt.Sprintf("Selected heatmap burst bucket %s (ERR=%d WRN=%d mode=%s resolution=%s)", chip.Target, chip.ErrCount, chip.WarnCount, m.HeatmapMode(), m.HeatmapResolution())
	}
	return chip, source, text, bucket, res, true
}

func (m *Model) applyPinnedBurstSnapshot(chip aichat.ContextChip, source, text string, bucket *HeatmapBucket, res store.HeatmapResolution) {
	chip.Pinned = true
	m.ai.pinned = true
	m.ai.pinnedBurst = bucket
	m.ai.pinnedBurstRes = res
	m.ai.ctxChip = chip
	m.ai.ctxSource = source
	m.ai.ctxText = text
	m.ai.ctxEstTokens = ai.EstimateTokens(text)
	m.ai.chat.SetContextChip(chip)
	m.syncAIHeader()
}

func (m *Model) setAIFocused(focused bool) tea.Cmd {
	if !m.aiSidebarOpen {
		focused = false
	}
	m.ai.focused = focused
	return m.ai.chat.SetFocused(focused)
}

// ToggleAIContextPin pins or unpins the active context chip so navigating the
// log pane does not replace the pinned context.
func (m *Model) ToggleAIContextPin() {
	m.ai.pinned = !m.ai.pinned
	if m.ai.pinned {
		// If currently pinning a selected heatmap burst bucket, capture its
		// on-demand bucket summary once right now.
		if m.heatmapVisible() && m.heatmap.selectedBucket >= 0 {
			m.captureBurstContextPayload()
		}
		m.ai.ctxChip.Pinned = true
		m.ai.chat.SetContextChip(m.ai.ctxChip)
		m.syncAIHeader()
		return
	}
	m.ai.pinnedBurst = nil
	m.ai.pinnedBurstRes = ""
	m.syncAIContext()
}

func (m *Model) syncAIHeader() {
	meta := m.aiMetadata()
	configured := m.aiConfigured()
	totalTok := m.ai.ctxEstTokens
	for _, it := range m.ai.chat.Items() {
		if it.Kind == aichat.KindUser || it.Kind == aichat.KindAssistant {
			totalTok += ai.EstimateTokens(it.Content)
		}
	}
	m.ai.chat.SetHeader(aichat.HeaderMeta{
		Configured: configured,
		Provider:   string(meta.Provider),
		Model:      meta.Model,
		Locality:   string(meta.Locality),
		Local:      meta.Local,
		Redacted:   meta.Redacted,
		Streaming:  m.ai.streaming,
		EstTokens:  totalTok,
	})
}

// syncAIContext refreshes the active context chip and lightweight context
// payload from the current view state unless the user has pinned the context.
// Always called in Update/mutators, never in View().
func (m *Model) syncAIContext() {
	if !m.aiSidebarOpen {
		return
	}
	if m.ai.pinned {
		m.ai.ctxChip.Pinned = true
		m.ai.chat.SetContextChip(m.ai.ctxChip)
		m.syncAIHeader()
		return
	}

	var chip aichat.ContextChip
	var source, text string

	switch {
	case m.diffActive():
		chip.Kind = "diff"
		aLbl := m.shortTraceLabel(m.diff.idA)
		bLbl := m.shortTraceLabel(m.diff.idB)
		chip.Target = fmt.Sprintf("%s vs %s", aLbl, bLbl)
		source = fmt.Sprintf("diff:%s:%s", m.diff.idA, m.diff.idB)
		text = m.buildDiffContextText()

	case m.waterfallActive():
		chip.Kind = "waterfall"
		chip.Target = m.shortTraceLabel(m.trace.id)
		source = "waterfall:" + m.trace.id
		text = m.buildWaterfallContextText()

	case m.heatmapVisible() && m.heatmap.selectedBucket >= 0:
		chip.Kind = "burst"
		idx := m.heatmap.selectedBucket
		snap := m.heatmap.comp.Snapshot()
		if start, _, ok := snap.BucketRange(idx); ok {
			tsFmt := "15:04:05"
			if snap.EffectiveResolution() == store.HeatmapResolution60m {
				tsFmt = "15:04"
			}
			chip.Target = start.In(m.TimeZone().Location()).Format(tsFmt)
			source = "burst:" + chip.Target
		} else {
			chip.Target = fmt.Sprintf("bucket#%d", idx)
			source = "burst"
		}
		if idx >= 0 && idx < store.HeatmapBuckets {
			chip.ErrCount = snap.Rows[store.HeatmapRowError].Counts[idx]
			chip.WarnCount = snap.Rows[store.HeatmapRowWarn].Counts[idx]
			chip.HasCounts = true
		}
		text = fmt.Sprintf("Selected heatmap burst bucket %s (ERR=%d WRN=%d mode=%s resolution=%s)", chip.Target, chip.ErrCount, chip.WarnCount, m.HeatmapMode(), m.HeatmapResolution())

	default:
		chip.Kind = "log"
		if entry, ok := m.table.SelectedEntry(); ok {
			switch {
			case entry.Entry.TraceID != "":
				chip.Target = m.shortTraceLabel(entry.Entry.TraceID)
				source = "trace:" + entry.Entry.TraceID
			case entry.Entry.Service != "":
				chip.Target = sanitizeInline(entry.Entry.Service)
				source = "service:" + entry.Entry.Service
			default:
				chip.Target = fmt.Sprintf("#%d", entry.Seq)
				source = fmt.Sprintf("seq:%d", entry.Seq)
			}
			text = formatEntryForContext(entry.Seq, entry.Entry.Time, entry.Entry.HasTime, entry.Entry.Level.String(), entry.Entry.Service, entry.Entry.TraceID, entry.Entry.SpanID, entry.Entry.Message, entry.Entry.Raw)
		} else if m.traceActive() {
			chip.Target = m.shortTraceLabel(m.trace.id)
			source = "trace:" + m.trace.id
		} else {
			chip.Target = "stream"
			source = "stream"
		}
	}

	m.ai.ctxChip = chip
	m.ai.ctxSource = source
	m.ai.ctxText = text
	m.ai.ctxEstTokens = ai.EstimateTokens(text)
	m.ai.chat.SetContextChip(chip)
	m.syncAIHeader()
}

func (m *Model) captureBurstContextPayload() {
	bucket := m.SelectedBucket()
	if bucket == nil {
		return
	}
	snap := m.heatmap.comp.Snapshot()
	res := snap.EffectiveResolution()
	m.ai.pinnedBurst = bucket
	m.ai.pinnedBurstRes = res
	m.ai.ctxText = buildBurstContextText(bucket, m.HeatmapMode(), string(res))
	m.ai.ctxEstTokens = ai.EstimateTokens(m.ai.ctxText)
}

func buildBurstContextText(bucket *HeatmapBucket, mode, res string) string {
	if bucket == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Burst window: %s to %s", bucket.Start.UTC().Format(time.RFC3339), bucket.End.UTC().Format(time.RFC3339))
	if mode != "" || res != "" {
		fmt.Fprintf(&b, " (mode=%s resolution=%s)", mode, res)
	}
	b.WriteByte('\n')
	if len(bucket.CountsByLevel) > 0 {
		keys := make([]string, 0, len(bucket.CountsByLevel))
		for k := range bucket.CountsByLevel {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s=%d", k, bucket.CountsByLevel[k])
		}
		fmt.Fprintf(&b, "Levels: %s\n", strings.Join(parts, " "))
	}
	if len(bucket.CountsByService) > 0 {
		keys := make([]string, 0, len(bucket.CountsByService))
		for k := range bucket.CountsByService {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s=%d", k, bucket.CountsByService[k])
		}
		fmt.Fprintf(&b, "Services: %s\n", strings.Join(parts, " "))
	}
	if len(bucket.SampleTraceIDs) > 0 {
		fmt.Fprintf(&b, "Sample traces: %s\n", strings.Join(bucket.SampleTraceIDs, ", "))
	}
	return b.String()
}

func (m Model) buildDiffContextText() string {
	idA, idB := m.activeDiffIDs()
	if m.diff == nil || m.diff.result == nil {
		if idA == "" && idB == "" {
			return ""
		}
		return fmt.Sprintf("base_trace_id=%s target_trace_id=%s\n", sanitizeInline(idA), sanitizeInline(idB))
	}
	d := m.diff.result
	if d.IDA != "" {
		idA = d.IDA
	}
	if d.IDB != "" {
		idB = d.IDB
	}
	var b strings.Builder
	fmt.Fprintf(&b, "base_trace_id=%s target_trace_id=%s spans=%d->%d errors=%d->%d",
		sanitizeInline(idA), sanitizeInline(idB), d.SpanCountA, d.SpanCountB, d.ErrorCountA, d.ErrorCountB)
	if d.HasTotalDurationA {
		fmt.Fprintf(&b, " base_duration=%s", waterfall.FormatDuration(d.TotalDurationA))
	}
	if d.HasTotalDurationB {
		fmt.Fprintf(&b, " target_duration=%s", waterfall.FormatDuration(d.TotalDurationB))
	}
	if d.HasTotalDelta {
		fmt.Fprintf(&b, " delta=%s", diff.FormatSignedDuration(d.TotalDelta))
	}
	if d.HasTotalDurationA && d.HasTotalDurationB && d.TotalDurationA > 0 {
		fmt.Fprintf(&b, " ratio=%.1fx", float64(d.TotalDurationB)/float64(d.TotalDurationA))
	}
	b.WriteByte('\n')
	limit := len(d.Rows)
	if limit > 40 {
		limit = 40
	}
	for i := 0; i < limit; i++ {
		r := d.Rows[i]
		fmt.Fprintf(&b, "- [%s] service=%s", r.Kind.String(), fallbackDash(sanitizeInline(r.Service)))
		if r.SpanB != nil && r.SpanB.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", sanitizeInline(r.SpanB.SpanID))
		} else if r.SpanA != nil && r.SpanA.SpanID != "" {
			fmt.Fprintf(&b, " span_id=%s", sanitizeInline(r.SpanA.SpanID))
		}
		if r.SpanA != nil && r.SpanB != nil && r.SpanA.SpanID != "" && r.SpanB.SpanID != "" && r.SpanA.SpanID != r.SpanB.SpanID {
			fmt.Fprintf(&b, " base_span_id=%s", sanitizeInline(r.SpanA.SpanID))
		}
		if r.HasDurationA {
			fmt.Fprintf(&b, " base_dur=%s", waterfall.FormatDuration(r.DurationA))
		}
		if r.HasDurationB {
			fmt.Fprintf(&b, " target_dur=%s", waterfall.FormatDuration(r.DurationB))
		}
		if r.HasDelta {
			fmt.Fprintf(&b, " delta=%s", diff.FormatSignedDuration(r.Delta))
		}
		if r.ErrorChange != trace.ErrorNone {
			fmt.Fprintf(&b, " err=%s", r.ErrorChange.String())
		}
		lbl := r.LabelB
		if lbl == "" {
			lbl = r.LabelA
		}
		if lbl != "" {
			fmt.Fprintf(&b, " msg=%q", sanitizeInline(lbl))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (m Model) buildWaterfallContextText() string {
	if m.trace == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Waterfall trace_id=%s events=%d errors=%d", m.trace.id, len(m.trace.entries), m.trace.errorCnt)
	if m.trace.slow {
		fmt.Fprintf(&b, " [SLOW >p95:%s]", formatTraceSpan(m.trace.slowP95))
	}
	b.WriteByte('\n')
	limit := len(m.trace.entries)
	if limit > 50 {
		limit = 50
	}
	for i := 0; i < limit; i++ {
		e := m.trace.entries[i].Entry
		fmt.Fprintf(&b, "%s service=%s span_id=%s", e.Level.String(), e.Service, e.SpanID)
		if e.ParentSpanID != "" {
			fmt.Fprintf(&b, " parent_span_id=%s", e.ParentSpanID)
		}
		if e.HasDuration {
			fmt.Fprintf(&b, " duration=%s", e.Duration)
		}
		fmt.Fprintf(&b, " msg=%s\n", e.Message)
	}
	return b.String()
}

func formatEntryForContext(seq uint64, ts time.Time, hasTime bool, level, svc, traceID, spanID, msg, raw string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "seq=%d", seq)
	if hasTime {
		fmt.Fprintf(&b, " time=%s", ts.UTC().Format(time.RFC3339Nano))
	}
	if level != "" {
		fmt.Fprintf(&b, " level=%s", level)
	}
	if svc != "" {
		fmt.Fprintf(&b, " service=%s", svc)
	}
	if traceID != "" {
		fmt.Fprintf(&b, " trace_id=%s", traceID)
	}
	if spanID != "" {
		fmt.Fprintf(&b, " span_id=%s", spanID)
	}
	if msg != "" {
		fmt.Fprintf(&b, " message=%s", msg)
	}
	if raw != "" {
		fmt.Fprintf(&b, "\nraw: %s", raw)
	}
	return b.String()
}

// --- Setup dialog & runtime model switcher (Crush flow) ---

func (m *Model) openAISetup() tea.Cmd {
	if _, ok := m.ai.cfg.EffectiveProvider(); !ok {
		return m.openAIModelPicker()
	}
	return m.openAISetupFor(m.ai.cfg, false)
}

func (m *Model) openAISetupFor(cfg ai.Config, fromPicker bool) tea.Cmd {
	m.ai.modelOpen = false
	m.ai.modelPicker.Close()
	m.ai.setupOpen = true
	m.ai.setupFromPicker = fromPicker
	m.ai.setup.SetSize(m.width, m.height)
	return m.ai.setup.Open(cfg, m.configPath)
}

func (m *Model) closeAISetup() {
	m.ai.setupOpen = false
	m.ai.setupFromPicker = false
	m.ai.setup.Close()
}

func (m Model) updateAISetupKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		returnToPicker := m.ai.setupFromPicker
		m.closeAISetup()
		if returnToPicker {
			return m, m.openAIModelPicker()
		}
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		cfg, err := m.ai.setup.Validate()
		if err != nil {
			return m, nil
		}
		return m.applyAISetupConfig(cfg, m.ai.setup.Persist())
	}

	return m, m.ai.setup.UpdateInput(msg)
}

func (m Model) applyAISetupConfig(cfg ai.Config, persist bool) (tea.Model, tea.Cmd) {
	m.closeAISetup()
	m.ai.cfg = cfg
	if m.ai.client != nil {
		m.ai.client.UpdateConfig(cfg)
	}
	if m.ai.injectedClient != nil {
		m.ai.injectedClient.UpdateConfig(cfg)
	}

	var saveCmd tea.Cmd
	if persist {
		m.ai.persisted = true
		saveCmd = m.saveConfig()
	}

	openCmd := m.SetAISidebarOpen(true)
	focusCmd := m.setAIFocused(true)
	pendingKind := m.ai.pendingExplainKind
	m.ai.pendingExplainKind = ""
	switch pendingKind {
	case "diff":
		if m.diffActive() {
			m.pinDiffContext()
		} else {
			m.syncAIContext()
			m.syncAIHeader()
		}
	case "burst":
		if m.ai.pinned && m.ai.ctxChip.Kind == "burst" {
			m.ai.chat.SetContextChip(m.ai.ctxChip)
			m.syncAIHeader()
		} else {
			m.syncAIContext()
			m.syncAIHeader()
		}
	default:
		m.syncAIContext()
		m.syncAIHeader()
	}

	meta := m.aiMetadata()
	noticeCmd := m.setTimedNotice(fmt.Sprintf("AI configured: %s/%s (%s)", meta.Provider, meta.Model, meta.Locality))
	return m, batchCmds(batchCmds(saveCmd, openCmd), batchCmds(focusCmd, noticeCmd))
}

func (m *Model) openAIModelPicker() tea.Cmd {
	m.closeAISetup()
	m.ai.modelOpen = true
	m.ai.modelPicker.SetSize(m.width, m.height)
	return m.ai.modelPicker.Open(m.ai.cfg)
}

func (m *Model) closeAIModelPicker() {
	m.ai.modelOpen = false
	m.ai.modelPicker.Close()
}

func (m Model) updateAIModelPickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		m.closeAIModelPicker()
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		choice, ok := m.ai.modelPicker.Confirm(false)
		if !ok {
			m.closeAIModelPicker()
			return m, nil
		}
		return m.applyModelChoice(choice)
	}

	switch msg.String() {
	case "ctrl+e":
		choice, ok := m.ai.modelPicker.Confirm(true)
		if !ok {
			return m, nil
		}
		return m.applyModelChoice(choice)
	case "up", "ctrl+k":
		m.ai.modelPicker.MoveUp()
		return m, nil
	case "down", "ctrl+j":
		m.ai.modelPicker.MoveDown()
		return m, nil
	case "pgup":
		m.ai.modelPicker.PageUp()
		return m, nil
	case "pgdown":
		m.ai.modelPicker.PageDown()
		return m, nil
	}

	return m, m.ai.modelPicker.UpdateInput(msg)
}

func (m Model) applyModelChoice(choice overlays.AIModelChoice) (tea.Model, tea.Cmd) {
	nextCfg := ai.Config{
		Provider: choice.Provider,
		Model:    strings.TrimSpace(ingest.StripControl(choice.Model)),
	}
	if curProv, ok := m.ai.cfg.EffectiveProvider(); ok && curProv == choice.Provider {
		nextCfg.APIKeyEnv = m.ai.cfg.APIKeyEnv
		nextCfg.BaseURL = m.ai.cfg.BaseURL
		nextCfg.Redact = m.ai.cfg.Redact
	}

	if choice.NeedsSetup || choice.EditConfig {
		return m, m.openAISetupFor(nextCfg, true)
	}

	m.closeAIModelPicker()
	return m.applyAISetupConfig(nextCfg, true)
}

// --- Sidebar keyboard interaction & async streaming ---

func (m Model) updateAISidebarKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if key.Matches(msg, m.keys.CommandPalette) {
		return m, m.openCommandPalette()
	}

	if key.Matches(msg, m.keys.Back) {
		if m.ai.streaming {
			m.cancelAIStream(true)
			return m, nil
		}
		if m.hasAIUndo() {
			return m, m.undoLastAIAction()
		}
		if m.ai.fullscreen {
			// On wide terminals where split mode fits, esc exits fullscreen
			// back to the 40-col split sidebar. On narrow terminals (< 110),
			// esc closes the overlay directly.
			if m.width >= aiSidebarMinSplitWidth {
				return m, m.SetAIFullscreen(false)
			}
			return m, m.SetAISidebarOpen(false)
		}
		lay := m.currentLayout()
		if lay.aiOverlay {
			cmd := m.SetAISidebarOpen(false)
			return m, cmd
		}
		return m, m.setAIFocused(false)
	}

	switch msg.String() {
	case "ctrl+f":
		return m, m.ToggleAIFullscreen()

	case "shift+enter", "alt+enter", "ctrl+j":
		return m, m.ai.chat.UpdateInput(msg)

	case "tab":
		lay := m.currentLayout()
		if lay.aiSplit {
			return m, m.setAIFocused(false)
		}
		return m, nil

	case "ctrl+t":
		m.ToggleAIContextPin()
		return m, nil

	case "ctrl+o":
		return m, m.openAIModelPicker()

	case "pgup":
		m.ai.chat.PageUp()
		return m, nil
	case "pgdown":
		m.ai.chat.PageDown()
		return m, nil
	}

	if msg.String() == "enter" || key.Matches(msg, m.keys.Confirm) {
		if !m.aiConfigured() {
			return m, m.openAISetup()
		}
		if m.ai.streaming {
			return m, nil
		}
		prompt := strings.TrimSpace(m.ai.chat.InputValue())
		if prompt == "" {
			// Empty enter expands/collapses the latest error card or thinking block.
			m.ai.chat.ToggleLatestExpandable()
			return m, nil
		}
		m.ai.chat.ClearInput()
		return m, m.startAIStream(prompt)
	}

	// Arrow scrolling when the prompt input is empty; when non-empty (e.g.
	// multiline prompt), arrows navigate inside the textarea editor.
	if m.ai.chat.InputValue() == "" {
		switch msg.String() {
		case "up":
			m.ai.chat.ScrollUp(1)
			return m, nil
		case "down":
			m.ai.chat.ScrollDown(1)
			return m, nil
		}
	}

	return m, m.ai.chat.UpdateInput(msg)
}

// currentAIViewName returns the canonical name of the currently active left
// pane view: "main", "trace", "waterfall", "diff", or "context".
func (m Model) currentAIViewName() string {
	switch {
	case m.diffActive():
		return "diff"
	case m.contextActive():
		return "context"
	case m.waterfallActive():
		return "waterfall"
	case m.traceActive():
		return "trace"
	default:
		return "main"
	}
}

// buildAIViewStateContext builds a compact, deterministic view-state summary
// describing where the user currently is (view, active filter expression,
// selected trace ID) so the model knows when to call return_to_main or other
// view-aware UI actions.
func (m Model) buildAIViewStateContext() string {
	viewName := m.currentAIViewName()

	activeFilter := "none"
	if m.filter.expr.Active() {
		activeFilter = sanitizeInline(m.filter.expr.Raw())
	} else if summary := m.activeFilterSummary(); summary != "" {
		activeFilter = summary
	}

	selectedTrace := "none"
	switch {
	case m.diffActive():
		selectedTrace = fmt.Sprintf("%s vs %s", sanitizeInline(m.diff.idA), sanitizeInline(m.diff.idB))
	case m.contextActive() && m.context.scope == ContextScopeTrace && m.context.scopeValue != "":
		selectedTrace = sanitizeInline(m.context.scopeValue)
	case m.waterfallActive() || m.traceActive():
		if m.trace != nil && m.trace.id != "" {
			selectedTrace = sanitizeInline(m.trace.id)
		}
	default:
		if entry, ok := m.table.SelectedEntry(); ok && entry.Entry.TraceID != "" {
			selectedTrace = sanitizeInline(entry.Entry.TraceID)
		}
	}

	var b strings.Builder
	fmt.Fprintf(&b, "UI state: view=%s active_filter=%s selected_trace_id=%s", viewName, activeFilter, selectedTrace)
	if m.HeatmapActive() {
		fmt.Fprintf(&b, " heatmap=%s/%s", m.HeatmapMode(), m.HeatmapResolution())
	}
	return b.String()
}

func (m *Model) startAIStream(prompt string) tea.Cmd {
	m.cancelAIStream(false)

	// If unpinned and currently scrubbing a heatmap burst bucket, capture its
	// detailed bucket payload on demand before sending.
	if !m.ai.pinned && m.heatmapVisible() && m.heatmap.selectedBucket >= 0 {
		m.captureBurstContextPayload()
	}

	// Build prior conversation messages before appending the new user turn.
	history := m.buildAIConversationHistory()

	meta := m.aiMetadata()
	provName := string(meta.Provider)
	if spec, ok := ai.LookupProvider(provName); ok {
		provName = spec.DisplayName
	}
	m.ai.chat.SetTimeZone(m.TimeZone().Location())
	m.ai.chat.AppendUser(prompt)
	m.ai.chat.BeginAssistantWithMeta(provName, meta.Model, time.Now())

	viewName := m.currentAIViewName()
	viewStateLine := m.buildAIViewStateContext()
	ctxSource := m.ai.ctxSource
	if ctxSource == "" {
		ctxSource = "view:" + viewName
	}
	ctxBody := viewStateLine
	if trimmed := strings.TrimSpace(m.ai.ctxText); trimmed != "" {
		ctxBody = viewStateLine + "\n\n" + trimmed
	}
	ctxIn := &ai.ContextInput{
		Source: ctxSource,
		Text:   ctxBody,
	}

	sysPrompt := ai.DefaultSystemPrompt() + fmt.Sprintf("\n\nCurrent UI view: %s.", viewName)
	switch m.ai.ctxChip.Kind {
	case "diff":
		sysPrompt += "\n\n" + ai.DiffExplainSystemInstruction()
	case "burst":
		sysPrompt += "\n\n" + ai.BurstExplainSystemInstruction()
	}

	client := m.ensureAIClient()
	streamCtx, cancel := context.WithCancel(m.ctx)
	m.ai.streamGen++
	gen := m.ai.streamGen
	m.ai.streaming = true
	m.ai.streamCancel = cancel
	ch := make(chan aiStreamEvent, aiStreamChanBuffer)
	m.ai.streamCh = ch

	m.syncAIHeader()

	// Build strict whitelisted per-turn read-only + UI action tools backed by an
	// immutable snapshot so background tool calls never touch ui.Model directly.
	runner := m.newAIToolRunner(func(act ai.Action) bool {
		select {
		case ch <- aiStreamEvent{kind: aiEventAction, action: act}:
			return true
		case <-streamCtx.Done():
			return false
		}
	})
	toolReg := ai.NewStrictToolRegistry()
	redactOpt := ai.WithToolRedactFunc(func() bool {
		return client.Metadata().Redacted
	})
	_ = ai.RegisterReadOnlyTools(toolReg, runner, redactOpt)
	_ = ai.RegisterUIActionTools(toolReg, runner, redactOpt)

	req := ai.StreamRequest{
		Prompt:       prompt,
		Messages:     history,
		Context:      ctxIn,
		SystemPrompt: sysPrompt,
		Tools:        toolReg.Tools(),
	}

	launchCmd := launchAIStreamCmd(streamCtx, client, req, ch, gen)
	spinCmd := m.ensureAISpinnerClock()
	return batchCmds(launchCmd, spinCmd)
}

func (m Model) buildAIConversationHistory() []fantasy.Message {
	items := m.ai.chat.Items()
	if len(items) == 0 {
		return nil
	}
	msgs := make([]fantasy.Message, 0, len(items))
	for _, it := range items {
		switch it.Kind {
		case aichat.KindUser:
			if strings.TrimSpace(it.Content) != "" {
				msgs = append(msgs, fantasy.NewUserMessage(it.Content))
			}
		case aichat.KindAssistant:
			if !it.Streaming && strings.TrimSpace(it.Content) != "" {
				msgs = append(msgs, fantasy.Message{
					Role: fantasy.MessageRoleAssistant,
					Content: []fantasy.MessagePart{
						fantasy.TextPart{Text: it.Content},
					},
				})
			}
		}
	}
	return msgs
}

func (m *Model) cancelAIStream(markCancelled bool) {
	if m.ai.streamCancel != nil {
		m.ai.streamCancel()
		m.ai.streamCancel = nil
	}
	wasStreaming := m.ai.streaming
	m.ai.streaming = false
	m.ai.streamCh = nil
	m.ai.streamGen++
	if wasStreaming && markCancelled {
		m.ai.chat.CancelAssistant()
	}
	m.stopAISpinnerClockIfIdle()
}

func (m *Model) ensureAISpinnerClock() tea.Cmd {
	if !m.ai.chat.HasSpinning() {
		m.stopAISpinnerClockIfIdle()
		return nil
	}
	if m.ai.spinPending {
		return nil
	}
	m.ai.spinPending = true
	m.ai.spinGen++
	return aiSpinnerTickCmd(m.ctx, m.ai.spinnerInterval, m.ai.spinGen)
}

func (m *Model) stopAISpinnerClockIfIdle() {
	if !m.ai.chat.HasSpinning() {
		m.ai.spinPending = false
		m.ai.spinGen++
	}
}

func (m Model) handleAIStreamEvents(msg AIStreamEventsMsg) (tea.Model, tea.Cmd) {
	if m.quitting || !m.ai.streaming || msg.Gen != m.ai.streamGen {
		return m, nil
	}

	finished := false
	var actionCmds []tea.Cmd
	for _, ev := range msg.Events {
		switch ev.kind {
		case aiEventReasoningStart:
			m.ai.chat.BeginAssistantThinking()

		case aiEventReasoningDelta:
			m.ai.chat.AppendAssistantThinking(ev.delta)

		case aiEventReasoningEnd:
			m.ai.chat.FinishAssistantThinking()

		case aiEventTextDelta:
			m.ai.chat.AppendAssistantDelta(ev.delta)

		case aiEventToolCall:
			args := formatCompactToolArgs(ev.toolName, ev.toolArgs)
			m.ai.chat.AppendToolBadgeWithID(ev.toolID, ev.toolName, args, "", true)

		case aiEventToolResult:
			m.ai.chat.UpdateToolBadgeWithMeta(ev.toolID, ev.toolErr, ev.toolMeta, ev.toolOut)

		case aiEventAction:
			nextModel, actCmd := m.handleAIAction(AIActionMsg{Gen: msg.Gen, Action: ev.action})
			m = nextModel.(Model)
			if actCmd != nil {
				actionCmds = append(actionCmds, actCmd)
			}

		case aiEventDone:
			finished = true
			if m.ai.streamCancel != nil {
				m.ai.streamCancel()
				m.ai.streamCancel = nil
			}
			m.ai.streaming = false
			m.ai.streamCh = nil

			if ev.err != nil {
				if ai.IsCanceled(ev.err) {
					m.ai.chat.CancelAssistant()
				} else {
					finalText := ""
					if ev.res != nil {
						finalText = ev.res.Text
					}
					m.ai.chat.FinishAssistant(finalText, ai.Redact(ingest.StripControl(ev.err.Error())))
				}
			} else {
				finalText := ""
				if ev.res != nil {
					finalText = ev.res.Text
				}
				m.ai.chat.FinishAssistant(finalText, "")
			}
			m.stopAISpinnerClockIfIdle()
		}
	}

	m.syncAIHeader()
	var cmds []tea.Cmd
	cmds = append(cmds, actionCmds...)
	if !finished && m.ai.streamCh != nil {
		cmds = append(cmds, waitAIStreamCmd(m.ctx, m.ai.streamCh, m.ai.streamGen))
		if spin := m.ensureAISpinnerClock(); spin != nil {
			cmds = append(cmds, spin)
		}
	}
	switch len(cmds) {
	case 0:
		return m, nil
	case 1:
		return m, cmds[0]
	default:
		return m, tea.Batch(cmds...)
	}
}

func (m Model) handleAISpinnerTick(msg AISpinnerTickMsg) (tea.Model, tea.Cmd) {
	if m.quitting || !m.ai.spinPending || msg.Gen != m.ai.spinGen {
		return m, nil
	}
	m.ai.spinPending = false
	if !m.ai.chat.AdvanceSpinner() {
		return m, nil
	}
	return m, m.ensureAISpinnerClock()
}

func launchAIStreamCmd(
	ctx context.Context,
	client *ai.Client,
	req ai.StreamRequest,
	ch chan aiStreamEvent,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		go func() {
			defer close(ch)
			send := func(ev aiStreamEvent) bool {
				select {
				case ch <- ev:
					return true
				case <-ctx.Done():
					return false
				}
			}

			res, err := client.Stream(ctx, req, ai.StreamCallbacks{
				OnReasoningStart: func(_ string) error {
					send(aiStreamEvent{kind: aiEventReasoningStart})
					return nil
				},
				OnReasoningDelta: func(_ string, delta string) error {
					if delta == "" {
						return nil
					}
					if !send(aiStreamEvent{kind: aiEventReasoningDelta, delta: delta}) {
						return ctx.Err()
					}
					return nil
				},
				OnReasoningEnd: func(_ string) error {
					send(aiStreamEvent{kind: aiEventReasoningEnd})
					return nil
				},
				OnTextDelta: func(_ string, delta string) error {
					if delta == "" {
						return nil
					}
					if !send(aiStreamEvent{kind: aiEventTextDelta, delta: delta}) {
						return ctx.Err()
					}
					return nil
				},
				OnToolCall: func(call fantasy.ToolCallContent) error {
					send(aiStreamEvent{
						kind:     aiEventToolCall,
						toolID:   call.ToolCallID,
						toolName: call.ToolName,
						toolArgs: call.Input,
					})
					return nil
				},
				OnToolResult: func(result fantasy.ToolResultContent) error {
					var (
						failed bool
						detail string
					)
					switch out := result.Result.(type) {
					case fantasy.ToolResultOutputContentError:
						failed = true
						if out.Error != nil {
							detail = out.Error.Error()
						}
					case fantasy.ToolResultOutputContentText:
						detail = out.Text
					}
					send(aiStreamEvent{
						kind:     aiEventToolResult,
						toolID:   result.ToolCallID,
						toolName: result.ToolName,
						toolMeta: result.ClientMetadata,
						toolErr:  failed,
						toolOut:  detail,
					})
					return nil
				},
			})

			select {
			case ch <- aiStreamEvent{kind: aiEventDone, res: res, err: err}:
			case <-ctx.Done():
			}
		}()

		return readAIStreamEvents(ctx, ch, gen)
	}
}

func waitAIStreamCmd(ctx context.Context, ch <-chan aiStreamEvent, gen uint64) tea.Cmd {
	return func() tea.Msg {
		return readAIStreamEvents(ctx, ch, gen)
	}
}

func readAIStreamEvents(ctx context.Context, ch <-chan aiStreamEvent, gen uint64) tea.Msg {
	select {
	case <-ctx.Done():
		return nil
	case first, ok := <-ch:
		if !ok {
			return AIStreamEventsMsg{
				Gen:    gen,
				Events: []aiStreamEvent{{kind: aiEventDone}},
			}
		}
		events := make([]aiStreamEvent, 1, 8)
		events[0] = first
		if first.kind == aiEventDone {
			return AIStreamEventsMsg{Gen: gen, Events: events}
		}

		// Coalesce immediately available deltas into one UI update turn.
		for len(events) < aiStreamMaxCoalesce {
			select {
			case ev, open := <-ch:
				if !open {
					events = append(events, aiStreamEvent{kind: aiEventDone})
					return AIStreamEventsMsg{Gen: gen, Events: events}
				}
				if (ev.kind == aiEventTextDelta || ev.kind == aiEventReasoningDelta) && events[len(events)-1].kind == ev.kind {
					events[len(events)-1].delta += ev.delta
				} else {
					events = append(events, ev)
				}
				if ev.kind == aiEventDone {
					return AIStreamEventsMsg{Gen: gen, Events: events}
				}
			default:
				return AIStreamEventsMsg{Gen: gen, Events: events}
			}
		}
		return AIStreamEventsMsg{Gen: gen, Events: events}
	}
}

func aiSpinnerTickCmd(ctx context.Context, interval time.Duration, gen uint64) tea.Cmd {
	if interval <= 0 {
		interval = DefaultAISpinnerInterval
	}
	return func() tea.Msg {
		timer := time.NewTimer(interval)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return AISpinnerTickMsg{Gen: gen}
		}
	}
}
