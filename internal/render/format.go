// Package render provides shared headless CLI output formatting, theme
// resolution, control-sequence sanitization, and JSON/JSONL encoding helpers.
package render

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

// Format identifies the requested or effective output mode for headless CLI
// subcommands.
type Format uint8

const (
	// FormatAuto selects Lip Gloss TTY styling when stdout is a color-enabled
	// terminal, and plain zero-ANSI output otherwise.
	FormatAuto Format = iota
	// FormatPlain forces plain zero-ANSI text output.
	FormatPlain
	// FormatTTY selects Lip Gloss styled output using the resolved theme
	// unless color is disabled by NoColor or a no-color theme.
	FormatTTY
	// FormatJSON emits strict JSON (or JSONL for streaming commands).
	FormatJSON
	// FormatMarkdown emits GitHub-flavored Markdown.
	FormatMarkdown
)

// String returns the canonical short name of f.
func (f Format) String() string {
	switch f {
	case FormatAuto:
		return "auto"
	case FormatPlain:
		return "plain"
	case FormatTTY:
		return "tty"
	case FormatJSON:
		return "json"
	case FormatMarkdown:
		return "md"
	default:
		return "unknown"
	}
}

// Options configures headless CLI rendering across TTY, plain, JSON, and
// Markdown output modes.
type Options struct {
	Format   Format
	IsTTY    bool
	Width    int
	ASCII    bool
	NoColor  bool
	Theme    *theme.Theme
	Location *time.Location
}

// EffectiveFormat resolves FormatAuto (and FormatTTY with color disabled) into
// the concrete output format to emit.
func (o Options) EffectiveFormat() Format {
	switch o.Format {
	case FormatJSON, FormatMarkdown, FormatPlain:
		return o.Format
	case FormatTTY:
		if o.colorDisabled() {
			return FormatPlain
		}
		return FormatTTY
	default:
		if o.IsTTY && !o.colorDisabled() {
			return FormatTTY
		}
		return FormatPlain
	}
}

// Styled reports whether ANSI/Lip Gloss terminal styling is enabled.
func (o Options) Styled() bool {
	return o.EffectiveFormat() == FormatTTY
}

// ResolvedTheme returns the active theme with the ASCII icon axis applied.
// When Styled() is false, it always returns theme.NoColor() so callers never
// emit ANSI sequences.
func (o Options) ResolvedTheme() theme.Theme {
	if !o.Styled() {
		return theme.NoColor().WithASCII(o.ASCII)
	}
	if o.Theme != nil {
		return o.Theme.WithASCII(o.ASCII)
	}
	return theme.Default(true).WithASCII(o.ASCII)
}

func (o Options) colorDisabled() bool {
	return o.NoColor || (o.Theme != nil && o.Theme.IsNoColor())
}

// SanitizeText strips ANSI and other control sequences from untrusted log text
// while keeping printable characters and line breaks intact.
func SanitizeText(s string) string {
	return ingest.StripControl(s)
}

// SanitizeInline strips ANSI and control sequences and collapses CR/LF/TAB
// characters to single spaces so untrusted text stays safely on one line.
func SanitizeInline(s string) string {
	clean := ingest.StripControl(s)
	if !strings.ContainsAny(clean, "\r\n\t") {
		return clean
	}
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(clean)
}

// SanitizeMarkdownCell sanitizes untrusted text for a single-line GitHub-
// flavored Markdown table cell, escaping pipe delimiters.
func SanitizeMarkdownCell(s string) string {
	clean := SanitizeInline(s)
	if !strings.Contains(clean, "|") {
		return clean
	}
	return strings.ReplaceAll(clean, "|", `\|`)
}

// ErrNilWriter is returned when a JSON writer helper is called with a nil writer.
var ErrNilWriter = errors.New("render: nil writer")

// WriteJSON encodes v as indented strict JSON with HTML escaping disabled.
func WriteJSON(w io.Writer, v any) error {
	if w == nil {
		return ErrNilWriter
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// WriteJSONLine encodes v as a single compact JSON line (JSONL) with HTML
// escaping disabled.
func WriteJSONLine(w io.Writer, v any) error {
	if w == nil {
		return ErrNilWriter
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}
