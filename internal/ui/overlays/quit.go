package overlays

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	quitQuestionText = "Are you sure you want to quit?"
	quitDialogInnerW = 34 // Padding(0, 2) + 30-cell question
	quitDialogMaxW   = 36 // 2 border cells + 34 inner cells
)

// Quit is a standalone Crush-style quit confirmation dialog built on
// TracePipe's shared rounded Primary DialogFrame and theme roles.
//
// It intentionally omits any title bar, diagonal logo stripe, or bottom hint
// chrome, showing only the prompt and the "Yep!" / "Nope" buttons ("Nope"
// selected by default).
type Quit struct {
	termW         int
	termH         int
	theme         theme.Theme
	selectedBtn   lipgloss.Style
	unselectedBtn lipgloss.Style
	selectedYes   bool
}

// NewQuit creates a Quit confirmation dialog styled for light or dark mode.
func NewQuit(isDark bool) Quit {
	return NewQuitWithTheme(theme.Default(isDark))
}

// NewQuitWithTheme creates a Quit confirmation dialog styled with t.
func NewQuitWithTheme(t theme.Theme) Quit {
	q := Quit{}
	q.SetTheme(t)
	return q
}

// SetDark updates the dialog's default light/dark theme.
func (q *Quit) SetDark(isDark bool) {
	q.SetTheme(theme.Default(isDark).WithASCII(q.theme.IsASCII()))
}

// SetTheme updates the dialog's cached theme and button styles.
func (q *Quit) SetTheme(t theme.Theme) {
	q.theme = t
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		q.selectedBtn = plain
		q.unselectedBtn = plain
		return
	}
	p := t.Palette
	q.selectedBtn = lipgloss.NewStyle().
		Foreground(p.OnPrimary).
		Background(p.Primary).
		Bold(true)
	q.unselectedBtn = lipgloss.NewStyle().
		Foreground(p.FgBase).
		Background(p.BgLessVisible)
}

// SetSize updates the host terminal dimensions.
func (q *Quit) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	q.termW = termW
	q.termH = termH
}

// Reset restores the default selection ("Nope").
func (q *Quit) Reset() {
	q.selectedYes = false
}

// SelectedYes reports whether "Yep!" is currently selected (false means "Nope").
func (q Quit) SelectedYes() bool {
	return q.selectedYes
}

// Toggle switches selection between "Yep!" and "Nope".
func (q *Quit) Toggle() {
	q.selectedYes = !q.selectedYes
}

// SelectYes selects the "Yep!" button.
func (q *Quit) SelectYes() {
	q.selectedYes = true
}

// SelectNo selects the "Nope" button.
func (q *Quit) SelectNo() {
	q.selectedYes = false
}

// PlainText renders an unstyled confirmation prompt for zero-size fallback views.
func (q Quit) PlainText() string {
	yep := "  Yep!  "
	nope := "[ Nope ]"
	if q.selectedYes {
		yep = "[ Yep! ]"
		nope = "  Nope  "
	}
	return quitQuestionText + "\n\n" + yep + "    " + nope
}

// Render draws the centered Crush-style quit confirmation box using the shared
// DialogFrame border and explicit theme backgrounds on every cell (unless
// NO_COLOR is active).
func (q Quit) Render() (content string, x, y int) {
	if q.termW <= 0 || q.termH <= 0 {
		return "", 0, 0
	}

	ds := q.theme.Dialog

	// Unbordered tiny-terminal fallback.
	if q.termW < minBorderedDialogW || q.termH < minBorderedDialogH {
		w := q.termW
		h := q.termH
		var rows []string
		switch {
		case h >= 3:
			rows = []string{
				ds.PrimaryText.Render(padRightTextWithIcons(quitQuestionText, w, q.theme.Icons)),
				ds.Surface.Render(strings.Repeat(" ", w)),
				q.renderButtons(w),
			}
		case h == 2:
			rows = []string{
				ds.PrimaryText.Render(padRightTextWithIcons(quitQuestionText, w, q.theme.Icons)),
				q.renderButtons(w),
			}
		default:
			rows = []string{q.renderButtons(w)}
		}
		return strings.Join(rows, "\n"), 0, 0
	}

	boxW := min(quitDialogMaxW, q.termW)
	innerW := boxW - 2
	padX := 0
	switch {
	case innerW >= quitDialogInnerW:
		padX = 2
	case innerW >= 14:
		padX = 1
	}
	contentW := innerW - 2*padX

	// Natural content is 3 lines: question, blank line, buttons.
	// Prefer Padding(1, padX) (outer height 7), shedding vertical padding on very short terminals.
	padY := 0
	if q.termH >= 7 {
		padY = 1
	}

	availContentH := q.termH - 2 - 2*padY
	var rows []string
	switch {
	case availContentH >= 3:
		rows = []string{
			q.renderCenteredPrompt(contentW),
			ds.Surface.Render(strings.Repeat(" ", contentW)),
			q.renderButtons(contentW),
		}
	case availContentH == 2:
		rows = []string{
			q.renderCenteredPrompt(contentW),
			q.renderButtons(contentW),
		}
	default:
		rows = []string{q.renderButtons(contentW)}
	}

	frame := ds.Frame.Padding(padY, padX)
	rendered := frame.Render(strings.Join(rows, "\n"))
	boxH := 2 + 2*padY + len(rows)

	x = (q.termW - boxW) / 2
	y = (q.termH - boxH) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	return rendered, x, y
}

func (q Quit) renderCenteredPrompt(width int) string {
	if width <= 0 {
		return ""
	}
	ds := q.theme.Dialog
	text := truncateTextWithIcons(quitQuestionText, width, q.theme.Icons)
	tw := lipgloss.Width(text)
	if tw >= width {
		return ds.PrimaryText.Render(text)
	}
	left := (width - tw) / 2
	right := width - tw - left
	var b strings.Builder
	if left > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", left)))
	}
	b.WriteString(ds.PrimaryText.Render(text))
	if right > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", right)))
	}
	return b.String()
}

func (q Quit) renderButtons(width int) string {
	if width <= 0 {
		return ""
	}
	ds := q.theme.Dialog
	noColor := q.theme.IsNoColor()

	yepLabel := "   Yep!   "
	nopeLabel := "   Nope   "
	gapW := 4
	if noColor {
		if q.selectedYes {
			yepLabel = "[ Yep! ]"
			nopeLabel = "  Nope  "
		} else {
			yepLabel = "  Yep!  "
			nopeLabel = "[ Nope ]"
		}
	}

	if lipgloss.Width(yepLabel)+gapW+lipgloss.Width(nopeLabel) > width {
		gapW = 2
		if noColor {
			if q.selectedYes {
				yepLabel = "[Yep!]"
				nopeLabel = " Nope "
			} else {
				yepLabel = " Yep! "
				nopeLabel = "[Nope]"
			}
		} else {
			yepLabel = " Yep! "
			nopeLabel = " Nope "
		}
	}
	if lipgloss.Width(yepLabel)+gapW+lipgloss.Width(nopeLabel) > width {
		gapW = 1
		if noColor {
			if q.selectedYes {
				yepLabel = "[Y]"
				nopeLabel = " N "
			} else {
				yepLabel = " Y "
				nopeLabel = "[N]"
			}
		} else {
			yepLabel = "Yep!"
			nopeLabel = "Nope"
		}
	}

	yepStyle := q.unselectedBtn
	nopeStyle := q.unselectedBtn
	if q.selectedYes {
		yepStyle = q.selectedBtn
	} else {
		nopeStyle = q.selectedBtn
	}

	totalW := lipgloss.Width(yepLabel) + gapW + lipgloss.Width(nopeLabel)
	if totalW > width {
		return ds.PrimaryText.Render(padRightTextWithIcons(yepLabel+" "+nopeLabel, width, q.theme.Icons))
	}

	leftPad := (width - totalW) / 2
	rightPad := width - totalW - leftPad

	var b strings.Builder
	if leftPad > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", leftPad)))
	}
	b.WriteString(yepStyle.Render(yepLabel))
	if gapW > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", gapW)))
	}
	b.WriteString(nopeStyle.Render(nopeLabel))
	if rightPad > 0 {
		b.WriteString(ds.Surface.Render(strings.Repeat(" ", rightPad)))
	}
	return b.String()
}
