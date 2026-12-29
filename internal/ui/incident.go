package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/render"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/components/aichat"
)

const incidentFilenamePrefix = "tracepipe-incident-"

// latestAIRootCauseSummary returns the most recent completed assistant turn
// from the AI sidebar (joining multi-segment assistant responses separated by
// mid-turn tool/action pills in chronological order). Returns "" when no
// completed AI summary exists yet.
func (m Model) latestAIRootCauseSummary() string {
	items := m.ai.chat.Items()
	if len(items) == 0 {
		return ""
	}

	var segments []string
	foundAny := false
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it == nil {
			continue
		}
		if it.Kind == aichat.KindUser {
			if foundAny {
				break
			}
			continue
		}
		if it.Kind != aichat.KindAssistant {
			continue
		}
		if it.Streaming {
			continue
		}
		txt := strings.TrimSpace(render.SanitizeText(it.Content))
		if txt == "" {
			continue
		}
		foundAny = true
		segments = append(segments, txt)
	}
	if len(segments) == 0 {
		return ""
	}
	// Reverse segments back into chronological order.
	for i, j := 0, len(segments)-1; i < j; i, j = i+1, j-1 {
		segments[i], segments[j] = segments[j], segments[i]
	}
	return strings.Join(segments, "\n\n")
}

// resolveIncidentTrace locates the best trace for manual incident export:
// active/selected trace first (matching copySelectedTraceMarkdown), falling
// back to the AI sidebar's active/pinned trace context when the selected line
// carries no correlation ID.
func (m Model) resolveIncidentTrace() (*trace.Trace, string) {
	traceID, entries, errNotice := m.resolveSelectedTraceForCopy()
	if errNotice == "" && len(entries) > 0 {
		var tr *trace.Trace
		if m.trace != nil && m.trace.id == traceID && m.trace.tree != nil {
			tr = m.trace.tree
		} else {
			tr = trace.Build(traceID, entries)
			if m.store != nil {
				tr.ApplySlow(m.store.SlowStats())
			}
		}
		return tr, traceID
	}

	// Fallback to the AI sidebar's active or pinned trace context.
	var ctxTraceID string
	switch {
	case strings.HasPrefix(m.ai.ctxSource, "waterfall:"):
		ctxTraceID = strings.TrimPrefix(m.ai.ctxSource, "waterfall:")
	case strings.HasPrefix(m.ai.ctxSource, "trace:"):
		ctxTraceID = strings.TrimPrefix(m.ai.ctxSource, "trace:")
	}
	if ctxTraceID != "" {
		if snap := m.snapshotTraceForCopy(ctxTraceID); len(snap) > 0 {
			tr := trace.Build(ctxTraceID, snap)
			if m.store != nil {
				tr.ApplySlow(m.store.SlowStats())
			}
			return tr, ctxTraceID
		}
	}
	return nil, ""
}

func (m Model) buildIncidentMarkdown(maxBytes int) (payload, traceID string, traceRows int, truncated, ok bool) {
	summary := m.latestAIRootCauseSummary()
	tr, id := m.resolveIncidentTrace()
	if summary == "" && (tr == nil || len(tr.Spans) == 0) {
		return "", "", 0, false, false
	}

	var meta render.IncidentMetadata
	meta.TraceID = id
	if m.aiConfigured() || summary != "" {
		aiMeta := m.aiMetadata()
		meta.Provider = string(aiMeta.Provider)
		meta.Model = aiMeta.Model
	}

	out, rows, trunc := render.FormatIncidentMarkdownBounded(summary, tr, meta, m.ascii, maxBytes)
	if out == "" {
		return "", id, rows, trunc, false
	}
	return out, id, rows, trunc, true
}

// copyIncidentReportMarkdown is a manual user action (never exposed as an AI
// tool) that copies the latest AI root-cause summary + selected trace
// waterfall as sanitized GitHub-flavored Markdown via OSC 52.
func (m *Model) copyIncidentReportMarkdown() tea.Cmd {
	payload, traceID, traceRows, truncated, ok := m.buildIncidentMarkdown(maxCopyBytes)
	if !ok {
		if truncated {
			return m.setTimedNotice("Incident report exceeds 1 MiB clipboard limit")
		}
		return m.setTimedNotice("No AI summary or selected trace to export")
	}

	payload = strings.TrimRight(payload, "\n")
	label := "incident report"
	if traceID != "" {
		if short := m.theme.Icons.FormatTraceID(sanitizeInline(traceID), theme.MaxCompactTraceBadgeWidth); short != "" {
			label = "incident report " + short
		}
	}

	var notice string
	switch {
	case truncated:
		notice = fmt.Sprintf("Copied %s (%d waterfall rows, 1 MiB limit)", label, traceRows)
	case traceRows > 0:
		notice = fmt.Sprintf("Copied %s (%d rows, %s)", label, traceRows, formatCopySize(len(payload)))
	default:
		notice = fmt.Sprintf("Copied %s (%s)", label, formatCopySize(len(payload)))
	}
	return tea.Batch(tea.SetClipboard(payload), m.setTimedNotice(notice))
}

// openIncidentExportDialog is a manual user action (never exposed as an AI
// tool) that opens the overwrite-safe export modal prefilled with a safe
// `tracepipe-incident-*.md` filename to write the combined sanitized Markdown
// report without ever silently overwriting existing files.
func (m *Model) openIncidentExportDialog() tea.Cmd {
	if m.exportOpen {
		return m.export.Focus()
	}

	payload, traceID, traceRows, _, ok := m.buildIncidentMarkdown(0)
	if !ok {
		return m.setTimedNotice("No AI summary or selected trace to export")
	}

	var summary string
	switch {
	case traceID != "" && traceRows > 0:
		lbl := m.theme.Icons.FormatTraceID(sanitizeInline(traceID), theme.MaxCompactTraceBadgeWidth)
		summary = fmt.Sprintf("Exporting AI summary + %s waterfall (%d spans) as Markdown", lbl, traceRows)
	case traceID != "":
		lbl := m.theme.Icons.FormatTraceID(sanitizeInline(traceID), theme.MaxCompactTraceBadgeWidth)
		summary = fmt.Sprintf("Exporting AI summary + %s as Markdown", lbl)
	default:
		summary = "Exporting AI root-cause summary as Markdown"
	}

	m.exportSource = exportSource{
		isIncidentMarkdown: true,
		rawMarkdown:        payload,
	}
	m.exportOpen = true
	m.export.SetSize(m.width, m.height)
	defaultPath := defaultIncidentFilename(m.nowFn(), traceID)
	return m.export.OpenWithTitle(
		"Export Incident Report",
		"path/to/incident.md",
		defaultPath,
		formatByteSize(int64(len(payload))),
		summary,
	)
}

func defaultIncidentFilename(now time.Time, traceID string) string {
	ts := now.Format("20060102-150405")
	if safeID := sanitizeFilenameID(traceID); safeID != "" {
		return incidentFilenamePrefix + safeID + "-" + ts + ".md"
	}
	return incidentFilenamePrefix + ts + ".md"
}
