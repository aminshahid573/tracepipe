package ui

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
	"github.com/aminshahid573/tracepipe/internal/ui/components/diff"
)

// diffState holds cached data for an active two-trace diff view. All trace
// reconstruction and span alignment run in Update() so View() stays pure.
type diffState struct {
	idA    string
	idB    string
	result *trace.TraceDiff
}

// MarkedTraces returns the two marked trace correlation IDs (A, B).
func (m Model) MarkedTraces() (string, string) {
	return m.markA, m.markB
}

// DiffActive reports whether the two-trace diff view is currently active.
func (m Model) DiffActive() bool {
	return m.diff != nil
}

// DiffView returns a value copy of the diff component model.
func (m Model) DiffView() diff.Model {
	return m.diffView
}

// ActiveDiff returns the cached *trace.TraceDiff for the active diff view, or
// nil when diff view is inactive.
func (m Model) ActiveDiff() *trace.TraceDiff {
	if m.diff == nil {
		return nil
	}
	return m.diff.result
}

func (m Model) diffActive() bool {
	return m.diff != nil
}

func (m Model) selectedTraceIDForMark() string {
	switch {
	case m.contextActive():
		if entry, ok := m.table.SelectedEntry(); ok {
			return entry.Entry.TraceID
		}
		return ""
	case m.waterfallActive():
		if m.trace != nil {
			return m.trace.id
		}
		return ""
	case m.traceActive():
		if m.trace != nil {
			return m.trace.id
		}
		return ""
	default:
		if entry, ok := m.table.SelectedEntry(); ok {
			return entry.Entry.TraceID
		}
		return ""
	}
}

func (m Model) shortTraceLabel(id string) string {
	clean := sanitizeInline(id)
	if clean == "" {
		return ""
	}
	return m.theme.Icons.FormatTraceID(clean, theme.MaxCompactTraceBadgeWidth)
}

func (m *Model) syncTableMarks() {
	m.table.SetMarkedTraces(m.markA, m.markB)
}

// markSelectedTrace toggles or assigns the selected line's correlation ID into
// the two-slot trace mark state (A -> A,B -> B,C; re-marking A or B unmarks it).
func (m *Model) markSelectedTrace() tea.Cmd {
	id := m.selectedTraceIDForMark()
	if id == "" {
		return m.setTimedNotice("No correlation ID on selected line")
	}

	dash := m.theme.Icons.EmDash
	if dash == "" {
		dash = "-"
	}
	lbl := m.shortTraceLabel(id)

	switch {
	case id == m.markA:
		m.markA = m.markB
		m.markB = ""
		m.syncTableMarks()
		if m.markA != "" {
			return m.setTimedNotice(fmt.Sprintf("Unmarked %s (A: %s)", lbl, m.shortTraceLabel(m.markA)))
		}
		return m.setTimedNotice(fmt.Sprintf("Unmarked %s", lbl))

	case id == m.markB:
		m.markB = ""
		m.syncTableMarks()
		return m.setTimedNotice(fmt.Sprintf("Unmarked B %s (A: %s)", lbl, m.shortTraceLabel(m.markA)))

	case m.markA == "":
		m.markA = id
		m.syncTableMarks()
		return m.setTimedNotice(fmt.Sprintf("Marked trace A: %s (mark a second trace with m, then press d)", lbl))

	case m.markB == "":
		m.markB = id
		m.syncTableMarks()
		return m.setTimedNotice(fmt.Sprintf("Marked trace B: %s %s press d to diff", lbl, dash))

	default:
		m.markA = m.markB
		m.markB = id
		m.syncTableMarks()
		return m.setTimedNotice(fmt.Sprintf("Marked trace B: %s (A: %s) %s press d to diff", lbl, m.shortTraceLabel(m.markA), dash))
	}
}

// openDiff enters the aligned two-trace diff view when both mark slots are
// filled; otherwise it shows a timed footer notice with zero state change.
func (m *Model) openDiff() tea.Cmd {
	if m.markA == "" {
		return m.setTimedNotice("Mark two traces with m first, then press d to diff")
	}
	if m.markB == "" {
		return m.setTimedNotice(fmt.Sprintf("Mark a second trace with m first (A: %s)", m.shortTraceLabel(m.markA)))
	}

	m.diff = &diffState{
		idA: m.markA,
		idB: m.markB,
	}
	m.clearHeatmapSelection(false)
	m.invalidateHeatmap()
	m.resizeTable()
	m.syncDiffStore(true)
	if m.aiSidebarOpen {
		m.syncAIContext()
	}
	return nil
}

func (m *Model) exitDiffView() tea.Cmd {
	if m.diff == nil {
		return nil
	}
	m.diff = nil
	m.diffView.Clear()
	m.clearNotice()
	m.resizeTable()
	m.syncFromStore()
	m.updateEmptyText()
	return m.startHeatmapScan()
}

func (m *Model) syncDiffStore(resetPos bool) bool {
	if m.diff == nil {
		return false
	}
	if m.store == nil {
		d := trace.DiffWithIDs(m.diff.idA, nil, m.diff.idB, nil)
		m.diff.result = d
		if resetPos {
			m.diffView.ResetDiff(d)
		} else {
			m.diffView.SetDiff(d)
		}
		m.updateDiffEmptyText()
		return false
	}

	prev := m.stats
	stA, rawA := m.store.SnapshotTrace(m.diff.idA)
	stB, rawB := m.store.SnapshotTrace(m.diff.idB)
	m.stats = stB
	if stA.TotalIngested > stB.TotalIngested {
		m.stats = stA
	}
	m.updatePausedCounter(m.stats)

	if m.paused {
		if m.pausedAtSeq == 0 {
			rawA = nil
			rawB = nil
		} else {
			endA := sort.Search(len(rawA), func(i int) bool {
				return rawA[i].Seq > m.pausedAtSeq
			})
			rawA = rawA[:endA]
			endB := sort.Search(len(rawB), func(i int) bool {
				return rawB[i].Seq > m.pausedAtSeq
			})
			rawB = rawB[:endB]
		}
	}

	slowStats := m.store.SlowStats()
	var trA, trB *trace.Trace
	if len(rawA) > 0 {
		trA = trace.Build(m.diff.idA, sortTraceEntriesChronologically(rawA))
		trA.ApplySlow(slowStats)
	}
	if len(rawB) > 0 {
		trB = trace.Build(m.diff.idB, sortTraceEntriesChronologically(rawB))
		trB.ApplySlow(slowStats)
	}

	d := trace.DiffWithIDs(m.diff.idA, trA, m.diff.idB, trB)
	m.diff.result = d
	if resetPos {
		m.diffView.ResetDiff(d)
	} else {
		m.diffView.SetDiff(d)
	}
	m.updateDiffEmptyText()
	return m.stats != prev
}

func (m *Model) updateDiffEmptyText() {
	if !m.diffActive() {
		return
	}
	if m.paused {
		if m.pausedAtSeq > 0 && pausedRowCount(m.stats, m.pausedAtSeq) == 0 {
			m.diffView.SetEmptyText("Pre-pause entries evicted from buffer. Press space to resume or esc to go back.")
			return
		}
		m.diffView.SetEmptyText("No paused entries for marked traces. Press space to resume or esc to go back.")
		return
	}
	m.diffView.SetEmptyText("Both marked traces were evicted from buffer. Press esc to go back.")
}

func (m Model) updateDiffKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Quit):
		return m.openQuitDialog()

	case key.Matches(msg, m.keys.Help):
		m.helpOpen = true
		m.help.SetSize(m.width, m.height)
		m.help.ResetScroll()
		return m, nil

	case key.Matches(msg, m.keys.ToggleAI):
		return m, m.openAIForDiff()

	case key.Matches(msg, m.keys.Back):
		if !m.ai.streaming && m.hasAIUndo() {
			return m, m.undoLastAIAction()
		}
		return m, m.exitDiffView()

	case key.Matches(msg, m.keys.Confirm):
		if entry, _, ok := m.diffView.SelectedEntry(); ok {
			m.inspectorOpen = true
			m.inspector.SetSize(m.width, m.height)
			m.inspector.SetEntry(entry)
		}
		return m, nil

	case msg.String() == "tab":
		side := m.diffView.ToggleSide()
		return m, m.setTimedNotice("Inspect side: Trace " + side.String())

	case key.Matches(msg, m.keys.CopyLine):
		return m, m.copySelectedLine()

	case key.Matches(msg, m.keys.CopyTrace):
		return m, m.copySelectedTrace()

	case key.Matches(msg, m.keys.NextError):
		m.jumpError(true)
		return m, nil

	case key.Matches(msg, m.keys.PrevError):
		m.jumpError(false)
		return m, nil

	case key.Matches(msg, m.keys.Pause):
		return m, m.togglePause()

	case key.Matches(msg, m.keys.Down):
		m.diffView.MoveDown(1)
	case key.Matches(msg, m.keys.Up):
		m.diffView.MoveUp(1)
	case key.Matches(msg, m.keys.HalfPageDown):
		m.diffView.HalfPageDown()
	case key.Matches(msg, m.keys.HalfPageUp):
		m.diffView.HalfPageUp()
	case key.Matches(msg, m.keys.PageDown):
		m.diffView.PageDown()
	case key.Matches(msg, m.keys.PageUp):
		m.diffView.PageUp()
	case key.Matches(msg, m.keys.GotoTop):
		m.diffView.GotoTop()
	case key.Matches(msg, m.keys.GotoBottom):
		m.diffView.GotoBottom()
	}
	return m, nil
}

func (m Model) markChipPlain() string {
	if m.markA == "" {
		return ""
	}
	if m.markB == "" {
		return "mark:" + m.shortTraceLabel(m.markA)
	}
	return "mark:2 (d)"
}

func (m Model) renderMarkChip(barWidth int) string {
	if m.markA == "" {
		return ""
	}
	padStyle := m.theme.Status.ServiceChipPad
	valStyle := m.theme.Status.ServiceChip

	if m.markB != "" {
		val := "A,B (d)"
		if barWidth < 44 {
			val = "2"
		}
		if barWidth < 24 {
			return valStyle.Render("m:" + val)
		}
		return padStyle.Render("mark:") + valStyle.Render(val)
	}

	val := m.shortTraceLabel(m.markA)
	if barWidth < 44 {
		val = "1"
	}
	if barWidth < 24 {
		return valStyle.Render("m:" + val)
	}
	return padStyle.Render("mark:") + valStyle.Render(val)
}

func (m Model) renderDiffBar(width int) string {
	if width <= 0 || m.diff == nil {
		return ""
	}
	ts := m.theme.Trace
	ic := m.theme.Icons
	barStyle := ts.Bar
	space := barStyle.Render(" ")

	insetW := 1
	if width < 12 {
		insetW = 0
	}
	innerW := width - 2*insetW
	if innerW < 0 {
		innerW = 0
	}

	badgeLabel := " DIFF "
	shortBadge := "DIFF"
	if width < 24 {
		badgeLabel = shortBadge
	}
	badge := ts.Badge.Render(badgeLabel)
	badgeW := lipgloss.Width(badge)
	if badgeW > innerW {
		badge = ts.Badge.Render(truncateInlineWithIcons(shortBadge, innerW, ic))
		badgeW = lipgloss.Width(badge)
	}

	type metricToken struct {
		text  string
		style lipgloss.Style
	}
	tokens := make([]metricToken, 0, 5)
	if d := m.diff.result; d != nil {
		tokens = append(tokens, metricToken{
			text:  fmt.Sprintf("%d vs %d spans", d.SpanCountA, d.SpanCountB),
			style: ts.Metric,
		})
		if d.HasTotalDelta {
			st := ts.Metric
			if d.TotalDelta > 0 {
				st = ts.Slow
			}
			tokens = append(tokens, metricToken{
				text:  diff.FormatSignedDuration(d.TotalDelta),
				style: st,
			})
		}
		if d.ErrorCountA > 0 || d.ErrorCountB > 0 {
			arrow := ic.Arrow
			if arrow == "" {
				arrow = "->"
			}
			st := ts.Metric
			if d.ErrorDelta > 0 || d.ErrorCountB > 0 {
				st = ts.Error
			}
			tokens = append(tokens, metricToken{
				text:  fmt.Sprintf("err %d%s%d", d.ErrorCountA, arrow, d.ErrorCountB),
				style: st,
			})
		}
		if d.MissingA && d.MissingB {
			tokens = append(tokens, metricToken{text: "A+B evicted", style: ts.Error})
		} else if d.MissingA {
			tokens = append(tokens, metricToken{text: "A evicted", style: ts.Error})
		} else if d.MissingB {
			tokens = append(tokens, metricToken{text: "B evicted", style: ts.Error})
		}
	}

	cleanA := sanitizeInline(m.diff.idA)
	cleanB := sanitizeInline(m.diff.idB)
	shortA := ic.FormatTraceID(cleanA, theme.MaxCompactTraceBadgeWidth)
	shortB := ic.FormatTraceID(cleanB, theme.MaxCompactTraceBadgeWidth)
	pairText := fmt.Sprintf("A:%s vs B:%s", shortA, shortB)
	minPairBudget := 10
	if w := lipgloss.Width(pairText); w < minPairBudget {
		minPairBudget = w
	}

	availForRight := innerW - badgeW - 1 - minPairBudget - 2
	if availForRight < 0 {
		availForRight = 0
	}

	sepText := ic.Sep
	if sepText == "" {
		sepText = " | "
	}
	sep := ts.Sep.Render(sepText)
	sepW := lipgloss.Width(sepText)
	var rightBuf strings.Builder
	rightW := 0
	rightCount := 0
	for _, tok := range tokens {
		tw := lipgloss.Width(tok.text)
		needed := tw
		if rightCount > 0 {
			needed += sepW
		}
		if rightW+needed > availForRight {
			continue
		}
		if rightCount > 0 {
			rightBuf.WriteString(sep)
			rightW += sepW
		}
		rightBuf.WriteString(tok.style.Render(tok.text))
		rightW += tw
		rightCount++
	}
	rightStr := rightBuf.String()

	pairBudget := innerW - badgeW - rightW
	if rightW > 0 {
		pairBudget -= 2
	} else {
		pairBudget -= 1
	}
	if pairBudget < 0 {
		pairBudget = 0
	}

	var leftBuf strings.Builder
	leftBuf.WriteString(badge)
	leftW := badgeW
	if pairBudget > 0 {
		pairRendered, pairW := renderDiffPairIDs(m.theme, cleanA, cleanB, pairBudget)
		if pairW > 0 && leftW+1+pairW <= innerW-rightW {
			leftBuf.WriteString(space)
			leftBuf.WriteString(pairRendered)
			leftW += 1 + pairW
		}
	}
	leftStr := leftBuf.String()

	gapW := innerW - leftW - rightW
	if gapW < 0 {
		gapW = 0
	}
	midStr := ""
	if gapW > 0 {
		midStr = barStyle.Render(strings.Repeat(" ", gapW))
	}

	insetStr := ""
	if insetW > 0 {
		insetStr = space
	}
	line := insetStr + leftStr + midStr + rightStr + insetStr
	w := lipgloss.Width(line)
	if w > width {
		line = lipgloss.NewStyle().MaxWidth(width).TabWidth(1).Render(line)
		w = lipgloss.Width(line)
	}
	if w < width {
		line += barStyle.Render(strings.Repeat(" ", width-w))
	}
	return line
}

func renderDiffPairIDs(th theme.Theme, cleanA, cleanB string, budget int) (string, int) {
	if budget <= 0 {
		return "", 0
	}
	ts := th.Trace
	ic := th.Icons
	shortA := ic.FormatTraceID(cleanA, theme.MaxCompactTraceBadgeWidth)
	shortB := ic.FormatTraceID(cleanB, theme.MaxCompactTraceBadgeWidth)
	fullA := "#" + cleanA
	fullB := "#" + cleanB

	fullPairW := lipgloss.Width("A:" + fullA + " vs B:" + fullB)
	if cleanA != "" && cleanB != "" && fullPairW <= budget {
		s := ts.Muted.Render("A:") + ts.IDStyle(cleanA).Render(fullA) +
			ts.Muted.Render(" vs B:") + ts.IDStyle(cleanB).Render(fullB)
		return s, fullPairW
	}

	shortPairW := lipgloss.Width("A:" + shortA + " vs B:" + shortB)
	if cleanA != "" && cleanB != "" && shortPairW <= budget {
		s := ts.Muted.Render("A:") + ts.IDStyle(cleanA).Render(shortA) +
			ts.Muted.Render(" vs B:") + ts.IDStyle(cleanB).Render(shortB)
		return s, shortPairW
	}

	plain := fmt.Sprintf("A:%s vs B:%s", shortA, shortB)
	trunc := ic.Truncate(plain, budget)
	return ts.ID.Render(trunc), lipgloss.Width(trunc)
}
