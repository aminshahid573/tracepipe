package trace

import (
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

func spanEntry(seq uint64, id, parent string, startOffsetMs, durMs int) store.StoredEntry {
	t0 := baseTime()
	return makeStored(seq, parser.Entry{
		TraceID:      "tr-cp",
		SpanID:       id,
		ParentSpanID: parent,
		StartTime:    t0.Add(time.Duration(startOffsetMs) * time.Millisecond),
		HasStartTime: true,
		Duration:     time.Duration(durMs) * time.Millisecond,
		HasDuration:  true,
	})
}

func TestCriticalPathParallelFanOut(t *testing.T) {
	// root [0, 500]:
	//   auth   [5, 25]    (sequential before fan-out -> critical)
	//   cache  [28, 80]   (parallel fast sibling starting slightly before db -> excluded)
	//   db     [30, 480]  (parallel slow sibling -> critical)
	//   render [485, 495] (sequential after fan-out -> critical)
	tr := Build("tr-cp", []store.StoredEntry{
		spanEntry(1, "root", "", 0, 500),
		spanEntry(2, "auth", "root", 5, 20),
		spanEntry(3, "cache", "root", 28, 52),
		spanEntry(4, "db", "root", 30, 450),
		spanEntry(5, "render", "root", 485, 10),
	})

	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"root", "auth", "db", "render"})
	for _, sp := range tr.Spans {
		if sp.SpanID == "cache" && sp.Critical {
			t.Error("parallel fast sibling 'cache' should not be on critical path")
		}
	}
}

func TestCriticalPathOverlappingSiblingsHeuristic(t *testing.T) {
	// Documents and tests the backward-walk heuristic on partially overlapping siblings:
	// root [0, 500]:
	//   prep     [5, 80]    (finishes before mainB starts at 100 -> critical)
	//   overlapA [10, 200]  (overlaps mainB [100, 480], finishes earlier -> excluded)
	//   mainB    [100, 480] (finishes latest -> critical)
	tr := Build("tr-cp", []store.StoredEntry{
		spanEntry(1, "root", "", 0, 500),
		spanEntry(2, "prep", "root", 5, 75),
		spanEntry(3, "overlapA", "root", 10, 190),
		spanEntry(4, "mainB", "root", 100, 380),
	})

	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"root", "prep", "mainB"})
	for _, sp := range tr.Spans {
		if sp.SpanID == "overlapA" && sp.Critical {
			t.Error("partially overlapping sibling 'overlapA' should be excluded by backward-walk heuristic")
		}
	}
}

func TestCriticalPathNestedParallelBranchesPreOrder(t *testing.T) {
	// root [0, 500]:
	//   branchA [10, 200] -> leafA [20, 190] (parallel, faster -> excluded)
	//   branchB [10, 490]:
	//     leafB1 [20, 100] (parallel, faster -> excluded)
	//     leafB2 [25, 480] (slow -> critical)
	tr := Build("tr-cp", []store.StoredEntry{
		spanEntry(1, "root", "", 0, 500),
		spanEntry(2, "branchA", "root", 10, 190),
		spanEntry(3, "leafA", "branchA", 20, 170),
		spanEntry(4, "branchB", "root", 10, 480),
		spanEntry(5, "leafB1", "branchB", 20, 80),
		spanEntry(6, "leafB2", "branchB", 25, 455),
	})

	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"root", "branchB", "leafB2"})

	// Verify CriticalPath strictly preserves pre-order index order from Trace.Spans.
	lastIdx := -1
	for _, cp := range tr.CriticalPath {
		if cp.flatIdx <= lastIdx {
			t.Fatalf("CriticalPath not in pre-order: %s (flatIdx=%d) after %d", cp.SpanID, cp.flatIdx, lastIdx)
		}
		lastIdx = cp.flatIdx
	}
}

func TestCriticalPathTieBreakingLongestDurationWins(t *testing.T) {
	// Two children end at the exact same timestamp (480ms):
	//   short [100, 480] (380ms)
	//   long  [20, 480]  (460ms) -> longer duration / earlier start must win.
	tr := Build("tr-cp", []store.StoredEntry{
		spanEntry(1, "root", "", 0, 500),
		spanEntry(2, "short", "root", 100, 380),
		spanEntry(3, "long", "root", 20, 460),
	})

	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"root", "long"})
}

func TestCriticalPathMultipleRoots(t *testing.T) {
	t.Run("parallel roots select slower root", func(t *testing.T) {
		tr := Build("tr-cp", []store.StoredEntry{
			spanEntry(1, "r-fast", "", 0, 100),
			spanEntry(2, "r-slow", "", 10, 400),
		})
		assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"r-slow"})
	})

	t.Run("sequential roots include both in pre-order", func(t *testing.T) {
		tr := Build("tr-cp", []store.StoredEntry{
			spanEntry(1, "r1", "", 0, 100),
			spanEntry(2, "r2", "", 120, 200),
		})
		assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"r1", "r2"})
	})
}

func TestCriticalPathPointMarkerParentWithTimedChild(t *testing.T) {
	t0 := baseTime()
	tr := Build("tr-cp", []store.StoredEntry{
		makeStored(1, parser.Entry{
			TraceID: "tr-cp",
			SpanID:  "parent-point",
			Time:    t0.Add(500 * time.Millisecond),
			HasTime: true, // point marker (no duration)
		}),
		spanEntry(2, "child-work", "parent-point", 50, 400),
	})

	// parent-point itself is a point marker (not Critical), while its timed child is Critical.
	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"child-work"})
	if tr.Roots[0].Critical {
		t.Error("point-marker parent should not be marked Critical")
	}
}

func TestCriticalPathClockSkewChildEndingAfterParent(t *testing.T) {
	tr := Build("tr-cp", []store.StoredEntry{
		spanEntry(1, "root", "", 0, 100),
		spanEntry(2, "skewed-child", "root", 20, 100), // [20, 120] ends 20ms after root
	})

	assertSpanIDs(t, "CriticalPath", tr.CriticalPath, []string{"root", "skewed-child"})
}

func TestCriticalPathUntimedAndPointOnlyTracesAreEmpty(t *testing.T) {
	t0 := baseTime()

	t.Run("all point markers", func(t *testing.T) {
		tr := Build("tr-pts", []store.StoredEntry{
			makeStored(1, parser.Entry{SpanID: "p1", Time: t0, HasTime: true}),
			makeStored(2, parser.Entry{SpanID: "p2", ParentSpanID: "p1", Time: t0.Add(50 * time.Millisecond), HasTime: true}),
		})
		if len(tr.CriticalPath) != 0 {
			t.Errorf("expected empty CriticalPath for point-only trace, got %v", spanIDs(tr.CriticalPath))
		}
	})

	t.Run("all untimed", func(t *testing.T) {
		tr := Build("tr-untimed", []store.StoredEntry{
			makeStored(1, parser.Entry{SpanID: "u1", Duration: 50 * time.Millisecond, HasDuration: true}),
		})
		if len(tr.CriticalPath) != 0 {
			t.Errorf("expected empty CriticalPath for untimed trace, got %v", spanIDs(tr.CriticalPath))
		}
	})
}
