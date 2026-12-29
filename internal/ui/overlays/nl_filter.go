package overlays

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	nlFilterDialogMaxWidth  = DefaultDialogMaxWidth
	nlFilterDialogMaxHeight = 14
	nlFilterDescCharLimit   = 512
	nlFilterExprCharLimit   = 512

	nlFilterDialogTitle     = "Filter from Description"
	nlFilterDescPrompt      = "? "
	nlFilterDescPlaceholder = `e.g. postgres errors over 500ms`
	nlFilterExprPrompt      = "f> "
	nlFilterExprPlaceholder = `svc:postgres lvl:error duration>500ms`
)

// NLFilterStage tracks the 3-stage natural-language -> native filter flow:
// input description -> async translation -> explicit user confirmation.
type NLFilterStage uint8

const (
	// NLFilterStageInput accepts a natural-language filter description.
	NLFilterStageInput NLFilterStage = iota
	// NLFilterStageTranslating waits for an asynchronous AI translation.
	NLFilterStageTranslating
	// NLFilterStageConfirm shows the generated TracePipe filter expression for
	// explicit user review/editing before applying.
	NLFilterStageConfirm
)

// NLFilter is a standalone Crush-style modal dialog for converting a natural-
// language description into a validated TracePipe filter expression and
// confirming it with the user before applying. It never performs I/O or
// network calls directly.
type NLFilter struct {
	termW       int
	termH       int
	theme       theme.Theme
	descInput   textinput.Model
	exprInput   textinput.Model
	stage       NLFilterStage
	description string
	errText     string

	errStyle  lipgloss.Style
	warnStyle lipgloss.Style
	okStyle   lipgloss.Style
}

// NewNLFilterWithTheme creates an NLFilter dialog styled with t.
func NewNLFilterWithTheme(t theme.Theme) NLFilter {
	desc := textinput.New()
	desc.Prompt = nlFilterDescPrompt
	desc.Placeholder = nlFilterDescPlaceholder
	desc.CharLimit = nlFilterDescCharLimit
	desc.SetVirtualCursor(false)

	expr := textinput.New()
	expr.Prompt = nlFilterExprPrompt
	expr.Placeholder = nlFilterExprPlaceholder
	expr.CharLimit = nlFilterExprCharLimit
	expr.SetVirtualCursor(false)

	f := NLFilter{
		descInput: desc,
		exprInput: expr,
	}
	f.SetTheme(t)
	return f
}

// SetTheme updates the dialog's cached theme and styles.
func (f *NLFilter) SetTheme(t theme.Theme) {
	f.theme = t
	f.descInput.SetStyles(t.Dialog.Input)
	f.exprInput.SetStyles(t.Dialog.Input)
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		f.errStyle = plain
		f.warnStyle = plain
		f.okStyle = plain
		return
	}
	p := t.Palette
	f.errStyle = t.Chrome.Error
	f.warnStyle = t.On(p.Warning, p.BgBase).Bold(true)
	f.okStyle = t.On(p.Success, p.BgBase).Bold(true)
}

// SetSize updates the host terminal dimensions.
func (f *NLFilter) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	f.termW = termW
	f.termH = termH
}

// Open initializes the dialog in input mode with optional initial description
// and focuses the description text input.
func (f *NLFilter) Open(initialDesc string) tea.Cmd {
	f.stage = NLFilterStageInput
	clean := sanitizeLine(initialDesc)
	f.description = clean
	f.errText = ""
	f.descInput.SetValue(clean)
	f.descInput.CursorEnd()
	f.exprInput.SetValue("")
	f.exprInput.Blur()
	return f.descInput.Focus()
}

// Close blurs inputs and clears transient error state.
func (f *NLFilter) Close() {
	f.descInput.Blur()
	f.exprInput.Blur()
	f.errText = ""
}

// Stage returns the current dialog stage.
func (f NLFilter) Stage() NLFilterStage {
	return f.stage
}

// Description returns the trimmed user-entered natural-language description.
func (f NLFilter) Description() string {
	if f.stage == NLFilterStageInput {
		return strings.TrimSpace(f.descInput.Value())
	}
	return strings.TrimSpace(f.description)
}

// Expression returns the trimmed candidate TracePipe filter expression in the
// confirmation input.
func (f NLFilter) Expression() string {
	return strings.TrimSpace(f.exprInput.Value())
}

// ErrText returns the sanitized inline error message, if any.
func (f NLFilter) ErrText() string {
	return f.errText
}

// SetTranslating enters the Translating stage for desc and blurs text inputs.
func (f *NLFilter) SetTranslating(desc string) {
	clean := sanitizeLine(desc)
	f.description = clean
	f.descInput.SetValue(clean)
	f.descInput.Blur()
	f.exprInput.Blur()
	f.errText = ""
	f.stage = NLFilterStageTranslating
}

// SetError returns the dialog to Input stage with a sanitized inline error and
// refocuses the description input so the user can revise or cancel.
func (f *NLFilter) SetError(msg string) tea.Cmd {
	f.stage = NLFilterStageInput
	f.exprInput.Blur()
	f.errText = sanitizeLine(msg)
	return f.descInput.Focus()
}

// EnterConfirm switches to Confirm stage with a validated candidate expression
// prefilled in an editable input for explicit user confirmation.
func (f *NLFilter) EnterConfirm(expr string) tea.Cmd {
	f.stage = NLFilterStageConfirm
	f.errText = ""
	f.descInput.Blur()
	f.exprInput.SetValue(sanitizeLine(expr))
	f.exprInput.CursorEnd()
	return f.exprInput.Focus()
}

// BackToInput returns from Confirm stage to Input stage preserving the user's
// description.
func (f *NLFilter) BackToInput() tea.Cmd {
	f.stage = NLFilterStageInput
	f.errText = ""
	f.exprInput.Blur()
	f.descInput.CursorEnd()
	return f.descInput.Focus()
}

// SetConfirmError sets an inline validation error while staying in Confirm stage.
func (f *NLFilter) SetConfirmError(msg string) {
	f.errText = sanitizeLine(msg)
}

// UpdateInput forwards a key or paste message to the active input field.
// In Confirm stage, every edit is live-validated with filter.ParseExpression.
func (f *NLFilter) UpdateInput(msg tea.Msg) tea.Cmd {
	switch f.stage {
	case NLFilterStageInput:
		prev := f.descInput.Value()
		var cmd tea.Cmd
		f.descInput, cmd = f.descInput.Update(msg)
		if f.descInput.Value() != prev {
			f.description = f.descInput.Value()
			f.errText = ""
		}
		return cmd

	case NLFilterStageConfirm:
		prev := f.exprInput.Value()
		var cmd tea.Cmd
		f.exprInput, cmd = f.exprInput.Update(msg)
		if f.exprInput.Value() != prev {
			f.validateConfirmExpr()
		}
		return cmd

	default:
		return nil
	}
}

func (f *NLFilter) validateConfirmExpr() {
	raw := strings.TrimSpace(f.exprInput.Value())
	if raw == "" {
		f.errText = "Filter expression cannot be empty"
		return
	}
	if _, err := filter.ParseExpression(raw); err != nil {
		f.errText = sanitizeLine(err.Error())
		return
	}
	f.errText = ""
}

// PlainText renders an unstyled fallback representation for zero-size views.
func (f NLFilter) PlainText() string {
	var b strings.Builder
	b.WriteString(nlFilterDialogTitle + "\n")
	switch f.stage {
	case NLFilterStageTranslating:
		fmt.Fprintf(&b, "Description: %s\n", sanitizeLine(f.description))
		b.WriteString("Translating" + f.theme.Icons.Ellipsis + "\n")
		b.WriteString("\nesc cancel")
	case NLFilterStageConfirm:
		fmt.Fprintf(&b, "Description: %s\n", sanitizeLine(f.description))
		fmt.Fprintf(&b, "Expression: %s%s\n", nlFilterExprPrompt, sanitizeLine(f.exprInput.Value()))
		if f.errText != "" {
			b.WriteString("Error: " + f.errText + "\n")
		} else {
			b.WriteString("Review expression and press enter to apply.\n")
		}
		ic := f.theme.Icons
		b.WriteString("\nenter apply" + ic.Sep + "tab edit description" + ic.Sep + "esc cancel")
	default:
		fmt.Fprintf(&b, "%s%s\n", nlFilterDescPrompt, sanitizeLine(f.descInput.Value()))
		if f.errText != "" {
			b.WriteString("Error: " + f.errText + "\n")
		}
		ic := f.theme.Icons
		b.WriteString("\nenter translate" + ic.Sep + "esc cancel")
	}
	return b.String()
}

// Render draws the centered NLFilter modal dialog and returns its styled
// content, top-left (x, y) placement, and translated terminal cursor.
func (f NLFilter) Render() (content string, x, y int, cursor *tea.Cursor) {
	if f.termW <= 0 || f.termH <= 0 {
		return "", 0, 0, nil
	}
	switch f.stage {
	case NLFilterStageTranslating:
		return f.renderTranslating()
	case NLFilterStageConfirm:
		return f.renderConfirm()
	default:
		return f.renderInput()
	}
}

func (f NLFilter) renderInput() (string, int, int, *tea.Cursor) {
	naturalBody := 1
	if f.errText != "" {
		naturalBody = 2
	}
	lay := ComputeDialogLayout(
		f.termW,
		f.termH,
		nlFilterDialogMaxWidth,
		nlFilterDialogMaxHeight,
		naturalBody,
		true,
		true,
	)
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}
	lay.ShowScrollbar = false
	lay.BodyW = lay.ContentW

	ds := f.theme.Dialog
	ic := f.theme.Icons
	guide := "Describe logs to match (converted to native filter for review)"
	body := make([]string, 0, lay.BodyH)
	if f.errText != "" {
		errLine := "Error: " + f.errText
		if lay.BodyH == 1 {
			body = append(body, f.errStyle.Render(padRightTextWithIcons(errLine, lay.BodyW, ic)))
		} else {
			body = append(body,
				ds.SecondaryText.Render(padRightTextWithIcons(guide, lay.BodyW, ic)),
				f.errStyle.Render(padRightTextWithIcons(errLine, lay.BodyW, ic)),
			)
		}
	} else {
		body = append(body, ds.SecondaryText.Render(padRightTextWithIcons(guide, lay.BodyW, ic)))
	}

	inLine, inCur := f.renderTextInput(f.descInput, lay.InputW)
	return RenderDialog(f.theme, lay, DialogSpec{
		Title:       nlFilterDialogTitle,
		TitleInfo:   "AI",
		InputLine:   inLine,
		InputCursor: inCur,
		BodyLines:   body,
		Hints: []Hint{
			{Key: "enter", Desc: "translate"},
			{Key: "esc", Desc: "cancel"},
		},
		MaxWidth:  nlFilterDialogMaxWidth,
		MaxHeight: nlFilterDialogMaxHeight,
	})
}

func (f NLFilter) renderTranslating() (string, int, int, *tea.Cursor) {
	lay := ComputeDialogLayout(
		f.termW,
		f.termH,
		nlFilterDialogMaxWidth,
		nlFilterDialogMaxHeight,
		2,
		false,
		true,
	)
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}
	lay.ShowScrollbar = false
	lay.BodyW = lay.ContentW

	ds := f.theme.Dialog
	ic := f.theme.Icons
	descLine := "Query: " + sanitizeLine(f.description)
	statusLine := "Translating to TracePipe filter syntax" + ic.Ellipsis
	var body []string
	if lay.BodyH == 1 {
		body = []string{f.warnStyle.Render(padRightTextWithIcons(statusLine, lay.BodyW, ic))}
	} else {
		body = []string{
			ds.PrimaryText.Render(padRightTextWithIcons(descLine, lay.BodyW, ic)),
			f.warnStyle.Render(padRightTextWithIcons(statusLine, lay.BodyW, ic)),
		}
	}

	return RenderDialog(f.theme, lay, DialogSpec{
		Title:     nlFilterDialogTitle,
		TitleInfo: "AI",
		BodyLines: body,
		Hints: []Hint{
			{Key: "esc", Desc: "cancel"},
		},
		MaxWidth:  nlFilterDialogMaxWidth,
		MaxHeight: nlFilterDialogMaxHeight,
	})
}

func (f NLFilter) renderConfirm() (string, int, int, *tea.Cursor) {
	naturalBody := 2
	lay := ComputeDialogLayout(
		f.termW,
		f.termH,
		nlFilterDialogMaxWidth,
		nlFilterDialogMaxHeight,
		naturalBody,
		true,
		true,
	)
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}
	lay.ShowScrollbar = false
	lay.BodyW = lay.ContentW

	ds := f.theme.Dialog
	ic := f.theme.Icons
	fromLine := "From: " + sanitizeLine(f.description)
	var statusRendered string
	if f.errText != "" {
		statusRendered = f.errStyle.Render(padRightTextWithIcons("Invalid: "+f.errText, lay.BodyW, ic))
	} else {
		statusRendered = f.okStyle.Render(padRightTextWithIcons("Valid TracePipe expression (review before applying)", lay.BodyW, ic))
	}

	var body []string
	if lay.BodyH == 1 {
		body = []string{statusRendered}
	} else {
		body = []string{
			ds.SecondaryText.Render(padRightTextWithIcons(fromLine, lay.BodyW, ic)),
			statusRendered,
		}
	}

	inLine, inCur := f.renderTextInput(f.exprInput, lay.InputW)
	return RenderDialog(f.theme, lay, DialogSpec{
		Title:       "Confirm Filter Expression",
		TitleInfo:   "review",
		InputLine:   inLine,
		InputCursor: inCur,
		BodyLines:   body,
		Hints: []Hint{
			{Key: "enter", Desc: "apply"},
			{Key: "tab", Desc: "edit prompt"},
			{Key: "esc", Desc: "cancel"},
		},
		MaxWidth:  nlFilterDialogMaxWidth,
		MaxHeight: nlFilterDialogMaxHeight,
	})
}

func (f NLFilter) renderTextInput(ti textinput.Model, width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := f.theme.Dialog
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, f.theme.Icons)), nil
	}
	ti.SetWidth(width - promptW - 1)
	line := ti.View()
	line = fitLineToSurface(line, width, ds.Surface)
	return line, ti.Cursor()
}
