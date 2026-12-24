package overlays

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	servicePickerMaxWidth  = 56
	servicePickerMaxHeight = 20
	servicePickerCharLimit = 128

	allServicesLabel    = "All services"
	defaultNoServices   = "No services found in live buffer."
	serviceInputPrompt  = "> "
	serviceInputSuggest = "Type to filter services..."
)

// ServiceOption describes one selectable service entry in ServicePicker.
type ServiceOption struct {
	Name       string
	Count      int
	ErrorCount int
}

type pickerRow struct {
	isAll      bool
	name       string
	cleanName  string
	lowerName  string
	count      int
	errorCount int
}

// ServicePicker is a standalone, filterable modal dialog for selecting one or
// more services. It builds directly on TracePipe's shared dialog chrome
// (ComputeDialogLayout, RenderDialog) and list renderer (RenderList).
//
// Enter / Confirm semantics:
//  1. Highlighted row is "All services": always clears the service filter
//     (returns nil, true), even if individual services were toggled earlier.
//  2. No matching rows are visible:
//     - If the user toggled at least one service (dirty == true), applies the
//     current checked set (which clears the filter if empty) and returns true.
//     - Otherwise returns (nil, false) so the dialog stays open to refine input.
//  3. Highlighted row is a service and no toggles occurred (dirty == false):
//     single-select fast path — immediately isolates the highlighted service.
//  4. Highlighted row is a service and toggles occurred (dirty == true):
//     multi-select path — applies the checked set; unchecking the last checked
//     service yields (nil, true), clearing the service filter.
type ServicePicker struct {
	termW    int
	termH    int
	theme    theme.Theme
	input    textinput.Model
	allOpts  []ServiceOption
	checked  map[string]bool
	dirty    bool
	visible  []pickerRow
	cursor   int
	offset   int
	emptyMsg string
}

// NewServicePicker creates a ServicePicker styled for light or dark mode.
func NewServicePicker(isDark bool) ServicePicker {
	return NewServicePickerWithTheme(theme.Default(isDark))
}

// NewServicePickerWithTheme creates a ServicePicker styled with t.
func NewServicePickerWithTheme(t theme.Theme) ServicePicker {
	ti := textinput.New()
	ti.Prompt = serviceInputPrompt
	ti.Placeholder = serviceInputSuggest
	ti.CharLimit = servicePickerCharLimit
	ti.SetVirtualCursor(false)

	sp := ServicePicker{
		input:    ti,
		checked:  make(map[string]bool),
		emptyMsg: defaultNoServices,
	}
	sp.SetTheme(t)
	return sp
}

// SetDark updates the picker's light/dark theme.
func (sp *ServicePicker) SetDark(isDark bool) {
	sp.SetTheme(theme.Default(isDark).WithASCII(sp.theme.IsASCII()))
}

// SetTheme updates the picker's cached theme and input styles.
func (sp *ServicePicker) SetTheme(t theme.Theme) {
	sp.theme = t
	sp.input.SetStyles(t.Dialog.Input)
}

// SetSize updates the host terminal dimensions and clamps the scroll window.
func (sp *ServicePicker) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	sp.termW = termW
	sp.termH = termH
	sp.ensureVisible()
}

// Open initializes the picker with the available service options and currently
// active service filter names, resets the filter query, and focuses the input.
// Any active service that is no longer present in options (for example,
// evicted from the ring buffer) is still included with Count 0 so the user can
// see and clear it.
func (sp *ServicePicker) Open(options []ServiceOption, active []string, emptyMsg string) tea.Cmd {
	if emptyMsg == "" {
		emptyMsg = defaultNoServices
	}
	sp.emptyMsg = sanitizeLine(emptyMsg)
	sp.checked = make(map[string]bool, len(active))
	for _, name := range active {
		if name != "" {
			sp.checked[name] = true
		}
	}
	sp.dirty = false
	sp.input.SetValue("")
	sp.input.CursorEnd()
	cmd := sp.input.Focus()

	sp.allOpts = mergeServiceOptions(options, sp.checked, active)
	sp.rebuildVisible(false, "")

	// Place cursor on the sole active service when single-filtered, otherwise
	// start at row 0 ("All services").
	sp.cursor = 0
	sp.offset = 0
	if len(sp.checked) == 1 {
		for target := range sp.checked {
			for i, r := range sp.visible {
				if !r.isAll && r.name == target {
					sp.cursor = i
					break
				}
			}
		}
	}
	sp.ensureVisible()
	return cmd
}

// Refresh updates the available service options and counts while preserving
// the current filter query, checked services, dirty flag, and highlighted row.
func (sp *ServicePicker) Refresh(options []ServiceOption, active []string) {
	hadSel, selIsAll, selName := sp.currentSelectionIdentity()
	sp.allOpts = mergeServiceOptions(options, sp.checked, active)
	if hadSel {
		sp.rebuildVisible(selIsAll, selName)
	} else {
		sp.rebuildVisible(false, "")
	}
	sp.ensureVisible()
}

// Close blurs the filter text input.
func (sp *ServicePicker) Close() {
	sp.input.Blur()
}

// UpdateInput forwards a Bubble Tea message (key press or paste) to the filter
// text input and refilters the visible service rows when the query changes.
func (sp *ServicePicker) UpdateInput(msg tea.Msg) tea.Cmd {
	prev := sp.input.Value()
	hadSel, selIsAll, selName := sp.currentSelectionIdentity()

	var cmd tea.Cmd
	sp.input, cmd = sp.input.Update(msg)

	if sp.input.Value() != prev {
		if hadSel {
			sp.rebuildVisible(selIsAll, selName)
		} else {
			sp.rebuildVisible(false, "")
		}
		sp.ensureVisible()
	}
	return cmd
}

// MoveUp moves the selection up by n rows and reports whether it moved.
func (sp *ServicePicker) MoveUp(n int) bool {
	if n <= 0 || len(sp.visible) == 0 || sp.cursor <= 0 {
		return false
	}
	prev := sp.cursor
	sp.cursor -= n
	if sp.cursor < 0 {
		sp.cursor = 0
	}
	sp.ensureVisible()
	return sp.cursor != prev
}

// MoveDown moves the selection down by n rows and reports whether it moved.
func (sp *ServicePicker) MoveDown(n int) bool {
	if n <= 0 || len(sp.visible) == 0 || sp.cursor >= len(sp.visible)-1 {
		return false
	}
	prev := sp.cursor
	sp.cursor += n
	if sp.cursor >= len(sp.visible) {
		sp.cursor = len(sp.visible) - 1
	}
	sp.ensureVisible()
	return sp.cursor != prev
}

// PageUp moves up by one visible body page (at least 1 row).
func (sp *ServicePicker) PageUp() bool {
	step := sp.bodyHeight()
	if step < 1 {
		step = 1
	}
	return sp.MoveUp(step)
}

// PageDown moves down by one visible body page (at least 1 row).
func (sp *ServicePicker) PageDown() bool {
	step := sp.bodyHeight()
	if step < 1 {
		step = 1
	}
	return sp.MoveDown(step)
}

// GotoTop jumps to the first visible row.
func (sp *ServicePicker) GotoTop() bool {
	if len(sp.visible) == 0 || sp.cursor == 0 {
		return false
	}
	sp.cursor = 0
	sp.ensureVisible()
	return true
}

// GotoBottom jumps to the last visible row.
func (sp *ServicePicker) GotoBottom() bool {
	if len(sp.visible) == 0 || sp.cursor == len(sp.visible)-1 {
		return false
	}
	sp.cursor = len(sp.visible) - 1
	sp.ensureVisible()
	return true
}

// ToggleSelected toggles the checked state of the highlighted service row (for
// multi-select). On the "All services" row, it clears all checked services.
func (sp *ServicePicker) ToggleSelected() bool {
	if len(sp.visible) == 0 || sp.cursor < 0 || sp.cursor >= len(sp.visible) {
		return false
	}
	r := sp.visible[sp.cursor]
	if r.isAll {
		clear(sp.checked)
		sp.dirty = true
		return true
	}
	if sp.checked[r.name] {
		delete(sp.checked, r.name)
	} else {
		sp.checked[r.name] = true
	}
	sp.dirty = true
	return true
}

// Confirm resolves the enter key into the resulting service selection and
// reports whether the selection should be applied and the picker closed.
//
// Exact semantics:
//   - Highlighted "All services" row -> (nil, true) (always clears filter).
//   - Empty visible list -> (checked, true) if dirty, else (nil, false).
//   - Highlighted service row with !dirty -> ([]string{row.name}, true)
//     (single-select fast path).
//   - Highlighted service row with dirty -> (checked, true) (multi-select;
//     clearing the last checked service returns nil, true to clear the filter).
func (sp ServicePicker) Confirm() (selected []string, apply bool) {
	if len(sp.visible) == 0 {
		if sp.dirty {
			return sp.Checked(), true
		}
		return nil, false
	}
	idx := sp.cursor
	if idx < 0 || idx >= len(sp.visible) {
		idx = 0
	}
	r := sp.visible[idx]
	if r.isAll {
		return nil, true
	}
	if sp.dirty {
		return sp.Checked(), true
	}
	return []string{r.name}, true
}

// Query returns the current filter input text.
func (sp ServicePicker) Query() string {
	return sp.input.Value()
}

// Cursor returns the currently highlighted visible row index.
func (sp ServicePicker) Cursor() int {
	return sp.cursor
}

// Offset returns the current top visible row index.
func (sp ServicePicker) Offset() int {
	return sp.offset
}

// Dirty reports whether the user toggled one or more checkboxes in this session.
func (sp ServicePicker) Dirty() bool {
	return sp.dirty
}

// VisibleCount returns the number of currently visible rows (including "All
// services" when shown).
func (sp ServicePicker) VisibleCount() int {
	return len(sp.visible)
}

// Checked returns the currently checked service names in sorted order, or nil
// when none are checked.
func (sp ServicePicker) Checked() []string {
	if len(sp.checked) == 0 {
		return nil
	}
	out := make([]string, 0, len(sp.checked))
	for name, on := range sp.checked {
		if on && name != "" {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// SelectedName returns the highlighted row's service name (or "" with isAll=true
// for "All services"), and ok=false when no rows are visible.
func (sp ServicePicker) SelectedName() (name string, isAll bool, ok bool) {
	if len(sp.visible) == 0 || sp.cursor < 0 || sp.cursor >= len(sp.visible) {
		return "", false, false
	}
	r := sp.visible[sp.cursor]
	return r.name, r.isAll, true
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (sp ServicePicker) PlainText() string {
	var b strings.Builder
	b.WriteString("Services\n")
	fmt.Fprintf(&b, "> %s\n\n", sanitizeLine(sp.input.Value()))
	if len(sp.visible) == 0 {
		msg := DefaultEmptyListMessage
		if len(sp.allOpts) == 0 {
			msg = sp.emptyMsg
		}
		b.WriteString("  " + msg + "\n")
	} else {
		for i, r := range sp.visible {
			prefix := "  "
			if i == sp.cursor {
				prefix = "> "
			}
			item := sp.rowToListItem(r)
			if item.Info != "" {
				fmt.Fprintf(&b, "%s%s  (%s)\n", prefix, item.Label, item.Info)
			} else {
				fmt.Fprintf(&b, "%s%s\n", prefix, item.Label)
			}
		}
	}
	ic := sp.theme.Icons
	b.WriteString("\nenter apply" + ic.Sep + "tab toggle" + ic.Sep + ic.ArrowUp + "/" + ic.ArrowDown + " move" + ic.Sep + "esc cancel")
	return b.String()
}

// Render draws the centered service picker dialog and returns its styled
// content, top-left (x, y) placement, and translated terminal cursor. Every
// cell carries an explicit theme background (unless NO_COLOR is active).
func (sp ServicePicker) Render() (content string, x, y int, cursor *tea.Cursor) {
	if sp.termW <= 0 || sp.termH <= 0 {
		return "", 0, 0, nil
	}

	lay := sp.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	items := make([]ListItem, len(sp.visible))
	for i, r := range sp.visible {
		items[i] = sp.rowToListItem(r)
	}

	offset := sp.offset
	maxOff := max(len(items)-lay.BodyH, 0)
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	emptyMsg := DefaultEmptyListMessage
	if len(sp.allOpts) == 0 {
		emptyMsg = sp.emptyMsg
	}

	body := RenderList(sp.theme, items, sp.cursor, offset, lay.BodyW, lay.BodyH, emptyMsg)
	inputLine, inCur := sp.renderInputLine(lay.InputW)

	titleInfo := ""
	switch {
	case len(sp.checked) > 0:
		titleInfo = fmt.Sprintf("%d selected", len(sp.checked))
	case len(sp.allOpts) == 1:
		titleInfo = "1 svc"
	case len(sp.allOpts) > 1:
		titleInfo = fmt.Sprintf("%d svcs", len(sp.allOpts))
	}

	ic := sp.theme.Icons
	hints := []Hint{
		{Key: "enter", Desc: "apply"},
		{Key: "tab", Desc: "toggle"},
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "move"},
		{Key: "esc", Desc: "cancel"},
	}

	return RenderDialog(sp.theme, lay, DialogSpec{
		Title:        "Services",
		TitleInfo:    titleInfo,
		InputLine:    inputLine,
		InputCursor:  inCur,
		BodyLines:    body,
		ScrollTotal:  len(items),
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     servicePickerMaxWidth,
		MaxHeight:    servicePickerMaxHeight,
	})
}

func (sp ServicePicker) renderInputLine(width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := sp.theme.Dialog
	ti := sp.input
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, sp.theme.Icons)), nil
	}

	// textinput renders Prompt + (Width + 1) cells; reserve 1 cell for the cursor slot.
	ti.SetWidth(width - promptW - 1)
	line := ti.View()
	line = fitLineToSurface(line, width, ds.Surface)
	return line, ti.Cursor()
}

func (sp ServicePicker) rowToListItem(r pickerRow) ListItem {
	if r.isAll {
		marker := "[ ] "
		if len(sp.checked) == 0 {
			marker = "[*] "
		}
		info := fmt.Sprintf("%d svcs", len(sp.allOpts))
		if len(sp.allOpts) == 1 {
			info = "1 svc"
		}
		return ListItem{
			Label: marker + allServicesLabel,
			Info:  info,
		}
	}

	marker := "[ ] "
	if sp.checked[r.name] {
		marker = "[x] "
	}
	info := fmt.Sprintf("%d", r.count)
	if r.errorCount > 0 {
		info = fmt.Sprintf("%d (%d err)", r.count, r.errorCount)
	}
	return ListItem{
		Label: marker + r.cleanName,
		Info:  info,
	}
}

func (sp ServicePicker) resolveLayout() DialogLayout {
	return ComputeFixedDialogLayout(
		sp.termW,
		sp.termH,
		servicePickerMaxWidth,
		servicePickerMaxHeight,
		len(sp.visible),
		true,
		true,
	)
}

func (sp ServicePicker) bodyHeight() int {
	return sp.resolveLayout().BodyH
}

func (sp *ServicePicker) ensureVisible() {
	if len(sp.visible) == 0 {
		sp.cursor = 0
		sp.offset = 0
		return
	}
	if sp.cursor < 0 {
		sp.cursor = 0
	}
	if sp.cursor >= len(sp.visible) {
		sp.cursor = len(sp.visible) - 1
	}
	bodyH := sp.bodyHeight()
	if bodyH <= 0 {
		sp.offset = 0
		return
	}
	if sp.cursor < sp.offset {
		sp.offset = sp.cursor
	}
	if sp.cursor >= sp.offset+bodyH {
		sp.offset = sp.cursor - bodyH + 1
	}
	maxOff := max(len(sp.visible)-bodyH, 0)
	if sp.offset > maxOff {
		sp.offset = maxOff
	}
	if sp.offset < 0 {
		sp.offset = 0
	}
}

func (sp ServicePicker) currentSelectionIdentity() (ok, isAll bool, name string) {
	if len(sp.visible) == 0 || sp.cursor < 0 || sp.cursor >= len(sp.visible) {
		return false, false, ""
	}
	r := sp.visible[sp.cursor]
	return true, r.isAll, r.name
}

func (sp *ServicePicker) rebuildVisible(preserveAll bool, preserveName string) {
	if len(sp.allOpts) == 0 {
		sp.visible = nil
		sp.cursor = 0
		sp.offset = 0
		return
	}

	query := strings.ToLower(strings.TrimSpace(sanitizeLine(sp.input.Value())))
	rows := make([]pickerRow, 0, len(sp.allOpts)+1)

	if query == "" || strings.Contains(strings.ToLower(allServicesLabel), query) {
		rows = append(rows, pickerRow{
			isAll:     true,
			cleanName: allServicesLabel,
			lowerName: strings.ToLower(allServicesLabel),
		})
	}

	for _, opt := range sp.allOpts {
		clean := sanitizeLine(opt.Name)
		lower := strings.ToLower(clean)
		if query != "" && !strings.Contains(lower, query) {
			continue
		}
		rows = append(rows, pickerRow{
			name:       opt.Name,
			cleanName:  clean,
			lowerName:  lower,
			count:      opt.Count,
			errorCount: opt.ErrorCount,
		})
	}

	sp.visible = rows
	if len(rows) == 0 {
		sp.cursor = 0
		sp.offset = 0
		return
	}

	if preserveAll || preserveName != "" {
		for i, r := range rows {
			if preserveAll && r.isAll {
				sp.cursor = i
				return
			}
			if !preserveAll && !r.isAll && r.name == preserveName {
				sp.cursor = i
				return
			}
		}
	}
	sp.cursor = 0
	sp.offset = 0
}

func mergeServiceOptions(options []ServiceOption, checked map[string]bool, active []string) []ServiceOption {
	byName := make(map[string]ServiceOption, len(options)+len(checked)+len(active))
	for _, opt := range options {
		if opt.Name == "" {
			continue
		}
		if existing, ok := byName[opt.Name]; ok {
			existing.Count += opt.Count
			existing.ErrorCount += opt.ErrorCount
			byName[opt.Name] = existing
		} else {
			byName[opt.Name] = opt
		}
	}
	for name, on := range checked {
		if !on || name == "" {
			continue
		}
		if _, ok := byName[name]; !ok {
			byName[name] = ServiceOption{Name: name}
		}
	}
	for _, name := range active {
		if name == "" {
			continue
		}
		if _, ok := byName[name]; !ok {
			byName[name] = ServiceOption{Name: name}
		}
	}
	if len(byName) == 0 {
		return nil
	}
	out := make([]ServiceOption, 0, len(byName))
	for _, opt := range byName {
		out = append(out, opt)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}
