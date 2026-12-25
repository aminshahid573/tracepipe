package overlays

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// MaxPinnedFieldLength is the maximum rune length allowed for a sanitized
	// custom pinned field path.
	MaxPinnedFieldLength = 128

	fieldPickerMaxWidth   = 60
	fieldPickerMaxHeight  = 20
	fieldPickerSampleMaxW = 22

	fieldDialogTitle   = "Pin Field"
	clearPinnedLabel   = "Clear pinned fields"
	defaultNoFieldsMsg = "No JSON fields found. Type a field path to pin."
	fieldInputPrompt   = "> "
	fieldInputSuggest  = "Filter fields or enter path..."
)

// FieldOption describes one candidate JSON field path in FieldPicker.
type FieldOption struct {
	Key        string
	Sample     string
	Count      int
	OnSelected bool
}

type fieldRowKind uint8

const (
	fieldRowOption fieldRowKind = iota
	fieldRowClearAll
	fieldRowCustom
)

type fieldRow struct {
	kind       fieldRowKind
	key        string
	cleanKey   string
	sample     string
	count      int
	onSelected bool
}

// SanitizeFieldPath strips terminal control sequences, collapses inline
// whitespace control characters, trims surrounding whitespace, and caps the
// result at MaxPinnedFieldLength runes. Returns "" for empty/invalid input.
func SanitizeFieldPath(raw string) string {
	clean := strings.TrimSpace(sanitizeLine(raw))
	if clean == "" {
		return ""
	}
	if utf8.RuneCountInString(clean) <= MaxPinnedFieldLength {
		return clean
	}
	runes := []rune(clean)
	return strings.TrimSpace(string(runes[:MaxPinnedFieldLength]))
}

// FieldPicker is a standalone, filterable modal dialog for pinning and
// unpinning JSON fields as table columns. It builds on TracePipe's shared
// dialog chrome (ComputeFixedDialogLayout, RenderDialog) and list renderer
// (RenderList).
//
// Enter / Confirm semantics:
//  1. Highlighted row is "Clear pinned fields": clears all pinned fields
//     (returns nil, true).
//  2. Highlighted row is the synthetic custom path row ("[+] Pin ..."):
//     appends the sanitized custom path to the pinned list and returns true.
//  3. No matching rows are visible:
//     - If dirty == true (user toggled checkboxes), applies the checked list.
//     - Otherwise returns (nil, false) so empty/unmatched input stays open.
//  4. Highlighted field option row:
//     - If dirty == true, applies the current checked list (preserving order).
//     - If dirty == false, toggles the highlighted field (pins if unpinned,
//     unpins if pinned) while preserving all other pinned fields.
type FieldPicker struct {
	termW       int
	termH       int
	theme       theme.Theme
	input       textinput.Model
	allOpts     []FieldOption
	pinnedOrder []string
	checked     map[string]bool
	dirty       bool
	visible     []fieldRow
	cursor      int
	offset      int
	emptyMsg    string
}

// NewFieldPicker creates a FieldPicker styled for light or dark mode.
func NewFieldPicker(isDark bool) FieldPicker {
	return NewFieldPickerWithTheme(theme.Default(isDark))
}

// NewFieldPickerWithTheme creates a FieldPicker styled with t.
func NewFieldPickerWithTheme(t theme.Theme) FieldPicker {
	ti := textinput.New()
	ti.Prompt = fieldInputPrompt
	ti.Placeholder = fieldInputSuggest
	ti.CharLimit = MaxPinnedFieldLength
	ti.SetVirtualCursor(false)

	fp := FieldPicker{
		input:    ti,
		checked:  make(map[string]bool),
		emptyMsg: defaultNoFieldsMsg,
	}
	fp.SetTheme(t)
	return fp
}

// SetDark updates the picker's light/dark theme.
func (fp *FieldPicker) SetDark(isDark bool) {
	fp.SetTheme(theme.Default(isDark).WithASCII(fp.theme.IsASCII()))
}

// SetTheme updates the picker's cached theme and input styles.
func (fp *FieldPicker) SetTheme(t theme.Theme) {
	fp.theme = t
	fp.input.SetStyles(t.Dialog.Input)
}

// SetSize updates the host terminal dimensions and clamps the scroll window.
func (fp *FieldPicker) SetSize(termW, termH int) {
	if termW < 0 {
		termW = 0
	}
	if termH < 0 {
		termH = 0
	}
	fp.termW = termW
	fp.termH = termH
	fp.ensureVisible()
}

// Open initializes the picker with candidate options and currently pinned
// field paths, resets the filter query, and focuses the input. Any pinned
// field absent from options is still listed so the user can view and unpin it.
func (fp *FieldPicker) Open(options []FieldOption, pinned []string, emptyMsg string) tea.Cmd {
	if emptyMsg == "" {
		emptyMsg = defaultNoFieldsMsg
	}
	fp.emptyMsg = sanitizeLine(emptyMsg)

	fp.checked = make(map[string]bool, len(pinned))
	fp.pinnedOrder = fp.pinnedOrder[:0]
	for _, raw := range pinned {
		key := SanitizeFieldPath(raw)
		if key == "" || fp.checked[key] {
			continue
		}
		fp.checked[key] = true
		fp.pinnedOrder = append(fp.pinnedOrder, key)
	}

	fp.dirty = false
	fp.input.SetValue("")
	fp.input.CursorEnd()
	cmd := fp.input.Focus()

	fp.allOpts = mergeFieldOptions(options, fp.pinnedOrder)
	fp.rebuildVisible(fieldRowOption, "")

	fp.cursor = 0
	fp.offset = 0
	// If "Clear pinned fields" is row 0 and actual fields follow, start on the
	// first field row so enter toggles a field instead of clearing all pins.
	if len(fp.visible) > 1 && fp.visible[0].kind == fieldRowClearAll {
		fp.cursor = 1
	}
	fp.ensureVisible()
	return cmd
}

// Close blurs the filter text input.
func (fp *FieldPicker) Close() {
	fp.input.Blur()
}

// Focus focuses the filter text input.
func (fp *FieldPicker) Focus() tea.Cmd {
	return fp.input.Focus()
}

// UpdateInput forwards a Bubble Tea message (key press or paste) to the filter
// text input and refilters the visible rows when the query changes.
func (fp *FieldPicker) UpdateInput(msg tea.Msg) tea.Cmd {
	prev := fp.input.Value()
	hadSel, selKind, selKey := fp.currentSelectionIdentity()

	var cmd tea.Cmd
	fp.input, cmd = fp.input.Update(msg)

	if fp.input.Value() != prev {
		if hadSel {
			fp.rebuildVisible(selKind, selKey)
		} else {
			fp.rebuildVisible(fieldRowOption, "")
		}
		fp.ensureVisible()
	}
	return cmd
}

// MoveUp moves the selection up by n rows and reports whether it moved.
func (fp *FieldPicker) MoveUp(n int) bool {
	if n <= 0 || len(fp.visible) == 0 || fp.cursor <= 0 {
		return false
	}
	prev := fp.cursor
	fp.cursor -= n
	if fp.cursor < 0 {
		fp.cursor = 0
	}
	fp.ensureVisible()
	return fp.cursor != prev
}

// MoveDown moves the selection down by n rows and reports whether it moved.
func (fp *FieldPicker) MoveDown(n int) bool {
	if n <= 0 || len(fp.visible) == 0 || fp.cursor >= len(fp.visible)-1 {
		return false
	}
	prev := fp.cursor
	fp.cursor += n
	if fp.cursor >= len(fp.visible) {
		fp.cursor = len(fp.visible) - 1
	}
	fp.ensureVisible()
	return fp.cursor != prev
}

// PageUp moves up by one visible body page (at least 1 row).
func (fp *FieldPicker) PageUp() bool {
	step := fp.bodyHeight()
	if step < 1 {
		step = 1
	}
	return fp.MoveUp(step)
}

// PageDown moves down by one visible body page (at least 1 row).
func (fp *FieldPicker) PageDown() bool {
	step := fp.bodyHeight()
	if step < 1 {
		step = 1
	}
	return fp.MoveDown(step)
}

// GotoTop jumps to the first visible row.
func (fp *FieldPicker) GotoTop() bool {
	if len(fp.visible) == 0 || fp.cursor == 0 {
		return false
	}
	fp.cursor = 0
	fp.ensureVisible()
	return true
}

// GotoBottom jumps to the last visible row.
func (fp *FieldPicker) GotoBottom() bool {
	if len(fp.visible) == 0 || fp.cursor == len(fp.visible)-1 {
		return false
	}
	fp.cursor = len(fp.visible) - 1
	fp.ensureVisible()
	return true
}

// ToggleSelected toggles the pinned checkbox of the highlighted row for
// multi-select editing.
func (fp *FieldPicker) ToggleSelected() bool {
	if len(fp.visible) == 0 || fp.cursor < 0 || fp.cursor >= len(fp.visible) {
		return false
	}
	r := fp.visible[fp.cursor]
	switch r.kind {
	case fieldRowClearAll:
		fp.pinnedOrder = nil
		clear(fp.checked)
		fp.dirty = true
		fp.rebuildVisible(fieldRowOption, "")
		fp.ensureVisible()
		return true

	case fieldRowCustom:
		key := SanitizeFieldPath(r.key)
		if key == "" {
			return false
		}
		if !fp.checked[key] {
			fp.checked[key] = true
			fp.pinnedOrder = append(fp.pinnedOrder, key)
			fp.allOpts = mergeFieldOptions(fp.allOpts, fp.pinnedOrder)
		}
		fp.dirty = true
		fp.rebuildVisible(fieldRowOption, key)
		fp.ensureVisible()
		return true

	default:
		if fp.checked[r.key] {
			delete(fp.checked, r.key)
			fp.pinnedOrder = removeString(fp.pinnedOrder, r.key)
		} else {
			fp.checked[r.key] = true
			fp.pinnedOrder = append(fp.pinnedOrder, r.key)
		}
		fp.dirty = true
		return true
	}
}

// Confirm resolves enter into the resulting ordered pinned fields and reports
// whether the changes should be applied and the picker closed.
func (fp FieldPicker) Confirm() (pinned []string, apply bool) {
	if len(fp.visible) == 0 {
		if fp.dirty {
			return fp.Checked(), true
		}
		return nil, false
	}

	idx := fp.cursor
	if idx < 0 || idx >= len(fp.visible) {
		idx = 0
	}
	r := fp.visible[idx]
	switch r.kind {
	case fieldRowClearAll:
		return nil, true

	case fieldRowCustom:
		key := SanitizeFieldPath(r.key)
		if key == "" {
			return nil, false
		}
		out := fp.Checked()
		if !fp.checked[key] {
			out = append(out, key)
		}
		return out, true

	default:
		if fp.dirty {
			return fp.Checked(), true
		}
		if fp.checked[r.key] {
			return removeStringCopy(fp.pinnedOrder, r.key), true
		}
		out := fp.Checked()
		out = append(out, r.key)
		return out, true
	}
}

// Query returns the current filter input text.
func (fp FieldPicker) Query() string {
	return fp.input.Value()
}

// Cursor returns the currently highlighted visible row index.
func (fp FieldPicker) Cursor() int {
	return fp.cursor
}

// Offset returns the current top visible row index.
func (fp FieldPicker) Offset() int {
	return fp.offset
}

// Dirty reports whether the user toggled one or more checkboxes in this session.
func (fp FieldPicker) Dirty() bool {
	return fp.dirty
}

// VisibleCount returns the number of currently visible rows.
func (fp FieldPicker) VisibleCount() int {
	return len(fp.visible)
}

// Checked returns the currently checked field paths in pinned order, or nil
// when none are checked.
func (fp FieldPicker) Checked() []string {
	if len(fp.pinnedOrder) == 0 {
		return nil
	}
	out := make([]string, len(fp.pinnedOrder))
	copy(out, fp.pinnedOrder)
	return out
}

// SelectedKey returns the highlighted row's field key (empty for "Clear pinned
// fields"), whether it is the clear-all row, whether it is a custom path row,
// and ok=false when no rows are visible.
func (fp FieldPicker) SelectedKey() (key string, isClear, isCustom, ok bool) {
	if len(fp.visible) == 0 || fp.cursor < 0 || fp.cursor >= len(fp.visible) {
		return "", false, false, false
	}
	r := fp.visible[fp.cursor]
	return r.key, r.kind == fieldRowClearAll, r.kind == fieldRowCustom, true
}

// PlainText renders an unstyled summary for zero-size fallback views.
func (fp FieldPicker) PlainText() string {
	var b strings.Builder
	b.WriteString(fieldDialogTitle + "\n")
	fmt.Fprintf(&b, "> %s\n\n", sanitizeLine(fp.input.Value()))
	if len(fp.visible) == 0 {
		msg := DefaultEmptyListMessage
		if len(fp.allOpts) == 0 {
			msg = fp.emptyMsg
		}
		b.WriteString("  " + msg + "\n")
	} else {
		for i, r := range fp.visible {
			prefix := "  "
			if i == fp.cursor {
				prefix = "> "
			}
			item := fp.rowToListItem(r)
			if item.Info != "" {
				fmt.Fprintf(&b, "%s%s  (%s)\n", prefix, item.Label, item.Info)
			} else {
				fmt.Fprintf(&b, "%s%s\n", prefix, item.Label)
			}
		}
	}
	ic := fp.theme.Icons
	b.WriteString("\nenter confirm" + ic.Sep + "tab toggle" + ic.Sep + ic.ArrowUp + "/" + ic.ArrowDown + " move" + ic.Sep + "esc cancel")
	return b.String()
}

// Render draws the centered field picker dialog and returns its styled
// content, top-left (x, y) placement, and translated terminal cursor. Every
// cell carries an explicit theme background (unless NO_COLOR is active).
func (fp FieldPicker) Render() (content string, x, y int, cursor *tea.Cursor) {
	if fp.termW <= 0 || fp.termH <= 0 {
		return "", 0, 0, nil
	}

	lay := fp.resolveLayout()
	if lay.BoxW <= 0 || lay.BoxH <= 0 {
		return "", 0, 0, nil
	}

	items := make([]ListItem, len(fp.visible))
	for i, r := range fp.visible {
		items[i] = fp.rowToListItem(r)
	}

	offset := fp.offset
	maxOff := max(len(items)-lay.BodyH, 0)
	if offset > maxOff {
		offset = maxOff
	}
	if offset < 0 {
		offset = 0
	}

	emptyMsg := DefaultEmptyListMessage
	if len(fp.allOpts) == 0 {
		emptyMsg = fp.emptyMsg
	}

	body := RenderList(fp.theme, items, fp.cursor, offset, lay.BodyW, lay.BodyH, emptyMsg)
	inputLine, inCur := fp.renderInputLine(lay.InputW)

	titleInfo := ""
	switch {
	case len(fp.pinnedOrder) > 0:
		titleInfo = fmt.Sprintf("%d pinned", len(fp.pinnedOrder))
	case len(fp.allOpts) == 1:
		titleInfo = "1 field"
	case len(fp.allOpts) > 1:
		titleInfo = fmt.Sprintf("%d fields", len(fp.allOpts))
	}

	ic := fp.theme.Icons
	hints := []Hint{
		{Key: "enter", Desc: "confirm"},
		{Key: "tab", Desc: "toggle"},
		{Key: ic.ArrowUp + "/" + ic.ArrowDown, Desc: "move"},
		{Key: "esc", Desc: "cancel"},
	}

	return RenderDialog(fp.theme, lay, DialogSpec{
		Title:        fieldDialogTitle,
		TitleInfo:    titleInfo,
		InputLine:    inputLine,
		InputCursor:  inCur,
		BodyLines:    body,
		ScrollTotal:  len(items),
		ScrollOffset: offset,
		Hints:        hints,
		MaxWidth:     fieldPickerMaxWidth,
		MaxHeight:    fieldPickerMaxHeight,
	})
}

func (fp FieldPicker) renderInputLine(width int) (string, *tea.Cursor) {
	if width <= 0 {
		return "", nil
	}
	ds := fp.theme.Dialog
	ti := fp.input
	promptW := lipgloss.Width(ti.Prompt)
	if width <= promptW+1 {
		return ds.PrimaryText.Render(padRightTextWithIcons(sanitizeLine(ti.Prompt+ti.Value()), width, fp.theme.Icons)), nil
	}

	ti.SetWidth(width - promptW - 1)
	line := ti.View()
	line = fitLineToSurface(line, width, ds.Surface)
	return line, ti.Cursor()
}

func (fp FieldPicker) rowToListItem(r fieldRow) ListItem {
	switch r.kind {
	case fieldRowClearAll:
		return ListItem{
			Label: "[-] " + clearPinnedLabel,
			Info:  fmt.Sprintf("%d pinned", len(fp.pinnedOrder)),
		}

	case fieldRowCustom:
		return ListItem{
			Label: "[+] Pin \"" + r.cleanKey + "\"",
			Info:  "custom",
		}

	default:
		marker := "[ ] "
		if fp.checked[r.key] {
			marker = "[x] "
		}
		var info string
		switch {
		case r.onSelected && r.sample != "":
			info = truncateTextWithIcons(r.sample, fieldPickerSampleMaxW, fp.theme.Icons)
		case r.count == 1:
			info = "1 row"
		case r.count > 1:
			info = fmt.Sprintf("%d rows", r.count)
		case fp.checked[r.key]:
			info = "pinned"
		}
		return ListItem{
			Label: marker + r.cleanKey,
			Info:  info,
		}
	}
}

func (fp FieldPicker) resolveLayout() DialogLayout {
	return ComputeFixedDialogLayout(
		fp.termW,
		fp.termH,
		fieldPickerMaxWidth,
		fieldPickerMaxHeight,
		len(fp.visible),
		true,
		true,
	)
}

func (fp FieldPicker) bodyHeight() int {
	return fp.resolveLayout().BodyH
}

func (fp *FieldPicker) ensureVisible() {
	if len(fp.visible) == 0 {
		fp.cursor = 0
		fp.offset = 0
		return
	}
	if fp.cursor < 0 {
		fp.cursor = 0
	}
	if fp.cursor >= len(fp.visible) {
		fp.cursor = len(fp.visible) - 1
	}
	bodyH := fp.bodyHeight()
	if bodyH <= 0 {
		fp.offset = 0
		return
	}
	if fp.cursor < fp.offset {
		fp.offset = fp.cursor
	}
	if fp.cursor >= fp.offset+bodyH {
		fp.offset = fp.cursor - bodyH + 1
	}
	maxOff := max(len(fp.visible)-bodyH, 0)
	if fp.offset > maxOff {
		fp.offset = maxOff
	}
	if fp.offset < 0 {
		fp.offset = 0
	}
}

func (fp FieldPicker) currentSelectionIdentity() (ok bool, kind fieldRowKind, key string) {
	if len(fp.visible) == 0 || fp.cursor < 0 || fp.cursor >= len(fp.visible) {
		return false, fieldRowOption, ""
	}
	r := fp.visible[fp.cursor]
	return true, r.kind, r.key
}

func (fp *FieldPicker) rebuildVisible(preserveKind fieldRowKind, preserveKey string) {
	query := SanitizeFieldPath(fp.input.Value())
	lowerQuery := strings.ToLower(query)

	rows := make([]fieldRow, 0, len(fp.allOpts)+2)
	if len(fp.pinnedOrder) > 0 && (lowerQuery == "" || strings.Contains(strings.ToLower(clearPinnedLabel), lowerQuery)) {
		rows = append(rows, fieldRow{
			kind:     fieldRowClearAll,
			cleanKey: clearPinnedLabel,
		})
	}

	exactMatch := false
	for _, opt := range fp.allOpts {
		clean := sanitizeLine(opt.Key)
		if clean == "" {
			continue
		}
		if query != "" && clean == query {
			exactMatch = true
		}
		if lowerQuery != "" && !strings.Contains(strings.ToLower(clean), lowerQuery) {
			continue
		}
		rows = append(rows, fieldRow{
			kind:       fieldRowOption,
			key:        opt.Key,
			cleanKey:   clean,
			sample:     sanitizeLine(opt.Sample),
			count:      opt.Count,
			onSelected: opt.OnSelected,
		})
	}

	if query != "" && !exactMatch {
		rows = append(rows, fieldRow{
			kind:     fieldRowCustom,
			key:      query,
			cleanKey: query,
		})
	}

	fp.visible = rows
	if len(rows) == 0 {
		fp.cursor = 0
		fp.offset = 0
		return
	}

	if preserveKind == fieldRowClearAll || preserveKey != "" {
		for i, r := range rows {
			if r.kind == preserveKind && r.key == preserveKey {
				fp.cursor = i
				return
			}
		}
	}
	fp.cursor = 0
	fp.offset = 0
}

func mergeFieldOptions(options []FieldOption, pinnedOrder []string) []FieldOption {
	pinnedRank := make(map[string]int, len(pinnedOrder))
	for i, k := range pinnedOrder {
		pinnedRank[k] = i
	}

	byKey := make(map[string]FieldOption, len(options)+len(pinnedOrder))
	for _, opt := range options {
		key := SanitizeFieldPath(opt.Key)
		if key == "" {
			continue
		}
		if existing, ok := byKey[key]; ok {
			existing.Count += opt.Count
			if opt.OnSelected {
				existing.OnSelected = true
				if opt.Sample != "" {
					existing.Sample = opt.Sample
				}
			} else if existing.Sample == "" && opt.Sample != "" {
				existing.Sample = opt.Sample
			}
			byKey[key] = existing
		} else {
			opt.Key = key
			byKey[key] = opt
		}
	}
	for _, k := range pinnedOrder {
		if k == "" {
			continue
		}
		if _, ok := byKey[k]; !ok {
			byKey[k] = FieldOption{Key: k}
		}
	}
	if len(byKey) == 0 {
		return nil
	}

	out := make([]FieldOption, 0, len(byKey))
	for _, opt := range byKey {
		out = append(out, opt)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		ra, pa := pinnedRank[a.Key]
		rb, pb := pinnedRank[b.Key]
		if pa != pb {
			return pa
		}
		if pa && pb {
			return ra < rb
		}
		if a.OnSelected != b.OnSelected {
			return a.OnSelected
		}
		if a.OnSelected && b.OnSelected {
			return a.Key < b.Key
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Key < b.Key
	})
	return out
}

func removeString(slice []string, target string) []string {
	for i, s := range slice {
		if s == target {
			return append(slice[:i], slice[i+1:]...)
		}
	}
	return slice
}

func removeStringCopy(slice []string, target string) []string {
	out := make([]string, 0, len(slice))
	for _, s := range slice {
		if s != target {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
