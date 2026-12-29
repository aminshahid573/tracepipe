package aichat

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func hasBackgroundSGR(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b || i+1 >= len(s) || s[i+1] != '[' {
			continue
		}
		j := i + 2
		for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == ';') {
			j++
		}
		if j < len(s) && s[j] == 'm' {
			if paramsHaveBg(s[i+2 : j]) {
				return true
			}
		}
		i = j
	}
	return false
}

func paramsHaveBg(params string) bool {
	if params == "" {
		return false
	}
	parts := strings.Split(params, ";")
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
	return false
}

func hasNonASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return true
		}
	}
	return false
}

func TestMarkdownEngineLazyInit(t *testing.T) {
	m := NewWithTheme(theme.Default(true))
	m.SetSize(40, 24)
	if m.EngineInitialized() || m.EngineRenderCalls() != 0 {
		t.Fatalf("glamour must not initialize before Markdown render: init=%v calls=%d",
			m.EngineInitialized(), m.EngineRenderCalls())
	}
	_ = m.View()
	if m.EngineInitialized() || m.EngineRenderCalls() != 0 {
		t.Fatalf("empty sidebar View() must not initialize glamour: init=%v calls=%d",
			m.EngineInitialized(), m.EngineRenderCalls())
	}
}

func TestStreamingMarkdownStablePrefixCacheAndHazards(t *testing.T) {
	th := theme.Default(true)
	engine := NewMarkdownEngine()
	var sm StreamingMarkdown

	// Paragraph 1 alone: no blank-line boundary yet.
	lines1 := sm.RenderLines("## Root Cause\n\nCheckout failed in payment.", 60, th, engine)
	if len(lines1) == 0 {
		t.Fatal("expected rendered markdown lines")
	}
	if sm.StablePrefixLen() == 0 {
		t.Fatal("expected stable prefix to lock past heading blank line")
	}
	p1, t1, _ := sm.Stats()

	// Append tokens to paragraph 2 (no new blank line): stable prefix must NOT re-render.
	doc := "## Root Cause\n\nCheckout failed in payment."
	for _, tok := range []string{" Timeout", " occurred", " after", " 500ms", " on", " span sp-9."} {
		doc += tok
		sm.RenderLines(doc, 60, th, engine)
	}
	p2, t2, _ := sm.Stats()
	if p2 != p1 {
		t.Fatalf("stable prefix re-rendered during tail streaming: before=%d after=%d", p1, p2)
	}
	if t2 <= t1 {
		t.Fatalf("expected tail renders to advance: before=%d after=%d", t1, t2)
	}

	// Cache hit on identical content performs zero additional glamour calls.
	callsBefore := engine.RenderCalls()
	sm.RenderLines(doc, 60, th, engine)
	if engine.RenderCalls() != callsBefore {
		t.Fatalf("cache hit triggered glamour render: before=%d after=%d", callsBefore, engine.RenderCalls())
	}

	// Open fenced code block with internal blank line MUST NOT advance stable prefix inside fence.
	stableBeforeFence := sm.StablePrefixLen()
	docWithOpenFence := doc + "\n\n```go\nfunc foo() {\n\n    return\n"
	sm.RenderLines(docWithOpenFence, 60, th, engine)
	// Prefix may advance up to before ```go, never past ```go into the open fence.
	if sm.StablePrefixLen() > len(doc)+2 {
		t.Fatalf("stable prefix advanced inside open fenced code block: stable=%d docLen=%d",
			sm.StablePrefixLen(), len(doc))
	}
	if sm.StablePrefixLen() <= stableBeforeFence {
		t.Fatalf("expected stable prefix to advance past closed paragraph before fence: before=%d now=%d",
			stableBeforeFence, sm.StablePrefixLen())
	}

	// Closing the fence + blank line + trailing paragraph allows safe advancement past the fence.
	docClosedFence := docWithOpenFence + "```\n\nNext step: check DB pool."
	sm.RenderLines(docClosedFence, 60, th, engine)
	if sm.StablePrefixLen() <= len(doc)+2 {
		t.Fatalf("expected stable prefix to advance after closed fence: stable=%d", sm.StablePrefixLen())
	}

	// Setext underline hazard must prevent splitting right before "---".
	var smSetext StreamingMarkdown
	setextDoc := "Possible heading\n\n---"
	smSetext.RenderLines(setextDoc, 60, th, engine)
	if smSetext.StablePrefixLen() != 0 {
		t.Fatalf("setext underline hazard should prevent boundary cut, got stable=%d", smSetext.StablePrefixLen())
	}

	// Width cap: width 180 is capped to MaxMarkdownWidth (100).
	var smWide StreamingMarkdown
	longPara := strings.Repeat("tracepipe ", 40)
	wideLines := smWide.RenderLines(longPara, 180, th, engine)
	for _, l := range wideLines {
		if w := lipgloss.Width(l); w > MaxMarkdownWidth+4 {
			t.Fatalf("rendered markdown exceeded capped width: got %d > %d", w, MaxMarkdownWidth)
		}
	}
}

func TestVirtualizedListScrollingBadgesAndNoViewReRender(t *testing.T) {
	m := NewWithTheme(theme.Default(true))
	m.SetSize(40, 18)
	m.SetHeader(HeaderMeta{
		Configured: true,
		Provider:   "openai",
		Model:      "gpt-4.1-mini",
		Locality:   "cloud",
		Redacted:   true,
		EstTokens:  420,
	})
	m.SetContextChip(ContextChip{Kind: "waterfall", Target: "#76f3cc…b0", Pinned: true})

	for i := 0; i < 40; i++ {
		m.AppendUser(fmt.Sprintf("Question %d about trace latency", i))
		m.BeginAssistant()
		m.AppendAssistantDelta(fmt.Sprintf("Answer %d:\n\nSpan `sp-%d` took **120ms**.", i, i))
		m.FinishAssistant("", "")
	}

	tool := m.AppendToolBadge("waterfall", "76f3cc95", true)
	if !m.HasSpinning() {
		t.Fatal("expected running tool badge to report HasSpinning() == true")
	}
	if !m.AdvanceSpinner() {
		t.Fatal("expected AdvanceSpinner() to advance while spinning")
	}
	m.UpdateToolBadge(tool.ID, false, "7 spans, 3 errors")
	if m.HasSpinning() {
		t.Fatal("expected HasSpinning() == false after tool finished")
	}
	if !tool.ToggleExpanded() {
		t.Fatal("expected tool badge to expand")
	}
	m.SyncRender()
	pill := m.AppendActionPillWithKind("open_waterfall", "opened waterfall #76f3cc…b0")
	if !m.MarkActionUndone(pill.ID) {
		t.Fatal("expected MarkActionUndone to mark action pill undone")
	}

	if m.TotalLines() <= 18 {
		t.Fatalf("expected many virtualized lines, got %d", m.TotalLines())
	}
	if !m.Follow() {
		t.Fatal("expected follow mode at bottom")
	}

	// Scrolling up disables follow; scrolling back to bottom re-enables follow.
	origOff := m.Offset()
	m.ScrollUp(5)
	if m.Follow() || m.Offset() >= origOff {
		t.Fatalf("ScrollUp failed: follow=%v offset=%d orig=%d", m.Follow(), m.Offset(), origOff)
	}
	m.ScrollDown(1000)
	if !m.Follow() {
		t.Fatal("expected ScrollDown to bottom to re-enable follow")
	}

	// Repeated View() calls must perform ZERO glamour renders (strictly O(visible lines)).
	callsBefore := m.EngineRenderCalls()
	firstView := m.View()
	for range 20 {
		if got := m.View(); got != firstView {
			t.Fatal("View() must be deterministic across repeated calls")
		}
	}
	if m.EngineRenderCalls() != callsBefore {
		t.Fatalf("View() triggered glamour renders: before=%d after=%d", callsBefore, m.EngineRenderCalls())
	}
	if lines := strings.Split(firstView, "\n"); len(lines) != 18 {
		t.Fatalf("rendered height = %d, want 18", len(lines))
	}
}

func TestAIChatSafetyModesNoColorASCIITransparent(t *testing.T) {
	seed := func(th theme.Theme) Model {
		m := NewWithTheme(th)
		m.SetSize(40, 22)
		m.SetFocused(true)
		m.SetHeader(HeaderMeta{
			Configured: true,
			Provider:   "openai",
			Model:      "gpt-4.1-mini",
			Locality:   "cloud",
			Redacted:   true,
			EstTokens:  95,
		})
		m.SetContextChip(ContextChip{Kind: "waterfall", Target: "#76f3cc", Pinned: true})
		m.AppendUser("Why did checkout fail? \x1b[31mUNTRUSTED\x1b[0m")
		m.BeginAssistant()
		m.AppendAssistantDelta("## Root Cause\n\n- `payment` timed out\n\n```go\nerr := timeout()\n```")
		m.CancelAssistant()
		m.AppendToolBadge("errors", "svc:payment", false)
		m.AppendActionPill("opened waterfall #76f3cc")
		return m
	}

	t.Run("NO_COLOR emits zero ANSI", func(t *testing.T) {
		m := seed(theme.NoColor())
		out := m.View()
		if strings.Contains(out, "\x1b") {
			t.Fatalf("NO_COLOR emitted ANSI escapes:\n%q", out)
		}
		if !strings.Contains(out, "cancelled") || !strings.Contains(out, "gpt-4.1-mini") {
			t.Fatalf("expected cancelled marker and model footer in output:\n%s", out)
		}
	})

	t.Run("ASCII emits zero non-ASCII runes", func(t *testing.T) {
		m := seed(theme.Default(true).WithASCII(true))
		plain := ingest.StripControl(m.View())
		if hasNonASCII(plain) {
			t.Fatalf("ASCII mode emitted non-ASCII runes:\n%s", plain)
		}
		if !strings.Contains(plain, "* gpt-4.1-mini") || !strings.Contains(plain, "... cancelled") {
			t.Fatalf("expected ASCII model footer and cancelled marker:\n%s", plain)
		}
	})

	t.Run("Transparent emits zero background SGR", func(t *testing.T) {
		m := seed(theme.Default(true).WithTransparent(true))
		out := m.View()
		if hasBackgroundSGR(out) {
			t.Fatalf("Transparent mode emitted background SGR:\n%q", out)
		}
	})
}

func TestCrushVisualFinishPanelSurfaceHeaderPillsCodeBoxErrorCardAndSendBox(t *testing.T) {
	th := theme.Default(true)
	m := NewWithTheme(th)
	m.SetSize(40, 34)
	m.SetFocused(true)
	m.SetHeader(HeaderMeta{
		Configured: true,
		Provider:   "lmstudio",
		Model:      "qwen2.5-coder",
		Locality:   "local",
		Local:      true,
		Redacted:   false,
		Streaming:  false,
		EstTokens:  310,
	})
	m.SetContextChip(ContextChip{
		Kind:      "burst",
		Target:    "22:01:51",
		ErrCount:  3,
		WarnCount: 2,
		HasCounts: true,
	})

	m.AppendUser("Why did checkout spike?")
	m.AppendToolBadgeWithMeta("window", "22:01:50..52", "11 logs", false)
	m.BeginAssistant()
	m.AppendAssistantDelta("## Root Cause\n\n- `postgres` lock on `sp-42`\n\n```sh\nt #1f61.69  # inspect db lock waterfall\n```")
	m.FinishAssistant("", "")

	out := m.View()
	plain := ingest.StripControl(out)

	// 1. Matching BgBase panel surface (#201f26 -> 48;2;32;31;38), subtle
	//    elevated pills (BgLeastVisible = #2d2c36 -> 48;2;45;44;54), muted left
	//    divider, and borderless Crush-style "> " composer (no box border around input).
	if !strings.Contains(out, "48;2;32;31;38") {
		t.Fatalf("expected solid sidebar matching BgBase surface (48;2;32;31;38)")
	}
	if !strings.Contains(out, "48;2;45;44;54") {
		t.Fatalf("expected subtle elevated pill/code surface BgLeastVisible (48;2;45;44;54)")
	}
	lines := strings.Split(plain, "\n")
	if strings.HasPrefix(lines[0], "╭") {
		t.Fatalf("split sidebar should use muted left divider, not an outer rounded box:\n%s", plain)
	}
	// Verify message text composer has NO box border around the "> " input line.
	for i, l := range lines {
		if strings.Contains(l, "Ask about this burst...") {
			if i > 0 && strings.Contains(lines[i-1], "╭") {
				t.Fatalf("composer input must be borderless like Crush, got top border:\n%s", plain)
			}
			if i+1 < len(lines) && strings.Contains(lines[i+1], "╰") {
				t.Fatalf("composer input must be borderless like Crush, got bottom border:\n%s", plain)
			}
		}
	}

	// 2. Clean 2-line split-view top: ONLY active log/context pill + rule (no brand/model header rows).
	if strings.Contains(plain, "AI ANALYST") {
		t.Fatalf("split view top should only show active context pill + rule, not brand header:\n%s", plain)
	}
	if !strings.Contains(plain, "22:01:51 · burst (3 ERR · 2 WRN)") {
		t.Fatalf("missing burst context pill with counts:\n%s", plain)
	}
	if strings.Contains(plain, "[ctx:") {
		t.Fatalf("raw '[ctx:' chip should be replaced with pill:\n%s", plain)
	}
	// Response ends with Crush-style model footer rule in split view.
	if !strings.Contains(plain, "◇ qwen2.5-coder ─") {
		t.Fatalf("missing Crush-style model footer rule in split view:\n%s", plain)
	}

	// 3. Tool pill with green ✓ + meta, user bar, rounded action/code box, and rounded send box.
	if !strings.Contains(plain, "✓ window(22:01:50..52) · 11 logs") {
		t.Fatalf("missing tool pill:\n%s", plain)
	}
	if !strings.Contains(plain, "▌ Why did checkout spike?") {
		t.Fatalf("missing distinct user bubble bar:\n%s", plain)
	}
	if !strings.Contains(plain, "╭") || !strings.Contains(plain, "t #1f61.69") {
		t.Fatalf("missing rounded code/action box:\n%s", plain)
	}
	if !strings.Contains(plain, "Ask about this burst...") ||
		!strings.Contains(plain, "enter send") ||
		!strings.Contains(plain, "ctrl+f full") ||
		!strings.Contains(plain, "esc close") {
		t.Fatalf("missing send box placeholder or right-aligned hints:\n%s", plain)
	}

	// 4. Compact error card: hides raw URL & redacts secrets by default; expands on toggle.
	rawErr := `ai (lmstudio/qwen2.5-coder) [network]: Post "http://localhost:1234/v1/chat/completions": dial tcp 127.0.0.1:1234: connect: connection refused Authorization: Bearer sk-secret-token-1234567890` + "\x1b[31m"
	m.BeginAssistant()
	m.FinishAssistant("", rawErr)
	errPlain := ingest.StripControl(m.View())
	if !strings.Contains(errPlain, "✗ connection refused · localhost:1234") {
		t.Fatalf("expected compact one-line error summary:\n%s", errPlain)
	}
	if strings.Contains(errPlain, "/v1/chat/completions") || strings.Contains(errPlain, "sk-secret-token") {
		t.Fatalf("collapsed error card must hide raw URL and redact secrets:\n%s", errPlain)
	}

	// Expand error details -> shows redacted, control-stripped detail without leaking secret.
	if !m.ToggleLatestErrorDetails() {
		t.Fatal("expected ToggleLatestErrorDetails() to expand latest error card")
	}
	expandedOut := m.View()
	expandedPlain := ingest.StripControl(expandedOut)
	if !strings.Contains(expandedPlain, "/v1/chat/") || !strings.Contains(expandedPlain, "dial tcp") {
		t.Fatalf("expanded error card should show provider details:\n%s", expandedPlain)
	}
	if strings.Contains(expandedPlain, "sk-secret-token") {
		t.Fatalf("expanded error details must stay redacted:\n%s", expandedPlain)
	}
	if !strings.Contains(expandedPlain, "[REDACTED:AUTH]") || !strings.Contains(expandedPlain, "[REDACTED:IP]") {
		t.Fatalf("expected redaction markers in expanded error details:\n%s", expandedPlain)
	}
}

func TestMultilineTextareaAndCrushFullscreenSidebar(t *testing.T) {
	th := theme.Default(true)
	m := NewWithTheme(th)
	m.SetSize(40, 28)
	m.SetFocused(true)
	m.SetHeader(HeaderMeta{
		Configured: true,
		Provider:   "openai",
		Model:      "gpt-6.2-sol",
		Locality:   "cloud",
		Redacted:   true,
		EstTokens:  240,
	})
	m.SetContextChip(ContextChip{
		Kind:      "burst",
		Target:    "22:01:51",
		ErrCount:  4,
		WarnCount: 1,
		HasCounts: true,
	})

	// Type line 1, insert newline via shift+enter, type line 2, insert newline via ctrl+j, type line 3.
	for _, r := range "line one" {
		m.UpdateInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m.UpdateInput(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift})
	for _, r := range "line two" {
		m.UpdateInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m.UpdateInput(tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl})
	for _, r := range "line three" {
		m.UpdateInput(tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	if got := m.InputValue(); got != "line one\nline two\nline three" {
		t.Fatalf("multiline input = %q, want 3 lines", got)
	}
	if m.InputLineCount() != 3 {
		t.Fatalf("InputLineCount() = %d, want 3", m.InputLineCount())
	}
	// Split view caps visible editor height at 2 lines while allowing scrolling across 3+ lines.
	if m.InputHeight() != editorMaxHeightSplit {
		t.Fatalf("split view editor visible height = %d, want %d", m.InputHeight(), editorMaxHeightSplit)
	}

	out, cur := m.RenderWithCursor(0, 0)
	plain := ingest.StripControl(out)
	if !strings.Contains(plain, "::: line two") || !strings.Contains(plain, "::: line three") {
		t.Fatalf("expected Crush multiline continuation prompts ('::: ') in 2-line split editor:\n%s", plain)
	}
	if cur == nil {
		t.Fatal("expected non-nil cursor for focused multiline editor")
	}

	// Multiline user message + thinking block + response with deterministic duration/time.
	m.SetTimeZone(time.UTC)
	m.AppendUser("first question\nsecond detail")
	m.AppendToolBadgeWithMeta("window", "22:01:50..52", "11 logs", false)
	start := time.Date(2026, 12, 29, 11, 42, 0, 0, time.UTC)
	it := m.BeginAssistantWithMeta("OpenAI", "gpt-6.2-sol", start)
	it.ThinkingStartedAt = start
	m.AppendAssistantThinking("Checking DB lock contention across payment spans.")
	it.ThinkingDuration = 1200 * time.Millisecond
	m.FinishAssistantThinking()
	m.AppendAssistantDelta("Root cause confirmed on `payment`.")
	m.FinishAssistantAt("", "", start.Add(1500*time.Millisecond))
	m.ClearInput()
	if m.InputHeight() != editorMinHeightSplit {
		t.Fatalf("expected ClearInput to restore min height %d, got %d", editorMinHeightSplit, m.InputHeight())
	}

	// Split view shows compact model rule without duration/clock timestamp.
	splitPlain := ingest.StripControl(m.View())
	if !strings.Contains(splitPlain, "Checking DB lock contention") || !strings.Contains(splitPlain, "Thought for 1.2s") {
		t.Fatalf("split view missing Crush ThinkingBox or Thought duration:\n%s", splitPlain)
	}
	if !strings.Contains(splitPlain, "◇ gpt-6.2-sol ─") {
		t.Fatalf("split view missing compact model footer rule:\n%s", splitPlain)
	}
	if strings.Contains(splitPlain, "11:42 AM") {
		t.Fatalf("split view footer should only show model name + rule, not timestamp:\n%s", splitPlain)
	}

	// Switch to wide fullscreen mode -> Crush 2-column layout with 32-col right sidebar
	// and full Crush assistant footer (model + provider + duration + timestamp + rule).
	m.SetOverlay(true)
	m.SetFullscreen(true)
	m.SetSize(140, 36)
	if !m.ShowingCrushSidebar() {
		t.Fatal("expected ShowingCrushSidebar() = true at 140x36 fullscreen")
	}
	if m.InputHeight() < editorMinHeightFull {
		t.Fatalf("expected fullscreen Crush editor min height >= %d, got %d", editorMinHeightFull, m.InputHeight())
	}

	fullPlain := ingest.StripControl(m.View())
	for _, want := range []string{
		"✦ AI ANALYST",
		"gpt-6.2-sol",
		"via openai",
		"Active Context",
		"22:01:51 · burst",
		"4 ERR · 1 WRN",
		"Tools (1)",
		"window(22:01:50..52)",
		"Shortcuts",
		"shift+enter",
		"ctrl+f",
		"▌ first question",
		"▌ second detail",
		"Thought for 1.2s",
		"◇ gpt-6.2-sol via OpenAI in 1.5s • 11:42 AM ─",
	} {
		if !strings.Contains(fullPlain, want) {
			t.Fatalf("fullscreen Crush layout missing %q:\n%s", want, fullPlain)
		}
	}
	// Clicking Active Context in the right sidebar hits ContextChipHit.
	if !m.ContextChipHit(120, m.ContextChipRowY()) {
		t.Fatalf("expected click inside right sidebar Active Context (y=%d) to hit", m.ContextChipRowY())
	}
	if m.ContextChipHit(10, m.ContextChipRowY()) {
		t.Fatal("click in left chat column should not hit right sidebar Active Context")
	}

	// Narrow fullscreen (80x24) collapses cleanly to single column with no overflow.
	m.SetSize(80, 24)
	if m.ShowingCrushSidebar() {
		t.Fatal("expected Crush right sidebar hidden at 80x24")
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(line); w > 80 {
			t.Fatalf("80x24 line %d width %d > 80", i, w)
		}
	}

	// Safety modes in wide Crush fullscreen (ASCII, NO_COLOR, Transparent).
	m.SetSize(140, 36)
	for _, tc := range []struct {
		name      string
		th        theme.Theme
		noANSI    bool
		asciiOnly bool
		noBG      bool
	}{
		{name: "ASCII", th: theme.Default(true).WithASCII(true), asciiOnly: true},
		{name: "NO_COLOR", th: theme.NoColor(), noANSI: true},
		{name: "Transparent", th: theme.Default(true).WithTransparent(true), noBG: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m.SetTheme(tc.th)
			rendered := m.View()
			if tc.noANSI && strings.Contains(rendered, "\x1b[") {
				t.Fatalf("NO_COLOR emitted ANSI in fullscreen Crush view")
			}
			if tc.asciiOnly {
				for _, r := range ingest.StripControl(rendered) {
					if r > 127 {
						t.Fatalf("ASCII emitted non-ASCII rune %q (%U)", r, r)
					}
				}
			}
			if tc.noBG && hasBackgroundSGR(rendered) {
				t.Fatalf("Transparent mode emitted background SGR in fullscreen Crush view")
			}
		})
	}
}

func TestChronologicalToolAndActionPillsBetweenCommentaryAndFinalAnswer(t *testing.T) {
	th := theme.Default(true)
	m := NewWithTheme(th)
	m.SetSize(60, 30)
	m.SetHeader(HeaderMeta{
		Configured: true,
		Provider:   "openai",
		Model:      "gpt-6.2-sol",
		Locality:   "cloud",
		Redacted:   true,
	})

	// Case 1: commentary -> tool pill -> action pill -> final answer.
	m.AppendUser("Why did checkout fail?")
	m.BeginAssistantWithMeta("OpenAI", "gpt-6.2-sol", time.Now())
	m.AppendAssistantDelta("Let me inspect the slow checkout waterfall.")
	m.AppendToolBadgeWithID("call_1", "waterfall", "76f3cc95", "", true)
	m.AppendActionPillWithKind("open_waterfall", "opened waterfall #76f3…b0")
	m.UpdateToolBadgeWithMeta("call_1", false, "3 spans", "")
	m.AppendAssistantDelta("Payment timed out on `sp-slow-pay` after 669ms.")
	m.FinishAssistant("Let me inspect the slow checkout waterfall.Payment timed out on `sp-slow-pay` after 669ms.", "")

	items := m.Items()
	if len(items) != 5 {
		t.Fatalf("items len = %d, want 5 (user, commentary, tool, action, final)", len(items))
	}
	wantKinds := []ItemKind{KindUser, KindAssistant, KindTool, KindAction, KindAssistant}
	for i, wk := range wantKinds {
		if items[i].Kind != wk {
			t.Fatalf("items[%d].Kind = %d, want %d", i, items[i].Kind, wk)
		}
	}
	if !items[1].SuppressFooter || items[4].SuppressFooter {
		t.Fatalf("expected SuppressFooter on commentary only: commentary=%v final=%v", items[1].SuppressFooter, items[4].SuppressFooter)
	}

	plain := ingest.StripControl(m.View())
	idxComment := strings.Index(plain, "Let me inspect the slow checkout waterfall.")
	idxTool := strings.Index(plain, "✓ waterfall(76f3cc95)")
	idxAction := strings.Index(plain, "→ opened waterfall #76f3…b0")
	idxFinal := strings.Index(plain, "Payment timed out on")
	idxFooter := strings.Index(plain, "◇ gpt-6.2-sol")
	if !(idxComment >= 0 && idxComment < idxTool && idxTool < idxAction && idxAction < idxFinal && idxFinal < idxFooter) {
		t.Fatalf("expected strict chronological order (comment=%d < tool=%d < action=%d < final=%d < footer=%d):\n%s",
			idxComment, idxTool, idxAction, idxFinal, idxFooter, plain)
	}
	if strings.Count(plain, "◇ gpt-6.2-sol") != 1 {
		t.Fatalf("expected exactly one model footer for the turn:\n%s", plain)
	}

	// Case 2: commentary -> tool pill -> NO follow-up text -> FinishAssistant must not duplicate commentary.
	m2 := NewWithTheme(th)
	m2.SetSize(60, 24)
	m2.AppendUser("Open waterfall")
	m2.BeginAssistantWithMeta("OpenAI", "gpt-6.2-sol", time.Now())
	m2.AppendAssistantDelta("Opening waterfall now.")
	m2.AppendActionPillWithKind("open_waterfall", "opened waterfall #76f3…b0")
	m2.FinishAssistant("Opening waterfall now.", "")

	plain2 := ingest.StripControl(m2.View())
	if strings.Count(plain2, "Opening waterfall now.") != 1 {
		t.Fatalf("commentary was duplicated when no trailing text arrived:\n%s", plain2)
	}
	if !strings.Contains(plain2, "◇ gpt-6.2-sol") {
		t.Fatalf("expected restored footer on commentary when no trailing text arrived:\n%s", plain2)
	}
}
