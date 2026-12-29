package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/fantasy"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

type nlFilterStubModel struct {
	provider string
	model    string
	streamFn func(ctx context.Context, call fantasy.Call, step int) (fantasy.StreamResponse, error)
}

func (s *nlFilterStubModel) Provider() string { return s.provider }
func (s *nlFilterStubModel) Model() string    { return s.model }
func (s *nlFilterStubModel) Generate(context.Context, fantasy.Call) (*fantasy.Response, error) {
	return nil, errors.New("not implemented")
}
func (s *nlFilterStubModel) GenerateObject(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
	return nil, errors.New("not implemented")
}
func (s *nlFilterStubModel) StreamObject(context.Context, fantasy.ObjectCall) (fantasy.ObjectStreamResponse, error) {
	return nil, errors.New("not implemented")
}
func (s *nlFilterStubModel) Stream(ctx context.Context, call fantasy.Call) (fantasy.StreamResponse, error) {
	return s.streamFn(ctx, call, 0)
}

func nlFilterTextStream(text string) fantasy.StreamResponse {
	return func(yield func(fantasy.StreamPart) bool) {
		parts := []fantasy.StreamPart{
			{Type: fantasy.StreamPartTypeTextStart, ID: "t1"},
			{Type: fantasy.StreamPartTypeTextDelta, ID: "t1", Delta: text},
			{Type: fantasy.StreamPartTypeTextEnd, ID: "t1"},
			{Type: fantasy.StreamPartTypeFinish, FinishReason: fantasy.FinishReasonStop},
		}
		for _, p := range parts {
			if !yield(p) {
				return
			}
		}
	}
}

func buildNLFilterTestStore() *store.Store {
	st := store.New(store.Config{MaxEntries: 100})
	base := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	st.AppendBatch([]parser.Entry{
		{
			Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api-gateway",
			TraceID: "tr-fast", SpanID: "s1", Duration: 40 * time.Millisecond, HasDuration: true,
			Message: "GET /health ok", Raw: `{"service":"api-gateway","level":"info","duration_ms":40,"msg":"GET /health ok"}`,
		},
		{
			Time: base.Add(time.Second), HasTime: true, Level: parser.LevelError, Service: "postgres",
			TraceID: "tr-slow", SpanID: "s2", Duration: 650 * time.Millisecond, HasDuration: true,
			Message: "slow query timeout", Raw: `{"service":"postgres","level":"error","duration_ms":650,"msg":"slow query timeout"}`,
		},
		{
			Time: base.Add(2 * time.Second), HasTime: true, Level: parser.LevelError, Service: "postgres",
			TraceID: "tr-quick-err", SpanID: "s3", Duration: 120 * time.Millisecond, HasDuration: true,
			Message: "constraint violation", Raw: `{"service":"postgres","level":"error","duration_ms":120,"msg":"constraint violation"}`,
		},
	})
	return st
}

func runFilterScanCmd(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	if cmd == nil {
		return m
	}
	msg := cmd()
	switch v := msg.(type) {
	case nil:
		return m
	case tea.BatchMsg:
		for _, c := range v {
			if c != nil {
				m = runFilterScanCmd(t, m, c)
			}
		}
		return m
	case FilterResultMsg, NLFilterResultMsg, HeatmapResultMsg:
		next, nextCmd := m.Update(v)
		m = next.(Model)
		if nextCmd != nil {
			return runFilterScanCmd(t, m, nextCmd)
		}
		return m
	default:
		next, _ := m.Update(v)
		return next.(Model)
	}
}

func TestNLFilterSlashQuestionPreservesSearchAndRequiresConfirmation(t *testing.T) {
	st := buildNLFilterTestStore()
	var sawTools int
	var sawSystem string
	stub := &nlFilterStubModel{
		provider: "ollama",
		model:    "qwen4",
		streamFn: func(_ context.Context, call fantasy.Call, _ int) (fantasy.StreamResponse, error) {
			sawTools = len(call.Tools)
			for _, msg := range call.Prompt {
				if msg.Role == fantasy.MessageRoleSystem {
					for _, p := range msg.Content {
						if tp, ok := p.(fantasy.TextPart); ok {
							sawSystem += tp.Text
						}
					}
				}
			}
			return nlFilterTextStream("```text\nsvc:postgres lvl:error duration>500ms\n```"), nil
		},
	}
	client := ai.NewClient(ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, ai.WithModel(stub), ai.WithMaxRetries(0))

	m := NewModel(Config{
		Store:          st,
		Mode:           ModeStdin,
		NoticeDuration: 10 * time.Millisecond,
		AIConfig:       &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"},
		AIClient:       client,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m = next.(Model)

	// 1. Pressing '/' then '?' preserves SearchQuery() == "?" and does not open help or NL modal yet.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	m = next.(Model)
	if m.HelpOpen() || m.NLFilterOpen() || !m.SearchOpen() {
		t.Fatalf("after '/?': help=%v nl=%v search=%v", m.HelpOpen(), m.NLFilterOpen(), m.SearchOpen())
	}
	if m.SearchQuery() != "?" {
		t.Fatalf("SearchQuery() = %q, want %q", m.SearchQuery(), "?")
	}
	if plain := ingest.StripControl(m.View().Content); !strings.Contains(plain, "[AI FILTER]") {
		t.Errorf("search bar missing [AI FILTER] badge when starting with '?':\n%s", plain)
	}

	// 2. Typing description and pressing Enter cancels search without applying literal '?' search,
	// and opens NLFilter in Translating stage.
	for _, r := range "postgres errors over 500ms" {
		next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		m = next.(Model)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.SearchOpen() || m.ActiveSearch().Active() {
		t.Fatalf("search must close without applying literal '?...' search: open=%v active=%v", m.SearchOpen(), m.ActiveSearch().Active())
	}
	if !m.NLFilterOpen() || m.NLFilter().Stage() != overlays.NLFilterStageTranslating {
		t.Fatalf("expected NLFilterStageTranslating, open=%v stage=%v", m.NLFilterOpen(), m.NLFilter().Stage())
	}

	// 3. Deliver async translation result -> MUST enter Confirm stage and MUST NOT auto-apply yet!
	m = runFilterScanCmd(t, m, cmd)
	if sawTools != 0 {
		t.Fatalf("NL filter translation must not expose any tools, got %d", sawTools)
	}
	if !strings.Contains(sawSystem, "TracePipe filter syntax") {
		t.Errorf("expected NLFilterSystemPrompt, got %q", sawSystem)
	}
	if !m.NLFilterOpen() || m.NLFilter().Stage() != overlays.NLFilterStageConfirm {
		t.Fatalf("expected NLFilterStageConfirm, open=%v stage=%v err=%q", m.NLFilterOpen(), m.NLFilter().Stage(), m.NLFilter().ErrText())
	}
	if got := m.NLFilter().Expression(); got != "svc:postgres lvl:error duration>500ms" {
		t.Fatalf("proposed expression = %q", got)
	}
	if m.ActiveExpr().Active() {
		t.Fatal("generated filter expression MUST NOT auto-apply before user confirmation")
	}

	// 4. Pressing Enter confirms and applies the native filter expression.
	next, applyCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	m = runFilterScanCmd(t, m, applyCmd)
	if m.NLFilterOpen() {
		t.Fatal("NLFilter modal should close after confirmation")
	}
	if m.ActiveExpr().Raw() != "svc:postgres lvl:error duration>500ms" {
		t.Fatalf("ActiveExpr = %q", m.ActiveExpr().Raw())
	}
	if m.Table().TotalRows() != 1 {
		t.Fatalf("filtered table rows = %d, want 1 (slow postgres error only)", m.Table().TotalRows())
	}
}

func TestNLFilterCancelInvalidAndUnconfigured(t *testing.T) {
	st := buildNLFilterTestStore()

	t.Run("esc at confirmation never applies filter and bare /? opens input", func(t *testing.T) {
		stub := &nlFilterStubModel{
			provider: "ollama",
			model:    "qwen4",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return nlFilterTextStream("svc:postgres lvl:error"), nil
			},
		}
		client := ai.NewClient(ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, ai.WithModel(stub), ai.WithMaxRetries(0))
		m := NewModel(Config{Store: st, Mode: ModeStdin, AIConfig: &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, AIClient: client})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
		m = next.(Model)

		// Bare '/?' followed by Enter opens NLFilter in Input stage cleanly.
		next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if !m.NLFilterOpen() || m.NLFilter().Stage() != overlays.NLFilterStageInput || m.SearchOpen() {
			t.Fatalf("bare '/?' + Enter: open=%v stage=%v searchOpen=%v", m.NLFilterOpen(), m.NLFilter().Stage(), m.SearchOpen())
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		m = next.(Model)

		// Open via command palette "Filter from Description".
		next, _ = m.executePaletteCommand(paletteCmdNLFilter)
		m = next.(Model)
		if !m.NLFilterOpen() || m.NLFilter().Stage() != overlays.NLFilterStageInput {
			t.Fatalf("palette NL filter: open=%v stage=%v", m.NLFilterOpen(), m.NLFilter().Stage())
		}
		for _, r := range "postgres errors" {
			next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = next.(Model)
		}
		next, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		m = runFilterScanCmd(t, m, cmd)
		if m.NLFilter().Stage() != overlays.NLFilterStageConfirm {
			t.Fatalf("expected confirm stage, got %v", m.NLFilter().Stage())
		}

		// Live-editing invalid syntax in confirm stage blocks Enter from applying.
		for _, r := range ` "unterminated` {
			next, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			m = next.(Model)
		}
		if m.NLFilter().ErrText() == "" {
			t.Fatal("expected live validation error when editing invalid expression in confirm stage")
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(Model)
		if !m.NLFilterOpen() || m.ActiveExpr().Active() {
			t.Fatalf("invalid edited expression must not close modal or apply: open=%v active=%v", m.NLFilterOpen(), m.ActiveExpr().Active())
		}

		// Cancel with Esc -> filter must NOT be applied.
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
		m = next.(Model)
		if m.NLFilterOpen() || m.ActiveExpr().Active() {
			t.Fatalf("esc cancel failed: open=%v exprActive=%v", m.NLFilterOpen(), m.ActiveExpr().Active())
		}
	})

	t.Run("invalid model expression is rejected and never applied", func(t *testing.T) {
		stub := &nlFilterStubModel{
			provider: "ollama",
			model:    "qwen4",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return nlFilterTextStream(`level:notalevel "unterminated`), nil
			},
		}
		client := ai.NewClient(ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, ai.WithModel(stub), ai.WithMaxRetries(0))
		m := NewModel(Config{Store: st, Mode: ModeStdin, AIConfig: &ai.Config{Provider: ai.ProviderOllama, Model: "qwen4"}, AIClient: client})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 26})
		m = next.(Model)

		cmd := m.openNLFilter("broken query")
		m = runFilterScanCmd(t, m, cmd)
		if !m.NLFilterOpen() || m.NLFilter().Stage() != overlays.NLFilterStageInput {
			t.Fatalf("invalid expression should return to input stage, open=%v stage=%v", m.NLFilterOpen(), m.NLFilter().Stage())
		}
		if m.NLFilter().ErrText() == "" {
			t.Fatal("expected inline validation error for invalid model expression")
		}
		if m.ActiveExpr().Active() {
			t.Fatal("invalid expression must never be applied")
		}
	})

	t.Run("provider error is redacted and unconfigured never initializes client", func(t *testing.T) {
		// Unconfigured AI -> inline error, client stays nil.
		mUnconf := NewModel(Config{
			Store:    st,
			Mode:     ModeStdin,
			AIGetenv: func(string) string { return "" },
		})
		next, _ := mUnconf.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		mUnconf = next.(Model)
		_ = mUnconf.openNLFilter("postgres errors")
		if mUnconf.AIClientInitialized() {
			t.Fatal("unconfigured NL filter must not initialize ai.Client")
		}
		if !strings.Contains(mUnconf.NLFilter().ErrText(), "No AI provider configured") {
			t.Errorf("unexpected unconfigured err: %q", mUnconf.NLFilter().ErrText())
		}

		// Provider error with secret -> redacted inline error.
		errStub := &nlFilterStubModel{
			provider: "openai",
			model:    "gpt-6.2-sol",
			streamFn: func(_ context.Context, _ fantasy.Call, _ int) (fantasy.StreamResponse, error) {
				return nil, errors.New("401 invalid sk-proj-secretvalue12345678901234")
			},
		}
		client := ai.NewClient(ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol"}, ai.WithModel(errStub), ai.WithMaxRetries(0))
		mErr := NewModel(Config{Store: st, Mode: ModeStdin, AIConfig: &ai.Config{Provider: ai.ProviderOpenAI, Model: "gpt-6.2-sol"}, AIClient: client})
		next, _ = mErr.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		mErr = next.(Model)
		cmd := mErr.openNLFilter("errors")
		mErr = runFilterScanCmd(t, mErr, cmd)
		if strings.Contains(mErr.NLFilter().ErrText(), "sk-proj-secretvalue12345678901234") {
			t.Fatalf("NL filter error leaked secret: %q", mErr.NLFilter().ErrText())
		}
		if !strings.Contains(mErr.NLFilter().ErrText(), "[REDACTED:API_KEY]") {
			t.Errorf("expected redacted secret placeholder, got %q", mErr.NLFilter().ErrText())
		}
	})
}

func TestNLFilterRenderingModesAndDeterministicView(t *testing.T) {
	st := buildNLFilterTestStore()
	cases := []struct {
		name        string
		th          theme.Theme
		ascii       bool
		transparent bool
		w, h        int
	}{
		{name: "80x24 default", th: theme.Default(true), w: 80, h: 24},
		{name: "180x50 ASCII NO_COLOR", th: theme.NoColor(), ascii: true, w: 180, h: 50},
		{name: "100x30 transparent", th: theme.Default(true), transparent: true, w: 100, h: 30},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.th
			m := NewModel(Config{
				Store:       st,
				Mode:        ModeStdin,
				Theme:       &th,
				ASCII:       tc.ascii,
				Transparent: tc.transparent,
			})
			next, _ := m.Update(tea.WindowSizeMsg{Width: tc.w, Height: tc.h})
			m = next.(Model)
			_ = m.openNLFilter("")
			_ = m.nlFilter.EnterConfirm("svc:postgres lvl:error")

			v1 := m.View().Content
			v2 := m.View().Content
			if v1 != v2 {
				t.Fatal("View() is not deterministic")
			}
			if tc.th.IsNoColor() && strings.Contains(v1, "\x1b") {
				t.Fatalf("NO_COLOR emitted ANSI:\n%q", v1)
			}
			if !strings.Contains(ingest.StripControl(v1), "Confirm Filter Expression") {
				t.Errorf("missing dialog title in view:\n%s", ingest.StripControl(v1))
			}
		})
	}
}
