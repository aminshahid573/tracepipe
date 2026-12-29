package render

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"charm.land/lipgloss/v2"
)

// AskJSON is the strict --json schema for `tracepipe ask` defined in
// docs/spec.md and docs/milestones/M10.md.
type AskJSON struct {
	Question       string   `json:"question"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model"`
	ToolsUsed      []string `json:"tools_used"`
	CitedTraces    []string `json:"cited_traces"`
	AnswerMarkdown string   `json:"answer_markdown"`
}

// AskReport holds the structured output of a headless `tracepipe ask` run.
type AskReport struct {
	Question       string
	Provider       string
	Model          string
	Locality       string
	Redacted       bool
	ToolsUsed      []string
	CitedTraces    []string
	AnswerMarkdown string
}

// AskRedactReport holds the dry-run redaction output for `tracepipe ask --redact`.
type AskRedactReport struct {
	Source          string
	OriginalBytes   int
	IncludedBytes   int
	EstimatedTokens int
	Truncated       bool
	OmittedBytes    int
	OmittedLines    int
	RedactedTotal   int
	ByCategory      map[string]int
	FramedText      string
}

// BuildAskJSON converts report into the exact strict JSON schema for
// `tracepipe ask --json`, sanitizing untrusted strings and ensuring slice
// fields always encode as [] rather than null.
func BuildAskJSON(report AskReport) AskJSON {
	tools := make([]string, 0, len(report.ToolsUsed))
	for _, t := range report.ToolsUsed {
		if clean := SanitizeInline(t); clean != "" {
			tools = append(tools, clean)
		}
	}

	cited := make([]string, 0, len(report.CitedTraces))
	seen := make(map[string]struct{}, len(report.CitedTraces))
	for _, id := range report.CitedTraces {
		clean := SanitizeInline(id)
		if clean == "" {
			continue
		}
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		cited = append(cited, clean)
	}

	return AskJSON{
		Question:       SanitizeInline(report.Question),
		Provider:       SanitizeInline(report.Provider),
		Model:          SanitizeInline(report.Model),
		ToolsUsed:      tools,
		CitedTraces:    cited,
		AnswerMarkdown: strings.TrimSpace(SanitizeText(report.AnswerMarkdown)),
	}
}

// RenderAsk writes a headless `tracepipe ask` result to w according to opts:
//   - FormatJSON: strict AskJSON schema, zero ANSI.
//   - FormatMarkdown: plain sanitized Markdown answer to stdout, zero ANSI.
//   - FormatPlain / piped / --no-color: plain sanitized text, zero ANSI.
//   - FormatTTY: Lip Gloss styled header + sanitized answer.
func RenderAsk(w io.Writer, report AskReport, opts Options) error {
	if w == nil {
		return ErrNilWriter
	}
	switch opts.EffectiveFormat() {
	case FormatJSON:
		return WriteJSON(w, BuildAskJSON(report))
	case FormatMarkdown:
		md := strings.TrimSpace(SanitizeText(report.AnswerMarkdown))
		if md == "" {
			return nil
		}
		_, err := io.WriteString(w, md+"\n")
		return err
	default:
		_, err := io.WriteString(w, renderAskTerminal(report, opts))
		return err
	}
}

func renderAskTerminal(report AskReport, opts Options) string {
	th := opts.ResolvedTheme()
	answer := strings.TrimSpace(SanitizeText(report.AnswerMarkdown))

	if th.IsNoColor() {
		if answer == "" {
			return ""
		}
		return SanitizeText(answer + "\n")
	}

	p := th.Palette
	sep := " · "
	if th.IsASCII() {
		sep = " | "
	}

	wordmark := th.RenderBoldGradientText("tracepipe", p.Primary, p.Secondary, nil)
	badge := lipgloss.NewStyle().Bold(true).Foreground(p.Primary).Render("ASK")
	metaStyle := lipgloss.NewStyle().Foreground(p.FgSubtle)
	sepStyle := lipgloss.NewStyle().Foreground(p.Separator)

	var b strings.Builder
	b.WriteString(wordmark)
	b.WriteByte(' ')
	b.WriteString(badge)

	provModel := strings.Trim(SanitizeInline(report.Provider)+"/"+SanitizeInline(report.Model), "/")
	if provModel != "" {
		b.WriteString(sepStyle.Render(sep))
		b.WriteString(metaStyle.Render(provModel))
	}
	if loc := SanitizeInline(report.Locality); loc != "" {
		b.WriteString(sepStyle.Render(sep))
		b.WriteString(metaStyle.Render(loc))
	}
	if report.Redacted {
		b.WriteString(sepStyle.Render(sep))
		b.WriteString(lipgloss.NewStyle().Foreground(p.Success).Render("redacted"))
	}
	b.WriteByte('\n')

	ruleW := opts.Width
	if ruleW <= 0 || ruleW > 80 {
		ruleW = 60
	}
	diagGlyph := th.Icons.HeaderDiag
	if diagGlyph == "" {
		diagGlyph = "/"
	}
	b.WriteString(th.RenderGradientRule(ruleW, diagGlyph, p.Primary, p.Secondary, nil))
	b.WriteByte('\n')
	if answer != "" {
		b.WriteString(answer)
		b.WriteByte('\n')
	}
	return b.String()
}

// RenderAskRedacted writes the `--redact` dry-run summary and redacted framed
// context to w without ever calling an AI provider.
func RenderAskRedacted(w io.Writer, report AskRedactReport, opts Options) error {
	if w == nil {
		return ErrNilWriter
	}
	th := opts.ResolvedTheme()
	plain := th.IsNoColor()

	var summary strings.Builder
	fmt.Fprintf(&summary, "Redacted dry-run context (no provider called): %d/%d bytes (~%d tokens)",
		report.IncludedBytes, report.OriginalBytes, report.EstimatedTokens)
	if report.Truncated {
		fmt.Fprintf(&summary, " [truncated: omitted %d bytes, %d lines]", report.OmittedBytes, report.OmittedLines)
	}
	summary.WriteByte('\n')

	if report.RedactedTotal > 0 {
		cats := make([]string, 0, len(report.ByCategory))
		for k, n := range report.ByCategory {
			if n > 0 {
				cats = append(cats, k)
			}
		}
		sort.Strings(cats)
		parts := make([]string, 0, len(cats))
		for _, k := range cats {
			parts = append(parts, fmt.Sprintf("%s=%d", SanitizeInline(k), report.ByCategory[k]))
		}
		fmt.Fprintf(&summary, "Redactions: %d (%s)\n", report.RedactedTotal, strings.Join(parts, ", "))
	} else {
		summary.WriteString("Redactions: 0\n")
	}

	framed := strings.TrimRight(SanitizeText(report.FramedText), "\n")

	if plain {
		var out strings.Builder
		out.WriteString(SanitizeText(summary.String()))
		if framed != "" {
			out.WriteByte('\n')
			out.WriteString(framed)
			out.WriteByte('\n')
		}
		_, err := io.WriteString(w, out.String())
		return err
	}

	p := th.Palette
	hdrStyle := lipgloss.NewStyle().Bold(true).Foreground(p.Primary)
	metaStyle := lipgloss.NewStyle().Foreground(p.FgSubtle)
	var out strings.Builder
	lines := strings.Split(strings.TrimSuffix(summary.String(), "\n"), "\n")
	if len(lines) > 0 {
		out.WriteString(hdrStyle.Render(SanitizeInline(lines[0])))
		out.WriteByte('\n')
	}
	for _, l := range lines[1:] {
		out.WriteString(metaStyle.Render(SanitizeInline(l)))
		out.WriteByte('\n')
	}
	if framed != "" {
		out.WriteByte('\n')
		out.WriteString(framed)
		out.WriteByte('\n')
	}
	_, err := io.WriteString(w, out.String())
	return err
}
