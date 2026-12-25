package trace

import (
	"fmt"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func makeDiffEntry(
	seq uint64,
	traceID, spanID, parentID string,
	svc, msg string,
	lvl parser.Level,
	endOffset time.Duration,
	dur time.Duration,
	hasDur bool,
) store.StoredEntry {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	return store.StoredEntry{
		Seq: seq,
		Entry: parser.Entry{
			HasTime:      true,
			Time:         base.Add(endOffset),
			Level:        lvl,
			Service:      svc,
			Message:      msg,
			TraceID:      traceID,
			SpanID:       spanID,
			ParentSpanID: parentID,
			HasDuration:  hasDur,
			Duration:     dur,
		},
	}
}

func TestDiffAlignsTreesWithDeltasAddedRemovedAndErrors(t *testing.T) {
	// Baseline healthy checkout trace A.
	entriesA := []store.StoredEntry{
		makeDiffEntry(1, "tr-a", "a-auth", "a-root", "auth", "verify jwt", parser.LevelInfo, 20*time.Millisecond, 15*time.Millisecond, true),
		makeDiffEntry(2, "tr-a", "a-pg-sel", "a-ord", "postgres", "SELECT stock FROM inventory", parser.LevelDebug, 35*time.Millisecond, 10*time.Millisecond, true),
		makeDiffEntry(3, "tr-a", "a-pg-ins", "a-ord", "postgres", "INSERT INTO orders (id, user_id)", parser.LevelDebug, 50*time.Millisecond, 12*time.Millisecond, true),
		makeDiffEntry(4, "tr-a", "a-pay", "a-ord", "payment", "charge captured", parser.LevelInfo, 90*time.Millisecond, 35*time.Millisecond, true),
		makeDiffEntry(5, "tr-a", "a-ord", "a-root", "orders", "order created", parser.LevelInfo, 95*time.Millisecond, 70*time.Millisecond, true),
		makeDiffEntry(6, "tr-a", "a-root", "", "api-gateway", "POST /v1/checkout completed", parser.LevelInfo, 100*time.Millisecond, 100*time.Millisecond, true),
	}

	// Slow failing checkout trace B (different span IDs, missing SELECT, added point marker, payment error).
	entriesB := []store.StoredEntry{
		makeDiffEntry(11, "tr-b", "b-auth", "b-root", "auth", "verify jwt", parser.LevelInfo, 18*time.Millisecond, 12*time.Millisecond, true),
		makeDiffEntry(12, "tr-b", "b-pg-ins", "b-ord", "postgres", "INSERT INTO orders (id, status)", parser.LevelDebug, 48*time.Millisecond, 24*time.Millisecond, true),
		makeDiffEntry(13, "tr-b", "b-pay", "b-ord", "payment", "charge gateway timeout", parser.LevelError, 700*time.Millisecond, 650*time.Millisecond, true),
		makeDiffEntry(14, "tr-b", "b-pt", "b-ord", "orders", "order marked pending_retry", parser.LevelWarn, 705*time.Millisecond, 0, false),
		makeDiffEntry(15, "tr-b", "b-ord", "b-root", "orders", "create order failed: timeout", parser.LevelError, 720*time.Millisecond, 695*time.Millisecond, true),
		makeDiffEntry(16, "tr-b", "b-root", "", "api-gateway", "POST /v1/checkout failed", parser.LevelError, 740*time.Millisecond, 740*time.Millisecond, true),
	}

	trA := Build("tr-a", entriesA)
	trB := Build("tr-b", entriesB)
	d := Diff(trA, trB)

	if d.IDA != "tr-a" || d.IDB != "tr-b" {
		t.Fatalf("IDs = (%q, %q), want (tr-a, tr-b)", d.IDA, d.IDB)
	}
	if d.MissingA || d.MissingB || d.SameTrace {
		t.Fatalf("unexpected flags: missingA=%v missingB=%v same=%v", d.MissingA, d.MissingB, d.SameTrace)
	}
	if !d.HasTotalDelta || d.TotalDelta != 640*time.Millisecond {
		t.Fatalf("TotalDelta = (%v, %v), want (true, 640ms)", d.HasTotalDelta, d.TotalDelta)
	}
	if d.ErrorCountA != 0 || d.ErrorCountB != 3 || d.ErrorDelta != 3 {
		t.Fatalf("errors = (A=%d, B=%d, delta=%d), want (0, 3, +3)", d.ErrorCountA, d.ErrorCountB, d.ErrorDelta)
	}
	if d.MatchedCount != 5 || d.OnlyACount != 1 || d.OnlyBCount != 1 {
		t.Fatalf("counts = (matched=%d, onlyA=%d, onlyB=%d), want (5, 1, 1)", d.MatchedCount, d.OnlyACount, d.OnlyBCount)
	}

	type wantRow struct {
		kind      DiffRowKind
		depth     int
		svc       string
		hasDelta  bool
		delta     time.Duration
		errChange ErrorDiffKind
	}
	want := []wantRow{
		{DiffMatched, 0, "api-gateway", true, 640 * time.Millisecond, ErrorAdded},
		{DiffMatched, 1, "auth", true, -3 * time.Millisecond, ErrorNone},
		{DiffMatched, 1, "orders", true, 625 * time.Millisecond, ErrorAdded},
		{DiffOnlyA, 2, "postgres", false, 0, ErrorNone},
		{DiffMatched, 2, "postgres", true, 12 * time.Millisecond, ErrorNone},
		{DiffMatched, 2, "payment", true, 615 * time.Millisecond, ErrorAdded},
		{DiffOnlyB, 2, "orders", false, 0, ErrorNone},
	}

	if len(d.Rows) != len(want) {
		t.Fatalf("len(Rows) = %d, want %d", len(d.Rows), len(want))
	}
	for i, w := range want {
		got := d.Rows[i]
		if got.Kind != w.kind || got.Depth != w.depth || got.Service != w.svc ||
			got.HasDelta != w.hasDelta || got.Delta != w.delta || got.ErrorChange != w.errChange {
			t.Errorf("row[%d] = (%v, depth=%d, svc=%q, hasDelta=%v, delta=%v, err=%v), want (%v, depth=%d, svc=%q, hasDelta=%v, delta=%v, err=%v)",
				i, got.Kind, got.Depth, got.Service, got.HasDelta, got.Delta, got.ErrorChange,
				w.kind, w.depth, w.svc, w.hasDelta, w.delta, w.errChange)
		}
	}
}

func TestDiffErrorTransitionsAndPointMarkers(t *testing.T) {
	trA := Build("tr-a", []store.StoredEntry{
		makeDiffEntry(1, "tr-a", "a1", "", "api", "resolved err", parser.LevelError, 20*time.Millisecond, 20*time.Millisecond, true),
		makeDiffEntry(2, "tr-a", "a2", "", "db", "persistent err", parser.LevelError, 40*time.Millisecond, 10*time.Millisecond, true),
		makeDiffEntry(3, "tr-a", "a3", "", "cache", "point event", parser.LevelInfo, 50*time.Millisecond, 0, false),
	})
	trB := Build("tr-b", []store.StoredEntry{
		makeDiffEntry(4, "tr-b", "b1", "", "api", "resolved err", parser.LevelInfo, 15*time.Millisecond, 15*time.Millisecond, true),
		makeDiffEntry(5, "tr-b", "b2", "", "db", "persistent err", parser.LevelError, 35*time.Millisecond, 10*time.Millisecond, true),
		makeDiffEntry(6, "tr-b", "b3", "", "cache", "point event", parser.LevelInfo, 45*time.Millisecond, 5*time.Millisecond, true),
	})

	d := Diff(trA, trB)
	if len(d.Rows) != 3 {
		t.Fatalf("len(Rows) = %d, want 3", len(d.Rows))
	}
	if d.Rows[0].ErrorChange != ErrorResolved || !d.Rows[0].HasError() || !d.Rows[0].Changed() {
		t.Errorf("row 0 error = %v, want ErrorResolved", d.Rows[0].ErrorChange)
	}
	if d.Rows[1].ErrorChange != ErrorBoth || !d.Rows[1].HasError() || d.Rows[1].Changed() {
		t.Errorf("row 1 = (err=%v, changed=%v), want (ErrorBoth, false)", d.Rows[1].ErrorChange, d.Rows[1].Changed())
	}
	if d.Rows[2].HasDurationA || !d.Rows[2].HasDurationB || d.Rows[2].HasDelta || !d.Rows[2].Changed() {
		t.Errorf("row 2 point-vs-duration = (hasA=%v, hasB=%v, hasDelta=%v, changed=%v), want (false, true, false, true)",
			d.Rows[2].HasDurationA, d.Rows[2].HasDurationB, d.Rows[2].HasDelta, d.Rows[2].Changed())
	}
}

func TestDiffHandlesMissingNilAndEvictedTraces(t *testing.T) {
	// Both nil.
	bothNil := DiffWithIDs("evicted-a", nil, "evicted-b", nil)
	if !bothNil.MissingA || !bothNil.MissingB || len(bothNil.Rows) != 0 {
		t.Fatalf("bothNil = (missA=%v, missB=%v, rows=%d), want (true, true, 0)",
			bothNil.MissingA, bothNil.MissingB, len(bothNil.Rows))
	}
	if bothNil.IDA != "evicted-a" || bothNil.IDB != "evicted-b" {
		t.Fatalf("IDs = (%q, %q), want preserved evicted IDs", bothNil.IDA, bothNil.IDB)
	}

	// Only A missing (evicted), B has nested tree.
	trB := Build("live-b", []store.StoredEntry{
		makeDiffEntry(1, "live-b", "b-root", "", "api", "root", parser.LevelInfo, 100*time.Millisecond, 100*time.Millisecond, true),
		makeDiffEntry(2, "live-b", "b-child", "b-root", "db", "query", parser.LevelError, 80*time.Millisecond, 50*time.Millisecond, true),
	})
	onlyB := DiffWithIDs("evicted-a", Build("evicted-a", nil), "live-b", trB)
	if !onlyB.MissingA || onlyB.MissingB || onlyB.OnlyBCount != 2 || onlyB.OnlyACount != 0 {
		t.Fatalf("onlyB summary = (missA=%v, missB=%v, onlyA=%d, onlyB=%d)",
			onlyB.MissingA, onlyB.MissingB, onlyB.OnlyACount, onlyB.OnlyBCount)
	}
	if len(onlyB.Rows) != 2 || onlyB.Rows[0].Depth != 0 || onlyB.Rows[1].Depth != 1 || onlyB.Rows[1].ErrorChange != ErrorAdded {
		t.Fatalf("onlyB rows = %+v, want depth 0/1 with ErrorAdded", onlyB.Rows)
	}

	// Only B missing (evicted), A has nested tree.
	onlyA := DiffWithIDs("live-a", trB, "evicted-b", nil)
	if onlyA.MissingA || !onlyA.MissingB || onlyA.OnlyACount != 2 || onlyA.OnlyBCount != 0 {
		t.Fatalf("onlyA summary = (missA=%v, missB=%v, onlyA=%d, onlyB=%d)",
			onlyA.MissingA, onlyA.MissingB, onlyA.OnlyACount, onlyA.OnlyBCount)
	}
	if len(onlyA.Rows) != 2 || onlyA.Rows[1].ErrorChange != ErrorResolved {
		t.Fatalf("onlyA rows = %+v, want ErrorResolved on error span", onlyA.Rows)
	}
}

func TestDiffHandlesCyclicOrphanAndDuplicateTraces(t *testing.T) {
	// Trace A has a 2-node cycle + orphan + duplicate span ID.
	trA := Build("cyc-a", []store.StoredEntry{
		makeDiffEntry(1, "cyc-a", "s1", "s2", "orders", "cycle node 1", parser.LevelWarn, 20*time.Millisecond, 10*time.Millisecond, true),
		makeDiffEntry(2, "cyc-a", "s2", "s1", "orders", "cycle node 2", parser.LevelError, 30*time.Millisecond, 15*time.Millisecond, true),
		makeDiffEntry(3, "cyc-a", "s3", "missing-parent", "payment", "orphan span", parser.LevelInfo, 40*time.Millisecond, 20*time.Millisecond, true),
		makeDiffEntry(4, "cyc-a", "s3", "s1", "payment", "dup span", parser.LevelInfo, 50*time.Millisecond, 5*time.Millisecond, true),
	})
	// Trace B has a self-cycle.
	trB := Build("cyc-b", []store.StoredEntry{
		makeDiffEntry(10, "cyc-b", "x1", "x1", "orders", "cycle node 1", parser.LevelInfo, 25*time.Millisecond, 12*time.Millisecond, true),
		makeDiffEntry(11, "cyc-b", "x2", "x1", "orders", "cycle node 2", parser.LevelError, 40*time.Millisecond, 25*time.Millisecond, true),
	})

	d := Diff(trA, trB)
	if trA.CycleBreakCount == 0 || trB.CycleBreakCount == 0 {
		t.Fatalf("expected cycle breaks in built traces: A=%d B=%d", trA.CycleBreakCount, trB.CycleBreakCount)
	}
	if d.SpanCountA != 4 || d.SpanCountB != 2 {
		t.Fatalf("span counts = (%d, %d), want (4, 2)", d.SpanCountA, d.SpanCountB)
	}
	if d.MatchedCount != 2 || d.OnlyACount != 2 {
		t.Fatalf("matched=%d onlyA=%d onlyB=%d, want 2/2/0", d.MatchedCount, d.OnlyACount, d.OnlyBCount)
	}
}

func TestDiffLargeFlatAndDeepTracesDoNotHangOrOverflow(t *testing.T) {
	// Deep chain of 600 spans (iterative traversal must not overflow stack).
	const depthN = 600
	deepA := make([]store.StoredEntry, depthN)
	deepB := make([]store.StoredEntry, depthN)
	for i := range depthN {
		parentA := ""
		parentB := ""
		if i > 0 {
			parentA = fmt.Sprintf("a-%d", i-1)
			parentB = fmt.Sprintf("b-%d", i-1)
		}
		deepA[i] = makeDiffEntry(uint64(i+1), "deep-a", fmt.Sprintf("a-%d", i), parentA, "svc", "step", parser.LevelInfo, time.Duration(i+1)*time.Millisecond, time.Millisecond, true)
		deepB[i] = makeDiffEntry(uint64(i+1), "deep-b", fmt.Sprintf("b-%d", i), parentB, "svc", "step", parser.LevelInfo, time.Duration(i+1)*time.Millisecond, 2*time.Millisecond, true)
	}
	dDeep := Diff(Build("deep-a", deepA), Build("deep-b", deepB))
	if len(dDeep.Rows) != depthN || dDeep.MatchedCount != depthN || dDeep.Rows[depthN-1].Depth != depthN-1 {
		t.Fatalf("deep diff = (rows=%d, matched=%d, lastDepth=%d)", len(dDeep.Rows), dDeep.MatchedCount, dDeep.Rows[len(dDeep.Rows)-1].Depth)
	}

	// Large flat sibling lists exceeding maxDiffDPCells (300 x 300 = 90000 > 65536).
	const flatN = 300
	flatA := make([]store.StoredEntry, flatN)
	flatB := make([]store.StoredEntry, flatN)
	for i := range flatN {
		flatA[i] = makeDiffEntry(uint64(i+1), "flat-a", "", "", "svc", fmt.Sprintf("op-%d", i), parser.LevelInfo, time.Duration(i+1)*time.Millisecond, time.Millisecond, true)
		flatB[i] = makeDiffEntry(uint64(i+1), "flat-b", "", "", "svc", fmt.Sprintf("op-%d", i), parser.LevelInfo, time.Duration(i+1)*time.Millisecond, 3*time.Millisecond, true)
	}
	dFlat := Diff(Build("flat-a", flatA), Build("flat-b", flatB))
	if len(dFlat.Rows) != flatN || dFlat.MatchedCount != flatN {
		t.Fatalf("flat linear diff = (rows=%d, matched=%d), want (%d, %d)", len(dFlat.Rows), dFlat.MatchedCount, flatN, flatN)
	}
	if !dFlat.Rows[0].HasDelta || dFlat.Rows[0].Delta != 2*time.Millisecond {
		t.Fatalf("flat row 0 delta = (%v, %v), want (true, 2ms)", dFlat.Rows[0].HasDelta, dFlat.Rows[0].Delta)
	}
}
