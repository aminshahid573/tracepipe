package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/fantasy"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/components/aichat"
)

func TestM105ExplainTraceDiffPinnedContextAndFocusedInstruction(t *testing.T) {
	st := newAIToolsTestStore()
	var (
		mu          sync.Mutex
		lastSys     string
		lastUserTxt string
		calls       int
	)
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			mu.Lock()
			calls++
			step := calls
			lastSys = ""
			lastUserTxt = ""
			for _, msg := range call.Prompt {
				for _, part := range msg.Content {
					if tp, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
						if msg.Role == fantasy.MessageRoleSystem {
							lastSys += tp.Text
						} else if msg.Role == fantasy.MessageRoleUser {
							lastUserTxt += tp.Text
						}
					}
				}
			}
			mu.Unlock()
			if step == 1 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "diff-call-1",
						ToolCallName:  ai.ToolDiff,
						ToolCallInput: `{"base_id":"` + testFastTraceID + `","target_id":"` + testSlowTraceID + `"}`,
					})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
				}, nil
			}
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Trace B (`" + testSlowTraceID + "`) regressed in `payment` (`span_id=sp-slow-pay`, `669ms` vs `47ms`)."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$OPENAI_API_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0), ai.WithGetenv(func(k string) string {
		if k == "OPENAI_API_KEY" {
			return "sk-test"
		}
		return ""
	}))

	m := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIClient: client,
		AIConfig: &ai.Config{
			Provider:  ai.ProviderOpenAI,
			Model:     "gpt-6.2-sol",
			APIKeyEnv: "$OPENAI_API_KEY",
		},
		AIGetenv: func(k string) string {
			if k == "OPENAI_API_KEY" {
				return "sk-test"
			}
			return ""
		},
		AISpinnerInterval: 5 * time.Millisecond,
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 160, Height: 44})
	m = nm.(Model)

	// Mark Trace A (fast) and Trace B (slow), then open DIFF view with 'd'.
	m.markA = testFastTraceID
	m.markB = testSlowTraceID
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'd', Text: "d"})
	if !m.DiffActive() {
		t.Fatal("expected DIFF view to be active")
	}
	if foot := ingest.StripControl(m.renderFooter(160)); !strings.Contains(foot, "a explain diff") {
		t.Errorf("DIFF footer missing 'a explain diff': %q", foot)
	}

	// Press 'a' inside DIFF view -> opens & focuses AI sidebar with pinned diff context.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.AISidebarOpen() || !m.AIFocused() {
		t.Fatalf("expected AI sidebar open & focused after 'a' in DIFF: open=%v focused=%v", m.AISidebarOpen(), m.AIFocused())
	}
	if !m.AIContextPinned() {
		t.Fatal("expected diff context to be pinned when pressing 'a' inside DIFF view")
	}
	chip := m.AIContextChip()
	if chip.Kind != "diff" || !chip.Pinned || !strings.Contains(chip.Target, "vs") {
		t.Fatalf("unexpected pinned diff chip: %+v", chip)
	}
	for _, want := range []string{
		"base_trace_id=" + testFastTraceID,
		"target_trace_id=" + testSlowTraceID,
		"service=payment",
		"span_id=sp-slow-pay",
		"669ms",
	} {
		if !strings.Contains(m.ai.ctxText, want) {
			t.Errorf("pinned diff context missing %q:\n%s", want, m.ai.ctxText)
		}
	}

	// Ask question -> verify focused diff system instruction and pinned context sent.
	cmd := m.startAIStream("why did trace B regress?")
	m = runToolTestCmds(t, m, cmd, 32)
	mu.Lock()
	sys, usr := lastSys, lastUserTxt
	mu.Unlock()
	for _, want := range []string{"Explain Trace Diff", "Trace B", "Trace A", "span_id", "duration"} {
		if !strings.Contains(sys, want) {
			t.Errorf("diff system prompt missing %q:\n%s", want, sys)
		}
	}
	for _, want := range []string{testFastTraceID, testSlowTraceID, "sp-slow-pay"} {
		if !strings.Contains(usr, want) {
			t.Errorf("diff user context missing %q:\n%s", want, usr)
		}
	}

	// Leaving DIFF view while pinned keeps diff context intact; unpinning resyncs.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.DiffActive() {
		t.Fatal("expected DIFF view to close")
	}
	if got := m.AIContextChip(); got.Kind != "diff" || !got.Pinned {
		t.Fatalf("pinned diff chip must persist after exiting DIFF: %+v", got)
	}
	m.ToggleAIContextPin()
	if m.AIContextPinned() || m.AIContextChip().Kind == "diff" {
		t.Fatalf("unpinning should resync away from exited DIFF: pinned=%v chip=%+v", m.AIContextPinned(), m.AIContextChip())
	}

	// Unconfigured 'a' inside DIFF opens model picker, and applying config pins diff context.
	mUnconf := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIGetenv: func(string) string { return "" },
	})
	nm, _ = mUnconf.Update(tea.WindowSizeMsg{Width: 160, Height: 44})
	mUnconf = nm.(Model)
	mUnconf.markA = testFastTraceID
	mUnconf.markB = testSlowTraceID
	mUnconf, _ = pressKey(mUnconf, tea.KeyPressMsg{Code: 'd', Text: "d"})
	mUnconf, _ = pressKey(mUnconf, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !mUnconf.AIModelPickerOpen() {
		t.Fatal("unconfigured 'a' in DIFF should open AI model picker")
	}
	nextModel, _ := mUnconf.applyAISetupConfig(ai.Config{Provider: ai.ProviderOllama, Model: "llama3.2"}, false)
	mUnconf = nextModel.(Model)
	if !mUnconf.AISidebarOpen() || !mUnconf.AIContextPinned() || mUnconf.AIContextChip().Kind != "diff" {
		t.Fatalf("completing AI setup from DIFF should pin diff context: open=%v pinned=%v chip=%+v",
			mUnconf.AISidebarOpen(), mUnconf.AIContextPinned(), mUnconf.AIContextChip())
	}
}

func TestM105ExplainHeatmapBurstViaKeyAndHintClickAndBurstTool(t *testing.T) {
	st := newAIToolsTestStore()
	// Add a secret-bearing error entry inside the same receive-time burst window
	// to verify cloud redaction on the read-only burst tool.
	st.Append(parser.Entry{
		Time:    time.Date(2026, 12, 29, 10, 0, 5, 250_000_000, time.UTC),
		HasTime: true,
		Level:   parser.LevelError,
		Service: "payment",
		TraceID: testSlowTraceID,
		SpanID:  "sp-slow-auth",
		Message: "upstream rejected Authorization: Bearer sk_live_secret_token_99999",
		Raw:     `{"service":"payment","msg":"upstream rejected Authorization: Bearer sk_live_secret_token_99999"}`,
	})
	var (
		mu             sync.Mutex
		lastSys        string
		lastUserTxt    string
		burstToolOut   string
		modelCallCount int
	)
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			mu.Lock()
			modelCallCount++
			step := modelCallCount
			if step == 1 {
				lastSys = ""
				lastUserTxt = ""
			}
			for _, msg := range call.Prompt {
				for _, part := range msg.Content {
					if tp, ok := fantasy.AsMessagePart[fantasy.TextPart](part); ok {
						if msg.Role == fantasy.MessageRoleSystem && step == 1 {
							lastSys += tp.Text
						} else if msg.Role == fantasy.MessageRoleUser && step == 1 {
							lastUserTxt += tp.Text
						}
					}
					if tr, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part); ok {
						if txt, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](tr.Output); ok {
							burstToolOut = txt.Text
						}
					}
				}
			}
			mu.Unlock()
			if step == 1 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "burst-call-1",
						ToolCallName:  ai.ToolBurst,
						ToolCallInput: `{}`,
					})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
				}, nil
			}
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: "Burst driven by `payment` (`span_id=sp-slow-pay`, `669ms`) and `postgres` (`span_id=sp-slow-db`, `613ms`) in `" + testSlowTraceID + "`."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$OPENAI_API_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0), ai.WithGetenv(func(k string) string {
		if k == "OPENAI_API_KEY" {
			return "sk-test"
		}
		return ""
	}))

	newConfiguredModel := func(w, h int) Model {
		m := NewModel(Config{
			Store:    st,
			Mode:     ModeStdin,
			AIClient: client,
			AIConfig: &ai.Config{
				Provider:  ai.ProviderOpenAI,
				Model:     "gpt-6.2-sol",
				APIKeyEnv: "$OPENAI_API_KEY",
			},
			AIGetenv: func(k string) string {
				if k == "OPENAI_API_KEY" {
					return "sk-test"
				}
				return ""
			},
			AISpinnerInterval: 5 * time.Millisecond,
		})
		nm, _ := m.Update(tea.WindowSizeMsg{Width: w, Height: h})
		return nm.(Model)
	}

	// 1. Wide terminal: open heatmap, select bucket, press 'a', run burst tool.
	m := newConfiguredModel(160, 44)
	m, cmd := toggleHeatmapViaPalette(t, m)
	m = runToolTestCmds(t, m, cmd, 8)
	snap := m.Heatmap().Snapshot()
	picked := -1
	for i := 0; i < store.HeatmapBuckets; i++ {
		if snap.ColTotals[i] > 0 {
			picked = i
		}
	}
	if picked < 0 {
		t.Fatal("expected non-empty heatmap bucket")
	}
	m.selectHeatmapBucket(picked)

	if foot := ingest.StripControl(m.renderFooter(160)); !strings.Contains(foot, "a explain burst") {
		t.Errorf("heatmap scrub footer missing 'a explain burst': %q", foot)
	}

	// Press 'a' with bucket selected -> pins burst context payload from SelectedBucket().
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !m.AISidebarOpen() || !m.AIFocused() || !m.AIContextPinned() {
		t.Fatalf("expected AI open/focused/pinned on 'a' with heatmap bucket: open=%v focused=%v pinned=%v",
			m.AISidebarOpen(), m.AIFocused(), m.AIContextPinned())
	}
	if chip := m.AIContextChip(); chip.Kind != "burst" || !chip.Pinned {
		t.Fatalf("expected pinned burst chip, got %+v", chip)
	}
	for _, want := range []string{"Burst window:", "Levels:", "Services:", "Sample traces:", testSlowTraceID} {
		if !strings.Contains(m.ai.ctxText, want) {
			t.Errorf("pinned burst context missing %q:\n%s", want, m.ai.ctxText)
		}
	}

	// Submit question -> focused burst instruction + burst tool output (redacted + framed).
	cmd = m.startAIStream("summarize concurrent failures in this burst")
	m = runToolTestCmds(t, m, cmd, 32)
	mu.Lock()
	sys, usr, bOut := lastSys, lastUserTxt, burstToolOut
	mu.Unlock()
	for _, want := range []string{"Explain Heatmap Burst", "concurrent failures", "root triggers", "burst"} {
		if !strings.Contains(sys, want) {
			t.Errorf("burst system prompt missing %q:\n%s", want, sys)
		}
	}
	if !strings.Contains(usr, "Burst window:") || !strings.Contains(usr, "Sample traces:") {
		t.Errorf("burst prompt missing pinned bucket summary:\n%s", usr)
	}
	for _, want := range []string{"<untrusted_log_data", "burst_window=", "levels:", "services:", "sp-slow-pay", "[REDACTED:AUTH]"} {
		if !strings.Contains(bOut, want) {
			t.Errorf("burst tool output missing %q:\n%s", want, bOut)
		}
	}
	if strings.Contains(bOut, "sk_live_secret_token_99999") {
		t.Fatalf("burst tool output leaked secret on cloud provider:\n%s", bOut)
	}

	// 2. Clicking the "a · explain burst" hint in Burst Summary auto-selects peak bucket and pins it.
	mClick := newConfiguredModel(160, 44)
	mClick, cmd = toggleHeatmapViaPalette(t, mClick)
	mClick = runToolTestCmds(t, mClick, cmd, 8)
	lay := mClick.currentLayout()
	// Find a coordinate inside ExplainBurstAt.
	clickX, clickY := -1, -1
	for y := 0; y < lay.heatmapHeight; y++ {
		for x := 0; x < lay.mainW; x++ {
			if mClick.Heatmap().ExplainBurstAt(x, y) {
				clickX = lay.marginX + x
				clickY = lay.heatmapY + y
				break
			}
		}
		if clickX >= 0 {
			break
		}
	}
	if clickX < 0 {
		t.Fatal("failed to locate clickable 'explain burst' hint in heatmap Burst Summary")
	}
	nm, clickCmd := mClick.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: clickX, Y: clickY})
	mClick = nm.(Model)
	mClick = runToolTestCmds(t, mClick, clickCmd, 8)
	if !mClick.AISidebarOpen() || !mClick.AIContextPinned() || mClick.AIContextChip().Kind != "burst" {
		t.Fatalf("clicking 'explain burst' should open AI with pinned burst context: open=%v pinned=%v chip=%+v",
			mClick.AISidebarOpen(), mClick.AIContextPinned(), mClick.AIContextChip())
	}
	if !strings.Contains(mClick.ai.ctxText, "Burst window:") || !strings.Contains(mClick.ai.ctxText, "Sample traces:") {
		t.Fatalf("click-triggered burst context missing bucket details:\n%s", mClick.ai.ctxText)
	}

	// 3. Narrow terminal (80x25 where heatmap fits alone, but opening AI auto-hides heatmap):
	// pinned burst payload MUST still survive and remain queryable by the burst tool.
	mSmall := newConfiguredModel(80, 26)
	mSmall, cmd = toggleHeatmapViaPalette(t, mSmall)
	mSmall = runToolTestCmds(t, mSmall, cmd, 8)
	if !mSmall.HeatmapVisible() {
		t.Fatal("expected heatmap visible at 80x26 before opening AI")
	}
	mSmall.selectHeatmapBucket(picked)
	mSmall, _ = pressKey(mSmall, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !mSmall.AISidebarOpen() || !mSmall.AIContextPinned() || mSmall.AIContextChip().Kind != "burst" {
		t.Fatalf("small-terminal burst explain lost pinned context: open=%v pinned=%v chip=%+v",
			mSmall.AISidebarOpen(), mSmall.AIContextPinned(), mSmall.AIContextChip())
	}
	if !strings.Contains(mSmall.ai.ctxText, "Burst window:") || mSmall.ai.pinnedBurst == nil {
		t.Fatalf("small-terminal burst explain lost SelectedBucket payload: text=%q pinnedBurst=%v", mSmall.ai.ctxText, mSmall.ai.pinnedBurst)
	}
	runner := mSmall.newAIToolRunner(nil)
	out, err := runner.Burst(t.Context(), "", "", 10)
	if err != nil {
		t.Fatalf("burst tool failed on pinned small-terminal burst: %v", err)
	}
	if !strings.Contains(out.Text, "sp-slow-pay") {
		t.Fatalf("burst tool missing expected entry on small-terminal pinned burst:\n%s", out.Text)
	}
}

func TestM10EndToEndMatrixStreamingPillsNLFilterIncidentExportAndModes(t *testing.T) {
	st := newAIToolsTestStore()
	var (
		mu          sync.Mutex
		getenvCalls atomic.Int32
		turn        int
	)
	stub := &stubLanguageModel{
		provider: "openai",
		model:    "gpt-6.2-sol",
		streamFn: func(_ context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
			mu.Lock()
			var sysTxt string
			for _, msg := range call.Prompt {
				if msg.Role == fantasy.MessageRoleSystem {
					for _, p := range msg.Content {
						if tp, ok := fantasy.AsMessagePart[fantasy.TextPart](p); ok {
							sysTxt += tp.Text
						}
					}
				}
			}
			// NL filter translation call.
			if strings.Contains(sysTxt, "TracePipe filter syntax") {
				mu.Unlock()
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "nl1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "nl1", Delta: "svc:postgres lvl:error duration>500ms"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "nl1"})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
				}, nil
			}
			turn++
			cur := turn
			mu.Unlock()

			if cur == 1 {
				return func(yield func(fantasy.StreamPart) bool) {
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "e2e-tc-1",
						ToolCallName:  ai.ToolWaterfall,
						ToolCallInput: `{"trace_id":"` + testSlowTraceID + `"}`,
					})
					yield(fantasy.StreamPart{
						Type:          fantasy.StreamPartTypeToolCall,
						ID:            "e2e-tc-2",
						ToolCallName:  ai.ToolOpenWaterfall,
						ToolCallInput: `{"trace_id":"` + testSlowTraceID + `"}`,
					})
					yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonToolCalls})
				}, nil
			}
			return func(yield func(fantasy.StreamPart) bool) {
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextStart, ID: "a1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextDelta, ID: "a1", Delta: "## Root Cause\n`payment` (`span_id=sp-slow-pay`, `669ms`) timed out in `" + testSlowTraceID + "`."})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeTextEnd, ID: "a1"})
				yield(fantasy.StreamPart{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop})
			}, nil
		},
	}

	getenv := func(k string) string {
		getenvCalls.Add(1)
		if k == "OPENAI_API_KEY" {
			return "sk-e2e"
		}
		return ""
	}
	client := ai.NewClient(ai.Config{
		Provider:  ai.ProviderOpenAI,
		Model:     "gpt-6.2-sol",
		APIKeyEnv: "$OPENAI_API_KEY",
	}, ai.WithModel(stub), ai.WithMaxRetries(0), ai.WithGetenv(getenv))

	m := NewModel(Config{
		Store:    st,
		Mode:     ModeStdin,
		AIClient: client,
		AIConfig: &ai.Config{
			Provider:  ai.ProviderOpenAI,
			Model:     "gpt-6.2-sol",
			APIKeyEnv: "$OPENAI_API_KEY",
		},
		AIGetenv:          getenv,
		AISpinnerInterval: 5 * time.Millisecond,
	})
	nm, _ := m.Update(tea.WindowSizeMsg{Width: 180, Height: 50})
	m = nm.(Model)

	// 1. Open AI via 'a', run streaming diagnosis with tool badge + UI action pill.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: 'a', Text: "a"})
	cmd := m.startAIStream("diagnose the checkout timeout")
	m = runToolTestCmds(t, m, cmd, 40)

	if !m.WaterfallActive() {
		t.Fatal("expected open_waterfall AI UI action to open waterfall view")
	}
	if m.AIUndoDepth() == 0 {
		t.Fatal("expected AI undo stack to record open_waterfall")
	}
	var sawTool, sawAction, sawAssistant bool
	for _, it := range m.AIChat().Items() {
		switch it.Kind {
		case aichat.KindTool:
			if it.ToolName == ai.ToolWaterfall {
				sawTool = true
			}
		case aichat.KindAction:
			if strings.Contains(it.ActionText, "opened waterfall") {
				sawAction = true
			}
		case aichat.KindAssistant:
			if strings.Contains(it.Content, "sp-slow-pay") {
				sawAssistant = true
			}
		}
	}
	if !sawTool || !sawAction || !sawAssistant {
		t.Fatalf("missing stream items: tool=%v action=%v assistant=%v", sawTool, sawAction, sawAssistant)
	}

	// 2. Manual Incident Export (Copy OSC 52 + Export .md file).
	copyCmd := m.copyIncidentReportMarkdown()
	if copyCmd == nil {
		t.Fatal("expected copyIncidentReportMarkdown to return OSC 52 tea.Cmd")
	}
	exportDir := t.TempDir()
	exportPath := filepath.Join(exportDir, "incident.md")
	m.openIncidentExportDialog()
	if !m.ExportOpen() {
		t.Fatal("expected incident export dialog open")
	}
	expCmd := m.startExport(exportPath, false)
	m = runToolTestCmds(t, m, expCmd, 8)
	rawMD, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("read exported incident markdown: %v", err)
	}
	if !strings.Contains(string(rawMD), "Root Cause") || !strings.Contains(string(rawMD), "sp-slow-pay") || !strings.Contains(string(rawMD), "## Incident Report") {
		t.Fatalf("exported incident markdown missing expected sections:\n%s", string(rawMD))
	}

	// 3. esc undoes AI open_waterfall action back to main table.
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.WaterfallActive() {
		t.Fatal("expected esc to undo AI open_waterfall action")
	}

	// 4. NL filter confirmation flow (`/?` -> translate -> confirm -> filter applied).
	m, _ = pressKey(m, tea.KeyPressMsg{Code: tea.KeyTab}) // focus main table
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '/', Text: "/"})
	m, _ = pressKey(m, tea.KeyPressMsg{Code: '?', Text: "?"})
	for _, r := range "postgres errors over 500ms" {
		m, _ = pressKey(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, nlCmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runToolTestCmds(t, m, nlCmd, 16)
	if !m.NLFilterOpen() {
		t.Fatal("expected NL filter confirmation modal to be open")
	}
	m, applyCmd := pressKey(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runToolTestCmds(t, m, applyCmd, 16)
	if m.NLFilterOpen() || m.filter.expr.Raw() != "svc:postgres lvl:error duration>500ms" {
		t.Fatalf("expected validated NL filter applied, open=%v expr=%q", m.NLFilterOpen(), m.filter.expr.Raw())
	}

	// 5. Render safety matrix across Default / ASCII / NO_COLOR / Transparent at 80x24 and 180x50,
	// plus View() zero-I/O and determinism check.
	modes := []struct {
		name        string
		th          theme.Theme
		checkNoANSI bool
		checkASCII  bool
	}{
		{name: "dark", th: theme.Default(true)},
		{name: "ascii", th: theme.Default(true).WithASCII(true), checkASCII: true},
		{name: "no_color", th: theme.NoColor(), checkNoANSI: true},
		{name: "transparent", th: theme.Default(true).WithTransparent(true)},
	}
	sizes := []struct{ w, h int }{
		{80, 24},
		{180, 50},
	}

	for _, md := range modes {
		for _, sz := range sizes {
			t.Run(md.name+"_"+string(rune('0'+sz.w/100)), func(t *testing.T) {
				m.ascii = md.th.IsASCII()
				m.transparent = md.th.IsTransparent()
				m.setTheme(md.th)
				nm, _ := m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
				m = nm.(Model)

				envBefore := getenvCalls.Load()
				glamBefore := m.AIChat().EngineRenderCalls()
				view1 := m.View().Content
				view2 := m.View().Content
				if view1 != view2 {
					t.Fatal("View() is not deterministic")
				}
				if getenvCalls.Load() != envBefore || m.AIChat().EngineRenderCalls() != glamBefore {
					t.Fatalf("View() performed I/O or extra render: env %d->%d glam %d->%d",
						envBefore, getenvCalls.Load(), glamBefore, m.AIChat().EngineRenderCalls())
				}

				lines := strings.Split(view1, "\n")
				if len(lines) != sz.h {
					t.Fatalf("line count = %d, want %d", len(lines), sz.h)
				}
				for i, line := range lines {
					w := lipgloss.Width(line)
					if md.checkNoANSI || md.th.IsTransparent() {
						if w > sz.w {
							t.Errorf("%s line[%d] width = %d, exceeds %d", md.name, i, w, sz.w)
						}
					} else if w != sz.w {
						t.Errorf("line[%d] width = %d, want %d", i, w, sz.w)
					}
				}
				if md.checkNoANSI && strings.Contains(view1, "\x1b") {
					t.Fatalf("NO_COLOR mode emitted ANSI escapes")
				}
				if md.checkASCII {
					for _, r := range ingest.StripControl(view1) {
						if r > 127 {
							t.Errorf("ASCII mode emitted non-ASCII rune %q (%U)", r, r)
							break
						}
					}
				}
			})
		}
	}
}
