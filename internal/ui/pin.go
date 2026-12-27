package ui

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	// Bounded candidate discovery limits computed in Update() when opening the
	// field picker (never inside View()).
	pinDiscoverMaxEntries = 50
	pinDiscoverMaxKeys    = 100
	pinDiscoverMaxDepth   = 4
)

// PinnedFields returns a defensive copy of the currently pinned JSON field
// paths in column display order, or nil when no fields are pinned.
func (m Model) PinnedFields() []string {
	return m.table.PinnedFields()
}

// FieldPickerOpen reports whether the floating field pinning modal is open.
func (m Model) FieldPickerOpen() bool {
	return m.fieldPickerOpen
}

// FieldPicker returns a value copy of the field picker overlay model.
func (m Model) FieldPicker() overlays.FieldPicker {
	return m.fieldPicker
}

func (m *Model) openFieldPicker() tea.Cmd {
	m.fieldPickerOpen = true
	m.fieldPicker.SetSize(m.width, m.height)
	opts, emptyMsg := m.fieldPickerOptions()
	return m.fieldPicker.Open(opts, m.table.PinnedFields(), emptyMsg)
}

func (m Model) fieldPickerOptions() ([]overlays.FieldOption, string) {
	var selEntry store.StoredEntry
	hasSel := false
	switch {
	case m.inspectorOpen && m.inspector.HasEntry():
		selEntry = m.inspector.Entry()
		hasSel = true
	case m.waterfallActive():
		selEntry, hasSel = m.waterfall.SelectedEntry()
	default:
		selEntry, hasSel = m.table.SelectedEntry()
	}

	recent := m.sampleEntriesForFieldDiscovery()
	opts := discoverFieldOptions(selEntry, hasSel, recent)
	return opts, "No JSON fields found. Type a field path to pin."
}

func (m Model) sampleEntriesForFieldDiscovery() []store.StoredEntry {
	switch {
	case m.contextActive():
		return tailEntries(m.context.entries, pinDiscoverMaxEntries)

	case m.traceActive():
		src := m.trace.filtered
		if m.trace.waterfall {
			src = m.trace.entries
		}
		return tailEntries(src, pinDiscoverMaxEntries)

	case m.store == nil:
		return nil

	case m.filterActive() && m.filter.hasCachedSeqs:
		_, entries := m.store.SnapshotSeqs(func(s store.Stats) []uint64 {
			var upper uint64
			if m.paused {
				upper = m.pausedAtSeq
			}
			live := filterSeqBounds(m.filter.seqs, s.OldestSeq, upper)
			if len(live) > pinDiscoverMaxEntries {
				live = live[len(live)-pinDiscoverMaxEntries:]
			}
			return live
		})
		return entries

	default:
		_, entries := m.store.SnapshotWindow(func(s store.Stats) (int, int) {
			total := s.LiveEntries
			if m.paused {
				total = pausedRowCount(s, m.pausedAtSeq)
			}
			if total <= 0 {
				return 0, 0
			}
			start := total - pinDiscoverMaxEntries
			if start < 0 {
				start = 0
			}
			return start, total
		})
		return entries
	}
}

func tailEntries(entries []store.StoredEntry, limit int) []store.StoredEntry {
	if len(entries) <= limit {
		return entries
	}
	return entries[len(entries)-limit:]
}

func discoverFieldOptions(selEntry store.StoredEntry, hasSel bool, recent []store.StoredEntry) []overlays.FieldOption {
	byKey := make(map[string]*overlays.FieldOption, 16)

	// Walk the selected entry first so its keys always have priority within
	// pinDiscoverMaxKeys and capture immediate value previews.
	if hasSel && selEntry.Entry.HasStructuredFields() && len(selEntry.Entry.Fields) > 0 {
		walkEntryFields(selEntry.Entry.Fields, "", 1, true, byKey)
	}

	// Sample recent entries (newest first) up to pinDiscoverMaxEntries.
	count := 0
	for i := len(recent) - 1; i >= 0 && count < pinDiscoverMaxEntries; i-- {
		e := recent[i]
		if hasSel && selEntry.Seq != 0 && e.Seq == selEntry.Seq {
			continue
		}
		count++
		if !e.Entry.HasStructuredFields() || len(e.Entry.Fields) == 0 {
			continue
		}
		walkEntryFields(e.Entry.Fields, "", 1, false, byKey)
	}

	if len(byKey) == 0 {
		return nil
	}
	out := make([]overlays.FieldOption, 0, len(byKey))
	for _, opt := range byKey {
		out = append(out, *opt)
	}
	return out
}

func walkEntryFields(
	fields map[string]any,
	prefix string,
	depth int,
	isSelected bool,
	byKey map[string]*overlays.FieldOption,
) {
	if len(fields) == 0 || depth > pinDiscoverMaxDepth {
		return
	}

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rawKey := range keys {
		seg := strings.TrimSpace(sanitizeInline(rawKey))
		if seg == "" {
			continue
		}
		path := seg
		if prefix != "" {
			path = prefix + "." + seg
		}
		if utf8.RuneCountInString(path) > overlays.MaxPinnedFieldLength {
			continue
		}

		val := fields[rawKey]
		if nested, isMap := val.(map[string]any); isMap && len(nested) > 0 && depth < pinDiscoverMaxDepth {
			walkEntryFields(nested, path, depth+1, isSelected, byKey)
			continue
		}

		if parser.IsBuiltinAliasKey(path) {
			continue
		}

		if existing, ok := byKey[path]; ok {
			existing.Count++
			if isSelected {
				existing.OnSelected = true
				if existing.Sample == "" {
					existing.Sample = formatFieldSample(val)
				}
			} else if existing.Sample == "" {
				existing.Sample = formatFieldSample(val)
			}
			continue
		}

		if len(byKey) >= pinDiscoverMaxKeys {
			continue
		}
		byKey[path] = &overlays.FieldOption{
			Key:        path,
			Sample:     formatFieldSample(val),
			Count:      1,
			OnSelected: isSelected,
		}
	}
}

func formatFieldSample(v any) string {
	switch val := v.(type) {
	case nil:
		return "null"
	case string:
		return sanitizeInline(val)
	case json.Number:
		return sanitizeInline(val.String())
	case bool:
		if val {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case uint64:
		return strconv.FormatUint(val, 10)
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case map[string]any:
		switch len(val) {
		case 0:
			return "{}"
		case 1:
			return "{1 key}"
		default:
			return fmt.Sprintf("{%d keys}", len(val))
		}
	case []any:
		switch len(val) {
		case 0:
			return "[]"
		case 1:
			return "[1 item]"
		default:
			return fmt.Sprintf("[%d items]", len(val))
		}
	default:
		return sanitizeInline(fmt.Sprint(v))
	}
}

func (m Model) updateFieldPickerKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Back):
		m.fieldPickerOpen = false
		m.fieldPicker.Close()
		return m, nil

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		next, apply := m.fieldPicker.Confirm()
		if !apply {
			return m, nil
		}
		m.fieldPickerOpen = false
		m.fieldPicker.Close()
		return m, m.applyPinnedFields(next)
	}

	// Note: ctrl+p is intentionally NOT bound here; it is reserved for the
	// command palette (M5.6).
	switch msg.String() {
	case "tab":
		m.fieldPicker.ToggleSelected()
		return m, nil
	case "up", "ctrl+k":
		m.fieldPicker.MoveUp(1)
		return m, nil
	case "down", "ctrl+j":
		m.fieldPicker.MoveDown(1)
		return m, nil
	case "pgup":
		m.fieldPicker.PageUp()
		return m, nil
	case "pgdown":
		m.fieldPicker.PageDown()
		return m, nil
	case "home":
		m.fieldPicker.GotoTop()
		return m, nil
	case "end":
		m.fieldPicker.GotoBottom()
		return m, nil
	case "ctrl+p":
		return m, nil
	}

	cmd := m.fieldPicker.UpdateInput(msg)
	return m, cmd
}

func (m *Model) applyPinnedFields(next []string) tea.Cmd {
	prev := m.table.PinnedFields()
	sanitized := make([]string, 0, len(next))
	for _, raw := range next {
		if key := overlays.SanitizeFieldPath(raw); key != "" {
			sanitized = append(sanitized, key)
		}
	}
	m.table.SetPinnedFields(sanitized)
	applied := m.table.PinnedFields()
	if stringSlicesEqual(prev, applied) {
		return nil
	}
	return m.setTimedNotice(formatPinNotice(prev, applied))
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func formatPinNotice(prev, next []string) string {
	if len(next) == 0 {
		return "Cleared pinned fields"
	}
	prevSet := make(map[string]bool, len(prev))
	for _, k := range prev {
		prevSet[k] = true
	}
	nextSet := make(map[string]bool, len(next))
	for _, k := range next {
		nextSet[k] = true
	}
	var added, removed []string
	for _, k := range next {
		if !prevSet[k] {
			added = append(added, k)
		}
	}
	for _, k := range prev {
		if !nextSet[k] {
			removed = append(removed, k)
		}
	}
	switch {
	case len(added) == 1 && len(removed) == 0:
		return "Pinned " + added[0]
	case len(removed) == 1 && len(added) == 0:
		return "Unpinned " + removed[0]
	case len(next) == 1:
		return "Pinned 1 field"
	default:
		return fmt.Sprintf("Pinned %d fields", len(next))
	}
}
