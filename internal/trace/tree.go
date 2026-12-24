package trace

import (
	"sort"

	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
)

// Build reconstructs a Trace (span tree, timeline bounds, self times, and
// critical path) from the log entries belonging to a single correlation ID.
//
// If traceID is empty, Build derives Trace.ID from the first entry with a
// non-empty Entry.TraceID.
//
// Structural rules:
//   - Entries without a SpanID are included in the trace (attaching to their
//     ParentSpanID if present and found, otherwise becoming roots) and are
//     never indexed as parents of other spans.
//   - Duplicate SpanIDs are all preserved as separate Span nodes. The earliest
//     span in canonical order (start, Seq, input) is indexed for parent lookup;
//     later duplicates are flagged DuplicateID.
//   - Spans whose ParentSpanID does not match any indexed span become roots
//     flagged Orphan, with their own subtrees preserved.
//   - Self-cycles (ParentSpanID == SpanID) and multi-node cycles are broken
//     deterministically in O(N) without recursion by detaching the parent link
//     of the earliest node in the cycle under canonical order (start, Seq,
//     input) and flagging it CycleBroken. Subtrees hanging off cycle nodes
//     remain attached.
func Build(traceID string, entries []store.StoredEntry) *Trace {
	t := &Trace{
		ID: traceID,
	}
	if len(entries) == 0 {
		return t
	}

	nodes := make([]*Span, len(entries))
	services := make(map[string]struct{}, 4)

	for i, se := range entries {
		e := se.Entry
		if t.ID == "" && e.TraceID != "" {
			t.ID = e.TraceID
		}
		if e.Service != "" {
			services[e.Service] = struct{}{}
		}
		isErr := e.Level == parser.LevelError
		if isErr {
			t.ErrorCount++
		}
		if e.SpanID != "" {
			t.HasSpanIDs = true
		}
		if e.HasDuration {
			t.HasDurations = true
		}

		s := &Span{
			Entry:        se,
			SpanID:       e.SpanID,
			ParentSpanID: e.ParentSpanID,
			IsError:      isErr,
			inputIdx:     i,
		}
		resolveSpanTiming(s)
		nodes[i] = s
	}
	t.ServiceCount = len(services)

	// Sort a working slice into canonical order (start, Seq, input) so
	// duplicate SpanID indexing and cycle-breaking are deterministic regardless
	// of arrival order.
	canonical := make([]*Span, len(nodes))
	copy(canonical, nodes)
	sortSpans(canonical)

	// Index canonical spans by non-empty SpanID. Entries without SpanID are
	// never indexed as parents.
	byID := make(map[string]*Span, len(canonical))
	for _, s := range canonical {
		if s.SpanID == "" {
			continue
		}
		if _, exists := byID[s.SpanID]; exists {
			s.DuplicateID = true
			t.DuplicateIDCount++
			continue
		}
		byID[s.SpanID] = s
	}

	// Pass 1: resolve tentative parent links.
	for _, s := range canonical {
		if s.ParentSpanID == "" {
			continue
		}
		if s.SpanID != "" && s.ParentSpanID == s.SpanID {
			s.CycleBroken = true
			t.CycleBreakCount++
			continue
		}
		parent, ok := byID[s.ParentSpanID]
		if !ok {
			s.Orphan = true
			t.OrphanCount++
			continue
		}
		s.Parent = parent
	}

	// Pass 2: iterative O(N) cycle detection and breaking over the functional
	// parent-pointer graph (each node has out-degree <= 1).
	breakCycles(canonical, t)

	// Pass 3: populate Roots and Children from acyclic Parent pointers.
	for _, s := range canonical {
		if s.Parent == nil {
			t.Roots = append(t.Roots, s)
		} else {
			s.Parent.Children = append(s.Parent.Children, s)
			t.HasParentLinks = true
		}
	}

	// Sort roots and each node's children in canonical order (start, Seq, input).
	sortSpans(t.Roots)
	for _, s := range canonical {
		if len(s.Children) > 1 {
			sortSpans(s.Children)
		}
	}

	// Pass 4: iterative pre-order traversal to assign Depth and populate Spans.
	flattenPreOrder(t, len(nodes))

	// Compute trace timeline bounds, per-span offsets, and self times.
	computeTimeline(t)

	// Compute critical path (populated in pre-order).
	computeCriticalPath(t)

	return t
}

// compareSpans defines the canonical total order over spans:
//  1. Timed spans before untimed spans.
//  2. Earliest Start ascending (for timed spans).
//  3. Entry.Seq ascending.
//  4. Original input slice index ascending.
func compareSpans(a, b *Span) int {
	if a.HasTiming != b.HasTiming {
		if a.HasTiming {
			return -1
		}
		return 1
	}
	if a.HasTiming {
		if cmp := a.Start.Compare(b.Start); cmp != 0 {
			return cmp
		}
	}
	if a.Entry.Seq != b.Entry.Seq {
		if a.Entry.Seq < b.Entry.Seq {
			return -1
		}
		return 1
	}
	if a.inputIdx < b.inputIdx {
		return -1
	}
	if a.inputIdx > b.inputIdx {
		return 1
	}
	return 0
}

func sortSpans(spans []*Span) {
	sort.Slice(spans, func(i, j int) bool {
		return compareSpans(spans[i], spans[j]) < 0
	})
}

// breakCycles eliminates all directed cycles in the Parent pointer graph in
// O(N) time without recursion. For each cycle, the earliest node under
// canonical order (start, Seq, input) has its Parent pointer cleared and
// CycleBroken set to true, turning it into a root while keeping attached
// subtrees intact.
func breakCycles(nodes []*Span, t *Trace) {
	const (
		unvisited uint8 = iota
		visiting
		done
	)

	// Index nodes by inputIdx (0..len(nodes)-1) to avoid map overhead.
	state := make([]uint8, len(nodes))
	posInPath := make([]int, len(nodes))
	path := make([]*Span, 0, 16)

	for _, start := range nodes {
		if state[start.inputIdx] != unvisited {
			continue
		}

		path = path[:0]
		cur := start
		for cur != nil && state[cur.inputIdx] == unvisited {
			state[cur.inputIdx] = visiting
			posInPath[cur.inputIdx] = len(path)
			path = append(path, cur)
			cur = cur.Parent
		}

		if cur != nil && state[cur.inputIdx] == visiting {
			cycle := path[posInPath[cur.inputIdx]:]
			breakNode := cycle[0]
			for _, candidate := range cycle[1:] {
				if compareSpans(candidate, breakNode) < 0 {
					breakNode = candidate
				}
			}
			breakNode.Parent = nil
			breakNode.CycleBroken = true
			t.CycleBreakCount++
		}

		for _, n := range path {
			state[n.inputIdx] = done
		}
	}
}

func flattenPreOrder(t *Trace, total int) {
	t.Spans = make([]*Span, 0, total)
	if len(t.Roots) == 0 {
		return
	}

	type stackItem struct {
		span  *Span
		depth int
	}

	stack := make([]stackItem, 0, len(t.Roots))
	for i := len(t.Roots) - 1; i >= 0; i-- {
		stack = append(stack, stackItem{span: t.Roots[i], depth: 0})
	}

	for len(stack) > 0 {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		s := top.span
		s.Depth = top.depth
		s.flatIdx = len(t.Spans)
		t.Spans = append(t.Spans, s)

		for i := len(s.Children) - 1; i >= 0; i-- {
			stack = append(stack, stackItem{
				span:  s.Children[i],
				depth: top.depth + 1,
			})
		}
	}
}
