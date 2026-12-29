package ui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/filter"
	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/ui/overlays"
)

const (
	exportFilenamePrefix = "tracepipe-export-"
	maxExportIDLen       = 32
	exportWriteBufBytes  = 64 * 1024
)

// renameExportFile replaces dst with src during explicit overwrite exports.
// Declared as a variable so tests can exercise atomic-rename failure paths
// (for example on Windows when replacing an existing/locked file).
var renameExportFile = os.Rename

// ExportResultMsg delivers the result of an asynchronous JSONL export command
// for generation Gen.
type ExportResultMsg struct {
	Gen            uint64
	Path           string
	Count          int
	Bytes          int64
	NeedsOverwrite bool
	IsIncident     bool
	Err            error
}

// exportSource captures an immutable description of the entries to export at
// the time the export dialog is opened.
type exportSource struct {
	// isIncidentMarkdown writes pre-sanitized GitHub-flavored Markdown (AI
	// summary + trace waterfall) using the same overwrite-safe atomic flow.
	isIncidentMarkdown bool
	rawMarkdown        string

	// entries holds a defensive snapshot for bounded views (context, trace,
	// waterfall). When useSnapshot is true, export writes entries directly.
	entries     []store.StoredEntry
	useSnapshot bool

	// store + matcher + upperSeq drive streaming chunked export for the main
	// buffer view (unfiltered or filtered, respecting pause upper bound).
	store       *store.Store
	matcher     filter.Matcher
	hasMatcher  bool
	paused      bool
	pausedAtSeq uint64
}

// ExportOpen reports whether the JSONL export modal dialog is currently visible.
func (m Model) ExportOpen() bool { return m.exportOpen }

// Export returns a value copy of the JSONL export overlay model.
func (m Model) Export() overlays.Export { return m.export }

// ExportGen returns the current asynchronous export generation counter.
func (m Model) ExportGen() uint64 { return m.exportGen }

// openExportDialog snapshots the active view's export scope and opens the
// JSONL export modal, or shows a timed footer notice when the view is known to
// contain zero entries.
func (m *Model) openExportDialog() tea.Cmd {
	if m.exportOpen {
		return m.export.Focus()
	}

	src, titleInfo, summary, traceID, ok := m.buildExportSource()
	if !ok {
		return m.setTimedNotice("No entries to export")
	}

	m.exportSource = src
	m.exportOpen = true
	m.export.SetSize(m.width, m.height)
	defaultPath := defaultExportFilename(m.nowFn(), traceID)
	return m.export.Open(defaultPath, titleInfo, summary)
}

func (m *Model) closeExportDialog() {
	m.cancelInFlightExport()
	m.exportOpen = false
	m.export.Close()
	m.exportSource = exportSource{}
}

func (m *Model) cancelInFlightExport() {
	m.exportGen++
	if m.exportCancel != nil {
		m.exportCancel()
		m.exportCancel = nil
	}
	m.export.SetExporting(false)
}

func (m Model) buildExportSource() (src exportSource, titleInfo, summary, traceID string, ok bool) {
	switch {
	case m.contextActive():
		if len(m.context.entries) == 0 {
			return exportSource{}, "", "", "", false
		}
		snap := make([]store.StoredEntry, len(m.context.entries))
		copy(snap, m.context.entries)
		n := len(snap)
		if m.context.scope == ContextScopeTrace {
			traceID = m.context.scopeValue
		}
		return exportSource{
			entries:     snap,
			useSnapshot: true,
		}, formatLineCount(n), fmt.Sprintf("Exporting %s from context (%s)", formatEntryCount(n), m.contextScopeLabel()), traceID, true

	case m.waterfallActive():
		if len(m.trace.entries) == 0 {
			return exportSource{}, "", "", "", false
		}
		snap := make([]store.StoredEntry, len(m.trace.entries))
		copy(snap, m.trace.entries)
		n := len(snap)
		label := m.theme.Icons.FormatTraceID(sanitizeInline(m.trace.id), theme.MaxCompactTraceBadgeWidth)
		if label == "" {
			label = "trace"
		}
		return exportSource{
			entries:     snap,
			useSnapshot: true,
		}, formatLineCount(n), fmt.Sprintf("Exporting %s from trace %s", formatEntryCount(n), label), m.trace.id, true

	case m.traceActive():
		if len(m.trace.filtered) == 0 {
			return exportSource{}, "", "", "", false
		}
		snap := make([]store.StoredEntry, len(m.trace.filtered))
		copy(snap, m.trace.filtered)
		n := len(snap)
		label := m.theme.Icons.FormatTraceID(sanitizeInline(m.trace.id), theme.MaxCompactTraceBadgeWidth)
		if label == "" {
			label = "trace"
		}
		if m.filterActive() {
			summary = fmt.Sprintf("Exporting %s filtered from trace %s", formatEntryCount(n), label)
		} else {
			summary = fmt.Sprintf("Exporting %s from trace %s", formatEntryCount(n), label)
		}
		return exportSource{
			entries:     snap,
			useSnapshot: true,
		}, formatLineCount(n), summary, m.trace.id, true

	default:
		if m.store == nil {
			return exportSource{}, "", "", "", false
		}
		if m.paused && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
			return exportSource{}, "", "", "", false
		}
		if !m.paused && m.stats.LiveEntries == 0 {
			return exportSource{}, "", "", "", false
		}

		filtered := m.filterActive()
		if filtered && !m.filter.pending && m.table.TotalRows() == 0 {
			return exportSource{}, "", "", "", false
		}

		src = exportSource{
			store:       m.store,
			hasMatcher:  filtered,
			paused:      m.paused,
			pausedAtSeq: m.pausedAtSeq,
		}
		if filtered {
			src.matcher = m.activeFilterMatcher()
			if m.filter.pending && !m.filter.hasCachedSeqs {
				titleInfo = "filtered"
				summary = "Exporting filtered view (" + m.activeFilterSummary() + ")"
			} else {
				n := m.table.TotalRows()
				titleInfo = formatLineCount(n)
				summary = fmt.Sprintf("Exporting %s (%s)", formatEntryCount(n), m.activeFilterSummary())
			}
		} else {
			n := m.visibleSourceCount()
			titleInfo = formatLineCount(n)
			if m.paused {
				summary = fmt.Sprintf("Exporting %s (paused snapshot)", formatEntryCount(n))
			} else {
				summary = fmt.Sprintf("Exporting %s from current view", formatEntryCount(n))
			}
		}
		return src, titleInfo, summary, "", true
	}
}

func (m Model) updateExportKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.export.Stage() == overlays.ExportStageConfirmOverwrite {
		if key.Matches(msg, m.keys.Back) {
			cmd := m.export.CancelOverwrite()
			return m, cmd
		}
		switch msg.String() {
		case "y", "Y", "shift+y":
			return m, m.startExport(m.export.ConfirmPath(), true)
		case "n", "N", "shift+n":
			cmd := m.export.CancelOverwrite()
			return m, cmd
		case "left", "right", "tab", "shift+tab":
			m.export.ToggleConfirm()
			return m, nil
		case "enter", "space":
			if m.export.SelectedOverwrite() {
				return m, m.startExport(m.export.ConfirmPath(), true)
			}
			cmd := m.export.CancelOverwrite()
			return m, cmd
		}
		return m, nil
	}

	switch {
	case key.Matches(msg, m.keys.Back):
		m.closeExportDialog()
		return m, nil

	case key.Matches(msg, m.keys.Confirm):
		if m.export.Exporting() {
			return m, nil
		}
		path := m.export.Path()
		if path == "" {
			cmd := m.export.SetError("Enter a file path")
			return m, cmd
		}
		return m, m.startExport(path, false)
	}

	if m.export.Exporting() {
		return m, nil
	}
	cmd := m.export.UpdateInput(msg)
	return m, cmd
}

func (m *Model) startExport(path string, overwrite bool) tea.Cmd {
	m.cancelInFlightExport()
	expCtx, cancel := context.WithCancel(m.ctx)
	m.exportCancel = cancel
	gen := m.exportGen
	m.export.SetExporting(true)
	return exportJSONLCmd(expCtx, m.exportSource, path, overwrite, gen)
}

func (m Model) handleExportResult(msg ExportResultMsg) (tea.Model, tea.Cmd) {
	if m.quitting || !m.exportOpen || msg.Gen != m.exportGen {
		return m, nil
	}
	if m.exportCancel != nil {
		m.exportCancel()
		m.exportCancel = nil
	}
	m.export.SetExporting(false)

	if msg.NeedsOverwrite {
		m.export.EnterOverwriteConfirm(msg.Path)
		return m, nil
	}
	if msg.Err != nil {
		cmd := m.export.SetError(msg.Err.Error())
		return m, cmd
	}

	m.exportOpen = false
	m.export.Close()
	m.exportSource = exportSource{}
	var notice string
	if msg.IsIncident {
		notice = fmt.Sprintf("Exported incident report to %s (%s)",
			sanitizeInline(msg.Path),
			formatByteSize(msg.Bytes),
		)
	} else {
		notice = fmt.Sprintf("Exported %s to %s (%s)",
			formatLineCount(msg.Count),
			sanitizeInline(msg.Path),
			formatByteSize(msg.Bytes),
		)
	}
	return m, m.setTimedNotice(notice)
}

// defaultExportFilename builds a safe default .jsonl filename using a fixed
// prefix, optional trace ID restricted to [A-Za-z0-9._-], and a timestamp.
func defaultExportFilename(now time.Time, traceID string) string {
	ts := now.Format("20060102-150405")
	if safeID := sanitizeFilenameID(traceID); safeID != "" {
		return exportFilenamePrefix + safeID + "-" + ts + ".jsonl"
	}
	return exportFilenamePrefix + ts + ".jsonl"
}

// sanitizeFilenameID strips control sequences and retains only [A-Za-z0-9._-],
// collapsing repeated dots and trimming leading/trailing punctuation so
// untrusted trace IDs can never inject path separators or traversal.
func sanitizeFilenameID(id string) string {
	clean := ingest.StripControl(id)
	var b strings.Builder
	for i := 0; i < len(clean) && b.Len() < maxExportIDLen; i++ {
		c := clean[i]
		if (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' {
			b.WriteByte(c)
		}
	}
	s := b.String()
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", ".")
	}
	return strings.Trim(s, ".-_")
}

// formatEntryForJSONL formats a single parser.Entry as one sanitized compact
// JSON object line (without trailing newline) so every exported line parses as
// valid JSONL. It never mutates e.Fields.
func formatEntryForJSONL(e parser.Entry) (string, error) {
	if e.HasStructuredFields() {
		clean := sanitizeJSONMap(e.Fields)
		if clean == nil {
			clean = map[string]any{}
		}
		if e.Stack != "" {
			if _, exists := clean["stack"]; !exists {
				clean["stack"] = sanitizeCopyRaw(e.Stack)
			}
		}
		if e.HasTime {
			if _, _, _, hasTimeField := e.RawTimeField(); !hasTimeField {
				if _, exists := clean["time"]; !exists {
					clean["time"] = e.Time.Format(time.RFC3339Nano)
				}
			}
		}
		if e.Service != "" && !hasAnyJSONKey(clean, "service", "service.name", "app", "logger", "name") {
			clean["service"] = ingest.StripControl(e.Service)
		}
		if e.Level != parser.LevelUnknown && !hasAnyJSONKey(clean, "level", "lvl", "severity", "log.level") {
			clean["level"] = e.Level.String()
		}
		if out, err := encodeSanitizedJSONMap(clean); err == nil {
			return out, nil
		}
	}
	return formatRawEntryForJSONL(e)
}

func formatRawEntryForJSONL(e parser.Entry) (string, error) {
	obj := make(map[string]any, 10)
	if e.HasTime {
		obj["time"] = e.Time.Format(time.RFC3339Nano)
	}
	if e.Level != parser.LevelUnknown {
		obj["level"] = e.Level.String()
	}
	if e.Service != "" {
		obj["service"] = ingest.StripControl(e.Service)
	}
	if e.TraceID != "" {
		obj["trace_id"] = ingest.StripControl(e.TraceID)
	}
	if e.SpanID != "" {
		obj["span_id"] = ingest.StripControl(e.SpanID)
	}
	if e.ParentSpanID != "" {
		obj["parent_span_id"] = ingest.StripControl(e.ParentSpanID)
	}
	if e.HasDuration {
		obj["duration_ms"] = float64(e.Duration) / float64(time.Millisecond)
	}
	if e.HasStartTime {
		obj["start_time"] = e.StartTime.Format(time.RFC3339Nano)
	}
	if msg := ingest.StripControl(e.Message); msg != "" {
		obj["msg"] = msg
	}
	if e.Stack != "" {
		obj["stack"] = sanitizeCopyRaw(e.Stack)
	}
	if e.Raw != "" {
		obj["raw"] = sanitizeCopyRaw(e.Raw)
	}
	if e.Source != "" {
		obj["source"] = ingest.StripControl(e.Source)
	}
	if e.Truncated {
		obj["truncated"] = true
	}
	return marshalSanitizedJSON(obj)
}

func hasAnyJSONKey(fields map[string]any, keys ...string) bool {
	for _, k := range keys {
		if _, ok := parser.LookupField(fields, k); ok {
			return true
		}
	}
	return false
}

func exportJSONLCmd(
	ctx context.Context,
	src exportSource,
	path string,
	overwrite bool,
	gen uint64,
) tea.Cmd {
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		if src.isIncidentMarkdown {
			written, needsOverwrite, err := writeExportText(ctx, src.rawMarkdown, path, overwrite)
			if ctx.Err() != nil {
				return nil
			}
			return ExportResultMsg{
				Gen:            gen,
				Path:           path,
				Bytes:          written,
				NeedsOverwrite: needsOverwrite,
				IsIncident:     true,
				Err:            err,
			}
		}
		count, written, needsOverwrite, err := writeExportJSONL(ctx, src, path, overwrite)
		if ctx.Err() != nil {
			return nil
		}
		return ExportResultMsg{
			Gen:            gen,
			Path:           path,
			Count:          count,
			Bytes:          written,
			NeedsOverwrite: needsOverwrite,
			Err:            err,
		}
	}
}

func writeExportText(
	ctx context.Context,
	content string,
	path string,
	overwrite bool,
) (written int64, needsOverwrite bool, err error) {
	if path == "" {
		return 0, false, errors.New("empty file path")
	}
	if strings.TrimSpace(content) == "" {
		return 0, false, errors.New("nothing to export")
	}
	if ctx.Err() != nil {
		return 0, false, ctx.Err()
	}

	var (
		file         *os.File
		createdPath  string
		tempPath     string
		cleanupOnErr = func() {
			if file != nil {
				_ = file.Close()
				file = nil
			}
			if createdPath != "" {
				_ = os.Remove(createdPath)
				createdPath = ""
			}
		}
	)

	if !overwrite {
		f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr != nil {
			if errors.Is(openErr, os.ErrExist) {
				if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
					return 0, false, fmt.Errorf("path is a directory: %s", path)
				}
				return 0, true, nil
			}
			return 0, false, openErr
		}
		file = f
		createdPath = path
	} else {
		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return 0, false, fmt.Errorf("path is a directory: %s", path)
		}
		dir := filepath.Dir(path)
		tmp, tmpErr := os.CreateTemp(dir, ".tracepipe-incident-*.tmp")
		if tmpErr != nil {
			return 0, false, tmpErr
		}
		file = tmp
		tempPath = tmp.Name()
		createdPath = tempPath
	}

	n, wErr := file.WriteString(content)
	if wErr != nil {
		cleanupOnErr()
		return 0, false, wErr
	}
	written = int64(n)

	if err = file.Sync(); err != nil {
		cleanupOnErr()
		return 0, false, err
	}
	if err = file.Close(); err != nil {
		file = nil
		cleanupOnErr()
		return 0, false, err
	}
	file = nil

	if ctx.Err() != nil {
		cleanupOnErr()
		return 0, false, ctx.Err()
	}

	if overwrite {
		if err = renameExportFile(tempPath, path); err != nil {
			cleanupOnErr()
			return 0, false, fmt.Errorf("replace existing file: %w", err)
		}
	}
	createdPath = ""
	return written, false, nil
}

func writeExportJSONL(
	ctx context.Context,
	src exportSource,
	path string,
	overwrite bool,
) (count int, written int64, needsOverwrite bool, err error) {
	if path == "" {
		return 0, 0, false, errors.New("empty file path")
	}

	var (
		file         *os.File
		bw           *bufio.Writer
		createdPath  string // path created exclusively by this call; only this path may be removed on failure
		tempPath     string
		opened       bool
		cleanupOnErr = func() {
			if file != nil {
				_ = file.Close()
				file = nil
			}
			if createdPath != "" {
				_ = os.Remove(createdPath)
				createdPath = ""
			}
		}
	)

	openDest := func() (bool, error) {
		if opened {
			return false, nil
		}
		if !overwrite {
			f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if openErr != nil {
				if errors.Is(openErr, os.ErrExist) {
					if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
						return false, fmt.Errorf("path is a directory: %s", path)
					}
					return true, nil
				}
				return false, openErr
			}
			file = f
			createdPath = path
			bw = bufio.NewWriterSize(f, exportWriteBufBytes)
			opened = true
			return false, nil
		}

		if info, statErr := os.Stat(path); statErr == nil && info.IsDir() {
			return false, fmt.Errorf("path is a directory: %s", path)
		}
		dir := filepath.Dir(path)
		tmp, tmpErr := os.CreateTemp(dir, ".tracepipe-export-*.tmp")
		if tmpErr != nil {
			return false, tmpErr
		}
		file = tmp
		tempPath = tmp.Name()
		createdPath = tempPath
		bw = bufio.NewWriterSize(tmp, exportWriteBufBytes)
		opened = true
		return false, nil
	}

	writeEntry := func(e parser.Entry) (bool, error) {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if !opened {
			exists, openErr := openDest()
			if exists || openErr != nil {
				return exists, openErr
			}
		}
		line, fmtErr := formatEntryForJSONL(e)
		if fmtErr != nil {
			return false, fmtErr
		}
		n, wErr := bw.WriteString(line)
		if wErr != nil {
			return false, wErr
		}
		if wErr = bw.WriteByte('\n'); wErr != nil {
			return false, wErr
		}
		count++
		written += int64(n + 1)
		return false, nil
	}

	if src.useSnapshot {
		for i := range src.entries {
			exists, wErr := writeEntry(src.entries[i].Entry)
			if exists {
				cleanupOnErr()
				return 0, 0, true, nil
			}
			if wErr != nil {
				cleanupOnErr()
				return 0, 0, false, wErr
			}
		}
	} else if src.store != nil {
		initial := src.store.Stats()
		scanEnd := initial.NewestSeq
		if src.paused {
			if src.pausedAtSeq == 0 {
				scanEnd = 0
			} else if src.pausedAtSeq < scanEnd {
				scanEnd = src.pausedAtSeq
			}
		}
		if scanEnd > 0 && initial.LiveEntries > 0 && initial.OldestSeq <= scanEnd {
			afterSeq := uint64(0)
			for {
				if ctx.Err() != nil {
					cleanupOnErr()
					return 0, 0, false, ctx.Err()
				}
				chunk, _ := src.store.Since(afterSeq, filterScanChunkSize)
				if len(chunk) == 0 {
					break
				}
				done := false
				lastSeq := afterSeq
				for i := range chunk {
					e := chunk[i]
					if e.Seq > scanEnd {
						done = true
						break
					}
					lastSeq = e.Seq
					if src.hasMatcher && !src.matcher.MatchEntry(e.Entry) {
						continue
					}
					exists, wErr := writeEntry(e.Entry)
					if exists {
						cleanupOnErr()
						return 0, 0, true, nil
					}
					if wErr != nil {
						cleanupOnErr()
						return 0, 0, false, wErr
					}
				}
				if done || lastSeq >= scanEnd {
					break
				}
				afterSeq = lastSeq
			}
		}
	}

	if count == 0 {
		cleanupOnErr()
		return 0, 0, false, errors.New("no entries to export")
	}

	if err = bw.Flush(); err != nil {
		cleanupOnErr()
		return 0, 0, false, err
	}
	if err = file.Sync(); err != nil {
		cleanupOnErr()
		return 0, 0, false, err
	}
	if err = file.Close(); err != nil {
		file = nil
		cleanupOnErr()
		return 0, 0, false, err
	}
	file = nil

	if ctx.Err() != nil {
		cleanupOnErr()
		return 0, 0, false, ctx.Err()
	}

	if overwrite {
		if err = renameExportFile(tempPath, path); err != nil {
			cleanupOnErr()
			return 0, 0, false, fmt.Errorf("replace existing file: %w", err)
		}
		createdPath = ""
	} else {
		createdPath = ""
	}

	return count, written, false, nil
}

func formatLineCount(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

func formatEntryCount(n int) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}
