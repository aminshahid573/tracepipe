package trace

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func loadFixtureStore(t *testing.T, name string) *store.Store {
	t.Helper()
	path := filepath.Join("..", "..", "testdata", name)
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open fixture %s: %v", name, err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil {
			t.Errorf("close fixture %s: %v", name, cerr)
		}
	}()

	st := store.New(store.Config{})
	sc := bufio.NewScanner(f)
	var lineNum int64
	for sc.Scan() {
		lineNum++
		text := sc.Text()
		entry := parser.ParseLine(ingest.Line{
			Text:    text,
			Raw:     text,
			LineNum: lineNum,
		})
		st.Append(entry)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan fixture %s: %v", name, err)
	}
	return st
}

func TestBuildEmptyAndNil(t *testing.T) {
	tr := Build("tr-empty", nil)
	if tr == nil {
		t.Fatal("Build returned nil")
	}
	if tr.ID != "tr-empty" {
		t.Errorf("ID = %q, want tr-empty", tr.ID)
	}
	if tr.SpanCount() != 0 || len(tr.Roots) != 0 || len(tr.CriticalPath) != 0 {
		t.Errorf("expected empty trace, got spans=%d roots=%d cp=%d", tr.SpanCount(), len(tr.Roots), len(tr.CriticalPath))
	}
	if tr.HasTimeline || tr.HasSpanIDs || tr.HasParentLinks || tr.HasDurations {
		t.Error("expected all Has* flags false on empty trace")
	}

	var nilTrace *Trace
	if nilTrace.SpanCount() != 0 {
		t.Errorf("nil Trace.SpanCount() = %d, want 0", nilTrace.SpanCount())
	}
}

func TestBuildSpansFixtureMultiService(t *testing.T) {
	st := loadFixtureStore(t, "spans.jsonl")
	const traceID = "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2"
	entries := st.TraceEntries(traceID)
	if len(entries) != 6 {
		t.Fatalf("got %d entries for %s, want 6", len(entries), traceID)
	}

	tr := Build("", entries) // also exercises TraceID derivation
	if tr.ID != traceID {
		t.Errorf("Trace.ID = %q, want %q", tr.ID, traceID)
	}
	if !tr.HasTimeline || !tr.HasSpanIDs || !tr.HasParentLinks || !tr.HasDurations {
		t.Fatalf("unexpected flags: timeline=%v spanIDs=%v parentLinks=%v durations=%v",
			tr.HasTimeline, tr.HasSpanIDs, tr.HasParentLinks, tr.HasDurations)
	}
	if tr.ServiceCount != 5 {
		t.Errorf("ServiceCount = %d, want 5", tr.ServiceCount)
	}
	if tr.ErrorCount != 3 {
		t.Errorf("ErrorCount = %d, want 3", tr.ErrorCount)
	}
	if tr.OrphanCount != 0 || tr.DuplicateIDCount != 0 || tr.CycleBreakCount != 0 {
		t.Errorf("unexpected anomaly counts: orphan=%d dup=%d cycle=%d",
			tr.OrphanCount, tr.DuplicateIDCount, tr.CycleBreakCount)
	}

	wantStart := time.Date(2026, 12, 23, 10, 0, 20, 0, time.UTC)
	wantEnd := wantStart.Add(620 * time.Millisecond)
	if !tr.Start.Equal(wantStart) || !tr.End.Equal(wantEnd) || tr.Duration != 620*time.Millisecond {
		t.Fatalf("bounds = [%v, %v] (%v), want [%v, %v] (620ms)",
			tr.Start, tr.End, tr.Duration, wantStart, wantEnd)
	}

	type wantSpan struct {
		id       string
		service  string
		depth    int
		offset   time.Duration
		dur      time.Duration
		selfTime time.Duration
		isPoint  bool
		isError  bool
		critical bool
	}

	want := []wantSpan{
		{"sp-root", "api-gateway", 0, 0, 620 * time.Millisecond, 45 * time.Millisecond, false, true, true},
		{"sp-auth", "auth", 1, 10 * time.Millisecond, 35 * time.Millisecond, 35 * time.Millisecond, false, false, true},
		{"sp-orders", "orders", 1, 60 * time.Millisecond, 540 * time.Millisecond, 18 * time.Millisecond, false, true, true},
		{"sp-pg", "postgres", 2, 70 * time.Millisecond, 42 * time.Millisecond, 42 * time.Millisecond, false, false, true},
		{"sp-pay", "payment", 2, 115 * time.Millisecond, 480 * time.Millisecond, 480 * time.Millisecond, false, true, true},
		{"sp-evt", "orders", 2, 598 * time.Millisecond, 0, 0, true, false, false},
	}

	if len(tr.Spans) != len(want) {
		t.Fatalf("len(Spans) = %d, want %d", len(tr.Spans), len(want))
	}
	for i, w := range want {
		got := tr.Spans[i]
		if got.SpanID != w.id {
			t.Errorf("span[%d].SpanID = %q, want %q", i, got.SpanID, w.id)
		}
		if got.Entry.Entry.Service != w.service {
			t.Errorf("span[%d] (%s) Service = %q, want %q", i, got.SpanID, got.Entry.Entry.Service, w.service)
		}
		if got.Depth != w.depth {
			t.Errorf("span[%d] (%s) Depth = %d, want %d", i, got.SpanID, got.Depth, w.depth)
		}
		if got.Offset != w.offset {
			t.Errorf("span[%d] (%s) Offset = %v, want %v", i, got.SpanID, got.Offset, w.offset)
		}
		if got.Duration != w.dur {
			t.Errorf("span[%d] (%s) Duration = %v, want %v", i, got.SpanID, got.Duration, w.dur)
		}
		if got.SelfTime != w.selfTime {
			t.Errorf("span[%d] (%s) SelfTime = %v, want %v", i, got.SpanID, got.SelfTime, w.selfTime)
		}
		if got.IsPoint != w.isPoint {
			t.Errorf("span[%d] (%s) IsPoint = %v, want %v", i, got.SpanID, got.IsPoint, w.isPoint)
		}
		if got.IsError != w.isError {
			t.Errorf("span[%d] (%s) IsError = %v, want %v", i, got.SpanID, got.IsError, w.isError)
		}
		if got.Critical != w.critical {
			t.Errorf("span[%d] (%s) Critical = %v, want %v", i, got.SpanID, got.Critical, w.critical)
		}
	}

	// Verify CriticalPath matches pre-order list of critical spans.
	wantCP := []string{"sp-root", "sp-auth", "sp-orders", "sp-pg", "sp-pay"}
	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, wantCP)
}

func TestBuildSpansFixtureOrphanDuplicateCycle(t *testing.T) {
	st := loadFixtureStore(t, "spans.jsonl")
	const traceID = "b102deadbeef0001"
	entries := st.TraceEntries(traceID)
	if len(entries) != 5 {
		t.Fatalf("got %d entries for %s, want 5", len(entries), traceID)
	}

	tr := Build(traceID, entries)
	if tr.SpanCount() != 5 {
		t.Fatalf("SpanCount = %d, want 5 (no entries dropped)", tr.SpanCount())
	}
	if tr.OrphanCount != 1 {
		t.Errorf("OrphanCount = %d, want 1", tr.OrphanCount)
	}
	if tr.DuplicateIDCount != 1 {
		t.Errorf("DuplicateIDCount = %d, want 1", tr.DuplicateIDCount)
	}
	if tr.CycleBreakCount != 1 {
		t.Errorf("CycleBreakCount = %d, want 1", tr.CycleBreakCount)
	}
	if len(tr.Roots) != 2 {
		t.Fatalf("len(Roots) = %d, want 2 (sp-orphan, sp-cyc-a)", len(tr.Roots))
	}

	// Pre-order: sp-orphan (0) -> sp-dup #1 (1), sp-dup #2 (1); sp-cyc-a (0) -> sp-cyc-b (1).
	assertSpanIDs(t, "Spans", tr.Spans, []string{"sp-orphan", "sp-dup", "sp-dup", "sp-cyc-a", "sp-cyc-b"})

	if !tr.Spans[0].Orphan || tr.Spans[0].Depth != 0 {
		t.Errorf("sp-orphan: Orphan=%v Depth=%d, want true/0", tr.Spans[0].Orphan, tr.Spans[0].Depth)
	}
	if tr.Spans[1].DuplicateID || tr.Spans[1].Depth != 1 || tr.Spans[1].Parent != tr.Spans[0] {
		t.Errorf("sp-dup #1: DuplicateID=%v Depth=%d Parent=%v", tr.Spans[1].DuplicateID, tr.Spans[1].Depth, tr.Spans[1].Parent)
	}
	if !tr.Spans[2].DuplicateID || tr.Spans[2].Depth != 1 || tr.Spans[2].Parent != tr.Spans[0] {
		t.Errorf("sp-dup #2: DuplicateID=%v Depth=%d Parent=%v", tr.Spans[2].DuplicateID, tr.Spans[2].Depth, tr.Spans[2].Parent)
	}
	if !tr.Spans[3].CycleBroken || tr.Spans[3].Depth != 0 || tr.Spans[3].Parent != nil {
		t.Errorf("sp-cyc-a: CycleBroken=%v Depth=%d Parent=%v", tr.Spans[3].CycleBroken, tr.Spans[3].Depth, tr.Spans[3].Parent)
	}
	if tr.Spans[4].CycleBroken || tr.Spans[4].Depth != 1 || tr.Spans[4].Parent != tr.Spans[3] {
		t.Errorf("sp-cyc-b: CycleBroken=%v Depth=%d Parent=%v", tr.Spans[4].CycleBroken, tr.Spans[4].Depth, tr.Spans[4].Parent)
	}

	wantStart := time.Date(2026, 12, 23, 10, 0, 21, 75_000_000, time.UTC)
	wantEnd := time.Date(2026, 12, 23, 10, 0, 21, 220_000_000, time.UTC)
	if !tr.Start.Equal(wantStart) || !tr.End.Equal(wantEnd) || tr.Duration != 145*time.Millisecond {
		t.Errorf("bounds = [%v, %v] (%v), want [%v, %v] (145ms)",
			tr.Start, tr.End, tr.Duration, wantStart, wantEnd)
	}
}

func TestCycleBreakingDeterminismAndTopologies(t *testing.T) {
	t0 := baseTime()

	t.Run("self cycle becomes root flagged CycleBroken", func(t *testing.T) {
		tr := Build("tr-self", []store.StoredEntry{
			makeStored(1, parser.Entry{
				SpanID:       "a",
				ParentSpanID: "a",
				StartTime:    t0,
				HasStartTime: true,
				Duration:     10 * time.Millisecond,
				HasDuration:  true,
			}),
		})
		if tr.CycleBreakCount != 1 || len(tr.Roots) != 1 || !tr.Roots[0].CycleBroken {
			t.Fatalf("self-cycle failed: breaks=%d roots=%d flag=%v",
				tr.CycleBreakCount, len(tr.Roots), tr.Roots[0].CycleBroken)
		}
	})

	t.Run("3-node cycle with attached subtree breaks earliest start deterministically across all permutations", func(t *testing.T) {
		// Cycle: a -> b -> c -> a; subtree d -> b (d starts earliest overall, but is NOT in the cycle!).
		// Earliest node inside the cycle {a, b, c} is a (t0+10ms), so a must always be broken.
		d := makeStored(10, parser.Entry{SpanID: "d", ParentSpanID: "b", StartTime: t0, HasStartTime: true, Duration: 5 * time.Millisecond, HasDuration: true})
		a := makeStored(20, parser.Entry{SpanID: "a", ParentSpanID: "c", StartTime: t0.Add(10 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})
		b := makeStored(30, parser.Entry{SpanID: "b", ParentSpanID: "a", StartTime: t0.Add(20 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})
		c := makeStored(40, parser.Entry{SpanID: "c", ParentSpanID: "b", StartTime: t0.Add(30 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})

		perms := [][]store.StoredEntry{
			{a, b, c, d},
			{d, c, b, a},
			{b, d, a, c},
			{c, a, d, b},
		}

		for pi, perm := range perms {
			tr := Build("tr-3cyc", perm)
			if tr.CycleBreakCount != 1 {
				t.Fatalf("perm %d: CycleBreakCount = %d, want 1", pi, tr.CycleBreakCount)
			}
			if len(tr.Roots) != 1 || tr.Roots[0].SpanID != "a" || !tr.Roots[0].CycleBroken {
				t.Fatalf("perm %d: expected sole cycle-broken root 'a', got %v", pi, spanIDs(tr.Roots))
			}
			// Tree: a (0) -> b (1) -> d (2, starts t0) and c (2, starts t0+30ms).
			assertSpanIDs(t, fmt.Sprintf("perm %d Spans", pi), tr.Spans, []string{"a", "b", "d", "c"})
			if tr.Spans[2].Parent != tr.Spans[1] || tr.Spans[3].Parent != tr.Spans[1] {
				t.Errorf("perm %d: expected d and c to remain children of b", pi)
			}
		}
	})

	t.Run("equal start times break cycle by lowest Seq regardless of input order", func(t *testing.T) {
		a := makeStored(5, parser.Entry{SpanID: "a", ParentSpanID: "b", StartTime: t0, HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})
		b := makeStored(2, parser.Entry{SpanID: "b", ParentSpanID: "a", StartTime: t0, HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})

		for _, perm := range [][]store.StoredEntry{{a, b}, {b, a}} {
			tr := Build("tr-seq", perm)
			if len(tr.Roots) != 1 || tr.Roots[0].SpanID != "b" || !tr.Roots[0].CycleBroken {
				t.Fatalf("expected lowest-Seq node 'b' to break cycle, got roots=%v", spanIDs(tr.Roots))
			}
			assertSpanIDs(t, "Spans", tr.Spans, []string{"b", "a"})
		}
	})

	t.Run("equal start and Seq break cycle by lowest original input index", func(t *testing.T) {
		first := makeStored(0, parser.Entry{SpanID: "first", ParentSpanID: "second", StartTime: t0, HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})
		second := makeStored(0, parser.Entry{SpanID: "second", ParentSpanID: "first", StartTime: t0, HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true})

		tr := Build("tr-input", []store.StoredEntry{first, second})
		if len(tr.Roots) != 1 || tr.Roots[0].SpanID != "first" || !tr.Roots[0].CycleBroken {
			t.Fatalf("expected first input index 'first' to break cycle, got roots=%v", spanIDs(tr.Roots))
		}
		assertSpanIDs(t, "Spans", tr.Spans, []string{"first", "second"})
	})

	t.Run("multiple disjoint cycles in one trace", func(t *testing.T) {
		entries := []store.StoredEntry{
			makeStored(1, parser.Entry{SpanID: "a1", ParentSpanID: "a2", StartTime: t0, HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
			makeStored(2, parser.Entry{SpanID: "a2", ParentSpanID: "a1", StartTime: t0.Add(5 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
			makeStored(3, parser.Entry{SpanID: "b1", ParentSpanID: "b2", StartTime: t0.Add(20 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
			makeStored(4, parser.Entry{SpanID: "b2", ParentSpanID: "b1", StartTime: t0.Add(25 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
		}
		tr := Build("tr-multi-cyc", entries)
		if tr.CycleBreakCount != 2 {
			t.Errorf("CycleBreakCount = %d, want 2", tr.CycleBreakCount)
		}
		assertSpanIDs(t, "Roots", tr.Roots, []string{"a1", "b1"})
		assertSpanIDs(t, "Spans", tr.Spans, []string{"a1", "a2", "b1", "b2"})
	})
}

func TestEntriesWithoutSpanIDIncludedNeverIndexedAsParents(t *testing.T) {
	t0 := baseTime()

	t.Run("flat trace with no span_id fields", func(t *testing.T) {
		entries := []store.StoredEntry{
			makeStored(1, parser.Entry{TraceID: "tr-flat", Service: "api", Message: "start", Time: t0, HasTime: true}),
			makeStored(2, parser.Entry{TraceID: "tr-flat", Service: "auth", Message: "check", Time: t0.Add(15 * time.Millisecond), HasTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
			makeStored(3, parser.Entry{TraceID: "tr-flat", Service: "api", Message: "done", Time: t0.Add(30 * time.Millisecond), HasTime: true}),
		}

		tr := Build("tr-flat", entries)
		if tr.HasSpanIDs {
			t.Error("HasSpanIDs = true, want false")
		}
		if tr.HasParentLinks {
			t.Error("HasParentLinks = true, want false")
		}
		if tr.DuplicateIDCount != 0 || tr.OrphanCount != 0 || tr.CycleBreakCount != 0 {
			t.Errorf("unexpected anomalies: dup=%d orphan=%d cycle=%d",
				tr.DuplicateIDCount, tr.OrphanCount, tr.CycleBreakCount)
		}
		if tr.SpanCount() != 3 || len(tr.Roots) != 3 {
			t.Fatalf("SpanCount=%d Roots=%d, want 3/3", tr.SpanCount(), len(tr.Roots))
		}
		for i, sp := range tr.Spans {
			if sp.Parent != nil || len(sp.Children) != 0 || sp.Depth != 0 {
				t.Errorf("span[%d]: Parent=%v Children=%d Depth=%d, want nil/0/0",
					i, sp.Parent, len(sp.Children), sp.Depth)
			}
		}
		if !tr.HasTimeline || tr.Duration != 30*time.Millisecond {
			t.Errorf("HasTimeline=%v Duration=%v, want true/30ms", tr.HasTimeline, tr.Duration)
		}
	})

	t.Run("mixed trace where entry without span_id attaches to parent but never parents others", func(t *testing.T) {
		entries := []store.StoredEntry{
			makeStored(1, parser.Entry{TraceID: "tr-mix", SpanID: "root", StartTime: t0, HasStartTime: true, Duration: 100 * time.Millisecond, HasDuration: true}),
			makeStored(2, parser.Entry{TraceID: "tr-mix", SpanID: "", ParentSpanID: "root", Message: "child event without span_id", Time: t0.Add(20 * time.Millisecond), HasTime: true}),
			makeStored(3, parser.Entry{TraceID: "tr-mix", SpanID: "", ParentSpanID: "", Message: "unattached event without span_id", Time: t0.Add(40 * time.Millisecond), HasTime: true}),
		}

		tr := Build("tr-mix", entries)
		if !tr.HasSpanIDs || !tr.HasParentLinks {
			t.Fatalf("HasSpanIDs=%v HasParentLinks=%v, want true/true", tr.HasSpanIDs, tr.HasParentLinks)
		}
		if tr.SpanCount() != 3 || len(tr.Roots) != 2 {
			t.Fatalf("SpanCount=%d Roots=%d, want 3/2", tr.SpanCount(), len(tr.Roots))
		}
		// Root 0 is "root" with child seq=2; Root 1 is seq=3 (not attached under seq=2!).
		if tr.Roots[0].SpanID != "root" || len(tr.Roots[0].Children) != 1 || tr.Roots[0].Children[0].Entry.Seq != 2 {
			t.Fatalf("unexpected children on root: %+v", tr.Roots[0].Children)
		}
		if tr.Roots[1].Entry.Seq != 3 || tr.Roots[1].Parent != nil || len(tr.Roots[1].Children) != 0 {
			t.Fatalf("expected seq=3 to be standalone root, got seq=%d parent=%v children=%d",
				tr.Roots[1].Entry.Seq, tr.Roots[1].Parent, len(tr.Roots[1].Children))
		}
		if len(tr.Roots[0].Children[0].Children) != 0 {
			t.Error("entry without span_id must never acquire children")
		}
	})
}

func TestDuplicateSpanIDChildrenAttachToCanonical(t *testing.T) {
	t0 := baseTime()
	entries := []store.StoredEntry{
		// Deliberately pass later duplicate first to confirm canonical ordering by start time.
		makeStored(2, parser.Entry{SpanID: "dup", Message: "later", StartTime: t0.Add(20 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
		makeStored(1, parser.Entry{SpanID: "dup", Message: "earlier", StartTime: t0.Add(10 * time.Millisecond), HasStartTime: true, Duration: 50 * time.Millisecond, HasDuration: true}),
		makeStored(3, parser.Entry{SpanID: "child", ParentSpanID: "dup", Message: "under canonical", StartTime: t0.Add(15 * time.Millisecond), HasStartTime: true, Duration: 10 * time.Millisecond, HasDuration: true}),
	}

	tr := Build("tr-dup", entries)
	if tr.DuplicateIDCount != 1 {
		t.Fatalf("DuplicateIDCount = %d, want 1", tr.DuplicateIDCount)
	}
	if len(tr.Roots) != 2 {
		t.Fatalf("len(Roots) = %d, want 2", len(tr.Roots))
	}
	canonical := tr.Roots[0]
	dup := tr.Roots[1]
	if canonical.Entry.Entry.Message != "earlier" || canonical.DuplicateID {
		t.Fatalf("expected 'earlier' as canonical root, got msg=%q dup=%v", canonical.Entry.Entry.Message, canonical.DuplicateID)
	}
	if dup.Entry.Entry.Message != "later" || !dup.DuplicateID {
		t.Fatalf("expected 'later' as duplicate root, got msg=%q dup=%v", dup.Entry.Entry.Message, dup.DuplicateID)
	}
	if len(canonical.Children) != 1 || canonical.Children[0].SpanID != "child" {
		t.Fatalf("expected 'child' attached to canonical span, got %v", spanIDs(canonical.Children))
	}
	if len(dup.Children) != 0 {
		t.Errorf("expected no children on duplicate span, got %d", len(dup.Children))
	}
}

func TestDeepChainDoesNotOverflowStack(t *testing.T) {
	const depth = 5000
	t0 := baseTime()
	entries := make([]store.StoredEntry, depth)
	for i := 0; i < depth; i++ {
		parentID := ""
		if i > 0 {
			parentID = fmt.Sprintf("sp-%d", i-1)
		}
		entries[i] = makeStored(uint64(i+1), parser.Entry{
			TraceID:      "tr-deep",
			SpanID:       fmt.Sprintf("sp-%d", i),
			ParentSpanID: parentID,
			StartTime:    t0.Add(time.Duration(i) * time.Microsecond),
			HasStartTime: true,
			Duration:     time.Duration(depth-i) * time.Millisecond,
			HasDuration:  true,
		})
	}

	tr := Build("tr-deep", entries)
	if tr.SpanCount() != depth {
		t.Fatalf("SpanCount = %d, want %d", tr.SpanCount(), depth)
	}
	if tr.Spans[depth-1].Depth != depth-1 {
		t.Errorf("leaf depth = %d, want %d", tr.Spans[depth-1].Depth, depth-1)
	}
	if len(tr.CriticalPath) != depth {
		t.Errorf("len(CriticalPath) = %d, want %d", len(tr.CriticalPath), depth)
	}
}

func spanIDs(spans []*Span) []string {
	out := make([]string, len(spans))
	for i, s := range spans {
		out[i] = s.SpanID
	}
	return out
}

func assertSpanIDs(t *testing.T, label string, got []*Span, want []string) {
	t.Helper()
	gotIDs := spanIDs(got)
	if len(gotIDs) != len(want) {
		t.Fatalf("%s = %v (len %d), want %v (len %d)", label, gotIDs, len(gotIDs), want, len(want))
	}
	for i := range want {
		if gotIDs[i] != want[i] {
			t.Fatalf("%s[%d] = %q, want %q (full got=%v, want=%v)", label, i, gotIDs[i], want[i], gotIDs, want)
		}
	}
}
