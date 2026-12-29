package render

import (
	"fmt"
	"strings"

	"github.com/aminshahid573/tracepipe/internal/trace"
)

// IncidentMetadata carries optional sanitized header fields for a manual
// Incident Export Markdown report.
type IncidentMetadata struct {
	Provider string
	Model    string
	TraceID  string
}

// FormatIncidentMarkdownBounded renders a manual Incident Export report
// combining the AI root-cause summary and the selected trace waterfall as
// sanitized GitHub-flavored Markdown.
//
// It reuses FormatTraceMarkdownBounded and SanitizeMarkdownCell so untrusted
// log fields, pipes, and ANSI/control sequences are stripped or escaped safely.
// When maxBytes > 0, the output is capped at maxBytes on whole table-row
// boundaries for the waterfall section.
func FormatIncidentMarkdownBounded(
	summary string,
	tr *trace.Trace,
	meta IncidentMetadata,
	ascii bool,
	maxBytes int,
) (out string, traceRows int, truncated bool) {
	cleanSummary := strings.TrimSpace(SanitizeText(summary))
	hasTrace := tr != nil && len(tr.Spans) > 0
	if cleanSummary == "" && !hasTrace {
		return "", 0, false
	}

	var prefix strings.Builder
	prefix.WriteString("## Incident Report\n\n")

	traceID := SanitizeInline(meta.TraceID)
	if traceID == "" && tr != nil {
		traceID = SanitizeInline(tr.ID)
	}
	provModel := strings.Trim(SanitizeInline(meta.Provider)+"/"+SanitizeInline(meta.Model), "/")

	var metaRows [][2]string
	if traceID != "" {
		metaRows = append(metaRows, [2]string{"Trace", "#" + shortTracePrefix(traceID) + " (`" + traceID + "`)"})
	}
	if tr != nil && len(tr.Spans) > 0 {
		durStr := "0ms"
		if totalDur, ok := traceTotalDuration(tr); ok {
			durStr = formatDuration(totalDur)
		}
		metaRows = append(metaRows, [2]string{"Waterfall", fmt.Sprintf("%d spans, %d errors, %s", len(tr.Spans), tr.ErrorCount, durStr)})
	}
	if provModel != "" {
		metaRows = append(metaRows, [2]string{"Assistant", provModel})
	}
	if len(metaRows) > 0 {
		prefix.WriteString("| Field | Value |\n")
		prefix.WriteString("| --- | --- |\n")
		for _, row := range metaRows {
			fmt.Fprintf(&prefix, "| %s | %s |\n", SanitizeMarkdownCell(row[0]), SanitizeMarkdownCell(row[1]))
		}
		prefix.WriteByte('\n')
	}

	prefix.WriteString("### AI Root-Cause Summary\n\n")
	if cleanSummary != "" {
		prefix.WriteString(cleanSummary)
		prefix.WriteString("\n")
	} else {
		prefix.WriteString("_No AI diagnosis generated yet._\n")
	}

	prefixStr := SanitizeText(prefix.String())
	if maxBytes > 0 && len(prefixStr) > maxBytes {
		return "", 0, true
	}

	if !hasTrace {
		return prefixStr, 0, false
	}

	sep := "\n"
	rem := 0
	if maxBytes > 0 {
		rem = maxBytes - len(prefixStr) - len(sep)
		if rem <= 0 {
			return prefixStr, 0, true
		}
	}

	traceMD, copied, traceTrunc := FormatTraceMarkdownBounded(tr, ascii, rem)
	if traceMD == "" {
		if maxBytes > 0 {
			return prefixStr, 0, true
		}
		return prefixStr, 0, false
	}

	return prefixStr + sep + traceMD, copied, traceTrunc
}
