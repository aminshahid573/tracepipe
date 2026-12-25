package trace

import (
	"strings"
	"time"
)

const maxDiffDPCells = 65536

// DiffRowKind describes how a row in a TraceDiff aligns across Trace A and Trace B.
type DiffRowKind uint8

const (
	// DiffMatched pairs a span from Trace A with a corresponding span in Trace B.
	DiffMatched DiffRowKind = iota
	// DiffOnlyA marks a span present only in Trace A (missing/removed in Trace B).
	DiffOnlyA
	// DiffOnlyB marks a span present only in Trace B (added/new in Trace B).
	DiffOnlyB
)

// String returns a human-readable identifier for k.
func (k DiffRowKind) String() string {
	switch k {
	case DiffMatched:
		return "matched"
	case DiffOnlyA:
		return "only-a"
	case DiffOnlyB:
		return "only-b"
	default:
		return "unknown"
	}
}

// ErrorDiffKind classifies how error status differs between Trace A and Trace B
// for a single diff row.
type ErrorDiffKind uint8

const (
	// ErrorNone indicates neither side is an error span.
	ErrorNone ErrorDiffKind = iota
	// ErrorAdded indicates Trace B errored where Trace A did not (or span is only in B and errored).
	ErrorAdded
	// ErrorResolved indicates Trace A errored where Trace B did not (or span is only in A and errored).
	ErrorResolved
	// ErrorBoth indicates both paired spans are errors.
	ErrorBoth
)

// String returns a human-readable identifier for k.
func (k ErrorDiffKind) String() string {
	switch k {
	case ErrorAdded:
		return "added"
	case ErrorResolved:
		return "resolved"
	case ErrorBoth:
		return "both"
	default:
		return "none"
	}
}

// DiffRow represents one aligned row in a two-trace diff in pre-order tree order.
type DiffRow struct {
	Kind  DiffRowKind
	Depth int

	SpanA *Span
	SpanB *Span

	Service string
	LabelA  string
	LabelB  string

	HasDurationA bool
	DurationA    time.Duration
	HasDurationB bool
	DurationB    time.Duration
	HasDelta     bool
	Delta        time.Duration

	ErrorA      bool
	ErrorB      bool
	ErrorChange ErrorDiffKind
}

// HasError reports whether either side of the diff row is an error span.
func (r DiffRow) HasError() bool {
	return r.ErrorA || r.ErrorB
}

// Changed reports whether the row represents any structural, duration, error,
// or message difference between Trace A and Trace B.
func (r DiffRow) Changed() bool {
	if r.Kind != DiffMatched {
		return true
	}
	if r.HasDelta && r.Delta != 0 {
		return true
	}
	if r.HasDurationA != r.HasDurationB {
		return true
	}
	if r.ErrorChange == ErrorAdded || r.ErrorChange == ErrorResolved {
		return true
	}
	return r.LabelA != r.LabelB
}

// TraceDiff holds the precomputed aligned span diff and summary deltas between
// two reconstructed traces (Trace A as baseline and Trace B as comparison).
// All alignment and summary calculations run once in Diff / DiffWithIDs so UI
// components never compute domain logic during View().
type TraceDiff struct {
	IDA       string
	IDB       string
	TraceA    *Trace
	TraceB    *Trace
	MissingA  bool
	MissingB  bool
	SameTrace bool

	Rows []DiffRow

	SpanCountA   int
	SpanCountB   int
	MatchedCount int
	OnlyACount   int
	OnlyBCount   int

	HasTotalDurationA bool
	TotalDurationA    time.Duration
	HasTotalDurationB bool
	TotalDurationB    time.Duration
	HasTotalDelta     bool
	TotalDelta        time.Duration

	ErrorCountA int
	ErrorCountB int
	ErrorDelta  int

	HasParentLinks bool
}

// Diff computes an aligned two-trace diff comparing baseline trace a against
// comparison trace b. Either or both traces may be nil or empty.
func Diff(a, b *Trace) *TraceDiff {
	var idA, idB string
	if a != nil {
		idA = a.ID
	}
	if b != nil {
		idB = b.ID
	}
	return DiffWithIDs(idA, a, idB, b)
}

// DiffWithIDs computes an aligned two-trace diff preserving explicit trace IDs
// even when trace a or b is nil or has zero live spans (for example after ring
// buffer eviction).
func DiffWithIDs(idA string, a *Trace, idB string, b *Trace) *TraceDiff {
	if idA == "" && a != nil {
		idA = a.ID
	}
	if idB == "" && b != nil {
		idB = b.ID
	}

	d := &TraceDiff{
		IDA:       idA,
		IDB:       idB,
		TraceA:    a,
		TraceB:    b,
		MissingA:  a == nil || len(a.Spans) == 0,
		MissingB:  b == nil || len(b.Spans) == 0,
		SameTrace: idA != "" && idA == idB,
	}

	if a != nil {
		d.SpanCountA = len(a.Spans)
		d.ErrorCountA = a.ErrorCount
		d.TotalDurationA, d.HasTotalDurationA = a.EffectiveDuration()
		if a.HasParentLinks {
			d.HasParentLinks = true
		}
	}
	if b != nil {
		d.SpanCountB = len(b.Spans)
		d.ErrorCountB = b.ErrorCount
		d.TotalDurationB, d.HasTotalDurationB = b.EffectiveDuration()
		if b.HasParentLinks {
			d.HasParentLinks = true
		}
	}

	d.ErrorDelta = d.ErrorCountB - d.ErrorCountA
	if d.HasTotalDurationA && d.HasTotalDurationB {
		d.HasTotalDelta = true
		d.TotalDelta = d.TotalDurationB - d.TotalDurationA
	}

	var rootsA, rootsB []*Span
	if a != nil {
		rootsA = a.Roots
	}
	if b != nil {
		rootsB = b.Roots
	}
	if len(rootsA) == 0 && len(rootsB) == 0 {
		return d
	}

	d.Rows = make([]DiffRow, 0, max(len(rootsA), len(rootsB)))
	alignTreesIterative(rootsA, rootsB, d)
	return d
}

type diffWorkKind uint8

const (
	workAlign diffWorkKind = iota
	workEmitRow
	workEmitOnlyA
	workEmitOnlyB
)

type diffWorkItem struct {
	kind  diffWorkKind
	depth int
	listA []*Span
	listB []*Span
	row   DiffRow
}

type alignOp struct {
	kind  DiffRowKind
	spanA *Span
	spanB *Span
}

// alignTreesIterative aligns two span forests in pre-order using an explicit
// stack so arbitrarily deep trees never overflow the call stack.
func alignTreesIterative(rootsA, rootsB []*Span, out *TraceDiff) {
	stack := make([]diffWorkItem, 0, 32)
	stack = append(stack, diffWorkItem{
		kind:  workAlign,
		depth: 0,
		listA: rootsA,
		listB: rootsB,
	})

	for len(stack) > 0 {
		item := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		switch item.kind {
		case workEmitRow:
			out.Rows = append(out.Rows, item.row)
			switch item.row.Kind {
			case DiffMatched:
				out.MatchedCount++
			case DiffOnlyA:
				out.OnlyACount++
			case DiffOnlyB:
				out.OnlyBCount++
			}

		case workEmitOnlyA:
			for i := len(item.listA) - 1; i >= 0; i-- {
				sp := item.listA[i]
				if len(sp.Children) > 0 {
					stack = append(stack, diffWorkItem{
						kind:  workEmitOnlyA,
						depth: item.depth + 1,
						listA: sp.Children,
					})
				}
				stack = append(stack, diffWorkItem{
					kind: workEmitRow,
					row:  buildDiffRow(DiffOnlyA, item.depth, sp, nil),
				})
			}

		case workEmitOnlyB:
			for i := len(item.listB) - 1; i >= 0; i-- {
				sp := item.listB[i]
				if len(sp.Children) > 0 {
					stack = append(stack, diffWorkItem{
						kind:  workEmitOnlyB,
						depth: item.depth + 1,
						listB: sp.Children,
					})
				}
				stack = append(stack, diffWorkItem{
					kind: workEmitRow,
					row:  buildDiffRow(DiffOnlyB, item.depth, nil, sp),
				})
			}

		case workAlign:
			if len(item.listA) == 0 && len(item.listB) == 0 {
				continue
			}
			if len(item.listA) == 0 {
				stack = append(stack, diffWorkItem{
					kind:  workEmitOnlyB,
					depth: item.depth,
					listB: item.listB,
				})
				continue
			}
			if len(item.listB) == 0 {
				stack = append(stack, diffWorkItem{
					kind:  workEmitOnlyA,
					depth: item.depth,
					listA: item.listA,
				})
				continue
			}

			ops := alignSiblingLists(item.listA, item.listB)
			// Push in reverse order so the LIFO stack emits in canonical pre-order.
			for i := len(ops) - 1; i >= 0; i-- {
				op := ops[i]
				switch op.kind {
				case DiffMatched:
					if len(op.spanA.Children) > 0 || len(op.spanB.Children) > 0 {
						stack = append(stack, diffWorkItem{
							kind:  workAlign,
							depth: item.depth + 1,
							listA: op.spanA.Children,
							listB: op.spanB.Children,
						})
					}
					stack = append(stack, diffWorkItem{
						kind: workEmitRow,
						row:  buildDiffRow(DiffMatched, item.depth, op.spanA, op.spanB),
					})

				case DiffOnlyA:
					if len(op.spanA.Children) > 0 {
						stack = append(stack, diffWorkItem{
							kind:  workEmitOnlyA,
							depth: item.depth + 1,
							listA: op.spanA.Children,
						})
					}
					stack = append(stack, diffWorkItem{
						kind: workEmitRow,
						row:  buildDiffRow(DiffOnlyA, item.depth, op.spanA, nil),
					})

				case DiffOnlyB:
					if len(op.spanB.Children) > 0 {
						stack = append(stack, diffWorkItem{
							kind:  workEmitOnlyB,
							depth: item.depth + 1,
							listB: op.spanB.Children,
						})
					}
					stack = append(stack, diffWorkItem{
						kind: workEmitRow,
						row:  buildDiffRow(DiffOnlyB, item.depth, nil, op.spanB),
					})
				}
			}
		}
	}
}

func buildDiffRow(kind DiffRowKind, depth int, sa, sb *Span) DiffRow {
	r := DiffRow{
		Kind:  kind,
		Depth: depth,
		SpanA: sa,
		SpanB: sb,
	}

	if sa != nil {
		r.Service = strings.TrimSpace(sa.Entry.Entry.Service)
		r.LabelA = spanDiffLabel(sa)
		r.ErrorA = sa.IsError
		if !sa.IsPoint {
			r.HasDurationA = true
			r.DurationA = sa.Duration
		}
	}
	if sb != nil {
		if r.Service == "" {
			r.Service = strings.TrimSpace(sb.Entry.Entry.Service)
		}
		r.LabelB = spanDiffLabel(sb)
		r.ErrorB = sb.IsError
		if !sb.IsPoint {
			r.HasDurationB = true
			r.DurationB = sb.Duration
		}
	}

	if r.HasDurationA && r.HasDurationB {
		r.HasDelta = true
		r.Delta = r.DurationB - r.DurationA
	}

	switch {
	case r.ErrorA && r.ErrorB:
		r.ErrorChange = ErrorBoth
	case !r.ErrorA && r.ErrorB:
		r.ErrorChange = ErrorAdded
	case r.ErrorA && !r.ErrorB:
		r.ErrorChange = ErrorResolved
	default:
		r.ErrorChange = ErrorNone
	}

	return r
}

type spanSig struct {
	service     string
	label       string
	firstTok    string
	hasChildren bool
	isPoint     bool
}

func makeSpanSig(s *Span) spanSig {
	lbl := spanDiffLabel(s)
	return spanSig{
		service:     strings.TrimSpace(s.Entry.Entry.Service),
		label:       lbl,
		firstTok:    firstWordLower(lbl),
		hasChildren: len(s.Children) > 0,
		isPoint:     s.IsPoint,
	}
}

// matchSigScore scores how well two sibling spans align. Returns 0 when spans
// are incompatible (for example, different services) and must not be paired.
func matchSigScore(a, b spanSig) int {
	if a.service != b.service {
		return 0
	}
	if a.service == "" {
		if a.label != "" && a.label == b.label {
			score := 6
			if a.hasChildren == b.hasChildren {
				score++
			}
			if a.isPoint == b.isPoint {
				score++
			}
			return score
		}
		if a.label == "" && b.label == "" {
			return 2
		}
		return 0
	}

	score := 3
	switch {
	case a.label != "" && a.label == b.label:
		score += 5
	case a.label == "" && b.label == "":
		score++
	case a.firstTok != "" && a.firstTok == b.firstTok:
		score += 2
	}
	if a.hasChildren == b.hasChildren {
		score++
	}
	if a.isPoint == b.isPoint {
		score++
	}
	return score
}

func alignSiblingLists(listA, listB []*Span) []alignOp {
	m, n := len(listA), len(listB)
	sigsA := make([]spanSig, m)
	for i, s := range listA {
		sigsA[i] = makeSpanSig(s)
	}
	sigsB := make([]spanSig, n)
	for j, s := range listB {
		sigsB[j] = makeSpanSig(s)
	}

	if int64(m)*int64(n) > maxDiffDPCells {
		return alignSiblingListsLinear(listA, sigsA, listB, sigsB)
	}
	return alignSiblingListsDP(listA, sigsA, listB, sigsB)
}

func alignSiblingListsDP(listA []*Span, sigsA []spanSig, listB []*Span, sigsB []spanSig) []alignOp {
	m, n := len(listA), len(listB)
	stride := n + 1
	dp := make([]int, (m+1)*stride)

	for i := m - 1; i >= 0; i-- {
		rowOff := i * stride
		nextOff := (i + 1) * stride
		for j := n - 1; j >= 0; j-- {
			best := dp[nextOff+j]
			if skipB := dp[rowOff+j+1]; skipB > best {
				best = skipB
			}
			if sc := matchSigScore(sigsA[i], sigsB[j]); sc > 0 {
				if cand := sc + dp[nextOff+j+1]; cand > best {
					best = cand
				}
			}
			dp[rowOff+j] = best
		}
	}

	ops := make([]alignOp, 0, max(m, n))
	i, j := 0, 0
	for i < m && j < n {
		cur := dp[i*stride+j]
		if sc := matchSigScore(sigsA[i], sigsB[j]); sc > 0 && sc+dp[(i+1)*stride+j+1] == cur {
			ops = append(ops, alignOp{kind: DiffMatched, spanA: listA[i], spanB: listB[j]})
			i++
			j++
			continue
		}
		if dp[(i+1)*stride+j] == cur {
			ops = append(ops, alignOp{kind: DiffOnlyA, spanA: listA[i]})
			i++
			continue
		}
		ops = append(ops, alignOp{kind: DiffOnlyB, spanB: listB[j]})
		j++
	}
	for ; i < m; i++ {
		ops = append(ops, alignOp{kind: DiffOnlyA, spanA: listA[i]})
	}
	for ; j < n; j++ {
		ops = append(ops, alignOp{kind: DiffOnlyB, spanB: listB[j]})
	}
	return ops
}

// alignSiblingListsLinear provides an O(m + n) order-preserving alignment
// fallback for very large flat sibling lists exceeding maxDiffDPCells.
func alignSiblingListsLinear(listA []*Span, sigsA []spanSig, listB []*Span, sigsB []spanSig) []alignOp {
	type exactKey struct {
		service string
		label   string
	}
	byExact := make(map[exactKey][]int, len(listB))
	byService := make(map[string][]int, 8)
	for j, sb := range sigsB {
		byExact[exactKey{service: sb.service, label: sb.label}] = append(byExact[exactKey{service: sb.service, label: sb.label}], j)
		if sb.service != "" {
			byService[sb.service] = append(byService[sb.service], j)
		}
	}

	nextPos := func(queue *[]int, minIdx int) (int, bool) {
		q := *queue
		for len(q) > 0 && q[0] < minIdx {
			q = q[1:]
		}
		*queue = q
		if len(q) == 0 {
			return -1, false
		}
		return q[0], true
	}

	ops := make([]alignOp, 0, max(len(listA), len(listB)))
	nextB := 0
	for i, sa := range sigsA {
		matchJ := -1
		if q, ok := byExact[exactKey{service: sa.service, label: sa.label}]; ok {
			if idx, found := nextPos(&q, nextB); found && matchSigScore(sa, sigsB[idx]) > 0 {
				matchJ = idx
				q = q[1:]
			}
			byExact[exactKey{service: sa.service, label: sa.label}] = q
		}
		if matchJ < 0 && sa.service != "" {
			if q, ok := byService[sa.service]; ok {
				if idx, found := nextPos(&q, nextB); found {
					matchJ = idx
					q = q[1:]
				}
				byService[sa.service] = q
			}
		}

		if matchJ < 0 {
			ops = append(ops, alignOp{kind: DiffOnlyA, spanA: listA[i]})
			continue
		}
		for ; nextB < matchJ; nextB++ {
			ops = append(ops, alignOp{kind: DiffOnlyB, spanB: listB[nextB]})
		}
		ops = append(ops, alignOp{kind: DiffMatched, spanA: listA[i], spanB: listB[matchJ]})
		nextB = matchJ + 1
	}
	for ; nextB < len(listB); nextB++ {
		ops = append(ops, alignOp{kind: DiffOnlyB, spanB: listB[nextB]})
	}
	return ops
}

func spanDiffLabel(s *Span) string {
	if s == nil {
		return ""
	}
	e := s.Entry.Entry
	if msg := strings.TrimSpace(e.Message); msg != "" {
		return msg
	}
	if e.Raw != "" {
		first := e.Raw
		if idx := strings.IndexByte(first, '\n'); idx >= 0 {
			first = first[:idx]
		}
		first = strings.TrimSpace(strings.TrimSuffix(first, "\r"))
		if first != "" {
			return first
		}
	}
	return strings.TrimSpace(s.SpanID)
}

func firstWordLower(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(fields[0])
}
