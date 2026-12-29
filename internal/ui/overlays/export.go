package overlays

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	exportDialogMaxWidth  = DefaultDialogMaxWidth
	exportDialogMaxHeight = 14
	exportPathCharLimit   = 1024

	exportDialogTitle    = "Export JSONL"
	exportInputPrompt    = "> "
	exportInputSuggest   = "path/to/export.jsonl"
	exportExistsHeader   = "File already exists:"
	exportConfirmPrompt  = "Overwrite existing file?"
	exportOverwriteLabel = "Overwrite"
	exportCancelLabel    = "Cancel"
)

// ExportStage tracks whether the export dialog is accepting a destination file
// path or confirming an explicit overwrite of an existing file.
type ExportStage uint8

const (
	// ExportStageInput accepts and validates the destination file path.
	ExportStageInput ExportStage = iota
	// ExportStageConfirmOverwrite asks the user before overwriting an existing file.
	ExportStageConfirmOverwrite
)

// Export is a standalone Crush-style modal dialog for exporting the active
// TracePipe view as JSONL. It never performs filesystem I/O directly; callers
// execute file operations in tea.Cmd and feed status/errors back via methods.
type Export struct {
	termW            int
	termH            int
	theme            theme.Theme
	input            textinput.Model
	stage            ExportStage
	title            string
	titleInfo        string
	summary          string
	errText          string
	exporting        bool
	confirmPath      string
	confirmOverwrite bool

	selectedBtn   lipgloss.Style
	unselectedBtn lipgloss.Style
	errStyle      lipgloss.Style
	warnStyle     lipgloss.Style
}

// NewExport creates an Export dialog styled for light or dark mode.
func NewExport(isDark bool) Export {
	return NewExportWithTheme(theme.Default(isDark))
}

// NewExportWithTheme creates an Export dialog styled with t.
func NewExportWithTheme(t theme.Theme) Export {
	ti := textinput.New()
	ti.Prompt = exportInputPrompt
	ti.Placeholder = exportInputSuggest
	ti.CharLimit = exportPathCharLimit
	ti.SetVirtualCursor(false)

	e := Export{
		input: ti,
	}
	e.SetTheme(t)
	return e
}

// SetDark updates the dialog's default light/dark theme.
func (e *Export) SetDark(isDark bool) {
	e.SetTheme(theme.Default(isDark).WithASCII(e.theme.IsASCII()))
}

// SetTheme updates the dialog's cached theme and styles.
func (e *Export) SetTheme(t theme.Theme) {
	e.theme = t
	e.input.SetStyles(t.Dialog.Input)
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		e.selectedBtn = plain
		e.unselectedBtn = plain
		e.errStyle = plain
		e.warnStyle = plain
		return
	}
	p := t.Palette
	e.selectedBtn = lipgloss.NewStyle().
		Foreground(p.OnPrimary).
		Background(p.Primary).
		Bold(true)
	e.unselectedBtn = t.On(p.FgBase, p.BgLessVisible)
	e.errStyle = t.Chrome.Error
	e.warnStyle = t.On(p.Warning, p.BgBase).Bold(true)
}

// SetSize updates the host terminal dimensions.
func (e *Export) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	e.termW = termW
	e.termH = termH
}

// Open initializes the export dialog in path-input mode prefilled with
// defaultPath, clears prior errors/confirmation state, and focuses the input.
func (e *Export) Open(defaultPath, titleInfo, summary string) tea.Cmd {
	return e.OpenWithTitle(exportDialogTitle, exportInputSuggest, defaultPath, titleInfo, summary)
}

// OpenWithTitle initializes the export dialog with a custom title and input
// placeholder (for example, Markdown incident report export) while preserving
// identical overwrite-confirmation and validation behavior.
func (e *Export) OpenWithTitle(title, placeholder, defaultPath, titleInfo, summary string) tea.Cmd {
	e.stage = ExportStageInput
	e.title = sanitizeLine(title)
	if e.title == "" {
		e.title = exportDialogTitle
	}
	if ph := sanitizeLine(placeholder); ph != "" {
		e.input.Placeholder = ph
	} else {
		e.input.Placeholder = exportInputSuggest
	}
	e.titleInfo = sanitizeLine(titleInfo)
	e.summary = sanitizeLine(summary)
	e.errText = ""
	e.exporting = false
	e.confirmPath = ""
	e.confirmOverwrite = false
	e.input.SetValue(sanitizeLine(defaultPath))
	e.input.CursorEnd()
	return e.input.Focus()
}

func (e Export) dialogTitle() string {
	if e.title != "" {
		return e.title
	}
	return exportDialogTitle
}

// Close blurs the text input and clears transient in-flight state.
func (e *Export) Close() {
	e.input.Blur()
	e.exporting = false
}

// Focus focuses the path text input.
func (e *Export) Focus() tea.Cmd {
	return e.input.Focus()
}

// UpdateInput forwards a Bubble Tea message (key press or paste) to the path
// text input while in ExportStageInput and not currently exporting.
func (e *Export) UpdateInput(msg tea.Msg) tea.Cmd {
	if e.stage != ExportStageInput || e.exporting {
		return nil
	}
	prev := e.input.Value()
	var cmd tea.Cmd
	e.input, cmd = e.input.Update(msg)
	if e.input.Value() != prev {
		e.errText = ""
	}
	return cmd
}

// Path returns the trimmed user-entered destination path.
func (e Export) Path() string {
	return strings.TrimSpace(e.input.Value())
}

// Stage returns the current dialog stage.
func (e Export) Stage() ExportStage {
	return e.stage
}

// Exporting reports whether an async export command is currently running.
func (e Export) Exporting() bool {
	return e.exporting
}

// SetExporting marks whether an async export command is currently in flight.
func (e *Export) SetExporting(v bool) {
	e.exporting = v
	if v {
		e.errText = ""
		e.input.Blur()
	}
}

// ErrText returns the sanitized inline error message, if any.
func (e Export) ErrText() string {
	return e.errText
}

// SetError returns the dialog to ExportStageInput, records a sanitized inline
// error, clears in-flight state, and refocuses the path input so the user can
// edit the destination or cancel.
func (e *Export) SetError(msg string) tea.Cmd {
	e.stage = ExportStageInput
	e.exporting = false
	e.confirmPath = ""
	e.confirmOverwrite = false
	e.errText = sanitizeLine(msg)
	return e.input.Focus()
}

// EnterOverwriteConfirm switches the dialog to explicit overwrite confirmation
// for path with Cancel selected by default.
func (e *Export) EnterOverwriteConfirm(path string) {
	e.stage = ExportStageConfirmOverwrite
	e.exporting = false
	e.errText = ""
	e.confirmPath = path
	e.confirmOverwrite = false
	e.input.Blur()
}

// CancelOverwrite returns from overwrite confirmation back to path input so
// the user can adjust the filename without losing their typed path.
func (e *Export) CancelOverwrite() tea.Cmd {
	e.stage = ExportStageInput
	e.exporting = false
	e.confirmPath = ""
	e.confirmOverwrite = false
	return e.input.Focus()
}

// ConfirmPath returns the exact destination path awaiting overwrite
// confirmation.
func (e Export) ConfirmPath() string {
	return e.confirmPath
}

// SelectedOverwrite reports whether "Overwrite" is currently selected (false
// means "Cancel").
func (e Export) SelectedOverwrite() bool {
	return e.confirmOverwrite
}

// ToggleConfirm switches selection between "Overwrite" and "Cancel".
func (e *Export) ToggleConfirm() {
	e.confirmOverwrite = !e.confirmOverwrite
}

// SelectOverwrite highlights the "Overwrite" button.
func (e *Export) SelectOverwrite() {
	e.confirmOverwrite = true
}

// SelectCancel highlights the "Cancel" button.
func (e *Export) SelectCancel() {
	e.confirmOverwrite = false
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (e Export) PlainText() string {
	var b strings.Builder
	b.WriteString(e.dialogTitle())
	if e.titleInfo != "" {
		fmt.Fprintf(&b, " (%s)", e.titleInfo)
	}
	b.WriteByte('\n')

	if e.stage == ExportStageConfirmOverwrite {
		b.WriteString(exportExistsHeader + " " + sanitizeLine(e.confirmPath) + "\n")
		b.WriteString(exportConfirmPrompt + "\n\n")
		ow := "  " + exportOverwriteLabel + "  "
		cn := "[ " + exportCancelLabel + " ]"
		if e.confirmOverwrite {
			ow = "[ " + exportOverwriteLabel + " ]"
			cn = "  " + exportCancelLabel + "  "
		}
		b.WriteString(ow + "    " + cn + "\n")
		return b.String()
	}

	fmt.Fprintf(&b, "%s%s\n", exportInputPrompt, sanitizeLine(e.input.Value()))
	if e.summary != "" {
		b.WriteString(e.summary + "\n")
	}
	if e.exporting {
		b.WriteString("Exporting" + e.theme.Icons.Ellipsis + "\n")
	} else if e.errText != "" {
		b.WriteString("Error: " + e.errText + "\n")
	}
	ic := e.theme.Icons
	b.WriteString("\nenter export" + ic.Sep + "esc cancel")
	return b.String()
}

// Render draws the centered export modal dialog and returns its styled content,
// top-left (x, y) placement, and translated terminal cursor. Every cell carries
// an explicit theme background (unless NO_COLOR is active).
func (e Export) Render() (content string, x, y int, cursor *tea.Cursor) {
	if e.termW <= 0 || e.termH <= 0 {
		return "", 0, 0, nil
	}

	if e.stage == ExportStageConfirmOverwrite {
		return e.renderOverwriteConfirm()
	}
	return e.renderPathInput()
}

func (e Export) renderPathInput() (string, int, int, *tea.Cursor) {
	naturalBody := 1
	if e.exporting || e.errText != "" {
		naturalBody = 2
	}

	lay := ComputeDialogLayout(
		e.termW,
		e.termH,
		exportDialogMaxWidth,
		exportDialogMaxHeight,
		naturalBody,
		true,
		true,
	)
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}
	// Export dialogs compact their body lines to fit BodyH and never scroll.
	lay.ShowScrollbar = false
	lay.BodyW = lay.ContentW

	ds := e.theme.Dialog
	body := make([]string, 0, lay.BodyH)
	if e.exporting {
		status := "Exporting" + e.theme.Icons.Ellipsis
		if lay.BodyH == 1 {
			body = append(body, e.warnStyle.Render(padRightTextWithIcons(status, lay.BodyW, e.theme.Icons)))
		} else {
			body = append(body,
				ds.SecondaryText.Render(padRightTextWithIcons(e.summary, lay.BodyW, e.theme.Icons)),
				e.warnStyle.Render(padRightTextWithIcons(status, lay.BodyW, e.theme.Icons)),
			)
		}
	} else if e.errText != "" {
		errLine := "Error: " + e.errText
		if lay.BodyH == 1 {
			body = append(body, e.errStyle.Render(padRightTextWithIcons(errLine, lay.BodyW, e.theme.Icons)))
		} else {
			body = append(body,
				ds.SecondaryText.Render(padRightTextWithIcons(e.summary, lay.BodyW, e.theme.Icons)),
				e.errStyle.Render(padRightTextWithIcons(errLine, lay.BodyW, e.theme.Icons)),
			)
		}
	} else {
		body = append(body, ds.SecondaryText.Render(padRightTextWithIcons(e.summary, lay.BodyW, e.theme.Icons)))
	}

	inputLine, inCur := e.renderInputLine(lay.InputW)
	if e.exporting {
		inCur = nil
	}

	hints := []Hint{
		{Key: "enter", Desc: "export"},
		{Key: "esc", Desc: "cancel"},
	}
	if e.exporting {
		hints = []Hint{
			{Key: "esc", Desc: "cancel"},
		}
	}

	return RenderDialog(e.theme, lay, DialogSpec{
		Title:       e.dialogTitle(),
		TitleInfo:   e.titleInfo,
		InputLine:   inputLine,
		InputCursor: inCur,
		BodyLines:   body,
		Hints:       hints,
		MaxWidth:    exportDialogMaxWidth,
		MaxHeight:   exportDialogMaxHeight,
	})
}

func (e Export) renderOverwriteConfirm() (string, int, int, *tea.Cursor) {
	naturalBody := 5
	lay := ComputeDialogLayout(
		e.termW,
		e.termH,
		exportDialogMaxWidth,
		exportDialogMaxHeight,
		naturalBody,
		false,
		true,
	)
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}
	// Export dialogs compact their body lines to fit BodyH and never scroll.
	lay.ShowScrollbar = false
	lay.BodyW = lay.ContentW

	ds := e.theme.Dialog
	w := lay.BodyW
	ic := e.theme.Icons

	warnLine := e.warnStyle.Render(padRightTextWithIcons(exportExistsHeader, w, ic))
	pathLine := ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(e.confirmPath), w, ic))
	promptLine := ds.SecondaryText.Render(padRightTextWithIcons(exportConfirmPrompt, w, ic))
	blankLine := ds.Surface.Render(strings.Repeat(" ", w))
	btnLine := e.renderConfirmButtons(w)

	var body []string
	switch {
	case lay.BodyH >= 5:
		body = []string{warnLine, pathLine, promptLine, blankLine, btnLine}
	case lay.BodyH == 4:
		body = []string{warnLine, pathLine, promptLine, btnLine}
	case lay.BodyH == 3:
		body = []string{warnLine, pathLine, btnLine}
	case lay.BodyH == 2:
		body = []string{pathLine, btnLine}
	default:
		body = []string{btnLine}
	}

	hints := []Hint{
		{Key: ic.ArrowLeft + "/" + ic.ArrowRight + "/tab", Desc: "switch"},
		{Key: "enter", Desc: "select"},
		{Key: "y/n", Desc: "confirm"},
		{Key: "esc", Desc: "back"},
	}

	return RenderDialog(e.theme, lay, DialogSpec{
		Title:     e.dialogTitle(),
		TitleInfo: e.titleInfo,
		BodyLines: body,
		Hints:     hints,
		MaxWidth:  exportDialogMaxWidth,
		MaxHeight: exportDialogMaxHeight,
	})
}

func (e Export) renderInputLine(width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := e.theme.Dialog
	ti := e.input
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, e.theme.Icons)), nil
	}

	ti.SetWidth(width - promptW - 1)
	line := ti.View()
	line = fitLineToSurface(line, width, ds.Surface)
	return line, ti.Cursor()
}

func (e Export) renderConfirmButtons(width int) string {
	if width <= 0 {
		return ""
	}
	ds := e.theme.Dialog
	noColor := e.theme.IsNoColor()

	owLabel := "  " + exportOverwriteLabel + "  "
	cnLabel := "   " + exportCancelLabel + "   "
	gapW := 4
	if noColor {
		if e.confirmOverwrite {
			owLabel = "[ " + exportOverwriteLabel + " ]"
			cnLabel = "  " + exportCancelLabel + "  "
		} else {
			owLabel = "  " + exportOverwriteLabel + "  "
			cnLabel = "[ " + exportCancelLabel + " ]"
		}
	}

	if lipgloss.Width(owLabel)+gapW+lipgloss.Width(cnLabel) > width {
		gapW = 2
		if noColor {
			if e.confirmOverwrite {
				owLabel = "[" + exportOverwriteLabel + "]"
				cnLabel = " " + exportCancelLabel + " "
			} else {
				owLabel = " " + exportOverwriteLabel + " "
				cnLabel = "[" + exportCancelLabel + "]"
			}
		} else {
			owLabel = " " + exportOverwriteLabel + " "
			cnLabel = " " + exportCancelLabel + " "
		}
	}
	if lipgloss.Width(owLabel)+gapW+lipgloss.Width(cnLabel) > width {
		gapW = 1
		if noColor {
			if e.confirmOverwrite {
				owLabel = "[Y]"
				cnLabel = " N "
			} else {
				owLabel = " Y "
				cnLabel = "[N]"
			}
		} else {
			owLabel = "Yes"
			cnLabel = "No"
		}
	}

	owStyle := e.unselectedBtn
	cnStyle := e.unselectedBtn
	if e.confirmOverwrite {
		owStyle = e.selectedBtn
	} else {
		cnStyle = e.selectedBtn
	}

	totalW := lipgloss.Width(owLabel) + gapW + lipgloss.Width(cnLabel)
	if totalW > width {
		return ds.PrimaryText.Render(padRightTextWithIcons(owLabel+" "+cnLabel, width, e.theme.Icons))
	}

	leftPad := (width - totalW) / 2
	rightPad := width - totalW - leftPad

	var b strings.Builder
	if leftPad > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", leftPad)))
	}
	b.WriteString(owStyle.Render(owLabel))
	if gapW > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", gapW)))
	}
	b.WriteString(cnStyle.Render(cnLabel))
	if rightPad > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", rightPad)))
	}
	return b.String()
}
