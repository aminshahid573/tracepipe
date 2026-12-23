package ingest

import "strings"

// StripControl removes raw ANSI/ECMA-48 escape sequences, C0 control bytes
// (preserving '\t' and '\n'), DEL (0x7F), and C1 control sequences/code points
// (U+0080-U+009F) from s.
//
// It is safe to call on decoded JSON strings, stack traces, and UI output.
func StripControl(s string) string {
	return stripControl(s, false)
}

// StripLineControl removes both raw control sequences (as in StripControl) and
// JSON-escaped control code points (\u0000-\u001F, \u007F, \u0080-\u009F) from
// a raw input line. When ESC (\u001b) or a C1 sequence introducer (\u009b,
// \u009d, \u0090, \u0098, \u009e, \u009f) is JSON-escaped, the entire ANSI
// sequence is stripped without consuming unescaped '"' JSON delimiters.
// Printable \u00XX escapes (such as \u0022 or \u003c) and escaped backslashes
// (such as \\u001b) are left untouched.
func StripLineControl(s string) string {
	return stripControl(s, true)
}

func stripControl(s string, stripJSONEscapes bool) string {
	for {
		first := findFirstControl(s, stripJSONEscapes)
		if first < 0 {
			return s
		}
		next := stripControlOnce(s, first, stripJSONEscapes)
		if len(next) >= len(s) {
			return next
		}
		s = next
	}
}

type jsonStringTracker struct {
	depth     int
	inString  bool
	escaped   bool
	lastNonWS byte
}

func (t *jsonStringTracker) feed(c byte) {
	if t.inString {
		if t.escaped {
			t.escaped = false
			return
		}
		if c == '\\' {
			t.escaped = true
			return
		}
		if c == '"' {
			t.inString = false
			t.lastNonWS = '"'
		}
		return
	}
	switch c {
	case '{', '[':
		t.depth++
		t.lastNonWS = c
	case '}', ']':
		if t.depth > 0 {
			t.depth--
		}
		t.lastNonWS = c
	case '"':
		if t.depth > 0 && (t.lastNonWS == '{' || t.lastNonWS == '[' || t.lastNonWS == ':' || t.lastNonWS == ',') {
			t.inString = true
			t.escaped = false
			return
		}
		t.lastNonWS = c
	case ' ', '\t', '\r', '\n':
		// Ignore ASCII whitespace between JSON tokens.
	default:
		t.lastNonWS = c
	}
}

func stripControlOnce(s string, first int, stripJSONEscapes bool) string {
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:first])

	var jst jsonStringTracker
	if stripJSONEscapes {
		for k := 0; k < first; k++ {
			jst.feed(s[k])
		}
	}

	i := first
	for i < len(s) {
		c := s[i]

		// Raw ESC (0x1B).
		if c == 0x1B {
			i = skipRawESC(s, i)
			continue
		}

		// Raw C0 controls except tab and newline, plus DEL.
		if (c < 0x20 && c != '\t' && c != '\n') || c == 0x7F {
			i++
			continue
		}

		// Raw UTF-8 encoded C1 controls (U+0080..U+009F -> 0xC2 0x80..0x9F).
		if c == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9F {
			i = skipRawC1(s, i, stripJSONEscapes && jst.inString)
			continue
		}

		// JSON-escaped control code points (\u00XX).
		if stripJSONEscapes && c == '\\' {
			if cp, ok := parseJSONControlEscape(s, i); ok && hasEvenPrecedingBackslashes(s, i) {
				i = skipJSONControl(s, i, cp)
				continue
			}
		}

		b.WriteByte(c)
		if stripJSONEscapes {
			jst.feed(c)
		}
		i++
	}

	return b.String()
}

func findFirstControl(s string, stripJSONEscapes bool) int {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 0x20 && c != '\t' && c != '\n') || c == 0x7F {
			return i
		}
		if c == 0xC2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9F {
			return i
		}
		if stripJSONEscapes && c == '\\' {
			if _, ok := parseJSONControlEscape(s, i); ok && hasEvenPrecedingBackslashes(s, i) {
				return i
			}
		}
	}
	return -1
}

// parseJSONControlEscape parses a JSON \u00XX escape at s[i:] and reports
// whether it represents a control code point (0x00-0x1F, 0x7F, or 0x80-0x9F).
func parseJSONControlEscape(s string, i int) (byte, bool) {
	if i+6 > len(s) || s[i] != '\\' || s[i+1] != 'u' || s[i+2] != '0' || s[i+3] != '0' {
		return 0, false
	}
	hi, ok1 := hexVal(s[i+4])
	lo, ok2 := hexVal(s[i+5])
	if !ok1 || !ok2 {
		return 0, false
	}
	cp := (hi << 4) | lo
	if cp <= 0x1F || cp == 0x7F || (cp >= 0x80 && cp <= 0x9F) {
		return cp, true
	}
	return 0, false
}

func isJSONBackslashEscape(s string, i int) bool {
	return i+6 <= len(s) &&
		s[i] == '\\' &&
		s[i+1] == 'u' &&
		s[i+2] == '0' &&
		s[i+3] == '0' &&
		s[i+4] == '5' &&
		(s[i+5] == 'c' || s[i+5] == 'C')
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func hasEvenPrecedingBackslashes(s string, i int) bool {
	count := 0
	for j := i - 1; j >= 0 && s[j] == '\\'; j-- {
		count++
	}
	return count%2 == 0
}

// skipRawESC skips an escape sequence starting with 0x1B at s[i].
func skipRawESC(s string, i int) int {
	j := i + 1
	if j >= len(s) {
		return j
	}
	switch s[j] {
	case '[': // CSI
		return skipCSI(s, j+1, false)
	case ']': // OSC
		return skipStringSeq(s, j+1, true, false)
	case 'P', 'X', '^', '_': // DCS, SOS, PM, APC
		return skipStringSeq(s, j+1, false, false)
	default:
		// nF sequences: intermediate bytes 0x20-0x2F followed by final 0x30-0x7E.
		if s[j] >= 0x20 && s[j] <= 0x2F {
			for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2F {
				j++
			}
			if j < len(s) && s[j] >= 0x30 && s[j] <= 0x7E {
				j++
			}
			return j
		}
		// Standard 2-byte Fe/Fp/Fs sequence: 0x30-0x7E.
		if s[j] >= 0x30 && s[j] <= 0x7E {
			return j + 1
		}
		return j
	}
}

// skipRawC1 skips a UTF-8 encoded C1 control (0xC2 0x80..0x9F) at s[i],
// consuming any associated CSI/OSC/DCS/SOS/PM/APC sequence.
func skipRawC1(s string, i int, jsonMode bool) int {
	code := s[i+1]
	j := i + 2
	switch code {
	case 0x9B: // CSI
		return skipCSI(s, j, jsonMode)
	case 0x9D: // OSC
		return skipStringSeq(s, j, true, jsonMode)
	case 0x90, 0x98, 0x9E, 0x9F: // DCS, SOS, PM, APC
		return skipStringSeq(s, j, false, jsonMode)
	default:
		return j
	}
}

// skipJSONControl skips a JSON-escaped control code point at s[i:i+6] and,
// when it introduces an ANSI sequence, consumes the rest of the sequence
// without crossing an unescaped '"' JSON string delimiter.
func skipJSONControl(s string, i int, cp byte) int {
	j := i + 6
	switch cp {
	case 0x1B: // ESC
		if j >= len(s) || s[j] == '"' {
			return j
		}
		switch s[j] {
		case '[': // CSI
			return skipCSI(s, j+1, true)
		case ']': // OSC
			return skipStringSeq(s, j+1, true, true)
		case 'P', 'X', '^', '_': // DCS, SOS, PM, APC
			return skipStringSeq(s, j+1, false, true)
		default:
			if s[j] >= 0x20 && s[j] <= 0x2F {
				for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2F && s[j] != '"' {
					j++
				}
				if j < len(s) && s[j] >= 0x30 && s[j] <= 0x7E && s[j] != '\\' {
					j++
				}
				return j
			}
			// Preserve JSON escapes like \" or \n after a lone \u001b;
			// consume \\ or \u005c as JSON-escaped ST (ESC \).
			if s[j] == '\\' {
				if j+1 < len(s) && s[j+1] == '\\' {
					return j + 2
				}
				if isJSONBackslashEscape(s, j) {
					return j + 6
				}
				return j
			}
			if s[j] >= 0x30 && s[j] <= 0x7E {
				return j + 1
			}
			return j
		}
	case 0x9B: // C1 CSI
		return skipCSI(s, j, true)
	case 0x9D: // C1 OSC
		return skipStringSeq(s, j, true, true)
	case 0x90, 0x98, 0x9E, 0x9F: // C1 DCS, SOS, PM, APC
		return skipStringSeq(s, j, false, true)
	default:
		return j
	}
}

// skipCSI skips CSI parameter bytes (0x30-0x3F), intermediate bytes (0x20-0x2F),
// and the final byte (0x40-0x7E). In jsonMode it stops before '"' or a JSON
// escape backslash to avoid corrupting surrounding JSON syntax.
func skipCSI(s string, j int, jsonMode bool) int {
	for j < len(s) && s[j] >= 0x30 && s[j] <= 0x3F {
		j++
	}
	for j < len(s) && s[j] >= 0x20 && s[j] <= 0x2F {
		if jsonMode && s[j] == '"' {
			return j
		}
		j++
	}
	if j < len(s) && s[j] >= 0x40 && s[j] <= 0x7E {
		if jsonMode && s[j] == '\\' {
			return j
		}
		j++
	}
	return j
}

// skipStringSeq skips an OSC/DCS/SOS/PM/APC string payload starting at s[j]
// until its terminator (ST, and BEL when allowBEL is true). Unterminated
// sequences stop before '\n' (and before an unescaped '"' in jsonMode) or EOF.
func skipStringSeq(s string, j int, allowBEL bool, jsonMode bool) int {
	for j < len(s) {
		c := s[j]
		if c == '\n' {
			return j
		}
		if allowBEL && c == 0x07 {
			return j + 1
		}
		if c == 0x1B {
			if jsonMode {
				if j+2 < len(s) && s[j+1] == '\\' && s[j+2] == '\\' {
					return j + 3
				}
				if isJSONBackslashEscape(s, j+1) {
					return j + 7
				}
				return j
			}
			if j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
			// Another ESC interrupts an unterminated string sequence.
			return j
		}
		if c == 0xC2 && j+1 < len(s) && s[j+1] == 0x9C {
			return j + 2
		}
		if jsonMode {
			if c == '"' {
				return j
			}
			if c == '\\' {
				if cp, ok := parseJSONControlEscape(s, j); ok {
					if allowBEL && cp == 0x07 {
						return j + 6
					}
					if cp == 0x9C {
						return j + 6
					}
					if cp == 0x1B {
						// In JSON strings, only \u001b\\ or \u001b\u005c is ST.
						// Do not consume a single backslash from \", \n, etc.
						if j+7 < len(s) && s[j+6] == '\\' && s[j+7] == '\\' {
							return j + 8
						}
						if isJSONBackslashEscape(s, j+6) {
							return j + 12
						}
						return j
					}
				}
				// Skip escaped character (e.g. \" or \\) inside JSON string payload.
				if j+1 < len(s) {
					j += 2
					continue
				}
			}
		}
		j++
	}
	return j
}
