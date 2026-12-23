package filter

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
)

const maxFieldMatchDepth = 32

// Matcher reports whether a normalized log entry passes a filter predicate.
// Search, level filters, and structured filter expressions can implement
// Matcher so callers compose them through a single filtered-sequence seam.
type Matcher interface {
	MatchEntry(entry parser.Entry) bool
}

// Search is a compiled plain-text or regular-expression log matcher.
//
// Matching semantics:
//   - Empty query: inactive (Active() == false); matches every entry.
//   - Plain mode (Regex() == false): case-insensitive substring match anywhere
//     in the target line.
//   - Regex mode (Regex() == true): RE2 regular expression match, case-sensitive
//     by default unless the pattern enables case-insensitivity (for example,
//     with (?i)).
//
// Target text semantics:
//   - When entry.Raw is non-empty, MatchEntry matches against
//     ingest.StripLineControl(entry.Raw). Because this searches the full
//     sanitized raw log line (including JSON keys, unrendered fields, full
//     correlation IDs, prefixes, and grouped stack traces), a search can match
//     text that is not shown in the table's visible columns, while raw or
//     JSON-escaped ANSI/control sequences cannot break matches or cause false
//     positives.
//   - When entry.Raw is empty (for example, synthetic entries constructed
//     without raw text), MatchEntry falls back to matching the entry's
//     normalized visible fields (Service, Level, TraceID, SpanID, ParentSpanID,
//     Message, Stack, Source, and Fields).
type Search struct {
	query      string
	regex      bool
	lowerQuery string
	asciiOnly  bool
	re         *regexp.Regexp
}

// CompileSearch compiles query in plain substring mode (regex == false) or
// Go RE2 regular expression mode (regex == true).
//
// An empty query always succeeds and returns an inactive Search (Active() ==
// false) that matches every entry. In regex mode, an invalid regular expression
// returns a non-nil error.
func CompileSearch(query string, regex bool) (Search, error) {
	if query == "" {
		return Search{regex: regex}, nil
	}
	if regex {
		re, err := regexp.Compile(query)
		if err != nil {
			return Search{}, err
		}
		return Search{
			query: query,
			regex: true,
			re:    re,
		}, nil
	}

	lower := strings.ToLower(query)
	return Search{
		query:      query,
		regex:      false,
		lowerQuery: lower,
		asciiOnly:  isASCII(lower),
	}, nil
}

// Active reports whether s has a non-empty search query configured.
func (s Search) Active() bool {
	return s.query != ""
}

// Query returns the original query string used to compile s.
func (s Search) Query() string {
	return s.query
}

// Regex reports whether s was compiled in regular expression mode.
func (s Search) Regex() bool {
	return s.regex
}

// Equal reports whether s and other represent the same query and regex mode.
func (s Search) Equal(other Search) bool {
	return s.query == other.query && s.regex == other.regex
}

// MatchLine reports whether text matches s. Callers passing untrusted raw text
// should strip control sequences first (or use MatchEntry).
func (s Search) MatchLine(text string) bool {
	if !s.Active() {
		return true
	}
	if s.regex {
		if s.re == nil {
			return false
		}
		return s.re.MatchString(text)
	}
	if s.asciiOnly {
		return containsFoldASCII(text, s.lowerQuery)
	}
	return strings.Contains(strings.ToLower(text), s.lowerQuery)
}

// MatchEntry reports whether entry matches s.
//
// When entry.Raw is non-empty, MatchEntry evaluates against
// ingest.StripLineControl(entry.Raw), so it matches anywhere in the sanitized
// raw line (including JSON keys, unrendered fields, and grouped stack traces
// that may not be visible in the table columns). When entry.Raw is empty, it
// falls back to matching the entry's normalized visible fields.
func (s Search) MatchEntry(entry parser.Entry) bool {
	if !s.Active() {
		return true
	}
	if entry.Raw != "" {
		return s.MatchLine(ingest.StripLineControl(entry.Raw))
	}
	return s.matchFallbackFields(entry)
}

func (s Search) matchFallbackFields(entry parser.Entry) bool {
	if entry.Message != "" && s.MatchLine(entry.Message) {
		return true
	}
	if entry.Service != "" && s.MatchLine(entry.Service) {
		return true
	}
	if entry.Level != parser.LevelUnknown {
		if s.MatchLine(entry.Level.String()) || s.MatchLine(entry.Level.Short()) {
			return true
		}
	}
	if entry.TraceID != "" && s.MatchLine(entry.TraceID) {
		return true
	}
	if entry.SpanID != "" && s.MatchLine(entry.SpanID) {
		return true
	}
	if entry.ParentSpanID != "" && s.MatchLine(entry.ParentSpanID) {
		return true
	}
	if entry.Stack != "" && s.MatchLine(entry.Stack) {
		return true
	}
	if entry.Source != "" && s.MatchLine(entry.Source) {
		return true
	}
	if len(entry.Fields) > 0 && s.matchMap(entry.Fields, 0) {
		return true
	}
	return false
}

func (s Search) matchMap(m map[string]any, depth int) bool {
	if depth >= maxFieldMatchDepth {
		return false
	}
	for k, v := range m {
		if s.MatchLine(k) || s.matchValue(v, depth+1) {
			return true
		}
	}
	return false
}

func (s Search) matchValue(v any, depth int) bool {
	switch val := v.(type) {
	case nil:
		return false
	case string:
		return s.MatchLine(val)
	case json.Number:
		return s.MatchLine(val.String())
	case bool:
		return s.MatchLine(strconv.FormatBool(val))
	case int:
		return s.MatchLine(strconv.Itoa(val))
	case int64:
		return s.MatchLine(strconv.FormatInt(val, 10))
	case float64:
		return s.MatchLine(strconv.FormatFloat(val, 'f', -1, 64))
	case map[string]any:
		return s.matchMap(val, depth)
	case []any:
		if depth >= maxFieldMatchDepth {
			return false
		}
		for _, elem := range val {
			if s.matchValue(elem, depth+1) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func toLowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// containsFoldASCII reports whether haystack contains lowerNeedle using
// zero-allocation ASCII case folding. lowerNeedle must be non-empty, ASCII-only,
// and already lowercased.
func containsFoldASCII(haystack, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(haystack) < n {
		return false
	}

	first := lowerNeedle[0]
	limit := len(haystack) - n

	if first >= 'a' && first <= 'z' {
		firstUpper := first - ('a' - 'A')
		for i := 0; i <= limit; i++ {
			c := haystack[i]
			if c != first && c != firstUpper {
				continue
			}
			matched := true
			for j := 1; j < n; j++ {
				if toLowerASCII(haystack[i+j]) != lowerNeedle[j] {
					matched = false
					break
				}
			}
			if matched {
				return true
			}
		}
		return false
	}

	for i := 0; i <= limit; {
		off := strings.IndexByte(haystack[i:limit+1], first)
		if off < 0 {
			return false
		}
		pos := i + off
		matched := true
		for j := 1; j < n; j++ {
			if toLowerASCII(haystack[pos+j]) != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
		i = pos + 1
	}
	return false
}
