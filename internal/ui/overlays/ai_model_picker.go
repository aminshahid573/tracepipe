package overlays

import (
	"fmt"
	"os"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ai"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	aiModelPickerMaxWidth  = 70
	aiModelPickerMaxHeight = 22
	aiModelPickerTitle     = "Switch Model"
	aiModelChooseTitle     = "Choose a Provider & Model"
)

// AIModelChoice represents a confirmed provider+model choice from AIModelPicker.
type AIModelChoice struct {
	Provider   ai.ProviderID
	Model      string
	NeedsSetup bool
	EditConfig bool
}

// AIModelPicker is a Crush-faithful unified provider and model picker modeled
// on Crush's dialog/models.go: a single filter input above models grouped by
// provider with right-aligned "✓ Configured" / "✓ Local" section badges.
type AIModelPicker struct {
	termW int
	termH int
	theme theme.Theme

	providers       []ai.ProviderSpec
	currentCfg      ai.Config
	currentProvider ai.ProviderID
	currentModel    string
	isOnboarding    bool

	cursor int
	offset int
	input  textinput.Model
	getenv func(string) string

	checkStyle      lipgloss.Style
	configuredStyle lipgloss.Style
}

// NewAIModelPickerWithTheme creates an AIModelPicker styled with t.
func NewAIModelPickerWithTheme(t theme.Theme) AIModelPicker {
	ti := textinput.New()
	ti.Prompt = "> "
	ti.Placeholder = "Find your fave"
	ti.CharLimit = 128
	ti.SetVirtualCursor(false)

	p := AIModelPicker{
		providers: ai.SupportedProviders(),
		input:     ti,
		getenv:    os.Getenv,
	}
	p.SetTheme(t)
	return p
}

// SetGetenv overrides environment lookups for checking which cloud providers
// already have credentials exported.
func (p *AIModelPicker) SetGetenv(fn func(string) string) {
	if fn != nil {
		p.getenv = fn
	}
}

// SetTheme updates the picker's cached theme and input styles.
func (p *AIModelPicker) SetTheme(t theme.Theme) {
	p.theme = t
	p.input.SetStyles(t.Dialog.PaletteInput)
	if t.IsNoColor() {
		plain := lipgloss.NewStyle()
		p.checkStyle = plain
		p.configuredStyle = plain
		return
	}
	p.checkStyle = t.On(t.Palette.Success, t.Palette.BgBase).Bold(true)
	p.configuredStyle = t.On(t.Palette.FgMostSubtle, t.Palette.BgBase)
}

// SetSize updates the host terminal dimensions.
func (p *AIModelPicker) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	p.termW = termW
	p.termH = termH
	p.ensureVisible()
}

// Open initializes the picker with all supported providers, pre-selecting the
// currently active provider/model if configured.
func (p *AIModelPicker) Open(cfg ai.Config) tea.Cmd {
	p.currentCfg = cfg
	p.currentProvider, _ = cfg.EffectiveProvider()
	p.currentModel = strings.TrimSpace(cfg.EffectiveModel())
	p.isOnboarding = !cfg.IsConfigured(p.getenv)
	p.input.SetValue("")
	p.offset = 0

	rows := p.visibleRows()
	p.cursor = 0
	for i, r := range rows {
		if r.provider == p.currentProvider && r.model == p.currentModel {
			p.cursor = i
			break
		}
	}
	p.ensureVisible()
	return p.input.Focus()
}

// Close blurs the filter input.
func (p *AIModelPicker) Close() {
	p.input.Blur()
}

func (p AIModelPicker) providerIsConfigured(spec ai.ProviderSpec) bool {
	if spec.DefaultLocal {
		return true
	}
	cfg := ai.Config{
		Provider: spec.ID,
		Model:    spec.DefaultModel,
	}
	if spec.ID == p.currentProvider {
		cfg.APIKeyEnv = p.currentCfg.APIKeyEnv
		cfg.BaseURL = p.currentCfg.BaseURL
	}
	return cfg.IsConfigured(p.getenv)
}

type modelPickerRow struct {
	provider   ai.ProviderID
	provSpec   ai.ProviderSpec
	model      string
	label      string
	info       string
	configured bool
	local      bool
	custom     bool
}

func (p AIModelPicker) visibleRows() []modelPickerRow {
	query := strings.TrimSpace(p.input.Value())
	lowerQ := strings.ToLower(query)

	rows := make([]modelPickerRow, 0, 20)
	exactModelMatch := false

	for _, spec := range p.providers {
		configured := p.providerIsConfigured(spec)

		// Collect models for this provider (include current custom model first if active).
		models := make([]string, 0, len(spec.SuggestedModels)+1)
		seen := make(map[string]struct{}, len(spec.SuggestedModels)+1)
		if spec.ID == p.currentProvider && p.currentModel != "" {
			models = append(models, p.currentModel)
			seen[p.currentModel] = struct{}{}
		}
		for _, m := range spec.SuggestedModels {
			if _, dup := seen[m]; !dup && m != "" {
				models = append(models, m)
				seen[m] = struct{}{}
			}
		}

		provMatches := lowerQ == "" ||
			strings.Contains(strings.ToLower(spec.DisplayName), lowerQ) ||
			strings.Contains(strings.ToLower(string(spec.ID)), lowerQ)

		for _, m := range models {
			if lowerQ != "" && !provMatches && !strings.Contains(strings.ToLower(m), lowerQ) {
				continue
			}
			if strings.EqualFold(m, query) {
				exactModelMatch = true
			}
			info := ""
			if spec.ID == p.currentProvider && m == p.currentModel {
				if p.theme.IsASCII() {
					info = "* active"
				} else {
					info = "✓ active"
				}
			}
			rows = append(rows, modelPickerRow{
				provider:   spec.ID,
				provSpec:   spec,
				model:      m,
				label:      m,
				info:       info,
				configured: configured,
				local:      spec.DefaultLocal,
			})
		}
	}

	// Allow typing any custom model ID directly.
	if query != "" && !exactModelMatch {
		clean := ingest.StripControl(query)
		if clean != "" {
			targetSpec := p.providers[0]
			if p.currentProvider != "" {
				if sp, ok := ai.LookupProvider(string(p.currentProvider)); ok {
					targetSpec = sp
				}
			}
			rows = append(rows, modelPickerRow{
				provider:   targetSpec.ID,
				provSpec:   targetSpec,
				model:      clean,
				label:      fmt.Sprintf("Use custom model %q", clean),
				info:       targetSpec.DisplayName,
				configured: p.providerIsConfigured(targetSpec),
				local:      targetSpec.DefaultLocal,
				custom:     true,
			})
		}
	}

	return rows
}

// Cursor returns the currently highlighted model index.
func (p AIModelPicker) Cursor() int { return p.cursor }

// Offset returns the current top visible body line offset.
func (p AIModelPicker) Offset() int { return p.offset }

func (p AIModelPicker) visualGeometry(rows []modelPickerRow) (totalLines, cursorLine, headerLine int) {
	var lastProv ai.ProviderID
	hasLastProv := false
	line := 0
	for i, r := range rows {
		hdr := line
		if r.custom {
			if line > 0 {
				line++ // blank spacer
			}
			hdr = line
			line++ // "Custom" section header
		} else if !hasLastProv || r.provider != lastProv {
			if hasLastProv {
				line++ // blank spacer
			}
			hdr = line
			line++ // provider section header
			lastProv = r.provider
			hasLastProv = true
		} else {
			hdr = line
		}
		if i == p.cursor {
			cursorLine = line
			headerLine = hdr
		}
		line++
	}
	return line, cursorLine, headerLine
}

func (p *AIModelPicker) ensureVisible() {
	rows := p.visibleRows()
	if len(rows) == 0 {
		p.cursor = 0
		p.offset = 0
		return
	}
	if p.cursor < 0 {
		p.cursor = 0
	}
	if p.cursor >= len(rows) {
		p.cursor = len(rows) - 1
	}

	totalLines, cursorLine, headerLine := p.visualGeometry(rows)
	if p.termW <= 0 || p.termH <= 0 {
		p.offset = 0
		return
	}
	lay := ComputeFixedDialogLayout(p.termW, p.termH, aiModelPickerMaxWidth, aiModelPickerMaxHeight, max(totalLines, 4), true, true)
	bodyH := lay.BodyH
	if bodyH <= 0 || totalLines <= bodyH {
		p.offset = 0
		return
	}

	// Only adjust p.offset when the selected item (or its immediately attached
	// section header on upward navigation) leaves the visible window so the
	// viewport stays completely steady while moving inside it.
	if headerLine < p.offset {
		p.offset = headerLine
	}
	if cursorLine < p.offset {
		p.offset = cursorLine
	}
	if cursorLine >= p.offset+bodyH {
		p.offset = cursorLine - bodyH + 1
	}

	maxOff := totalLines - bodyH
	if p.offset > maxOff {
		p.offset = maxOff
	}
	if p.offset < 0 {
		p.offset = 0
	}
}

// MoveUp moves selection upward across all provider groups.
func (p *AIModelPicker) MoveUp() {
	rows := p.visibleRows()
	if len(rows) == 0 {
		return
	}
	if p.cursor <= 0 {
		p.cursor = len(rows) - 1
	} else {
		p.cursor--
	}
	p.ensureVisible()
}

// MoveDown moves selection downward across all provider groups.
func (p *AIModelPicker) MoveDown() {
	rows := p.visibleRows()
	if len(rows) == 0 {
		return
	}
	if p.cursor >= len(rows)-1 {
		p.cursor = 0
	} else {
		p.cursor++
	}
	p.ensureVisible()
}

// PageUp moves selection up by one page.
func (p *AIModelPicker) PageUp() {
	rows := p.visibleRows()
	if len(rows) == 0 {
		return
	}
	step := 5
	p.cursor -= step
	if p.cursor < 0 {
		p.cursor = 0
	}
	p.ensureVisible()
}

// PageDown moves selection down by one page.
func (p *AIModelPicker) PageDown() {
	rows := p.visibleRows()
	if len(rows) == 0 {
		return
	}
	step := 5
	p.cursor += step
	if p.cursor >= len(rows) {
		p.cursor = len(rows) - 1
	}
	p.ensureVisible()
}

// UpdateInput updates the model/provider filter input.
func (p *AIModelPicker) UpdateInput(msg tea.Msg) tea.Cmd {
	prev := p.input.Value()
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	if p.input.Value() != prev {
		p.cursor = 0
		p.offset = 0
		p.ensureVisible()
	}
	return cmd
}

// Confirm returns the currently highlighted model choice.
func (p AIModelPicker) Confirm(editConfig bool) (AIModelChoice, bool) {
	rows := p.visibleRows()
	if len(rows) == 0 {
		return AIModelChoice{}, false
	}
	idx := p.cursor
	if idx < 0 || idx >= len(rows) {
		idx = 0
	}
	r := rows[idx]
	return AIModelChoice{
		Provider:   r.provider,
		Model:      r.model,
		NeedsSetup: !r.configured && !r.local,
		EditConfig: editConfig,
	}, true
}

// renderProviderSection renders Crush's exact ModelGroup section header:
// ` OpenAI ─────────────────────── ✓ Configured` (or `✓ Local`).
func (p AIModelPicker) renderProviderSection(spec ai.ProviderSpec, configured bool, width int) string {
	ds := p.theme.Dialog
	ruleGlyph := p.theme.Icons.SectionRule
	if ruleGlyph == "" {
		ruleGlyph = "-"
	}

	title := " " + spec.DisplayName + " "
	var rightBadge string
	var rightW int
	if spec.DefaultLocal {
		icon := "✓"
		if p.theme.IsASCII() {
			icon = "*"
		}
		rightBadge = p.checkStyle.Render(icon) + ds.Surface.Render(" ") + p.configuredStyle.Render("Local")
		rightW = lipgloss.Width(icon) + 1 + len("Local")
	} else if configured {
		icon := "✓"
		if p.theme.IsASCII() {
			icon = "*"
		}
		rightBadge = p.checkStyle.Render(icon) + ds.Surface.Render(" ") + p.configuredStyle.Render("Configured")
		rightW = lipgloss.Width(icon) + 1 + len("Configured")
	}

	avail := width - 1 // leave 1-col right breathing margin matching Crush
	if avail < 6 {
		avail = width
	}
	titleW := lipgloss.Width(title)
	if rightW > 0 && titleW+rightW+3 > avail {
		rightBadge = ""
		rightW = 0
	}
	if rightW == 0 && titleW >= avail {
		title = " " + p.theme.Icons.Truncate(spec.DisplayName, max(avail-2, 1)) + " "
		titleW = lipgloss.Width(title)
	}

	var b strings.Builder
	b.WriteString(ds.SectionTitle.Render(title))
	ruleCount := avail - titleW
	if rightW > 0 {
		ruleCount = avail - titleW - rightW - 1
	}
	if ruleCount > 0 {
		b.WriteString(ds.SectionRule.Render(strings.Repeat(ruleGlyph, ruleCount)))
	}
	if rightW > 0 {
		b.WriteString(ds.Surface.Render(" "))
		b.WriteString(rightBadge)
	}
	return padSetupLine(b.String(), width, ds.Surface)
}

// Render renders the centered Crush-style grouped provider+model picker.
func (p AIModelPicker) Render() (string, int, int, *tea.Cursor) {
	if p.termW <= 0 || p.termH <= 0 {
		return "", 0, 0, nil
	}
	rows := p.visibleRows()

	// Build visual lines grouped by provider (section headers + model rows + spacers).
	ds := p.theme.Dialog
	ic := p.theme.Icons

	totalLines, _, _ := p.visualGeometry(rows)
	lay := ComputeFixedDialogLayout(p.termW, p.termH, aiModelPickerMaxWidth, aiModelPickerMaxHeight, max(totalLines, 4), true, true)
	if lay.BodyW <= 0 || lay.BodyH <= 0 {
		return "", 0, 0, nil
	}

	blank := ds.Surface.Render(strings.Repeat(" ", lay.BodyW))
	cursor := p.cursor
	if cursor >= len(rows) {
		cursor = len(rows) - 1
	}
	if cursor < 0 {
		cursor = 0
	}

	ti := p.input
	promptW := lipgloss.Width(ti.Prompt)
	var inputLine string
	var inputCur *tea.Cursor
	if lay.InputW > promptW+1 {
		ti.SetWidth(lay.InputW - promptW - 1)
		inputLine = padSetupLine(ti.View(), lay.InputW, ds.Surface)
		inputCur = ti.Cursor()
	} else {
		inputLine = padSetupLine(ds.PrimaryText.Render(ic.Truncate(ti.Prompt+ti.Value(), lay.InputW)), lay.InputW, ds.Surface)
	}

	allLines := make([]string, 0, totalLines)
	var lastProv ai.ProviderID
	hasLastProv := false
	for i, r := range rows {
		if r.custom {
			if len(allLines) > 0 {
				allLines = append(allLines, blank)
			}
			allLines = append(allLines, RenderSectionRule(p.theme, "Custom", lay.BodyW))
		} else if !hasLastProv || r.provider != lastProv {
			if hasLastProv {
				allLines = append(allLines, blank)
			}
			allLines = append(allLines, p.renderProviderSection(r.provSpec, r.configured, lay.BodyW))
			lastProv = r.provider
			hasLastProv = true
		}

		allLines = append(allLines, renderPreferenceRow(p.theme, ListItem{
			Label: r.label,
			Info:  r.info,
		}, i == cursor, lay.BodyW))
	}

	if len(allLines) == 0 {
		allLines = append(allLines, padSetupLine(ds.MutedText.Render(" No matching models."), lay.BodyW, ds.Surface))
	}

	offset := p.offset
	if maxOff := max(len(allLines)-lay.BodyH, 0); offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	end := offset + lay.BodyH
	if end > len(allLines) {
		end = len(allLines)
	}
	bodyLines := make([]string, 0, lay.BodyH)
	for i := offset; i < end; i++ {
		bodyLines = append(bodyLines, allLines[i])
	}
	for len(bodyLines) < lay.BodyH {
		bodyLines = append(bodyLines, blank)
	}

	title := aiModelPickerTitle
	titleInfo := ""
	if p.isOnboarding {
		title = aiModelChooseTitle
		titleInfo = "BYOK / Local"
	} else if p.currentProvider != "" && p.currentModel != "" {
		titleInfo = string(p.currentProvider) + "/" + p.currentModel
	}

	hints := []Hint{
		{Key: "enter", Desc: "confirm"},
		{Key: "esc", Desc: "close"},
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "choose"},
		{Key: "ctrl+e", Desc: "config"},
	}

	return RenderDialog(p.theme, lay, DialogSpec{
		Title:        title,
		TitleInfo:    titleInfo,
		InputLine:    inputLine,
		InputCursor:  inputCur,
		BodyLines:    bodyLines,
		ScrollTotal:  len(allLines),
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     aiModelPickerMaxWidth,
		MaxHeight:    aiModelPickerMaxHeight,
	})
}

// PlainText returns a compact fallback representation before WindowSizeMsg.
func (p AIModelPicker) PlainText() string {
	var b strings.Builder
	b.WriteString(aiModelPickerTitle + "\n")
	for i, r := range p.visibleRows() {
		mark := " "
		if i == p.cursor {
			mark = ">"
		}
		fmt.Fprintf(&b, "%s %s (%s)\n", mark, r.label, r.provSpec.DisplayName)
	}
	return b.String()
}
