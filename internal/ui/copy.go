package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/components/diff"
	"github.com/aminshahid573/tracepipe/internal/ui/components/inspector"
)

// DefaultNoticeDuration is how long transient copy notices remain visible in
// the footer before auto-dismissing.
const DefaultNoticeDuration = 3 * time.Second

// maxCopyBytes caps whole-trace OSC 52 copy payloads on whole-entry boundaries
// so copied JSONL stays valid and memory remains bounded.
const maxCopyBytes = 1 << 20

// NoticeClearMsg dismisses the active transient footer notice when Gen matches
// the model's current notice generation.
type NoticeClearMsg struct {
	Gen uint64
}

func noticeClearCmd(ctx context.Context, d time.Duration, gen uint64) tea.Cmd {
	if d <= 0 {
		d = DefaultNoticeDuration
	}
	return func() tea.Msg {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return NoticeClearMsg{Gen: gen}
		}
	}
}

func (m *Model) setTimedNotice(text string) tea.Cmd {
	m.notice = text
	m.noticeGen++
	return noticeClearCmd(m.ctx, m.noticeDuration, m.noticeGen)
}

func (m *Model) clearNotice() {
	m.notice = ""
	m.noticeGen++
}

// NoticeGen returns the current transient notice generation counter.
func (m Model) NoticeGen() uint64 {
	return m.noticeGen
}

// copySelectedLine copies the currently selected (or inspected) log entry to
// the system clipboard via OSC 52 and returns a transient footer notice timer.
func (m *Model) copySelectedLine() tea.Cmd {
	if m.inspectorOpen {
		if !m.inspector.HasEntry() {
			return m.setTimedNotice("No entry selected")
		}
		return m.copyEntry(m.inspector.Entry(), m.inspector.Mode() == inspector.ModeRaw)
	}
	if m.diffActive() {
		entry, _, ok := m.diffView.SelectedEntry()
		if !ok {
			return m.setTimedNotice("No entry selected")
		}
		return m.copyEntry(entry, false)
	}
	if m.waterfallActive() {
		entry, ok := m.waterfall.SelectedEntry()
		if !ok {
			return m.setTimedNotice("No entry selected")
		}
		return m.copyEntry(entry, false)
	}
	entry, ok := m.table.SelectedEntry()
	if !ok {
		return m.setTimedNotice("No entry selected")
	}
	return m.copyEntry(entry, false)
}

func (m Model) resolveSelectedTraceForCopy() (traceID string, entries []store.StoredEntry, errNotice string) {
	switch {
	case m.inspectorOpen:
		if !m.inspector.HasEntry() {
			return "", nil, "No entry selected"
		}
		entry := m.inspector.Entry()
		if entry.Entry.TraceID == "" {
			return "", nil, "No correlation ID on selected line"
		}
		traceID = entry.Entry.TraceID
		if m.trace != nil && m.trace.id == traceID && len(m.trace.entries) > 0 {
			entries = m.trace.entries
		} else {
			entries = m.snapshotTraceForCopy(traceID)
		}

	case m.diffActive():
		side := m.diffView.InspectSide()
		if _, resolvedSide, ok := m.diffView.SelectedEntry(); ok {
			side = resolvedSide
		}
		if side == diff.SideA {
			traceID = m.diff.idA
		} else {
			traceID = m.diff.idB
		}
		entries = m.snapshotTraceForCopy(traceID)

	case m.traceActive():
		traceID = m.trace.id
		entries = m.trace.entries

	default:
		entry, ok := m.table.SelectedEntry()
		if !ok {
			return "", nil, "No entry selected"
		}
		if entry.Entry.TraceID == "" {
			return "", nil, "No correlation ID on selected line"
		}
		traceID = entry.Entry.TraceID
		entries = m.snapshotTraceForCopy(traceID)
	}

	if len(entries) == 0 {
		return traceID, nil, "Trace has no live entries"
	}
	return traceID, entries, ""
}

// copySelectedTrace copies the active or selected entry's full trace as
// chronological sanitized lines (JSONL for JSON entries) via OSC 52.
func (m *Model) copySelectedTrace() tea.Cmd {
	traceID, entries, errNotice := m.resolveSelectedTraceForCopy()
	if errNotice != "" {
		return m.setTimedNotice(errNotice)
	}

	payload, copied, truncated := formatTraceForCopy(entries, maxCopyBytes)
	if copied == 0 {
		if truncated {
			return m.setTimedNotice("Trace entry exceeds 1 MiB copy limit")
		}
		return m.setTimedNotice("Nothing to copy for trace")
	}
	if payload == "" {
		return m.setTimedNotice("Nothing to copy for trace")
	}

	label := m.theme.Icons.FormatTraceID(sanitizeInline(traceID), theme.MaxCompactTraceBadgeWidth)
	if label == "" {
		label = "trace"
	}

	var notice string
	if truncated {
		notice = fmt.Sprintf("Copied %d/%d lines of %s (1 MiB limit)", copied, len(entries), label)
	} else {
		noun := "lines"
		if copied == 1 {
			noun = "line"
		}
		notice = fmt.Sprintf("Copied %s (%d %s, %s)", label, copied, noun, formatCopySize(len(payload)))
	}
	noticeCmd := m.setTimedNotice(notice)
	return tea.Batch(tea.SetClipboard(payload), noticeCmd)
}

// copySelectedTraceMarkdown copies the active or selected entry's full trace
// immediately as a sanitized GitHub-flavored Markdown table via OSC 52.
func (m *Model) copySelectedTraceMarkdown() tea.Cmd {
	traceID, entries, errNotice := m.resolveSelectedTraceForCopy()
	if errNotice != "" {
		return m.setTimedNotice(errNotice)
	}

	var tr *trace.Trace
	if m.trace != nil && m.trace.id == traceID && m.trace.tree != nil {
		tr = m.trace.tree
	} else {
		tr = trace.Build(traceID, entries)
		if m.store != nil {
			tr.ApplySlow(m.store.SlowStats())
		}
	}

	payload, copied, truncated := formatTraceMarkdownForCopy(tr, m.ascii, maxCopyBytes)
	if copied == 0 {
		if truncated {
			return m.setTimedNotice("Trace entry exceeds 1 MiB Markdown copy limit")
		}
		return m.setTimedNotice("Nothing to copy for trace")
	}
	if payload == "" {
		return m.setTimedNotice("Nothing to copy for trace")
	}

	label := m.theme.Icons.FormatTraceID(sanitizeInline(traceID), theme.MaxCompactTraceBadgeWidth)
	if label == "" {
		label = "trace"
	}

	var notice string
	if truncated {
		notice = fmt.Sprintf("Copied %d/%d rows of %s as Markdown (1 MiB limit)", copied, len(entries), label)
	} else {
		noun := "rows"
		if copied == 1 {
			noun = "row"
		}
		notice = fmt.Sprintf("Copied %s as Markdown (%d %s, %s)", label, copied, noun, formatCopySize(len(payload)))
	}
	noticeCmd := m.setTimedNotice(notice)
	return tea.Batch(tea.SetClipboard(payload), noticeCmd)
}

func (m *Model) copyEntry(entry store.StoredEntry, preferRaw bool) tea.Cmd {
	payload, kind := formatEntryForCopy(entry.Entry, preferRaw)
	if payload == "" {
		return m.setTimedNotice("Nothing to copy on selected line")
	}
	notice := fmt.Sprintf("Copied %s (%s)", kind, formatCopySize(len(payload)))
	noticeCmd := m.setTimedNotice(notice)
	return tea.Batch(tea.SetClipboard(payload), noticeCmd)
}

func (m Model) snapshotTraceForCopy(traceID string) []store.StoredEntry {
	if m.store == nil || traceID == "" {
		return nil
	}
	_, rawEntries := m.store.SnapshotTrace(traceID)
	if m.paused {
		if m.pausedAtSeq == 0 {
			return nil
		}
		end := sort.Search(len(rawEntries), func(i int) bool {
			return rawEntries[i].Seq > m.pausedAtSeq
		})
		rawEntries = rawEntries[:end]
	}
	return sortTraceEntriesChronologically(rawEntries)
}

// formatEntryForCopy returns the sanitized clipboard payload and a short human
// label ("JSON", "raw line", or "line") for e. It never returns unsanitized
// Raw text and never mutates e.Fields.
func formatEntryForCopy(e parser.Entry, preferRaw bool) (payload string, kind string) {
	if !preferRaw && e.HasStructuredFields() {
		if out, err := marshalSanitizedJSON(e.Fields); err == nil {
			return out, "JSON"
		}
	}

	src := e.Raw
	if src == "" {
		src = e.Message
		if e.Stack != "" {
			if src != "" {
				src += "\n" + e.Stack
			} else {
				src = e.Stack
			}
		}
	}
	clean := sanitizeCopyRaw(src)
	if preferRaw {
		return clean, "raw line"
	}
	return clean, "line"
}

// formatTraceForCopy formats chronologically sorted trace entries into
// newline-delimited sanitized lines (JSONL for JSON entries), capped at
// maxBytes on whole-entry boundaries so copied JSON stays valid.
func formatTraceForCopy(entries []store.StoredEntry, maxBytes int) (payload string, copied int, truncated bool) {
	if len(entries) == 0 {
		return "", 0, false
	}
	if maxBytes <= 0 {
		maxBytes = maxCopyBytes
	}

	var b strings.Builder
	for i := range entries {
		line, _ := formatEntryForCopy(entries[i].Entry, false)
		added := len(line)
		if copied > 0 {
			added++ // '\n' separator
		}
		if b.Len()+added > maxBytes {
			truncated = true
			break
		}
		if copied > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		copied++
	}
	return b.String(), copied, truncated
}

// formatTraceMarkdownForCopy formats a reconstructed trace as a sanitized
// GitHub-flavored Markdown table reusing internal/render's bounded formatter,
// capped at maxBytes on whole table-row boundaries.
func formatTraceMarkdownForCopy(tr *trace.Trace, ascii bool, maxBytes int) (payload string, copied int, truncated bool) {
	if maxBytes <= 0 {
		maxBytes = maxCopyBytes
	}
	out, copied, truncated := render.FormatTraceMarkdownBounded(tr, ascii, maxBytes)
	return strings.TrimRight(out, "\n"), copied, truncated
}

// sanitizeCopyRaw strips raw ANSI/C0/DEL/C1 control sequences (preserving
// '\t' and '\n') and JSON-escaped control sequences from untrusted raw text.
func sanitizeCopyRaw(s string) string {
	if s == "" {
		return ""
	}
	normalized := strings.ReplaceAll(s, "\r\n", "\n")
	return ingest.StripLineControl(normalized)
}

func marshalSanitizedJSON(fields map[string]any) (string, error) {
	return encodeSanitizedJSONMap(sanitizeJSONMap(fields))
}

func encodeSanitizedJSONMap(clean map[string]any) (string, error) {
	if clean == nil {
		clean = map[string]any{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(clean); err != nil {
		return "", err
	}
	out := strings.TrimSuffix(buf.String(), "\n")
	return ingest.StripControl(out), nil
}

// sanitizeJSONMap builds a fresh deep copy of src with all keys and nested
// values sanitized of control sequences so caller/store maps are never mutated.
func sanitizeJSONMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	cleaned := make(map[string]any, len(src))
	// Preserve already-clean keys first so a dirty key colliding after
	// stripping cannot clobber a clean key with the same name.
	for k, v := range src {
		if ingest.StripControl(k) == k {
			cleaned[k] = sanitizeJSONValue(v)
		}
	}
	for k, v := range src {
		cleanKey := ingest.StripControl(k)
		if cleanKey != k {
			if _, exists := cleaned[cleanKey]; !exists {
				cleaned[cleanKey] = sanitizeJSONValue(v)
			}
		}
	}
	return cleaned
}

func sanitizeJSONValue(v any) any {
	switch val := v.(type) {
	case nil, bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return val
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return strconv.FormatFloat(val, 'g', -1, 64)
		}
		return val
	case float32:
		if math.IsNaN(float64(val)) || math.IsInf(float64(val), 0) {
			return strconv.FormatFloat(float64(val), 'g', -1, 32)
		}
		return val
	case string:
		return ingest.StripControl(val)
	case json.Number:
		clean := strings.TrimSpace(ingest.StripControl(val.String()))
		if isValidJSONNumber(clean) {
			return json.Number(clean)
		}
		return clean
	case map[string]any:
		return sanitizeJSONMap(val)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = sanitizeJSONValue(elem)
		}
		return out
	default:
		return ingest.StripControl(fmt.Sprint(val))
	}
}

func isValidJSONNumber(s string) bool {
	if s == "" {
		return false
	}
	if s[0] != '-' && (s[0] < '0' || s[0] > '9') {
		return false
	}
	return json.Valid([]byte(s))
}

func formatCopySize(n int) string {
	return formatByteSize(int64(n))
}

func formatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1024*1024))
	}
}
