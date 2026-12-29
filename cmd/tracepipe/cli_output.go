package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

const (
	// cliMinTwoColWidth is the minimum terminal width for side-by-side flag
	// descriptions; widths <= 0 or < cliMinTwoColWidth use a stacked
	// single-column layout so flag names are never wrapped or clipped.
	cliMinTwoColWidth = 48

	cliFlagColWidth = 20
	cliMaxDescWidth = 60
	cliMaxRuleWidth = 72
)

type cliOutputOpts struct {
	IsTTY   bool
	Width   int
	ASCII   bool
	NoColor bool
	Theme   *theme.Theme
}

type cliStyles struct {
	plain      bool
	theme      theme.Theme
	wordmark   string
	tagline    lipgloss.Style
	section    lipgloss.Style
	command    lipgloss.Style
	flag       lipgloss.Style
	desc       lipgloss.Style
	errPrefix  lipgloss.Style
	warnPrefix lipgloss.Style
	errText    lipgloss.Style
	version    lipgloss.Style
}

// resolveCLIStyles resolves independent color and glyph axes:
//   - Color is enabled iff opts.IsTTY && !opts.NoColor (and any explicit theme
//     is not NoColor); otherwise theme.NoColor() is used with zero ANSI escapes.
//   - Glyphs are ASCII iff opts.ASCII is true; otherwise Unicode icons are used.
//     ASCII mode still allows theme colors when color is enabled on a TTY.
func resolveCLIStyles(opts cliOutputOpts) cliStyles {
	colorOn := opts.IsTTY && !opts.NoColor
	var th theme.Theme
	if colorOn {
		if opts.Theme != nil {
			th = *opts.Theme
		} else {
			th = theme.Default(true)
		}
	} else {
		th = theme.NoColor()
	}
	th = th.WithASCII(opts.ASCII)

	if th.IsNoColor() {
		plain := lipgloss.NewStyle()
		return cliStyles{
			plain:      true,
			theme:      th,
			wordmark:   "tracepipe",
			tagline:    plain,
			section:    plain,
			command:    plain,
			flag:       plain,
			desc:       plain,
			errPrefix:  plain,
			warnPrefix: plain,
			errText:    plain,
			version:    plain,
		}
	}

	p := th.Palette
	return cliStyles{
		plain:      false,
		theme:      th,
		wordmark:   th.RenderBoldGradientText("tracepipe", p.Primary, p.Secondary, nil),
		tagline:    lipgloss.NewStyle().Foreground(p.FgMoreSubtle),
		section:    lipgloss.NewStyle().Bold(true).Foreground(p.Primary),
		command:    lipgloss.NewStyle().Foreground(p.FgBase),
		flag:       lipgloss.NewStyle().Bold(true).Foreground(p.Accent),
		desc:       lipgloss.NewStyle().Foreground(p.FgSubtle),
		errPrefix:  lipgloss.NewStyle().Bold(true).Foreground(p.Destructive),
		warnPrefix: lipgloss.NewStyle().Bold(true).Foreground(p.Warning),
		errText:    lipgloss.NewStyle().Foreground(p.FgBase),
		version:    lipgloss.NewStyle().Foreground(p.FgSubtle),
	}
}

func resolveTerminalWidth(f *os.File) int {
	if f != nil && isTerminalFile(f) {
		if w := terminalWidthFile(f); w > 0 {
			return w
		}
	}
	if raw := strings.TrimSpace(os.Getenv("COLUMNS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 0
}

type cliFlagDoc struct {
	spec string
	desc string
}

func cliFlagDocs() []cliFlagDoc {
	themes := strings.Join(theme.BuiltinNames(), ", ")
	return []cliFlagDoc{
		{
			spec: "--demo",
			desc: "Stream realistic mixed-service demo logs (ignores stdin; cannot be combined with input files).",
		},
		{
			spec: "--no-tui",
			desc: "Stream headless filter output to stdout instead of launching the TUI (supports --json, --md, --no-color).",
		},
		{
			spec: "--file <path>",
			desc: "Read log file or glob pattern to EOF (repeatable; ignores stdin). Combined with positional files, --file paths precede positional paths when breaking chronological ties.",
		},
		{
			spec: "--follow",
			desc: "Keep tailing input files for appended lines after initial EOF (handles truncation and rotation; cannot be combined with --demo or --no-tui).",
		},
		{
			spec: "--buffer <N>",
			desc: fmt.Sprintf("Maximum log entries kept in memory (default %d).", store.DefaultMaxEntries),
		},
		{
			spec: "--max-bytes <size>",
			desc: "Maximum estimated ring buffer bytes, e.g. 128MiB or 134217728 (default 128MiB).",
		},
		{
			spec: "--theme <name>",
			desc: fmt.Sprintf("Color theme (%s, no-color). Overrides NO_COLOR when set; defaults to auto dark/light detection (or NO_COLOR when set).", themes),
		},
		{
			spec: "--ascii",
			desc: "Use ASCII icons and borders instead of Unicode. Overrides TRACEPIPE_ASCII and locale/TERM auto-detection (--ascii=false forces Unicode).",
		},
		{
			spec: "--no-color",
			desc: "Disable ANSI color and styling (plain zero-ANSI output).",
		},
		{
			spec: "--json",
			desc: "Emit strict JSON output for headless subcommands (mutually exclusive with --md).",
		},
		{
			spec: "--md",
			desc: "Emit GitHub-flavored Markdown output for headless subcommands (mutually exclusive with --json).",
		},
		{
			spec: "--help, -h",
			desc: "Show this help message and exit.",
		},
		{
			spec: "--version",
			desc: `Print "tracepipe <version>" and exit.`,
		},
	}
}

var cliUsageCommands = []string{
	"<command> | tracepipe [flags]",
	"tracepipe [flags] <file> [file...]",
	"tracepipe --file <path> [--file <path>...]",
	"tracepipe --demo [flags]",
}

var cliSubcommandDocs = []cliFlagDoc{
	{
		spec: "trace <id> [file...]",
		desc: "Isolate a trace by exact or unambiguous prefix ID and render its span waterfall.",
	},
	{
		spec: "errors [file...]",
		desc: "Extract ERROR entries (--svc, --since, --group, --limit, --fail-on-error) as a table, JSON, or Markdown.",
	},
	{
		spec: "stats [file...]",
		desc: "Summarize stream entries, traces, error rates, per-service latency percentiles, and slowest traces.",
	},
	{
		spec: "diff <base> <target>",
		desc: "Compare two traces by exact or unambiguous prefix IDs and highlight regressions.",
	},
	{
		spec: "filter [file...]",
		desc: "Stream filtered entries (--svc, --lvl, --trace, --min-delta, --grep, --expr) as styled rows, plain text, JSONL, or Markdown.",
	},
	{
		spec: `ask "<question>"`,
		desc: "Ask the AI assistant to diagnose logs or traces (--trace, --redact, --json, --md).",
	},
	{
		spec: "completion <shell>",
		desc: "Generate shell completion script for bash, zsh, or fish.",
	},
}

func renderUsage(opts cliOutputOpts) string {
	st := resolveCLIStyles(opts)
	stacked := opts.Width <= 0 || opts.Width < cliMinTwoColWidth

	var b strings.Builder

	// Styled TTY header banner; plain fallback starts directly with Usage: so
	// piped/captured help stays crisp and compact.
	if !st.plain {
		if stacked {
			b.WriteString(st.wordmark)
			b.WriteByte('\n')
			b.WriteString(st.tagline.Render("Trace-first terminal explorer for piped JSON logs"))
			b.WriteByte('\n')
		} else {
			sep := st.theme.Icons.Sep
			if sep == "" {
				sep = " | "
			}
			b.WriteString(st.wordmark)
			b.WriteString(st.tagline.Render(sep + "Trace-first terminal explorer for piped JSON logs"))
			b.WriteByte('\n')
			ruleW := opts.Width
			if ruleW > cliMaxRuleWidth {
				ruleW = cliMaxRuleWidth
			}
			glyph := st.theme.Icons.HeaderRule
			if glyph == "" {
				glyph = "-"
			}
			b.WriteString(st.theme.RenderGradientRule(ruleW, glyph, st.theme.Palette.Primary, st.theme.Palette.Secondary, nil))
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}

	b.WriteString(st.section.Render("Usage:"))
	b.WriteByte('\n')
	for _, cmd := range cliUsageCommands {
		b.WriteString("  ")
		b.WriteString(st.command.Render(cmd))
		b.WriteByte('\n')
	}

	writeDocSection := func(title string, docs []cliFlagDoc) {
		b.WriteByte('\n')
		b.WriteString(st.section.Render(title))
		b.WriteByte('\n')
		if stacked {
			descW := opts.Width - 4
			for _, f := range docs {
				b.WriteString("  ")
				b.WriteString(st.flag.Render(f.spec))
				b.WriteByte('\n')
				lines := wrapWordsNoMidTokenSplit(f.desc, descW)
				for _, line := range lines {
					b.WriteString("    ")
					b.WriteString(st.desc.Render(line))
					b.WriteByte('\n')
				}
			}
			return
		}
		descW := opts.Width - (2 + cliFlagColWidth)
		if descW > cliMaxDescWidth {
			descW = cliMaxDescWidth
		}
		if descW < 24 {
			descW = 24
		}
		padPrefix := strings.Repeat(" ", 2+cliFlagColWidth)
		for _, f := range docs {
			lines := wrapWordsNoMidTokenSplit(f.desc, descW)
			b.WriteString("  ")
			b.WriteString(st.flag.Render(f.spec))
			pad := cliFlagColWidth - lipgloss.Width(f.spec)
			if pad < 2 {
				pad = 2
			}
			b.WriteString(strings.Repeat(" ", pad))
			b.WriteString(st.desc.Render(lines[0]))
			b.WriteByte('\n')
			for _, cont := range lines[1:] {
				b.WriteString(padPrefix)
				b.WriteString(st.desc.Render(cont))
				b.WriteByte('\n')
			}
		}
	}

	writeDocSection("Commands:", cliSubcommandDocs)
	writeDocSection("Flags:", cliFlagDocs())

	out := b.String()
	if st.plain {
		return ingest.StripControl(out)
	}
	return out
}

func renderVersion(ver string, opts cliOutputOpts) string {
	cleanVer := sanitizeCLIInline(ver)
	st := resolveCLIStyles(opts)
	if st.plain {
		return ingest.StripControl("tracepipe " + cleanVer + "\n")
	}
	return st.wordmark + " " + st.version.Render(cleanVer) + "\n"
}

func renderCLIError(msg string, opts cliOutputOpts) string {
	cleanMsg := sanitizeCLIInline(msg)
	st := resolveCLIStyles(opts)
	if st.plain {
		return ingest.StripControl("tracepipe: " + cleanMsg + "\n")
	}
	return st.errPrefix.Render("tracepipe:") + " " + st.errText.Render(cleanMsg) + "\n"
}

func renderCLIWarning(msg string, opts cliOutputOpts) string {
	cleanMsg := sanitizeCLIInline(msg)
	st := resolveCLIStyles(opts)
	if st.plain {
		return ingest.StripControl("tracepipe: warning: " + cleanMsg + "\n")
	}
	return st.warnPrefix.Render("tracepipe: warning:") + " " + st.errText.Render(cleanMsg) + "\n"
}

func writeUsage(w io.Writer) {
	writeUsageWithOpts(w, cliOutputOpts{NoColor: true, ASCII: theme.EnvASCII()})
}

func writeUsageWithOpts(w io.Writer, opts cliOutputOpts) {
	if w == nil {
		return
	}
	_, _ = io.WriteString(w, renderUsage(opts))
}

func writeVersionWithOpts(w io.Writer, ver string, opts cliOutputOpts) {
	if w == nil {
		return
	}
	_, _ = io.WriteString(w, renderVersion(ver, opts))
}

func writeCLIError(w io.Writer, msg string, opts cliOutputOpts) {
	if w == nil {
		return
	}
	_, _ = io.WriteString(w, renderCLIError(msg, opts))
}

func writeCLIWarning(w io.Writer, msg string, opts cliOutputOpts) {
	if w == nil {
		return
	}
	_, _ = io.WriteString(w, renderCLIWarning(msg, opts))
}

// wrapWordsNoMidTokenSplit wraps text at ASCII space boundaries so lines stay
// within maxW cells whenever possible, while never splitting or clipping any
// individual token (such as a flag name or theme identifier). When maxW <= 0,
// the original text is returned unwrapped on a single line.
func wrapWordsNoMidTokenSplit(text string, maxW int) []string {
	if text == "" {
		return []string{""}
	}
	if maxW <= 0 {
		return []string{text}
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	lines := make([]string, 0, 4)
	cur := words[0]
	curW := lipgloss.Width(cur)
	for _, w := range words[1:] {
		ww := lipgloss.Width(w)
		if curW+1+ww <= maxW {
			cur += " " + w
			curW += 1 + ww
		} else {
			lines = append(lines, cur)
			cur = w
			curW = ww
		}
	}
	lines = append(lines, cur)
	return lines
}

func sanitizeCLIInline(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}
