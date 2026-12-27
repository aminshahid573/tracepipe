package filter

import (
	"testing"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

func TestLevelFilterZeroValueAndAllLevels(t *testing.T) {
	var zero LevelFilter
	all := AllLevels()
	if !zero.Equal(all) {
		t.Fatalf("zero LevelFilter != AllLevels()")
	}
	if zero.Active() || zero.IsErrorsOnly() || zero.NoneEnabled() {
		t.Fatalf("unexpected zero flags: active=%v errorsOnly=%v none=%v",
			zero.Active(), zero.IsErrorsOnly(), zero.NoneEnabled())
	}
	if zero.String() != "" {
		t.Fatalf("zero.String() = %q, want empty", zero.String())
	}

	for _, lvl := range []parser.Level{
		parser.LevelDebug,
		parser.LevelInfo,
		parser.LevelWarn,
		parser.LevelError,
	} {
		if !zero.Enabled(lvl) {
			t.Errorf("zero.Enabled(%v) = false, want true", lvl)
		}
	}
	if zero.Enabled(parser.LevelUnknown) {
		t.Error("zero.Enabled(LevelUnknown) = true, want false")
	}

	// Inactive filter matches every entry including LevelUnknown.
	for _, lvl := range []parser.Level{
		parser.LevelUnknown,
		parser.LevelDebug,
		parser.LevelInfo,
		parser.LevelWarn,
		parser.LevelError,
	} {
		if !zero.MatchEntry(parser.Entry{Level: lvl}) {
			t.Errorf("inactive MatchEntry(%v) = false, want true", lvl)
		}
	}
}

func TestLevelFilterTogglesErrorsOnlyAndUnknownExclusion(t *testing.T) {
	// Toggle DEBUG off -> active; INFO, WARN, ERROR match; DEBUG and LevelUnknown excluded.
	f := AllLevels().Toggle(parser.LevelDebug)
	if !f.Active() || f.IsErrorsOnly() || f.NoneEnabled() {
		t.Fatalf("after hiding DEBUG: active=%v errorsOnly=%v none=%v",
			f.Active(), f.IsErrorsOnly(), f.NoneEnabled())
	}
	if f.String() != "lvl:INF,WRN,ERR" {
		t.Fatalf("String() = %q, want %q", f.String(), "lvl:INF,WRN,ERR")
	}
	want := map[parser.Level]bool{
		parser.LevelUnknown: false,
		parser.LevelDebug:   false,
		parser.LevelInfo:    true,
		parser.LevelWarn:    true,
		parser.LevelError:   true,
	}
	for lvl, exp := range want {
		if got := f.MatchEntry(parser.Entry{Level: lvl}); got != exp {
			t.Errorf("MatchEntry(%v) = %v, want %v", lvl, got, exp)
		}
	}

	// Toggle INFO and WARN off -> identical to ErrorsOnly().
	f = f.Toggle(parser.LevelInfo).Toggle(parser.LevelWarn)
	if !f.IsErrorsOnly() || !f.Equal(ErrorsOnly()) {
		t.Fatalf("expected IsErrorsOnly() == true and Equal(ErrorsOnly()), got %+v", f)
	}
	if f.String() != "ERR ONLY" {
		t.Fatalf("ErrorsOnly String() = %q, want %q", f.String(), "ERR ONLY")
	}
	for _, lvl := range []parser.Level{
		parser.LevelUnknown,
		parser.LevelDebug,
		parser.LevelInfo,
		parser.LevelWarn,
	} {
		if f.MatchEntry(parser.Entry{Level: lvl}) {
			t.Errorf("ErrorsOnly MatchEntry(%v) = true, want false", lvl)
		}
	}
	if !f.MatchEntry(parser.Entry{Level: parser.LevelError}) {
		t.Error("ErrorsOnly MatchEntry(LevelError) = false, want true")
	}

	// Toggle ERROR off too -> NoneEnabled(), 0 matches (including LevelUnknown).
	f = f.Toggle(parser.LevelError)
	if !f.Active() || !f.NoneEnabled() || f.IsErrorsOnly() {
		t.Fatalf("all disabled flags: active=%v none=%v errorsOnly=%v",
			f.Active(), f.NoneEnabled(), f.IsErrorsOnly())
	}
	if f.String() != "lvl:NONE" {
		t.Fatalf("NoneEnabled String() = %q, want %q", f.String(), "lvl:NONE")
	}
	if len(f.EnabledLevels()) != 0 {
		t.Fatalf("NoneEnabled EnabledLevels() = %v, want empty", f.EnabledLevels())
	}
	for _, lvl := range []parser.Level{
		parser.LevelUnknown,
		parser.LevelDebug,
		parser.LevelInfo,
		parser.LevelWarn,
		parser.LevelError,
	} {
		if f.MatchEntry(parser.Entry{Level: lvl}) {
			t.Errorf("NoneEnabled MatchEntry(%v) = true, want false", lvl)
		}
	}

	// Re-enabling ERROR via Toggle(LevelError) from all-off reaches ErrorsOnly().
	f = f.Toggle(parser.LevelError)
	if !f.IsErrorsOnly() || !f.Equal(ErrorsOnly()) {
		t.Fatalf("re-enabling ERROR from none should equal ErrorsOnly(), got %+v", f)
	}

	// Set and unknown/invalid level calls are safe no-ops.
	orig := f
	if !f.Toggle(parser.LevelUnknown).Equal(orig) ||
		!f.Toggle(parser.Level(99)).Equal(orig) ||
		!f.Set(parser.LevelUnknown, true).Equal(orig) ||
		!f.Set(parser.Level(99), false).Equal(orig) {
		t.Fatal("unknown/invalid level operations must be no-ops")
	}

	// Re-enabling remaining levels via Set returns to inactive AllLevels().
	f = f.Set(parser.LevelDebug, true).Set(parser.LevelInfo, true).Set(parser.LevelWarn, true)
	if f.Active() || !f.Equal(AllLevels()) {
		t.Fatalf("re-enabled all levels should be inactive: active=%v f=%+v", f.Active(), f)
	}
}

type countMatcher struct {
	calls int
	match bool
}

func (c *countMatcher) MatchEntry(parser.Entry) bool {
	c.calls++
	return c.match
}

func TestAndMatcherCompositionAndShortCircuit(t *testing.T) {
	// Empty or all-nil returns a match-all Matcher without panicking.
	if !And().MatchEntry(parser.Entry{Message: "any"}) {
		t.Fatal("And() should match everything")
	}
	if !And(nil, nil).MatchEntry(parser.Entry{Message: "any"}) {
		t.Fatal("And(nil, nil) should match everything")
	}

	// Single matcher passes through cleanly.
	s, err := CompileSearch("timeout", false)
	if err != nil {
		t.Fatalf("CompileSearch failed: %v", err)
	}
	single := And(nil, s, nil)
	if !single.MatchEntry(parser.Entry{Raw: `{"msg":"db timeout"}`}) {
		t.Fatal("single And matcher did not match")
	}
	if single.MatchEntry(parser.Entry{Raw: `{"msg":"ok"}`}) {
		t.Fatal("single And matcher matched non-matching entry")
	}

	// LevelFilter + Search composes with AND semantics.
	composed := And(ErrorsOnly(), s)
	if !composed.MatchEntry(parser.Entry{Level: parser.LevelError, Raw: `{"level":"error","msg":"db timeout"}`}) {
		t.Fatal("ErrorsOnly + search failed to match matching error")
	}
	if composed.MatchEntry(parser.Entry{Level: parser.LevelInfo, Raw: `{"level":"info","msg":"db timeout"}`}) {
		t.Fatal("ErrorsOnly + search matched non-error entry")
	}
	if composed.MatchEntry(parser.Entry{Level: parser.LevelError, Raw: `{"level":"error","msg":"other"}`}) {
		t.Fatal("ErrorsOnly + search matched error without search term")
	}
	if composed.MatchEntry(parser.Entry{Level: parser.LevelUnknown, Raw: `db timeout`}) {
		t.Fatal("ErrorsOnly + search matched LevelUnknown entry")
	}

	// Short-circuit: when LevelFilter rejects an entry, the second matcher is never called.
	spy := &countMatcher{match: true}
	sc := And(ErrorsOnly(), spy)
	if sc.MatchEntry(parser.Entry{Level: parser.LevelInfo}) {
		t.Fatal("expected rejection for INFO entry")
	}
	if spy.calls != 0 {
		t.Fatalf("expected short-circuit (0 calls), got %d", spy.calls)
	}
	if !sc.MatchEntry(parser.Entry{Level: parser.LevelError}) {
		t.Fatal("expected match for ERROR entry")
	}
	if spy.calls != 1 {
		t.Fatalf("expected 1 call for matching level, got %d", spy.calls)
	}
}

func TestParseLevelOnlyLevelsAndTracePrefixFilter(t *testing.T) {
	levelCases := []struct {
		raw  string
		want parser.Level
		ok   bool
	}{
		{"dbg", parser.LevelDebug, true},
		{"DEBUG", parser.LevelDebug, true},
		{"trace", parser.LevelDebug, true},
		{"inf", parser.LevelInfo, true},
		{"info", parser.LevelInfo, true},
		{"wrn", parser.LevelWarn, true},
		{"warning", parser.LevelWarn, true},
		{"err", parser.LevelError, true},
		{"ERROR", parser.LevelError, true},
		{"fatal", parser.LevelError, true},
		{"", parser.LevelUnknown, false},
		{"bogus", parser.LevelUnknown, false},
	}
	for _, tc := range levelCases {
		got, ok := ParseLevel(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseLevel(%q) = (%v, %v), want (%v, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	if f := OnlyLevels(); !f.NoneEnabled() {
		t.Fatalf("OnlyLevels() should have NoneEnabled() == true, got %+v", f)
	}
	if f := OnlyLevels(parser.LevelError); !f.Equal(ErrorsOnly()) {
		t.Fatalf("OnlyLevels(ERROR) != ErrorsOnly()")
	}
	we := OnlyLevels(parser.LevelWarn, parser.LevelError)
	if !we.MatchEntry(parser.Entry{Level: parser.LevelWarn}) ||
		!we.MatchEntry(parser.Entry{Level: parser.LevelError}) ||
		we.MatchEntry(parser.Entry{Level: parser.LevelInfo}) ||
		we.MatchEntry(parser.Entry{Level: parser.LevelUnknown}) {
		t.Fatalf("OnlyLevels(WARN, ERROR) matched unexpected levels")
	}

	// TracePrefixFilter: inactive matches all; active matches exact or prefix.
	var zeroTP TracePrefixFilter
	if zeroTP.Active() || !zeroTP.MatchEntry(parser.Entry{}) {
		t.Fatal("zero TracePrefixFilter should be inactive and match all")
	}
	tp := NewTracePrefixFilter("76f3cc95")
	if !tp.Active() || tp.Prefix() != "76f3cc95" {
		t.Fatalf("TracePrefixFilter state unexpected: active=%v prefix=%q", tp.Active(), tp.Prefix())
	}
	if !tp.MatchEntry(parser.Entry{TraceID: "76f3cc95"}) {
		t.Error("TracePrefixFilter should match exact ID")
	}
	if !tp.MatchEntry(parser.Entry{TraceID: "76f3cc95746c1855"}) {
		t.Error("TracePrefixFilter should match prefix")
	}
	if tp.MatchEntry(parser.Entry{TraceID: "f689aabb"}) || tp.MatchEntry(parser.Entry{TraceID: ""}) {
		t.Error("TracePrefixFilter matched non-matching or empty TraceID")
	}
	if tp.MatchEntry(parser.Entry{TraceID: "xx76f3cc95"}) {
		t.Error("TracePrefixFilter must match prefix only, not substring")
	}
}

func BenchmarkLevelFilter100k(b *testing.B) {
	entries := makeBenchmarkEntries(100_000)
	for i := range entries {
		if i%500 == 0 {
			entries[i].Level = parser.LevelError
		}
	}
	f := ErrorsOnly()
	b.ResetTimer()
	for range b.N {
		hits := 0
		for i := range entries {
			if f.MatchEntry(entries[i]) {
				hits++
			}
		}
		if hits != 200 {
			b.Fatalf("hits = %d, want 200", hits)
		}
	}
}
