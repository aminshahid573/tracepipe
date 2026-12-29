package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

// NLFilterResultMsg delivers the validated TracePipe filter expression (or
// error) produced asynchronously for generation Gen.
type NLFilterResultMsg struct {
	Gen        uint64
	Expression string
	Err        error
}

// NLFilterOpen reports whether the natural-language -> native filter modal is
// currently visible.
func (m Model) NLFilterOpen() bool { return m.nlFilterOpen }

// NLFilter returns a value copy of the natural-language filter overlay model.
func (m Model) NLFilter() overlays.NLFilter { return m.nlFilter }

// NLFilterGen returns the current asynchronous NL-filter translation generation.
func (m Model) NLFilterGen() uint64 { return m.nlFilterGen }

func (m *Model) openNLFilter(initialDesc string) tea.Cmd {
	if !m.canUseStreamFilters() {
		return m.setTimedNotice("Natural-language filter is available in stream and trace views")
	}
	m.inspectorOpen = false
	m.dismissInlineInputs()

	m.nlFilterOpen = true
	m.nlFilter.SetSize(m.width, m.height)
	focusCmd := m.nlFilter.Open(initialDesc)
	if trimmed := strings.TrimSpace(initialDesc); trimmed != "" {
		return m.startNLFilterTranslate(trimmed)
	}
	return focusCmd
}

func (m *Model) closeNLFilter() {
	m.cancelNLFilter()
	m.nlFilterOpen = false
	m.nlFilter.Close()
}

func (m *Model) cancelNLFilter() {
	m.nlFilterGen++
	if m.nlFilterCancel != nil {
		m.nlFilterCancel()
		m.nlFilterCancel = nil
	}
}

func (m *Model) startNLFilterTranslate(desc string) tea.Cmd {
	desc = strings.TrimSpace(ingest.StripControl(desc))
	if desc == "" {
		return m.nlFilter.SetError("Enter a filter description")
	}
	if !m.aiConfigured() {
		return m.nlFilter.SetError("No AI provider configured (press 'a' to set up)")
	}

	m.cancelNLFilter()
	gen := m.nlFilterGen
	ctx, cancel := context.WithCancel(m.ctx)
	m.nlFilterCancel = cancel
	m.nlFilter.SetTranslating(desc)

	var ctxIn *ai.ContextInput
	if svcText := m.buildNLFilterServicesContext(); svcText != "" {
		ctxIn = &ai.ContextInput{
			Source: "services",
			Text:   svcText,
		}
	}

	client := m.ensureAIClient()
	return nlFilterTranslateCmd(ctx, client, desc, ctxIn, gen)
}

func (m Model) buildNLFilterServicesContext() string {
	if m.store == nil {
		return ""
	}
	svcs := m.store.Services()
	if len(svcs) == 0 {
		return ""
	}
	limit := min(len(svcs), 25)
	names := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		if n := sanitizeInline(svcs[i].Name); n != "" {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return "Observed service names: " + strings.Join(names, ", ")
}

func nlFilterTranslateCmd(
	ctx context.Context,
	client *ai.Client,
	description string,
	ctxIn *ai.ContextInput,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		res, err := client.Stream(ctx, ai.StreamRequest{
			Prompt:       description,
			Context:      ctxIn,
			SystemPrompt: ai.NLFilterSystemPrompt(),
			MaxSteps:     1,
		}, ai.StreamCallbacks{})
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return NLFilterResultMsg{Gen: gen, Err: err}
		}

		rawText := ""
		if res != nil {
			rawText = res.Text
		}
		candidate := ai.ExtractFilterExpression(rawText)
		if candidate == "" {
			return NLFilterResultMsg{
				Gen: gen,
				Err: errors.New("model returned an empty filter expression"),
			}
		}
		compiled, parseErr := filter.ParseExpression(candidate)
		if parseErr != nil {
			return NLFilterResultMsg{
				Gen: gen,
				Err: fmt.Errorf("generated invalid filter %q: %w", sanitizeInline(candidate), parseErr),
			}
		}
		if !compiled.Active() {
			return NLFilterResultMsg{
				Gen: gen,
				Err: errors.New("model returned an empty filter expression"),
			}
		}
		return NLFilterResultMsg{
			Gen:        gen,
			Expression: compiled.Raw(),
		}
	}
}

func (m Model) handleNLFilterResult(msg NLFilterResultMsg) (tea.Model, tea.Cmd) {
	if m.quitting || !m.nlFilterOpen || msg.Gen != m.nlFilterGen {
		return m, nil
	}
	if m.nlFilterCancel != nil {
		m.nlFilterCancel()
		m.nlFilterCancel = nil
	}
	if msg.Err != nil {
		errText := ai.Redact(ingest.StripControl(msg.Err.Error()))
		if strings.TrimSpace(errText) == "" {
			errText = "Failed to generate filter expression"
		}
		return m, m.nlFilter.SetError(errText)
	}

	// Re-validate defensively before entering confirmation; never auto-apply.
	compiled, err := filter.ParseExpression(msg.Expression)
	if err != nil || !compiled.Active() {
		if err != nil {
			return m, m.nlFilter.SetError("Invalid filter expression: " + sanitizeInline(err.Error()))
		}
		return m, m.nlFilter.SetError("Model returned an empty filter expression")
	}
	return m, m.nlFilter.EnterConfirm(compiled.Raw())
}

func (m Model) updateNLFilterKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.nlFilter.Stage() {
	case overlays.NLFilterStageTranslating:
		if key.Matches(msg, m.keys.Back) {
			m.closeNLFilter()
		}
		return m, nil

	case overlays.NLFilterStageConfirm:
		switch {
		case key.Matches(msg, m.keys.Back):
			m.closeNLFilter()
			return m, nil

		case msg.String() == "tab":
			return m, m.nlFilter.BackToInput()

		case key.Matches(msg, m.keys.Confirm):
			raw := m.nlFilter.Expression()
			compiled, err := filter.ParseExpression(raw)
			if err != nil {
				m.nlFilter.SetConfirmError(err.Error())
				return m, nil
			}
			if !compiled.Active() {
				m.nlFilter.SetConfirmError("Filter expression cannot be empty")
				return m, nil
			}
			m.closeNLFilter()
			if !m.filterActive() && m.preFilterScroll == nil {
				saved := m.captureScroll()
				m.preFilterScroll = &saved
			}
			m.exprOpen = false
			m.exprInput.Blur()
			m.exprErr = ""
			m.exprCancel = nil
			m.exprInput.SetValue(compiled.Raw())
			m.applyExprInputStyles()
			m.resizeTable()

			cmd := m.applyExprQuery(compiled.Raw(), false)
			m.syncFromStore()
			m.updateEmptyText()
			noticeCmd := m.setTimedNotice("Applied filter: " + sanitizeInline(compiled.Raw()))
			return m, batchCmds(cmd, noticeCmd)
		}

		return m, m.nlFilter.UpdateInput(msg)

	default: // NLFilterStageInput
		switch {
		case key.Matches(msg, m.keys.Back):
			m.closeNLFilter()
			return m, nil

		case key.Matches(msg, m.keys.Confirm):
			return m, m.startNLFilterTranslate(m.nlFilter.Description())
		}

		return m, m.nlFilter.UpdateInput(msg)
	}
}
