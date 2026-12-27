package filter

import (
	"strings"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	levelBitDebug uint8 = 1 << iota
	levelBitInfo
	levelBitWarn
	levelBitError

	levelBitsAll = levelBitDebug | levelBitInfo | levelBitWarn | levelBitError
)

// LevelFilter filters log entries by normalized severity level (DEBUG, INFO,
// WARN, ERROR).
//
// Matching semantics:
//   - Zero value / AllLevels(): all four levels are enabled (Active() == false)
//     and every entry matches, including entries with parser.LevelUnknown (for
//     example, raw non-JSON lines or JSON records without a level field).
//   - Active() == true (one or more levels disabled, including ErrorsOnly()):
//     only entries whose normalized Level is enabled match; entries with
//     parser.LevelUnknown are excluded.
//   - NoneEnabled() == true (all four levels disabled): no entries match.
type LevelFilter struct {
	// disabled stores disabled bits among levelBitsAll so the Go zero value
	// naturally represents all levels enabled (inactive).
	disabled uint8
}

// AllLevels returns an inactive LevelFilter with DEBUG, INFO, WARN, and ERROR
// all enabled.
func AllLevels() LevelFilter {
	return LevelFilter{}
}

// ErrorsOnly returns a LevelFilter with only ERROR enabled.
func ErrorsOnly() LevelFilter {
	return LevelFilter{
		disabled: levelBitDebug | levelBitInfo | levelBitWarn,
	}
}

// OnlyLevels returns a LevelFilter enabling only the recognized severity levels
// in levels. If no recognized levels are provided, all levels are disabled
// (NoneEnabled() == true).
func OnlyLevels(levels ...parser.Level) LevelFilter {
	f := LevelFilter{disabled: levelBitsAll}
	for _, lvl := range levels {
		f = f.Set(lvl, true)
	}
	return f
}

// Active reports whether at least one of DEBUG, INFO, WARN, or ERROR is
// disabled.
func (f LevelFilter) Active() bool {
	return (f.disabled & levelBitsAll) != 0
}

// Enabled reports whether lvl is one of the four recognized severity levels
// (DEBUG, INFO, WARN, ERROR) and is currently enabled. Returns false for
// parser.LevelUnknown or unrecognized values.
func (f LevelFilter) Enabled(lvl parser.Level) bool {
	bit, ok := levelBit(lvl)
	if !ok {
		return false
	}
	return (f.disabled & bit) == 0
}

// Set returns a copy of f with lvl enabled or disabled. Unknown or unrecognized
// levels are ignored.
func (f LevelFilter) Set(lvl parser.Level, enabled bool) LevelFilter {
	bit, ok := levelBit(lvl)
	if !ok {
		return f
	}
	if enabled {
		f.disabled &^= bit
	} else {
		f.disabled |= bit
	}
	f.disabled &= levelBitsAll
	return f
}

// Toggle returns a copy of f with lvl inverted. Unknown or unrecognized levels
// are ignored.
func (f LevelFilter) Toggle(lvl parser.Level) LevelFilter {
	bit, ok := levelBit(lvl)
	if !ok {
		return f
	}
	f.disabled = (f.disabled ^ bit) & levelBitsAll
	return f
}

// IsErrorsOnly reports whether ERROR is the sole enabled level.
func (f LevelFilter) IsErrorsOnly() bool {
	return (f.disabled & levelBitsAll) == (levelBitDebug | levelBitInfo | levelBitWarn)
}

// NoneEnabled reports whether all four levels are disabled.
func (f LevelFilter) NoneEnabled() bool {
	return (f.disabled & levelBitsAll) == levelBitsAll
}

// Equal reports whether f and other enable the exact same set of levels.
func (f LevelFilter) Equal(other LevelFilter) bool {
	return (f.disabled & levelBitsAll) == (other.disabled & levelBitsAll)
}

// EnabledLevels returns the enabled severity levels in canonical order
// (DEBUG, INFO, WARN, ERROR).
func (f LevelFilter) EnabledLevels() []parser.Level {
	out := make([]parser.Level, 0, 4)
	for _, lvl := range []parser.Level{
		parser.LevelDebug,
		parser.LevelInfo,
		parser.LevelWarn,
		parser.LevelError,
	} {
		if f.Enabled(lvl) {
			out = append(out, lvl)
		}
	}
	return out
}

// MatchEntry implements Matcher.
//
// When Active() is false (all four levels enabled), MatchEntry returns true for
// every entry including parser.LevelUnknown. When Active() is true, MatchEntry
// returns true only if entry.Level is an enabled recognized level (entries with
// parser.LevelUnknown are excluded).
func (f LevelFilter) MatchEntry(entry parser.Entry) bool {
	if !f.Active() {
		return true
	}
	bit, ok := levelBit(entry.Level)
	if !ok {
		return false
	}
	return (f.disabled & bit) == 0
}

// String returns a concise textual summary of the active level filter, or ""
// when inactive.
func (f LevelFilter) String() string {
	if !f.Active() {
		return ""
	}
	if f.IsErrorsOnly() {
		return "ERR ONLY"
	}
	if f.NoneEnabled() {
		return "lvl:NONE"
	}
	enabled := f.EnabledLevels()
	parts := make([]string, len(enabled))
	for i, lvl := range enabled {
		parts[i] = lvl.Short()
	}
	return "lvl:" + strings.Join(parts, ",")
}

func levelBit(lvl parser.Level) (uint8, bool) {
	switch lvl {
	case parser.LevelDebug:
		return levelBitDebug, true
	case parser.LevelInfo:
		return levelBitInfo, true
	case parser.LevelWarn:
		return levelBitWarn, true
	case parser.LevelError:
		return levelBitError, true
	default:
		return 0, false
	}
}

type matchAll struct{}

func (matchAll) MatchEntry(parser.Entry) bool { return true }

type andMatcher []Matcher

func (a andMatcher) MatchEntry(entry parser.Entry) bool {
	for _, m := range a {
		if !m.MatchEntry(entry) {
			return false
		}
	}
	return true
}

// And composes matchers with short-circuit logical AND in argument order.
// Nil matchers are ignored. If no non-nil matchers remain, And returns a
// Matcher that matches every entry.
func And(matchers ...Matcher) Matcher {
	var nonNil []Matcher
	for _, m := range matchers {
		if m != nil {
			nonNil = append(nonNil, m)
		}
	}
	switch len(nonNil) {
	case 0:
		return matchAll{}
	case 1:
		return nonNil[0]
	default:
		return andMatcher(nonNil)
	}
}

// TracePrefixFilter matches entries whose correlation ID (Entry.TraceID)
// equals or starts with Prefix. An empty Prefix is inactive and matches every
// entry.
type TracePrefixFilter struct {
	prefix string
}

// NewTracePrefixFilter constructs a TracePrefixFilter for prefix.
func NewTracePrefixFilter(prefix string) TracePrefixFilter {
	return TracePrefixFilter{prefix: prefix}
}

// Active reports whether f has a non-empty trace prefix configured.
func (f TracePrefixFilter) Active() bool {
	return f.prefix != ""
}

// Prefix returns the configured trace ID prefix.
func (f TracePrefixFilter) Prefix() string {
	return f.prefix
}

// MatchEntry implements Matcher. When Active() is true, MatchEntry returns
// true only when entry.TraceID is non-empty and starts with Prefix.
func (f TracePrefixFilter) MatchEntry(entry parser.Entry) bool {
	if !f.Active() {
		return true
	}
	return entry.TraceID != "" && strings.HasPrefix(entry.TraceID, f.prefix)
}
