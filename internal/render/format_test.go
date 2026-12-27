package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestOptionsEffectiveFormatAndTheme(t *testing.T) {
	nostromo, err := theme.ByName("nostromo")
	if err != nil {
		t.Fatal(err)
	}
	noColor := theme.NoColor()

	cases := []struct {
		name        string
		opts        Options
		wantFormat  Format
		wantStyled  bool
		wantTheme   string
		wantNoColor bool
		wantASCII   bool
	}{
		{
			name:        "auto on TTY uses default dark theme",
			opts:        Options{Format: FormatAuto, IsTTY: true},
			wantFormat:  FormatTTY,
			wantStyled:  true,
			wantTheme:   "tracepipe-conduit",
			wantNoColor: false,
			wantASCII:   false,
		},
		{
			name:        "auto on TTY with explicit theme and ASCII",
			opts:        Options{Format: FormatAuto, IsTTY: true, Theme: &nostromo, ASCII: true},
			wantFormat:  FormatTTY,
			wantStyled:  true,
			wantTheme:   "nostromo",
			wantNoColor: false,
			wantASCII:   true,
		},
		{
			name:        "auto when piped degrades to plain no-color",
			opts:        Options{Format: FormatAuto, IsTTY: false, Theme: &nostromo},
			wantFormat:  FormatPlain,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   false,
		},
		{
			name:        "auto with NoColor on TTY degrades to plain no-color",
			opts:        Options{Format: FormatAuto, IsTTY: true, NoColor: true, Theme: &nostromo},
			wantFormat:  FormatPlain,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   false,
		},
		{
			name:        "auto with no-color theme on TTY degrades to plain",
			opts:        Options{Format: FormatAuto, IsTTY: true, Theme: &noColor},
			wantFormat:  FormatPlain,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   false,
		},
		{
			name:        "explicit FormatTTY with NoColor degrades to plain",
			opts:        Options{Format: FormatTTY, IsTTY: true, NoColor: true, Theme: &nostromo},
			wantFormat:  FormatPlain,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   false,
		},
		{
			name:        "explicit JSON stays JSON and disables styling",
			opts:        Options{Format: FormatJSON, IsTTY: true, Theme: &nostromo},
			wantFormat:  FormatJSON,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   false,
		},
		{
			name:        "explicit Markdown stays Markdown and disables styling",
			opts:        Options{Format: FormatMarkdown, IsTTY: true, Theme: &nostromo, ASCII: true},
			wantFormat:  FormatMarkdown,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   true,
		},
		{
			name:        "explicit Plain on TTY stays Plain",
			opts:        Options{Format: FormatPlain, IsTTY: true, Theme: &nostromo},
			wantFormat:  FormatPlain,
			wantStyled:  false,
			wantTheme:   "no-color",
			wantNoColor: true,
			wantASCII:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.opts.EffectiveFormat(); got != tc.wantFormat {
				t.Errorf("EffectiveFormat() = %v, want %v", got, tc.wantFormat)
			}
			if got := tc.opts.Styled(); got != tc.wantStyled {
				t.Errorf("Styled() = %v, want %v", got, tc.wantStyled)
			}
			th := tc.opts.ResolvedTheme()
			if th.Name() != tc.wantTheme {
				t.Errorf("ResolvedTheme().Name() = %q, want %q", th.Name(), tc.wantTheme)
			}
			if th.IsNoColor() != tc.wantNoColor {
				t.Errorf("ResolvedTheme().IsNoColor() = %v, want %v", th.IsNoColor(), tc.wantNoColor)
			}
			if th.IsASCII() != tc.wantASCII {
				t.Errorf("ResolvedTheme().IsASCII() = %v, want %v", th.IsASCII(), tc.wantASCII)
			}
		})
	}
}

func TestFormatString(t *testing.T) {
	cases := map[Format]string{
		FormatAuto:     "auto",
		FormatPlain:    "plain",
		FormatTTY:      "tty",
		FormatJSON:     "json",
		FormatMarkdown: "md",
		Format(99):     "unknown",
	}
	for f, want := range cases {
		if got := f.String(); got != want {
			t.Errorf("Format(%d).String() = %q, want %q", f, got, want)
		}
	}
}

func TestSanitizers(t *testing.T) {
	raw := "\x1b[31merr\x1b]52;c;evil\x07\x1b[0m\tline1\r\nline2 | col"

	txt := SanitizeText(raw)
	if strings.ContainsAny(txt, "\x1b\x07") {
		t.Fatalf("SanitizeText leaked control chars: %q", txt)
	}
	if !strings.Contains(txt, "err") || !strings.Contains(txt, "line2 | col") {
		t.Errorf("SanitizeText unexpectedly stripped content: %q", txt)
	}

	inline := SanitizeInline(raw)
	if strings.ContainsAny(inline, "\x1b\x07\r\n\t") {
		t.Fatalf("SanitizeInline leaked control/whitespace chars: %q", inline)
	}
	if inline != "err line1 line2 | col" {
		t.Errorf("SanitizeInline = %q, want %q", inline, "err line1 line2 | col")
	}

	cell := SanitizeMarkdownCell(raw)
	if cell != `err line1 line2 \| col` {
		t.Errorf("SanitizeMarkdownCell = %q, want %q", cell, `err line1 line2 \| col`)
	}
}

func TestWriteJSONAndJSONLine(t *testing.T) {
	payload := map[string]any{
		"msg":   "a < b & c > d",
		"count": 3,
	}

	var pretty bytes.Buffer
	if err := WriteJSON(&pretty, payload); err != nil {
		t.Fatalf("WriteJSON err = %v", err)
	}
	if !strings.Contains(pretty.String(), "\n  ") {
		t.Errorf("WriteJSON output should be indented:\n%s", pretty.String())
	}
	if strings.Contains(pretty.String(), `\u003c`) {
		t.Errorf("WriteJSON should not HTML-escape <, >, &:\n%s", pretty.String())
	}
	var decoded map[string]any
	if err := json.Unmarshal(pretty.Bytes(), &decoded); err != nil {
		t.Fatalf("WriteJSON invalid JSON: %v", err)
	}
	if decoded["msg"] != "a < b & c > d" {
		t.Errorf("decoded msg = %v", decoded["msg"])
	}

	var line bytes.Buffer
	if err := WriteJSONLine(&line, payload); err != nil {
		t.Fatalf("WriteJSONLine err = %v", err)
	}
	if strings.Count(line.String(), "\n") != 1 {
		t.Errorf("WriteJSONLine should be a single line, got %q", line.String())
	}
	if strings.Contains(line.String(), `\u003c`) {
		t.Errorf("WriteJSONLine should not HTML-escape: %q", line.String())
	}
	var decodedLine map[string]any
	if err := json.Unmarshal(line.Bytes(), &decodedLine); err != nil {
		t.Fatalf("WriteJSONLine invalid JSON: %v", err)
	}

	if err := WriteJSON(nil, payload); !errors.Is(err, ErrNilWriter) {
		t.Errorf("WriteJSON(nil) err = %v, want ErrNilWriter", err)
	}
	if err := WriteJSONLine(nil, payload); !errors.Is(err, ErrNilWriter) {
		t.Errorf("WriteJSONLine(nil) err = %v, want ErrNilWriter", err)
	}
}
