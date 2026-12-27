package parser

import (
	"strings"

	"github.com/aminshahid573/tracepipe/internal/ingest"
)

// parseLogfmtLine parses a logfmt line (whitespace-separated key=value pairs)
// into a sanitized field map.
//
// Qualification rules:
//   - Leading '{' (after trimming whitespace) always returns (nil, false) so
//     JSON and malformed JSON stay on the JSON/raw path.
//   - Input is sanitized with ingest.StripLineControl before tokenizing so
//     both the ingest -> parser path and direct ParseRecord calls strip raw
//     ANSI/control sequences and JSON-escaped control sequences (such as
//     \u001b inside quoted values).
//   - Every token on the line must be a valid key=value pair whose key matches
//     [A-Za-z_][A-Za-z0-9_.-]* and whose value is either a bare non-space token
//     (with no unescaped '"') or a double-quoted string supporting \", \\, \n,
//     \t, \r escapes.
//   - Any stray text, invalid key, unterminated quote, or fewer than 2
//     distinct pairs returns (nil, false) so the caller keeps the raw line.
func parseLogfmtLine(text string) (map[string]any, bool) {
	rawTrimmed := trimASCIIWhitespace(text)
	if rawTrimmed == "" || rawTrimmed[0] == '{' {
		return nil, false
	}

	s := trimASCIIWhitespace(ingest.StripLineControl(text))
	if s == "" || s[0] == '{' || strings.IndexByte(s, '=') < 0 {
		return nil, false
	}

	var fields map[string]any
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}

		keyStart := i
		if !isLogfmtKeyStart(s[i]) {
			return nil, false
		}
		i++
		for i < n && isLogfmtKeyChar(s[i]) {
			i++
		}
		if i >= n || s[i] != '=' {
			return nil, false
		}
		key := s[keyStart:i]
		i++ // consume '='

		var val string
		if i < n && s[i] == '"' {
			var ok bool
			val, i, ok = parseLogfmtQuoted(s, i)
			if !ok {
				return nil, false
			}
			if i < n && s[i] != ' ' && s[i] != '\t' {
				return nil, false
			}
		} else {
			valStart := i
			for i < n && s[i] != ' ' && s[i] != '\t' {
				if s[i] == '"' {
					return nil, false
				}
				i++
			}
			val = s[valStart:i]
		}

		if fields == nil {
			fields = make(map[string]any, 8)
		}
		fields[key] = ingest.StripControl(val)
	}

	if len(fields) < 2 {
		return nil, false
	}
	return fields, true
}

func parseLogfmtQuoted(s string, start int) (string, int, bool) {
	i := start + 1
	n := len(s)

	// Fast path when no backslash escape appears before the closing quote.
	for j := i; j < n; j++ {
		if s[j] == '"' {
			return s[i:j], j + 1, true
		}
		if s[j] == '\\' {
			break
		}
	}

	var b strings.Builder
	for i < n {
		c := s[i]
		if c == '"' {
			return b.String(), i + 1, true
		}
		if c == '\\' {
			i++
			if i >= n {
				return "", 0, false
			}
			switch s[i] {
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			default:
				b.WriteByte('\\')
				b.WriteByte(s[i])
			}
			i++
			continue
		}
		b.WriteByte(c)
		i++
	}
	return "", 0, false
}

func trimASCIIWhitespace(s string) string {
	start := 0
	for start < len(s) && isASCIIWhitespace(s[start]) {
		start++
	}
	end := len(s)
	for end > start && isASCIIWhitespace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func isLogfmtKeyStart(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '_'
}

func isLogfmtKeyChar(c byte) bool {
	return isLogfmtKeyStart(c) || (c >= '0' && c <= '9') || c == '.' || c == '-'
}
