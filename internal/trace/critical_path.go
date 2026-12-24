package trace

import "time"

type cpMeta struct {
	hasDur   bool
	effStart time.Time
	effEnd   time.Time
}

// computeCriticalPath marks spans on the trace's critical path and populates
// Trace.CriticalPath in pre-order traversal order.
//
// Heuristic note:
// Because piped logs carry parent/child intervals without explicit causal
// edges between sibling spans, this uses an approximate backward-walk
// heuristic (adapted from Jaeger-style critical path analysis):
//   - Starting from a virtual trace root covering all Roots, and recursively
//     (iteratively) within each selected span, walk backwards from the span's
//     effective end time (`cursor`).
//   - At each step, pick the direct child whose subtree finishes latest at or
//     before `cursor` (breaking ties by earliest effective start / longest
//     effective duration, then canonical span order), and move `cursor` back
//     to that child's effective start.
//   - Sequential children (finishing at or before the critical successor's
//     start) are included; concurrent or partially overlapping siblings that
//     finish after the critical successor started are excluded.
//   - Point markers (IsPoint == true) and zero-duration spans are never marked
//     Critical, though untimed or point-marker parents are still traversed if
//     they have timed descendants with positive duration.
func computeCriticalPath(t *Trace) {
	n := len(t.Spans)
	if n == 0 {
		return
	}

	// Bottom-up pass over reverse pre-order computes effective subtree bounds
	// without recursion (every child appears after its parent in t.Spans).
	meta := make([]cpMeta, n)
	for i := n - 1; i >= 0; i-- {
		s := t.Spans[i]
		var m cpMeta
		if s.HasTiming && !s.IsPoint && s.Duration > 0 {
			m.hasDur = true
			m.effStart = s.Start
			m.effEnd = s.End
		}
		for _, c := range s.Children {
			cm := meta[c.flatIdx]
			if !cm.hasDur {
				continue
			}
			if !m.hasDur {
				m.hasDur = true
				m.effStart = cm.effStart
				m.effEnd = cm.effEnd
				continue
			}
			if cm.effStart.Before(m.effStart) {
				m.effStart = cm.effStart
			}
			if cm.effEnd.After(m.effEnd) {
				m.effEnd = cm.effEnd
			}
		}
		meta[i] = m
	}

	var virtualEnd time.Time
	hasAny := false
	for _, r := range t.Roots {
		rm := meta[r.flatIdx]
		if !rm.hasDur {
			continue
		}
		if !hasAny || rm.effEnd.After(virtualEnd) {
			virtualEnd = rm.effEnd
			hasAny = true
		}
	}
	if !hasAny {
		return
	}

	stack := selectCriticalChildren(t.Roots, virtualEnd, meta)
	for len(stack) > 0 {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if s.HasTiming && !s.IsPoint && s.Duration > 0 {
			s.Critical = true
		}
		if len(s.Children) > 0 {
			selected := selectCriticalChildren(s.Children, meta[s.flatIdx].effEnd, meta)
			stack = append(stack, selected...)
		}
	}

	// Collect CriticalPath strictly in pre-order traversal order.
	for _, s := range t.Spans {
		if s.Critical {
			t.CriticalPath = append(t.CriticalPath, s)
		}
	}
}

// selectCriticalChildren walks backwards from initialCursor, selecting direct
// children with positive-duration subtrees that finish at or before cursor.
func selectCriticalChildren(children []*Span, initialCursor time.Time, meta []cpMeta) []*Span {
	if len(children) == 0 {
		return nil
	}

	var picked []bool
	var selected []*Span
	cursor := initialCursor

	for {
		bestIdx := -1
		var best *Span
		var bestMeta cpMeta

		for i, c := range children {
			if picked != nil && picked[i] {
				continue
			}
			cm := meta[c.flatIdx]
			if !cm.hasDur || cm.effEnd.After(cursor) {
				continue
			}
			if bestIdx < 0 || betterCriticalCandidate(c, cm, best, bestMeta) {
				bestIdx = i
				best = c
				bestMeta = cm
			}
		}

		if bestIdx < 0 {
			break
		}
		if picked == nil {
			picked = make([]bool, len(children))
		}
		picked[bestIdx] = true
		selected = append(selected, best)
		cursor = bestMeta.effStart
	}

	return selected
}

func betterCriticalCandidate(a *Span, am cpMeta, b *Span, bm cpMeta) bool {
	if cmp := am.effEnd.Compare(bm.effEnd); cmp != 0 {
		return cmp > 0 // latest finishing child wins
	}
	if cmp := am.effStart.Compare(bm.effStart); cmp != 0 {
		return cmp < 0 // earliest start (longest duration) wins on tie
	}
	return compareSpans(a, b) < 0
}
