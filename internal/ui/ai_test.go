package ui

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/fantasy"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/config"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	tpParser "github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func uiHasBackgroundSGR(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b || i+1 >= len(s) || s[i+1] != '[' {
			continue
		}
		j := i + 2
		for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == ';') {
			j++
		}
		if j < len(s) && s[j] == 'm' {
			parts := strings.Split(s[i+2:j], ";")
			for k := 0; k < len(parts); k++ {
				n, err := strconv.Atoi(parts[k])
				if err != nil {
					continue
				}
				if n == 38 || n == 58 {
					if k+1 < len(parts) {
						if parts[k+1] == "5" {
							k += 2
						} else if parts[k+1] == "2" {
							k += 4
						}
					}
					continue
				}
				if n == 48 || (n >= 40 && n <= 47) || (n >= 100 && n <= 107) {
					return true
				}
			}
		}
		i = j
	}
	return false
}

type stubLanguageModel struct {
	provider string
	model    string
	streamFn func(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error)
}

func (s *stubLanguageModel) Provider() string { return s.provider }
func (s *stubLanguageModel) Model() string    { return s.model }

func (s *stubLanguageModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return &fantasy.Response{}, nil
}

func (s *stubLanguageModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	if s.streamFn != nil {
		return s.streamFn(ctx, call)
	}
	return func(yield func(fantasy.StreamPart) bool) {
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Root cause: timeout."})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
		yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
	}, nil
}

func (s *stubLanguageModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, nil
}

func (s *stubLanguageModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, nil
}

func newAITestStore() *store.Store {
	st := store.New(store.Config{MaxEntries: 200})
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	entries := []tpParser.Entry{
		{Time: base, HasTime: true, Level: tpParser.LevelInfo, Service: "gateway", TraceID: "trace-aaa111", SpanID: "sp-1", Duration: 120 * time.Millisecond, HasDuration: true, Message: "POST /checkout"},
		{Time: base.Add(20 * time.Millisecond), HasTime: true, Level: tpParser.LevelError, Service: "payment", TraceID: "trace-aaa111", SpanID: "sp-2", ParentSpanID: "sp-1", Duration: 520 * time.Millisecond, HasDuration: true, Message: "card gateway timeout"},
		{Time: base.Add(1 * time.Second), HasTime: true, Level: tpParser.LevelInfo, Service: "gateway", TraceID: "trace-bbb222", SpanID: "sp-3", Duration: 40 * time.Millisecond, HasDuration: true, Message: "GET /health"},
		{Time: base.Add(2 * time.Second), HasTime: true, Level: tpParser.LevelWarn, Service: "inventory", TraceID: "trace-ccc333", SpanID: "sp-4", Duration: 90 * time.Millisecond, HasDuration: true, Message: "low stock"},
	}
	st.AppendBatch(entries)
	return st
}

func toggleAISidebarViaPalette(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	if !m.CommandPaletteOpen() {
		t.Fatal("expected command palette to open")
	}
	for _, r := range "Toggle AI Sidebar" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, cmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	return m, cmd
}

func TestAIZeroConfigLazyStartup(t *testing.T) {
	st := newAITestStore()
	m := NewModel(Config{
		Store: st,
		Mode:  ModeStdin,
		AI: config.AIConfig{
			Provider:  "openai",
			Model:     "gpt-4.1-mini",
			APIKeyEnv: "$OPENAI_API_KEY",
		},
		AIGetenv: func(string) string { return "test-key" },
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(Model)

	if m.AISidebarOpen() || m.AISetupOpen() {
		t.Fatalf("startup must not open AI sidebar or setup dialog: sidebar=%v setup=%v",
			m.AISidebarOpen(), m.AISetupOpen())
	}
	if m.AIClientInitialized() || m.AIGlamourInitialized() {
		t.Fatalf("startup must stay lazy: clientInit=%v glamourInit=%v",
			m.AIClientInitialized(), m.AIGlamourInitialized())
	}
	_ = m.View()
	if m.AIClientInitialized() || m.AIGlamourInitialized() {
		t.Fatalf("non-AI View() must not initialize fantasy or glamour: clientInit=%v glamourInit=%v",
			m.AIClientInitialized(), m.AIGlamourInitialized())
	}
}

func TestAISidebarLayoutWidthsAndPaletteToggle(t *testing.T) {
	st := newAITestStore()
	m := NewModel(Config{
		Store: st,
		Mode:  ModeStdin,
		AIConfig: &ai.Config{
			Provider: ai.ProviderOllama,
			Model:    "llama3.2",
		},
		AIGetenv: func(string) string { return "" },
	})

	cases := []struct {
		width     int
		height    int
		wantSplit bool
		wantOver  bool
		wantSideW int
	}{
		{width: 80, height: 24, wantSplit: false, wantOver: true, wantSideW: 78},
		{width: 100, height: 30, wantSplit: false, wantOver: true, wantSideW: 98},
		{width: 110, height: 35, wantSplit: true, wantOver: false, wantSideW: 40},
		{width: 140, height: 40, wantSplit: true, wantOver: false, wantSideW: 40},
		{width: 180, height: 50, wantSplit: true, wantOver: false, wantSideW: 40},
	}

	// Toggle open via ctrl+p "Toggle AI Sidebar".
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(Model)
	m, _ = toggleAISidebarViaPalette(t, m)
	if !m.AISidebarOpen() || !m.AIFocused() {
		t.Fatalf("expected AI sidebar open & focused after palette toggle: open=%v focused=%v",
			m.AISidebarOpen(), m.AIFocused())
	}

	for _, tc := range cases {
		next, _ := m.Update(tea.WindowSizeMsg{Width: tc.width, Height: tc.height})
		m = next.(Model)
		lay := m.currentLayout()
		if lay.aiSplit != tc.wantSplit || lay.aiOverlay != tc.wantOver || lay.aiSidebarW != tc.wantSideW {
			t.Fatalf("%dx%d layout: split=%v overlay=%v sideW=%d, want %v/%v/%d",
				tc.width, tc.height, lay.aiSplit, lay.aiOverlay, lay.aiSidebarW,
				tc.wantSplit, tc.wantOver, tc.wantSideW)
		}
		v := m.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) != tc.height {
			t.Fatalf("%dx%d View height = %d, want %d", tc.width, tc.height, len(lines), tc.height)
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w > tc.width {
				t.Fatalf("%dx%d line %d width = %d > %d", tc.width, tc.height, i, w, tc.width)
			}
		}
		plain := ingest.StripControl(v.Content)
		if tc.wantSplit {
			// Split view top shows ONLY the 2-line active log/context pill + rule
			// (model name renders at the end of each AI response).
			if !strings.Contains(plain, "· log") {
				t.Fatalf("%dx%d split view missing active log context chip:\n%s", tc.width, tc.height, plain)
			}
			// Top header + rule must span the full terminal width ABOVE the AI sidebar.
			if lay.aiSidebarY != lay.marginY+2 {
				t.Fatalf("%dx%d aiSidebarY = %d, want %d (directly below full-width header + rule)",
					tc.width, tc.height, lay.aiSidebarY, lay.marginY+2)
			}
			headerRowPlain := ingest.StripControl(lines[lay.marginY])
			if !strings.Contains(headerRowPlain, "tracepipe") || strings.Contains(headerRowPlain, "AI ANALYST") {
				t.Fatalf("%dx%d top header must span full width above AI sidebar, got: %q", tc.width, tc.height, headerRowPlain)
			}
			// Left pane retains normal log footer hints while AI sidebar is open.
			if !strings.Contains(plain, "j/k move") {
				t.Fatalf("%dx%d left pane should keep normal log footer hints while AI is open:\n%s", tc.width, tc.height, plain)
			}
		} else {
			if !strings.Contains(plain, "AI ANALYST") || !strings.Contains(plain, "ollama/llama3.2") || !strings.Contains(plain, "LOCAL") {
				t.Fatalf("%dx%d narrow overlay missing AI header metadata in View:\n%s", tc.width, tc.height, plain)
			}
		}
	}

	// Toggle closed via ctrl+p "Toggle AI Sidebar".
	m, _ = toggleAISidebarViaPalette(t, m)
	if m.AISidebarOpen() {
		t.Fatal("expected second palette toggle to close AI sidebar")
	}
}

func TestAIContextChipAutoUpdateAndPinUnpin(t *testing.T) {
	st := newAITestStore()
	m := NewModel(Config{
		Store: st,
		Mode:  ModeStdin,
		AIConfig: &ai.Config{
			Provider: ai.ProviderOllama,
			Model:    "llama3.2",
		},
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(Model)

	// Open AI via 'a' when configured.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.AISidebarOpen() || !m.AIFocused() {
		t.Fatalf("pressing 'a' when configured should open & focus AI sidebar: open=%v focused=%v",
			m.AISidebarOpen(), m.AIFocused())
	}

	// Table starts at bottom (trace-ccc333).
	initialChip := m.AIContextChip()
	if initialChip.Kind != "log" || !strings.Contains(initialChip.Target, "tr") && !strings.Contains(initialChip.Target, "33") {
		t.Fatalf("unexpected initial log chip: %+v", initialChip)
	}

	// Return focus to main pane with tab and move cursor up to trace-aaa111 (seq 2).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	if m.AIFocused() {
		t.Fatal("tab in split mode should move focus to main pane")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'k', Text: "k"})
	movedChip := m.AIContextChip()
	if movedChip.Target == initialChip.Target {
		t.Fatalf("unpinned context chip should update when cursor moves: still %+v", movedChip)
	}

	// Open waterfall -> chip updates to waterfall.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Text: "w"})
	wfChip := m.AIContextChip()
	if wfChip.Kind != "waterfall" {
		t.Fatalf("expected waterfall context chip, got %+v", wfChip)
	}

	// Focus sidebar and pin via ctrl+t.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl})
	if !m.AIContextPinned() || !m.AIContextChip().Pinned {
		t.Fatalf("expected context chip pinned: pinned=%v chip=%+v", m.AIContextPinned(), m.AIContextChip())
	}

	// Navigate away from waterfall back to log table -> pinned chip must stay frozen!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape}) // exit waterfall
	if m.WaterfallActive() {
		t.Fatal("expected waterfall to close")
	}
	if got := m.AIContextChip(); got.Kind != "waterfall" || !got.Pinned {
		t.Fatalf("pinned chip changed after leaving waterfall: got %+v", got)
	}

	// Unpin -> snaps back to current log view.
	m.ToggleAIContextPin()
	if m.AIContextPinned() || m.AIContextChip().Kind != "log" {
		t.Fatalf("unpin should resync chip to current log view: pinned=%v chip=%+v",
			m.AIContextPinned(), m.AIContextChip())
	}

	// Scrubbing a heatmap bucket populates cached (ERR · WRN) counts in the burst pill without store scans in View().
	m, _ = toggleHeatmapViaPalette(t, m)
	snap := store.NewHeatmapSnapshotWithConfig(store.HeatmapConfig{
		Mode:       store.HeatmapModeSeverity,
		Resolution: store.HeatmapResolution60s,
		WindowEnd:  time.Date(2026, 12, 29, 22, 1, 51, 0, time.UTC),
	})
	snap.Rows[store.HeatmapRowError].Counts[59] = 3
	snap.Rows[store.HeatmapRowWarn].Counts[59] = 2
	snap.ColTotals[59] = 5
	snap.Total = 5
	m.applyHeatmapResult(snap)
	m.selectHeatmapBucket(59)
	burstChip := m.AIContextChip()
	if burstChip.Kind != "burst" || !burstChip.HasCounts || burstChip.ErrCount != 3 || burstChip.WarnCount != 2 {
		t.Fatalf("expected burst pill with cached 3 ERR / 2 WRN, got %+v", burstChip)
	}
	burstPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(burstPlain, "burst (3 ERR · 2 WRN)") {
		t.Fatalf("expected rendered burst pill with counts:\n%s", burstPlain)
	}
}

func TestAISetupValidationQuickFillPersistenceAndRuntimeModelSwitch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.toml")
	env := map[string]string{
		"MY_OPENAI_KEY": "sk-test-env-secret-value",
	}
	getenv := func(k string) string { return env[k] }

	st := newAITestStore()
	m := NewModel(Config{
		Store:          st,
		Mode:           ModeStdin,
		ConfigPath:     cfgPath,
		NoticeDuration: 5 * time.Millisecond,
		AIGetenv:       getenv,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = next.(Model)

	// Zero-config: pressing 'a' opens Crush's unified Provider & Model picker.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.AIModelPickerOpen() {
		t.Fatal("pressing 'a' without config must open Crush-style Provider & Model picker")
	}
	pickerPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"Choose a Provider & Model", "╱", "OpenAI", "Google Gemini"} {
		if !strings.Contains(pickerPlain, want) {
			t.Fatalf("Crush-style Provider & Model picker missing %q:\n%s", want, pickerPlain)
		}
	}

	// Selecting an unconfigured cloud model (first item: OpenAI gpt-4.1-mini) opens
	// Crush's clean single-focus Key Env dialog.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.AIModelPickerOpen() || !m.AISetupOpen() {
		t.Fatalf("selecting unconfigured cloud model should open Key Env setup: picker=%v setup=%v",
			m.AIModelPickerOpen(), m.AISetupOpen())
	}
	setupPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"Enter your OpenAI Key Env", "╱", "$OPENAI_API_KEY"} {
		if !strings.Contains(setupPlain, want) {
			t.Fatalf("Crush-style Key Env setup dialog missing %q:\n%s", want, setupPlain)
		}
	}

	// Clear default "$OPENAI_API_KEY" with backspaces and type a plaintext secret -> MUST be rejected!
	for range 20 {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range "sk-plaintext-bad" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.AISetupOpen() {
		t.Fatal("setup dialog must stay open when plaintext API key is entered")
	}
	if !strings.Contains(strings.ToLower(m.AISetup().ErrorText()), "template") {
		t.Fatalf("expected plaintext key validation error, got %q", m.AISetup().ErrorText())
	}

	// Replace with valid $MY_OPENAI_KEY template -> succeeds and persists [ai] via tea.Cmd!
	for range 25 {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	for _, r := range "$MY_OPENAI_KEY" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.AISetupOpen() || !m.AISidebarOpen() || !m.AIConfigured() {
		t.Fatalf("valid setup should close setup and open configured sidebar: setup=%v open=%v cfg=%v",
			m.AISetupOpen(), m.AISidebarOpen(), m.AIConfigured())
	}

	// Execute async config save tea.Cmd and verify config.toml on disk.
	runBatchCmds := func(c tea.Cmd) {
		if c == nil {
			return
		}
		var exec func(tea.Cmd)
		exec = func(cur tea.Cmd) {
			if cur == nil {
				return
			}
			msg := cur()
			if msg == nil {
				return
			}
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					exec(sub)
				}
				return
			}
			if saved, ok := msg.(ConfigSavedMsg); ok {
				nextModel, _ := m.Update(saved)
				m = nextModel.(Model)
			}
		}
		exec(c)
	}
	runBatchCmds(cmd)

	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("expected config.toml written: %v", err)
	}
	if strings.Contains(string(rawCfg), "sk-test-env-secret-value") {
		t.Fatalf("plaintext secret leaked into config.toml:\n%s", rawCfg)
	}
	loaded := config.Load(cfgPath)
	if loaded.AI.Provider != "openai" || loaded.AI.APIKeyEnv != "$MY_OPENAI_KEY" {
		t.Fatalf("persisted [ai] mismatch: %+v", loaded.AI)
	}

	// Typing sentences starting with capital M, S, or P into the focused prompt
	// must NOT conflict with shortcuts or open dialogs.
	for _, sample := range []string{"Memory leak?", "Show errors", "Please check"} {
		m.ai.chat.ClearInput()
		for _, r := range sample {
			m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
		}
		if m.AIModelPickerOpen() || m.AISetupOpen() || m.AIContextPinned() {
			t.Fatalf("typing %q conflicted with shortcut: picker=%v setup=%v pinned=%v",
				sample, m.AIModelPickerOpen(), m.AISetupOpen(), m.AIContextPinned())
		}
		if got := m.AIChat().InputValue(); got != sample {
			t.Fatalf("typed input = %q, want %q", got, sample)
		}
	}
	m.ai.chat.ClearInput()

	// Runtime model switch via ctrl+o (while focused) without restart!
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	if !m.AIModelPickerOpen() {
		t.Fatal("expected ctrl+o in sidebar to open runtime model switcher")
	}
	modelPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"Switch Model", "╱", "OpenAI", "Configured", "active"} {
		if !strings.Contains(modelPlain, want) {
			t.Fatalf("Crush-style Switch Model picker missing %q:\n%s", want, modelPlain)
		}
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown}) // second suggested model ("gpt-6.3-astra")
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.AIModelPickerOpen() {
		t.Fatal("expected model picker to close on enter")
	}
	if m.AIConfig().Model != "gpt-6.3-astra" {
		t.Fatalf("runtime model switch failed: got %q, want gpt-6.3-astra", m.AIConfig().Model)
	}
	runBatchCmds(cmd)
	if loaded2 := config.Load(cfgPath); loaded2.AI.Model != "gpt-6.3-astra" {
		t.Fatalf("persisted switched model = %q, want gpt-6.3-astra", loaded2.AI.Model)
	}

	// Runtime model switch via 'M' when sidebar is open and unfocused (zero typing conflict).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab}) // blur sidebar to main pane
	if m.AIFocused() {
		t.Fatal("expected tab to return focus to main pane")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'M', Text: "M"})
	if !m.AIModelPickerOpen() {
		t.Fatal("expected 'M' when sidebar is open & unfocused to open model picker")
	}
	// Smooth scrolling: moving down past the viewport persists offset; moving up by 1
	// inside the viewport keeps offset rock steady without jumping back to 0.
	for range 9 {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyDown})
	}
	downOffset := m.AIModelPicker().Offset()
	if downOffset <= 0 {
		t.Fatalf("expected persisted scroll offset > 0 after scrolling down, got %d", downOffset)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyUp})
	if got := m.AIModelPicker().Offset(); got != downOffset {
		t.Fatalf("scrolling up inside visible window should not jump offset: got %d, want %d", got, downOffset)
	}
	for _, r := range "ollama" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	ollamaPickerPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(ollamaPickerPlain, "Ollama") || !strings.Contains(ollamaPickerPlain, "Local") {
		t.Fatalf("filtered picker missing Ollama / Local badge:\n%s", ollamaPickerPlain)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.AIModelPickerOpen() || m.AISetupOpen() || m.AIConfig().Provider != ai.ProviderOllama || !m.AIConfig().IsLocal() {
		t.Fatalf("selecting local Ollama model should apply immediately: picker=%v setup=%v cfg=%+v",
			m.AIModelPickerOpen(), m.AISetupOpen(), m.AIConfig())
	}

	// Opening Switch Model (ctrl+o) and pressing ctrl+e on Ollama opens Crush's
	// single-focus Endpoint config dialog (leaving ctrl+e in the prompt editor
	// free for standard readline End-of-Line navigation).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})
	if !m.AIModelPickerOpen() {
		t.Fatal("expected ctrl+o to open model picker")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if !m.AISetupOpen() {
		t.Fatal("expected ctrl+e in model picker to open local endpoint setup dialog")
	}
	if cfg := m.AISetup().BuildConfig(); cfg.Provider != ai.ProviderOllama || cfg.BaseURL != ai.DefaultOllamaBaseURL {
		t.Fatalf("Ollama endpoint setup mismatch: %+v", cfg)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.AISetupOpen() || m.AIConfig().Provider != ai.ProviderOllama {
		t.Fatalf("expected Ollama endpoint config applied cleanly: setup=%v cfg=%+v", m.AISetupOpen(), m.AIConfig())
	}
}

func TestAIStreamingEscCancelPartialMarkerAndUnblockedLogScroll(t *testing.T) {
	st := newAITestStore()
	gate := make(chan struct{})
	canceled := make(chan struct{}, 1)

	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-4.1-mini",
		streamFn: func(ctx context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Partial diagnosis for `payment`."})
				select {
				case <-ctx.Done():
					select {
					case canceled <- struct{}{}:
					default:
					}
					return
				case <-gate:
				}
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: " Never reached."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-4.1-mini",
		APIKeyEnv: "$OPENAI_API_KEY",
	}, ai.WithModel(stub))

	m := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIClient: client,
		AIConfig: &ai.Config{
			Provider:  ai.ProviderOpenAI,
			Model:     "gpt-4.1-mini",
			APIKeyEnv: "$OPENAI_API_KEY",
		},
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 35})
	m = next.(Model)

	// Open sidebar and submit a prompt.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	for _, r := range "why timeout?" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	var startCmd tea.Cmd
	m, startCmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.AIStreaming() || startCmd == nil {
		t.Fatalf("expected streaming to start: streaming=%v cmd=%v", m.AIStreaming(), startCmd != nil)
	}

	// Execute the stream launch command to receive the first partial delta.
	var deliverFirstDelta func(tea.Cmd)
	deliverFirstDelta = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				// Avoid blocking on the spinner timer in the same step; find stream msg first.
				done := make(chan tea.Msg, 1)
				go func(fn tea.Cmd) { done <- fn() }(sub)
				select {
				case got := <-done:
					if ev, ok := got.(AIStreamEventsMsg); ok {
						nm, _ := m.Update(ev)
						m = nm.(Model)
					}
				case <-time.After(2 * time.Second):
					t.Fatal("timed out waiting for first stream delta")
				}
			}
			return
		}
		if ev, ok := msg.(AIStreamEventsMsg); ok {
			nm, _ := m.Update(ev)
			m = nm.(Model)
		}
	}
	deliverFirstDelta(startCmd)

	if !m.AIStreaming() {
		t.Fatal("expected stream to still be in flight after first partial delta")
	}

	// Log scrolling MUST NOT be blocked while tokens arrive!
	beforeCursor := m.Table().Cursor()
	nm, _ := m.Update(tea.MouseWheelMsg{X: 10, Y: 10, Button: tea.MouseWheelUp})
	m = nm.(Model)
	if m.Table().Cursor() == beforeCursor && m.Table().Follow() {
		t.Fatal("mouse wheel on left pane should scroll logs while AI is streaming")
	}

	// Press esc while streaming -> cancels context cleanly and marks partial answer "… cancelled".
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.AIStreaming() {
		t.Fatal("esc must stop streaming immediately")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected stream context.CancelFunc to cancel in-flight provider stream")
	}
	plain := ingest.StripControl(m.View().Content)
	if !strings.Contains(plain, "Partial diagnosis") || !strings.Contains(plain, "… cancelled") {
		t.Fatalf("expected partial output and '… cancelled' marker:\n%s", plain)
	}
	if !m.AISidebarOpen() || !m.AIFocused() {
		t.Fatal("esc while streaming should keep sidebar open so user sees partial answer")
	}

	// Next esc when idle in split mode returns focus to main pane while keeping sidebar visible.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.AISidebarOpen() || m.AIFocused() {
		t.Fatalf("esc when idle in split mode should blur sidebar: open=%v focused=%v",
			m.AISidebarOpen(), m.AIFocused())
	}

	// In narrow overlay mode (< 110 cols), esc closes the AI overlay cleanly.
	nm, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = nm.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.AIFocused() {
		t.Fatal("expected 'a' to refocus AI overlay")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.AISidebarOpen() {
		t.Fatal("esc in idle overlay mode (<110 cols) must close AI overlay")
	}
}

func TestAIViewNoIOAndModesSafety(t *testing.T) {
	st := newAITestStore()
	var getenvCalls atomic.Int32
	getenv := func(k string) string {
		getenvCalls.Add(1)
		if k == "OPENAI_API_KEY" {
			return "secret-val"
		}
		return ""
	}

	for _, tc := range []struct {
		name        string
		th          theme.Theme
		width       int
		height      int
		checkNoANSI bool
		checkASCII  bool
		checkTransp bool
	}{
		{name: "180x50-solid", th: theme.Default(true), width: 180, height: 50},
		{name: "80x24-nocolor", th: theme.NoColor(), width: 80, height: 24, checkNoANSI: true},
		{name: "140x40-ascii", th: theme.Default(true).WithASCII(true), width: 140, height: 40, checkASCII: true},
		{name: "140x40-transparent", th: theme.Default(true).WithTransparent(true), width: 140, height: 40, checkTransp: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{
				Store:       st,
				Mode:        ModeStdin,
				Theme:       &th,
				ASCII:       th.IsASCII(),
				Transparent: th.IsTransparent(),
				AIConfig: &ai.Config{
					Provider:  ai.ProviderOpenAI,
					Model:     "gpt-4.1-mini",
					APIKeyEnv: "$OPENAI_API_KEY",
				},
				AIGetenv: getenv,
			})
			nm, _ := m.Update(tea.WindowSizeMsg{Width: tc.width, Height: tc.height})
			m = nm.(Model)
			m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
			m.ai.chat.AppendUser("check errors")
			m.ai.chat.BeginAssistant()
			m.ai.chat.AppendAssistantDelta("## Summary\n\n`payment` failed.\n\n```go\nreturn err\n```")
			m.ai.chat.CancelAssistant()

			// Verify View() performs zero getenv I/O and zero additional glamour renders.
			envBefore := getenvCalls.Load()
			glamourBefore := m.AIChat().EngineRenderCalls()
			first := m.View().Content
			for range 15 {
				if got := m.View().Content; got != first {
					t.Fatal("View() output changed across repeated calls")
				}
			}
			if getenvCalls.Load() != envBefore {
				t.Fatalf("View() called getenv: before=%d after=%d", envBefore, getenvCalls.Load())
			}
			if m.AIChat().EngineRenderCalls() != glamourBefore {
				t.Fatalf("View() ran glamour: before=%d after=%d", glamourBefore, m.AIChat().EngineRenderCalls())
			}

			if tc.checkNoANSI && strings.Contains(first, "\x1b") {
				t.Fatalf("NO_COLOR emitted ANSI in View()")
			}
			if tc.checkASCII {
				plain := ingest.StripControl(first)
				for _, r := range plain {
					if r > 127 {
						t.Fatalf("ASCII mode emitted non-ASCII rune %q (%U)", r, r)
					}
				}
			}
			if tc.checkTransp {
				// Verify the AI sidebar itself emits zero background SGR in transparent mode.
				if uiHasBackgroundSGR(m.AIChat().View()) {
					t.Fatalf("Transparent mode emitted background SGR in AI sidebar")
				}
				// Verify AI Setup and Model Picker dialogs emit zero surface/canvas background fills
				// (BgBase, BgLeastVisible, BgLessVisible) in transparent mode.
				bgFills := []string{"48;2;32;31;38", "48;2;45;44;54", "48;2;58;57;67"}
				m.openAISetup()
				setupBox, _, _, _ := m.AISetup().Render()
				for _, bg := range bgFills {
					if strings.Contains(setupBox, bg) {
						t.Fatalf("Transparent AI setup dialog emitted surface background %s", bg)
					}
				}
				m.closeAISetup()
				m.openAIModelPicker()
				modBox, _, _, _ := m.AIModelPicker().Render()
				for _, bg := range bgFills {
					if strings.Contains(modBox, bg) {
						t.Fatalf("Transparent AI model picker emitted surface background %s", bg)
					}
				}
			}
		})
	}
}

func TestDomainPackagesImportBoundariesUnaffected(t *testing.T) {
	domainDirs := []string{
		filepath.Join("..", "ingest"),
		filepath.Join("..", "parser"),
		filepath.Join("..", "store"),
		filepath.Join("..", "trace"),
		filepath.Join("..", "filter"),
		filepath.Join("..", "config"),
	}
	forbidden := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/lipgloss",
		"charm.land/glamour",
		"charm.land/fantasy",
		"github.com/charmbracelet/bubbletea",
		"github.com/charmbracelet/bubbles",
		"github.com/charmbracelet/lipgloss",
		"github.com/charmbracelet/glamour",
		"github.com/spf13/cobra",
		"github.com/aminshahid573/tracepipe/internal/ai",
	}

	fset := token.NewFileSet()
	for _, dir := range domainDirs {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatalf("glob %s: %v", dir, err)
		}
		if len(files) == 0 {
			t.Fatalf("no go files in %s", dir)
		}
		for _, path := range files {
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbidden {
					if p == bad || strings.HasPrefix(p, bad+"/") {
						t.Errorf("%s imports forbidden package %q", path, p)
					}
				}
			}
		}
	}
}

func TestAIMultilineInputAndFullscreenToggleWithCrushSidebar(t *testing.T) {
	st := newAITestStore()
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Checked both lines."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}
	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$TEST_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0))

	m := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIClient: client,
		AIConfig: &ai.Config{
			Provider:  ai.ProviderOpenAI,
			Model:     "gpt-6.2-sol",
			APIKeyEnv: "$TEST_KEY",
		},
		AIGetenv: func(k string) string {
			if k == "TEST_KEY" {
				return "ok"
			}
			return ""
		},
		AISpinnerInterval: 5 * time.Millisecond,
	})
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = resized.(Model)

	// Open AI in split mode first.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.AISidebarOpen() || m.AIFullscreen() || m.AIChat().ShowingCrushSidebar() {
		t.Fatalf("expected 40-col split mode on wide terminal: open=%v full=%v crushSide=%v",
			m.AISidebarOpen(), m.AIFullscreen(), m.AIChat().ShowingCrushSidebar())
	}

	// Toggle fullscreen with ctrl+f -> expands workspace with Crush right sidebar.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	if !m.AIFullscreen() || !m.AIChat().ShowingCrushSidebar() {
		t.Fatalf("expected ctrl+f to enable fullscreen with Crush sidebar: full=%v crushSide=%v",
			m.AIFullscreen(), m.AIChat().ShowingCrushSidebar())
	}
	fullPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"AI ANALYST", "gpt-6.2-sol", "via openai", "Active Context", "Shortcuts"} {
		if !strings.Contains(fullPlain, want) {
			t.Fatalf("fullscreen Crush AI view missing %q:\n%s", want, fullPlain)
		}
	}

	// Compose a multiline prompt using shift+enter (must NOT send prematurely).
	for _, r := range "check trace" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	for _, r := range "focus on timeouts" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if m.AIStreaming() {
		t.Fatal("shift+enter must insert newline, not submit stream")
	}
	if got := m.AIChat().InputValue(); got != "check trace\nfocus on timeouts" {
		t.Fatalf("multiline prompt = %q, want two lines", got)
	}

	// Bare enter submits the full multiline prompt.
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.AIStreaming() || cmd == nil {
		t.Fatal("expected bare enter to submit multiline prompt")
	}
	for i := 0; i < 16 && m.AIStreaming(); i++ {
		if cmd == nil {
			break
		}
		var next tea.Cmd
		var exec func(tea.Cmd)
		exec = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			if msg == nil {
				return
			}
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					exec(sub)
				}
				return
			}
			if _, ok := msg.(AIStreamEventsMsg); ok {
				var nm tea.Model
				nm, next = m.Update(msg)
				m = nm.(Model)
			}
		}
		exec(cmd)
		cmd = next
	}
	if m.AIStreaming() {
		t.Fatal("expected stream to finish")
	}
	sentPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(sentPlain, "check trace") || !strings.Contains(sentPlain, "focus on timeouts") || !strings.Contains(sentPlain, "Checked both lines.") {
		t.Fatalf("expected multiline user prompt and assistant reply in fullscreen view:\n%s", sentPlain)
	}

	// Pressing esc in fullscreen on wide terminal exits back to 40-col split sidebar.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.AIFullscreen() || !m.AISidebarOpen() {
		t.Fatalf("expected esc in wide fullscreen to return to split sidebar: full=%v open=%v",
			m.AIFullscreen(), m.AISidebarOpen())
	}

	// Command palette "Toggle AI Fullscreen" re-enters fullscreen.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	for _, r := range "Toggle AI Fullscreen" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil {
		if msg := cmd(); msg != nil {
			nm, _ := m.Update(msg)
			m = nm.(Model)
		}
	}
	if !m.AIFullscreen() {
		t.Fatal("expected command palette 'Toggle AI Fullscreen' to enter fullscreen")
	}
}

func TestAIReadlineEditingAndThinkingStreaming(t *testing.T) {
	st := newAITestStore()
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, _ fantasy.Call) (fantasy.StreamResponse, error) {
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningStart, ID: "r1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningDelta, ID: "r1", Delta: "Tracing payment retries."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeReasoningEnd, ID: "r1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Timeout in payment service."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}
	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$TEST_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0))

	m := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIClient: client,
		AIConfig: &ai.Config{
			Provider:  ai.ProviderOpenAI,
			Model:     "gpt-6.2-sol",
			APIKeyEnv: "$TEST_KEY",
		},
		AIGetenv: func(k string) string {
			if k == "TEST_KEY" {
				return "ok"
			}
			return ""
		},
		AISpinnerInterval: 5 * time.Millisecond,
	})
	resized, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	m = resized.(Model)
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})

	// Verify standard readline shortcuts work inside the prompt textarea:
	// ctrl+u (delete before cursor), ctrl+a (line start), ctrl+e (line end),
	// ctrl+w (delete word backward), ctrl+k (delete after cursor), ctrl+d (delete forward).
	for _, r := range "hello world" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	if got := m.AIChat().InputValue(); got != "" {
		t.Fatalf("ctrl+u should delete line before cursor, got %q", got)
	}

	for _, r := range "alpha beta gamma" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	if got := m.AIChat().InputValue(); got != "alpha beta " {
		t.Fatalf("ctrl+w should delete previous word, got %q", got)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if got := m.AIChat().InputValue(); got != "lpha beta " {
		t.Fatalf("ctrl+a + ctrl+d should delete first char, got %q", got)
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if m.AISetupOpen() {
		t.Fatal("ctrl+e in focused prompt must move to line end, not open setup")
	}
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl})
	for _, r := range "why failed?" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	// Submit and drain stream containing native reasoning + answer text.
	var cmd tea.Cmd
	m, cmd = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	for i := 0; i < 20 && m.AIStreaming(); i++ {
		if cmd == nil {
			break
		}
		var next tea.Cmd
		var exec func(tea.Cmd)
		exec = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			if msg == nil {
				return
			}
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					exec(sub)
				}
				return
			}
			if _, ok := msg.(AIStreamEventsMsg); ok {
				var nm tea.Model
				nm, next = m.Update(msg)
				m = nm.(Model)
			}
		}
		exec(cmd)
		cmd = next
	}
	if m.AIStreaming() {
		t.Fatal("expected stream to finish")
	}

	// Split view shows ThinkingBox + answer + compact model footer rule.
	splitPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"Tracing payment retries.", "Thought", "Timeout in payment service.", "◇ gpt-6.2-sol ─"} {
		if !strings.Contains(splitPlain, want) {
			t.Fatalf("split view missing %q:\n%s", want, splitPlain)
		}
	}

	// Fullscreen view upgrades footer to include provider, response time, and clock time.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	fullPlain := ingest.StripControl(m.View().Content)
	if !strings.Contains(fullPlain, "◇ gpt-6.2-sol via OpenAI in ") || !strings.Contains(fullPlain, "•") {
		t.Fatalf("fullscreen view missing full Crush response footer:\n%s", fullPlain)
	}
}
