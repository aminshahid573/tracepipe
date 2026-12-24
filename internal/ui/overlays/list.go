package overlays

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// DefaultEmptyListMessage is displayed when a filterable dialog list has no
	// matching entries.
	DefaultEmptyListMessage = "No matches."

	// DefaultInfoMaxPercent caps how much of a row width the right-aligned info
	// column may occupy before it is uniformly hidden.
	DefaultInfoMaxPercent = 35
)

// ListItem describes one selectable entry inside a Crush-style picker dialog.
type ListItem struct {
	Label string
	Info  string
}

// ShouldHideInfoColumn reports whether the widest Info column across items
// would consume more than maxPercent of rowWidth, so pickers can hide
// secondary hints uniformly on narrow terminals.
func ShouldHideInfoColumn(items []ListItem, rowWidth, maxPercent int) bool {
	if rowWidth <= 0 || maxPercent <= 0 {
		return true
	}
	widest := 0
	for _, it := range items {
		info := sanitizeLine(it.Info)
		if info == "" {
			continue
		}
		if w := lipgloss.Width(info) + 2; w > widest {
			widest = w
		}
	}
	if widest == 0 {
		return false
	}
	return widest*100 > rowWidth*maxPercent
}

// RenderListRow renders a single dialog list row to exactly width cells.
// Selected rows fill with Primary/OnPrimary and carry a leading "> " marker
// (never relying on color alone).
func RenderListRow(t theme.Theme, item ListItem, selected bool, width int, hideInfo bool) string {
	if width <= 0 {
		return ""
	}

	ds := t.Dialog
	rowStyle := ds.NormalRow
	infoStyle := ds.NormalRowInfo
	if selected {
		rowStyle = ds.SelectedRow
		infoStyle = ds.SelectedRowInfo
	}

	label := sanitizeLine(item.Label)
	info := ""
	if !hideInfo {
		info = sanitizeLine(item.Info)
	}

	prefix := "  "
	if selected {
		prefix = "> "
	}
	rightPad := " "
	if width < 4 {
		prefix = ""
		rightPad = ""
	} else if width < 6 {
		rightPad = ""
	}

	innerW := width - lipgloss.Width(prefix) - lipgloss.Width(rightPad)
	if innerW <= 0 {
		return rowStyle.Render(padRightTextWithIcons(prefix, width, t.Icons))
	}

	infoRendered := ""
	infoW := 0
	if info != "" && innerW >= 6 {
		maxInfo := innerW / 2
		if maxInfo >= 2 {
			trimmedInfo := truncateTextWithIcons(info, maxInfo-1, t.Icons)
			infoW = lipgloss.Width(trimmedInfo) + 1
			infoRendered = rowStyle.Render(" ") + infoStyle.Render(trimmedInfo)
		}
	}

	labelAvail := innerW - infoW
	trimmedLabel := truncateTextWithIcons(label, labelAvail, t.Icons)
	labelW := lipgloss.Width(trimmedLabel)
	gapW := innerW - labelW - infoW
	if gapW < 0 {
		gapW = 0
	}

	return rowStyle.Render(prefix+trimmedLabel+strings.Repeat(" ", gapW)) +
		infoRendered +
		rowStyle.Render(rightPad)
}

// RenderList renders a height-line viewport slice of items starting at offset,
// padded to width with explicit backgrounds. When items is empty, it renders
// emptyMsg (or DefaultEmptyListMessage) on the first row.
func RenderList(
	t theme.Theme,
	items []ListItem,
	selected, offset int,
	width, height int,
	emptyMsg string,
) []string {
	if width <= 0 || height <= 0 {
		return nil
	}
	ds := t.Dialog
	blank := ds.Surface.Render(strings.Repeat(" ", width))
	lines := make([]string, height)

	if len(items) == 0 {
		msg := sanitizeLine(emptyMsg)
		if msg == "" {
			msg = DefaultEmptyListMessage
		}
		prefix := "  "
		if width < 4 {
			prefix = ""
		}
		lines[0] = ds.MutedText.Render(padRightTextWithIcons(prefix+msg, width, t.Icons))
		for i := 1; i < height; i++ {
			lines[i] = blank
		}
		return lines
	}

	if offset < 0 {
		offset = 0
	}
	if offset > len(items) {
		offset = len(items)
	}

	hideInfo := ShouldHideInfoColumn(items, width, DefaultInfoMaxPercent)
	for i := 0; i < height; i++ {
		idx := offset + i
		if idx < len(items) {
			lines[i] = RenderListRow(t, items[idx], idx == selected, width, hideInfo)
		} else {
			lines[i] = blank
		}
	}
	return lines
}
