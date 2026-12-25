package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func extractDeltaCol(line string, width int) string {
	plain := ingest.StripControl(line)
	// Match table's column layout at width >= 58 (specifically 80..180):
	// marker(2) + time(12) + 1 + svc(svcW) + 1 + lvl(3) + 1 + trace(traceW) + 1 + delta(7)
	svcW := 10
	if width >= 100 {
		extra := (width - 80) / 10
		if extra > 6 {
			extra = 6
		}
		svcW += extra
	}
	traceW := 8
	if width >= 140 {
		traceW = 10
	}
	// MarginX = 1 when width >= 4; pass the inner table width (lay.contentW)
	// and strip outer 1-cell margin when extracting from full screen lines.
	deltaStart := 2 + 12 + 1 + svcW + 1 + 3 + 1 + traceW + 1
	runes := []rune(plain)
	if deltaStart+7 > len(runes) {
		return ""
	}
	return strings.TrimSpace(string(runes[deltaStart : deltaStart+7]))
}

func TestModelTracePivotEveryCorrelationAliasAndMixedServices(t *testing.T) {
	aliases := []struct {
		key   string
		val   string
		rawID string // JSON literal for value
	}{
		{"trace_id", "corr-trace-snake", `"corr-trace-snake"`},
		{"traceId", "corr-trace-camel", `"corr-trace-camel"`},
		{"request_id", "corr-req-snake", `"corr-req-snake"`},
		{"req_id", "corr-req-short", `"corr-req-short"`},
		{"reqId", "900123", `900123`},
		{"correlation_id", "corr-id-long", `"corr-id-long"`},
		{"x-request-id", "corr-x-req-hdr", `"corr-x-req-hdr"`},
	}

	// 1. Pivot individually on every correlation alias (including numeric reqId).
	for _, tc := range aliases {
		t.Run("alias_"+tc.key, func(t *testing.T) {
			st := store.New(store.Config{MaxEntries: 100})
			lines := []string{
				fmt.Sprintf(`{"time":"2026-12-23T10:00:02.000Z","level":"error","service":"api","msg":"second-%s",%q:%s}`, tc.key, tc.key, tc.rawID),
				`{"time":"2026-12-23T10:00:01.500Z","level":"info","service":"noise","msg":"unrelated","trace_id":"other-trace"}`,
				fmt.Sprintf(`{"time":"2026-12-23T10:00:01.000Z","level":"info","service":"edge","msg":"first-%s",%q:%s}`, tc.key, tc.key, tc.rawID),
			}
			for i, raw := range lines {
				st.Append(parser.ParseLine(ingest.Line{Text: raw, Raw: raw, LineNum: int64(i + 1)}))
			}

			m := NewModel(Config{Store: st, Mode: ModeStdin})
			m.table.SetLocation(time.UTC)
			next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
			m = next.(Model)

			// Follow mode selects seq 3 ("first-<alias>"). Press t to pivot.
			next, cmd := m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
			if cmd != nil {
				t.Fatalf("t returned unexpected cmd")
			}
			m = next.(Model)

			if !m.TraceActive() || m.TraceID() != tc.val {
				t.Fatalf("after t on %s: active=%v id=%q, want true/%q", tc.key, m.TraceActive(), m.TraceID(), tc.val)
			}
			if m.Table().TotalRows() != 2 {
				t.Fatalf("trace rows = %d, want 2", m.Table().TotalRows())
			}
			// Chronological order: seq 3 (10:00:01) before seq 1 (10:00:02).
			entries := m.TraceEntries()
			if len(entries) != 2 || entries[0].Seq != 3 || entries[1].Seq != 1 {
				t.Fatalf("trace entries seqs = %+v, want [3, 1]", entries)
			}
			// Pivoted entry (seq 3) remains selected.
			if m.Table().SelectedSeq() != 3 {
				t.Fatalf("selectedSeq = %d, want 3", m.Table().SelectedSeq())
			}
			// Delta on row 1 is 1.0s.
			tblLines := strings.Split(m.Table().View(), "\n")
			if d0 := extractDeltaCol(tblLines[1], m.Table().Width()); d0 != "" {
				t.Errorf("row 0 delta = %q, want blank", d0)
			}
			if d1 := extractDeltaCol(tblLines[2], m.Table().Width()); d1 != "1.0s" {
				t.Errorf("row 1 delta = %q, want 1.0s (line=%q)", d1, ingest.StripControl(tblLines[2]))
			}
		})
	}

	// 2. Mixed correlation aliases across services sharing the same correlation ID.
	t.Run("mixed_all_seven_aliases_same_trace", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		shared := "shared-req-777"
		// Deliberately out-of-order timestamps across all 7 alias keys.
		raws := []struct {
			key string
			ts  string
			svc string
			msg string
		}{
			{"x-request-id", "2026-12-23T10:00:00.700Z", "edge", "step-7"},
			{"trace_id", "2026-12-23T10:00:00.100Z", "gw", "step-1"},
			{"correlation_id", "2026-12-23T10:00:00.600Z", "pay", "step-6"},
			{"reqId", "2026-12-23T10:00:00.500Z", "db", "step-5"},
			{"traceId", "2026-12-23T10:00:00.200Z", "auth", "step-2"},
			{"req_id", "2026-12-23T10:00:00.400Z", "inv", "step-4"},
			{"request_id", "2026-12-23T10:00:00.300Z", "ord", "step-3"},
		}
		for i, r := range raws {
			line := fmt.Sprintf(`{"time":%q,"level":"info","service":%q,"msg":%q,%q:%q}`, r.ts, r.svc, r.msg, r.key, shared)
			st.Append(parser.ParseLine(ingest.Line{Text: line, Raw: line, LineNum: int64(i + 1)}))
		}
		// Interleave noise with different trace.
		noise := `{"time":"2026-12-23T10:00:00.250Z","level":"warn","service":"other","msg":"noise","trace_id":"other-999"}`
		st.Append(parser.ParseLine(ingest.Line{Text: noise, Raw: noise, LineNum: 8}))

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		m.table.SetLocation(time.UTC)
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		// Move to row 0 (seq 1, which used x-request-id) and pivot.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		m = next.(Model)

		if !m.TraceActive() || m.TraceID() != shared {
			t.Fatalf("mixed pivot: active=%v id=%q, want true/%q", m.TraceActive(), m.TraceID(), shared)
		}
		entries := m.TraceEntries()
		if len(entries) != 7 {
			t.Fatalf("mixed trace len = %d, want 7", len(entries))
		}
		for i, wantMsg := range []string{"step-1", "step-2", "step-3", "step-4", "step-5", "step-6", "step-7"} {
			if entries[i].Entry.Message != wantMsg {
				t.Fatalf("chronological[%d] = %q, want %q", i, entries[i].Entry.Message, wantMsg)
			}
		}
		// Pivoted entry was seq 1 ("step-7", now at chronological index 6).
		if m.Table().SelectedSeq() != 1 || m.Table().Cursor() != 6 {
			t.Fatalf("pivoted selection = (seq=%d, cur=%d), want (1, 6)", m.Table().SelectedSeq(), m.Table().Cursor())
		}
		// Every step delta is 100ms (row 0 blank, rows 1..6 = "100ms").
		tblLines := strings.Split(m.Table().View(), "\n")
		for i := 0; i < 7; i++ {
			want := "100ms"
			if i == 0 {
				want = ""
			}
			if got := extractDeltaCol(tblLines[i+1], m.Table().Width()); got != want {
				t.Errorf("row %d delta = %q, want %q", i, got, want)
			}
		}
	})
}

func TestModelTracePivotSpansFixtureChronologicalAndDeltas(t *testing.T) {
	path := filepath.Join("..", "..", "testdata", "spans.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open spans.jsonl: %v", err)
	}
	defer func() { _ = f.Close() }()

	st := store.New(store.Config{MaxEntries: 100})
	rr := ingest.NewRecordReader(f)
	for {
		rec, err := rr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read spans.jsonl: %v", err)
		}
		st.Append(parser.ParseRecord(rec))
	}

	m := NewModel(Config{Store: st, Mode: ModeFiles, Sources: []string{path}})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	m = next.(Model)

	// Select seq 1 (api-gateway root error with trace_id a94f...) and press t.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	if m.Table().SelectedSeq() != 1 {
		t.Fatalf("selectedSeq = %d, want 1", m.Table().SelectedSeq())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)

	const wantTrace = "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2"
	if !m.TraceActive() || m.TraceID() != wantTrace {
		t.Fatalf("trace = (active=%v, id=%q), want true/%q", m.TraceActive(), m.TraceID(), wantTrace)
	}

	// Expected chronological order from spans.jsonl:
	// seq 2 (20.045 auth) -> seq 4 (20.112 postgres) -> seq 5 (20.595 payment)
	// -> seq 6 (20.598 orders retry) -> seq 3 (20.600 orders create) -> seq 1 (20.620 api-gateway)
	wantSeqs := []uint64{2, 4, 5, 6, 3, 1}
	wantDeltas := []string{"", "67ms", "483ms", "3ms", "2ms", "20ms"}

	got := m.TraceEntries()
	if len(got) != len(wantSeqs) {
		t.Fatalf("trace entries = %d, want %d", len(got), len(wantSeqs))
	}
	for i, wSeq := range wantSeqs {
		if got[i].Seq != wSeq {
			t.Fatalf("trace[%d].Seq = %d, want %d", i, got[i].Seq, wSeq)
		}
	}

	tblLines := strings.Split(m.Table().View(), "\n")
	for i, wDelta := range wantDeltas {
		if gotDelta := extractDeltaCol(tblLines[i+1], m.Table().Width()); gotDelta != wDelta {
			t.Errorf("row %d delta = %q, want %q (line=%q)", i, gotDelta, wDelta, ingest.StripControl(tblLines[i+1]))
		}
	}

	// Trace bar displays trace ID, event count, error count, service count, and span duration (575ms).
	viewPlain := ingest.StripControl(m.View().Content)
	for _, want := range []string{"TRACE", "#" + wantTrace, "6 events", "3 err", "5 svcs", "575ms", "esc back"} {
		if !strings.Contains(viewPlain, want) {
			t.Errorf("spans trace view missing %q:\n%s", want, viewPlain)
		}
	}
}

func TestModelTraceUntimestampedOrderingAndBlankDeltas(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{MaxEntries: 100})

	// Arrival order:
	// seq 1: leading untimestamped ("lead-notime") -> sorts first (before timestamped)
	// seq 2: 10:00:00.500 ("late-ts")
	// seq 3: untimestamped right after seq 2 ("after-late-notime") -> inherits 10:00:00.500, stays right after seq 2
	// seq 4: 10:00:00.100 ("early-ts")
	// seq 5: untimestamped right after seq 4 ("after-early-notime") -> inherits 10:00:00.100, stays right after seq 4
	// seq 6: 10:00:00.250 ("mid-ts")
	// seq 7: 10:00:00.300 ("mid2-ts")
	// seq 8: 10:00:00.650 ("final-ts")
	//
	// Expected chronological order & DELTA rules:
	// idx 0: seq 1 (no time)           -> DELTA ""
	// idx 1: seq 4 (10:00:00.100)      -> DELTA "" (previous row has no time!)
	// idx 2: seq 5 (no time)           -> DELTA "" (this row has no time!)
	// idx 3: seq 6 (10:00:00.250)      -> DELTA "" (previous row has no time!)
	// idx 4: seq 7 (10:00:00.300)      -> DELTA "50ms" (both idx 3 and idx 4 have times!)
	// idx 5: seq 2 (10:00:00.500)      -> DELTA "200ms"
	// idx 6: seq 3 (no time)           -> DELTA "" (this row has no time!)
	// idx 7: seq 8 (10:00:00.650)      -> DELTA "" (previous row has no time!)
	st.AppendBatch([]parser.Entry{
		{HasTime: false, Service: "svc", Message: "lead-notime", TraceID: "tr-u"},
		{Time: base.Add(500 * time.Millisecond), HasTime: true, Service: "svc", Message: "late-ts", TraceID: "tr-u"},
		{HasTime: false, Service: "svc", Message: "after-late-notime", TraceID: "tr-u"},
		{Time: base.Add(100 * time.Millisecond), HasTime: true, Service: "svc", Message: "early-ts", TraceID: "tr-u"},
		{HasTime: false, Service: "svc", Message: "after-early-notime", TraceID: "tr-u"},
		{Time: base.Add(250 * time.Millisecond), HasTime: true, Service: "svc", Message: "mid-ts", TraceID: "tr-u"},
		{Time: base.Add(300 * time.Millisecond), HasTime: true, Service: "svc", Message: "mid2-ts", TraceID: "tr-u"},
		{Time: base.Add(650 * time.Millisecond), HasTime: true, Service: "svc", Message: "final-ts", TraceID: "tr-u"},
	})

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	m.table.SetLocation(time.UTC)
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)

	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)

	wantSeqs := []uint64{1, 4, 5, 6, 7, 2, 3, 8}
	wantDeltas := []string{"", "", "", "", "50ms", "200ms", "", ""}

	entries := m.TraceEntries()
	if len(entries) != len(wantSeqs) {
		t.Fatalf("entries = %d, want %d", len(entries), len(wantSeqs))
	}
	for i, wSeq := range wantSeqs {
		if entries[i].Seq != wSeq {
			t.Fatalf("entry[%d].Seq = %d (%q), want %d", i, entries[i].Seq, entries[i].Entry.Message, wSeq)
		}
	}

	tblLines := strings.Split(m.Table().View(), "\n")
	for i, wDelta := range wantDeltas {
		if got := extractDeltaCol(tblLines[i+1], m.Table().Width()); got != wDelta {
			t.Errorf("full-view row %d (seq %d) delta = %q, want %q (line=%q)",
				i, wantSeqs[i], got, wDelta, ingest.StripControl(tblLines[i+1]))
		}
	}

	// Also verify scrolled viewport delta boundary when windowStart > 0:
	// Shrink height so bodyHeight = 3 (height 10: margins 2 + header 1 + rule 1 + trace 1 + footer 1 = 6 -> tableHeight 4 -> 3 body rows).
	next, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 10})
	m = next.(Model)
	if m.Table().BodyHeight() != 3 {
		t.Fatalf("bodyHeight = %d, want 3", m.Table().BodyHeight())
	}

	// Scroll to top then move down to idx 4 (offset 2 -> visible idx 2,3,4), then down to idx 5 (offset 3 -> visible idx 3,4,5),
	// then down to idx 6 (offset 4 -> visible idx 4,5,6).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	for i := 0; i < 5; i++ {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	// Offset = 3 (windowStart = 3): preceding row idx 2 (seq 5) has NO time -> top visible row idx 3 (seq 6) MUST have blank DELTA!
	if m.Table().Offset() != 3 {
		t.Fatalf("offset = %d, want 3", m.Table().Offset())
	}
	scrolledLines := strings.Split(m.Table().View(), "\n")
	if got := extractDeltaCol(scrolledLines[1], m.Table().Width()); got != "" {
		t.Errorf("scrolled top row idx 3 (after untimestamped idx 2) delta = %q, want blank", got)
	}
	if got := extractDeltaCol(scrolledLines[2], m.Table().Width()); got != "50ms" {
		t.Errorf("scrolled row idx 4 delta = %q, want 50ms", got)
	}

	// Move down 1 more -> offset = 4 (windowStart = 4): preceding row idx 3 (seq 6) HAS time -> top visible row idx 4 (seq 7) MUST show "50ms"!
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	if m.Table().Offset() != 4 {
		t.Fatalf("offset = %d, want 4", m.Table().Offset())
	}
	scrolledLines2 := strings.Split(m.Table().View(), "\n")
	if got := extractDeltaCol(scrolledLines2[1], m.Table().Width()); got != "50ms" {
		t.Errorf("scrolled top row idx 4 (after timestamped idx 3) delta = %q, want 50ms", got)
	}
	if got := extractDeltaCol(scrolledLines2[2], m.Table().Width()); got != "200ms" {
		t.Errorf("scrolled row idx 5 delta = %q, want 200ms", got)
	}
	if got := extractDeltaCol(scrolledLines2[3], m.Table().Width()); got != "" {
		t.Errorf("scrolled row idx 6 (untimestamped) delta = %q, want blank", got)
	}
}

func TestModelTraceMouseClickHitTestingWithTraceBarAndSearchBar(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{MaxEntries: 100})
	for i := 1; i <= 10; i++ {
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(11-i) * 10 * time.Millisecond), // reversed timestamps so trace reorders them
			HasTime: true,
			Level:   parser.LevelInfo,
			Service: "api",
			Message: fmt.Sprintf("evt-%02d", i),
			TraceID: "tr-click",
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	m = next.(Model)

	normalLay := m.currentLayout()
	if normalLay.showTrace {
		t.Fatal("expected showTrace == false before pivot")
	}

	// Pivot into trace view (seq 10 was selected; it has earliest timestamp -> chronological idx 0).
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)

	lay := m.currentLayout()
	if !lay.showTrace {
		t.Fatal("expected showTrace == true in trace view")
	}
	if lay.tableY != normalLay.tableY+1 {
		t.Fatalf("trace tableY = %d, want %d (shifted by 1 for trace bar)", lay.tableY, normalLay.tableY+1)
	}
	// Height 16: marginY(0), header(1), rule(2), traceBar(3), tableHeader(4), body(5..13), footer(14), marginY(15).
	if lay.tableY != 4 || lay.tableHeight != 10 {
		t.Fatalf("layout = %+v, want tableY=4 tableHeight=10", lay)
	}

	// Click on body row 2 (Y = lay.tableY + 1 + 2 = 7) -> chronological index 2 -> seq 8.
	next, _ = m.Update(tea.MouseClickMsg{X: lay.marginX + 5, Y: lay.tableY + 3, Button: tea.MouseLeft})
	m = next.(Model)
	if m.Table().Cursor() != 2 || m.Table().SelectedSeq() != 8 || m.Table().Follow() {
		t.Fatalf("after click body row 2: cur=%d seq=%d follow=%v, want 2/8/false",
			m.Table().Cursor(), m.Table().SelectedSeq(), m.Table().Follow())
	}

	// Non-body clicks MUST be ignored (top margin, header, rule, trace bar, table header, footer, bottom margin, side margins).
	ignored := []tea.MouseClickMsg{
		{X: 5, Y: 0, Button: tea.MouseLeft},                            // top margin
		{X: 5, Y: 1, Button: tea.MouseLeft},                            // header
		{X: 5, Y: 2, Button: tea.MouseLeft},                            // header rule
		{X: 5, Y: 3, Button: tea.MouseLeft},                            // trace bar!
		{X: 5, Y: lay.tableY, Button: tea.MouseLeft},                   // table header
		{X: 5, Y: lay.tableY + lay.tableHeight, Button: tea.MouseLeft}, // footer
		{X: 5, Y: 15, Button: tea.MouseLeft},                           // bottom margin
		{X: 0, Y: lay.tableY + 1, Button: tea.MouseLeft},               // left margin
		{X: 79, Y: lay.tableY + 1, Button: tea.MouseLeft},              // right margin
	}
	for _, click := range ignored {
		next, _ = m.Update(click)
		m = next.(Model)
		if m.Table().Cursor() != 2 || m.Table().SelectedSeq() != 8 {
			t.Fatalf("click at (%d,%d) should be ignored, changed selection to cur=%d seq=%d",
				click.X, click.Y, m.Table().Cursor(), m.Table().SelectedSeq())
		}
	}

	// Now apply an inner search filter so BOTH trace bar (Y=3) AND locked search bar (Y=4) are visible -> tableY = 5.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	for _, ch := range "evt" {
		next, _ = m.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	bothLay := m.currentLayout()
	if !bothLay.showTrace || !bothLay.showSearch || bothLay.searchY != 4 || bothLay.tableY != 5 {
		t.Fatalf("trace+search layout = %+v, want showTrace/showSearch=true searchY=4 tableY=5", bothLay)
	}
	// Clicking locked search bar (Y=4) and table header (Y=5) are ignored; clicking body row 4 (Y=10) selects idx 4 (seq 6).
	for _, y := range []int{3, 4, 5} {
		next, _ = m.Update(tea.MouseClickMsg{X: 5, Y: y, Button: tea.MouseLeft})
		m = next.(Model)
		if m.Table().Cursor() != 2 || m.Table().SelectedSeq() != 8 {
			t.Fatalf("click at Y=%d with trace+search bar should be ignored, got cur=%d seq=%d",
				y, m.Table().Cursor(), m.Table().SelectedSeq())
		}
	}
	next, _ = m.Update(tea.MouseClickMsg{X: 5, Y: bothLay.tableY + 5, Button: tea.MouseLeft}) // body row 4
	m = next.(Model)
	if m.Table().Cursor() != 4 || m.Table().SelectedSeq() != 6 {
		t.Fatalf("click body row 4 with trace+search bar: cur=%d seq=%d, want 4/6",
			m.Table().Cursor(), m.Table().SelectedSeq())
	}
}

func TestModelTracePausedExcludesEntriesAbovePausedAtSeq(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	t.Run("pause_before_pivot_then_resume", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		st.AppendBatch([]parser.Entry{
			{Time: base.Add(200 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "gw", Message: "pre-2", TraceID: "tr-p"},
			{Time: base.Add(100 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "auth", Message: "pre-1", TraceID: "tr-p"},
		})

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
		m = next.(Model)

		// Pause at seq 2.
		next, _ = m.Update(spaceKeyMsg())
		m = next.(Model)
		if !m.Paused() || m.pausedAtSeq != 2 {
			t.Fatalf("paused=%v pausedAtSeq=%d, want true/2", m.Paused(), m.pausedAtSeq)
		}

		// Append new entries for the SAME trace (including earlier and later timestamps and an ERROR).
		st.AppendBatch([]parser.Entry{
			{Time: base.Add(50 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "edge", Message: "post-early", TraceID: "tr-p"},
			{Time: base.Add(500 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "pay", Message: "post-late", TraceID: "tr-p"},
		})
		next, _ = m.Update(StoreUpdatedMsg{})
		m = next.(Model)
		if m.PausedNew() != 2 {
			t.Fatalf("pausedNew = %d, want 2", m.PausedNew())
		}

		// Pivot into trace while paused -> MUST exclude seq 3 and seq 4 (> pausedAtSeq=2).
		next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		m = next.(Model)
		if !m.TraceActive() || !m.Paused() {
			t.Fatalf("after t while paused: traceActive=%v paused=%v, want true/true", m.TraceActive(), m.Paused())
		}
		got := m.TraceEntries()
		if len(got) != 2 || got[0].Seq != 2 || got[1].Seq != 1 {
			t.Fatalf("paused trace entries = %+v, want only seqs [2, 1]", got)
		}
		plain := ingest.StripControl(m.View().Content)
		if strings.Contains(plain, "post-early") || strings.Contains(plain, "post-late") || strings.Contains(plain, "err") {
			t.Errorf("paused trace view leaked entries above pausedAtSeq:\n%s", plain)
		}
		if !strings.Contains(plain, "+2 new") || !strings.Contains(plain, "2 events") {
			t.Errorf("paused trace view missing +2 new or 2 events:\n%s", plain)
		}

		// Resume with space -> all 4 trace entries now appear in chronological order [3, 2, 1, 4].
		next, _ = m.Update(spaceKeyMsg())
		m = next.(Model)
		if m.Paused() {
			t.Fatal("expected unpaused after space")
		}
		gotAfter := m.TraceEntries()
		if len(gotAfter) != 4 || gotAfter[0].Seq != 3 || gotAfter[1].Seq != 2 || gotAfter[2].Seq != 1 || gotAfter[3].Seq != 4 {
			t.Fatalf("resumed trace entries = %+v, want seqs [3, 2, 1, 4]", gotAfter)
		}
	})

	t.Run("pause_inside_trace_view_freezes_new_arrivals", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 100})
		st.AppendBatch([]parser.Entry{
			{Time: base.Add(100 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "gw", Message: "a", TraceID: "tr-p2"},
			{Time: base.Add(200 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "db", Message: "b", TraceID: "tr-p2"},
		})

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 24})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		m = next.(Model)

		// Pause inside trace view at seq 2.
		next, _ = m.Update(spaceKeyMsg())
		m = next.(Model)
		if !m.Paused() || m.pausedAtSeq != 2 {
			t.Fatalf("paused=%v pausedAtSeq=%d, want true/2", m.Paused(), m.pausedAtSeq)
		}

		// New entry for same trace arrives with seq 3 -> excluded while paused.
		st.Append(parser.Entry{Time: base.Add(300 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "pay", Message: "after-pause", TraceID: "tr-p2"})
		next, _ = m.Update(StoreUpdatedMsg{})
		m = next.(Model)
		if len(m.TraceEntries()) != 2 || m.Table().TotalRows() != 2 || m.PausedNew() != 1 {
			t.Fatalf("while paused in trace: entries=%d rows=%d pausedNew=%d, want 2/2/1",
				len(m.TraceEntries()), m.Table().TotalRows(), m.PausedNew())
		}
	})
}

func TestModelTraceTwoStepEscStateRestoreAndQuitBehavior(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{MaxEntries: 200})

	// Populate 30 interleaved entries across 6 traces; trace "tr-target" has INFO, WARN, and ERROR entries.
	for i := 1; i <= 30; i++ {
		tid := fmt.Sprintf("tr-%d", i%5)
		lvl := parser.LevelInfo
		msg := fmt.Sprintf("info-msg-%02d", i)
		if i%3 == 0 {
			lvl = parser.LevelError
			msg = fmt.Sprintf("boom-error-%02d", i)
		} else if i%5 == 0 {
			lvl = parser.LevelWarn
			msg = fmt.Sprintf("warn-msg-%02d", i)
		}
		if i == 6 || i == 12 || i == 18 || i == 24 {
			tid = "tr-target"
		}
		if i == 7 || i == 13 {
			tid = "tr-target"
			lvl = parser.LevelInfo
			msg = fmt.Sprintf("target-context-%02d", i)
		}
		st.Append(parser.Entry{
			Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
			HasTime: true,
			Level:   lvl,
			Service: fmt.Sprintf("svc-%d", i%3),
			Message: msg,
			TraceID: tid,
			Raw:     fmt.Sprintf(`{"level":%q,"msg":%q,"trace_id":%q}`, lvl.String(), msg, tid),
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 90, Height: 14}) // compact height so list scrolls
	m = next.(Model)

	// 1. Move to a non-follow position in unfiltered stream before applying any filters.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	for i := 0; i < 4; i++ {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	origSeq := m.Table().SelectedSeq()
	origCursor := m.Table().Cursor()
	origOffset := m.Table().Offset()
	origFollow := m.Table().Follow()
	if origFollow || origSeq != 5 {
		t.Fatalf("pre-filter pos = (seq=%d, follow=%v), want 5/false", origSeq, origFollow)
	}

	// 2. Apply errors-only ('e') + search ("boom") and move cursor to seq 12 ("boom-error-12", trace "tr-target").
	m, _ = pressChar(t, m, 'e', true)
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	for _, ch := range "boom" {
		m, _ = pressChar(t, m, ch, true)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	// Navigate to seq 12 in filtered results (errors are seqs 3, 6, 9, 12, 15, 18, 21, 24, 27, 30 -> idx 3 is seq 12).
	next, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	m = next.(Model)
	for i := 0; i < 3; i++ {
		next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		m = next.(Model)
	}
	preTraceSeq := m.Table().SelectedSeq()
	preTraceCursor := m.Table().Cursor()
	preTraceOffset := m.Table().Offset()
	preTraceFollow := m.Table().Follow()
	preTraceRows := m.Table().TotalRows()
	if preTraceSeq != 12 || preTraceFollow {
		t.Fatalf("pre-trace pos = (seq=%d, cur=%d, off=%d, follow=%v), want seq=12 follow=false",
			preTraceSeq, preTraceCursor, preTraceOffset, preTraceFollow)
	}

	// 3. Pivot with 't' -> clears search & level filters so ALL 6 tr-target entries (including INFO context) appear.
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() || m.TraceID() != "tr-target" {
		t.Fatalf("trace = (%v, %q), want true/tr-target", m.TraceActive(), m.TraceID())
	}
	if m.ActiveSearch().Active() || m.ActiveLevels().Active() {
		t.Fatalf("entering trace must clear active search/level filters: search=%v levels=%v",
			m.ActiveSearch().Active(), m.ActiveLevels().Active())
	}
	if m.Table().TotalRows() != 6 {
		t.Fatalf("full trace rows = %d, want 6 (4 ERROR + 2 INFO)", m.Table().TotalRows())
	}
	if m.Table().SelectedSeq() != 12 {
		t.Fatalf("pivoted selection seq = %d, want 12", m.Table().SelectedSeq())
	}

	// 4. Verify q opens quit dialog inside trace view; esc cancels back to trace view.
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	m = next.(Model)
	if !m.QuitOpen() || m.Quitting() || cmd != nil || m.QuitSelectedYes() {
		t.Fatalf("q in trace view should open quit dialog: open=%v quitting=%v cmd=%v yes=%v",
			m.QuitOpen(), m.Quitting(), cmd != nil, m.QuitSelectedYes())
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.QuitOpen() || !m.TraceActive() || m.TraceID() != "tr-target" {
		t.Fatalf("esc from quit dialog should return to trace view: quitOpen=%v trace=%v/%q",
			m.QuitOpen(), m.TraceActive(), m.TraceID())
	}

	// 5. Verify first ctrl+c opens quit dialog inside trace view and cancel keeps trace view;
	//    on a separate copy verify second ctrl+c force-quits cleanly.
	cloneForForceQuit := m
	next, cmd = cloneForForceQuit.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	cloneForForceQuit = next.(Model)
	if !cloneForForceQuit.QuitOpen() || cloneForForceQuit.Quitting() || cmd != nil {
		t.Fatal("first ctrl+c in trace view must open quit confirmation")
	}
	next, cmd = cloneForForceQuit.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	cloneForForceQuit = next.(Model)
	if !cloneForForceQuit.Quitting() || cloneForForceQuit.QuitOpen() || cmd == nil {
		t.Fatal("second ctrl+c in trace view must force-quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("force-quit cmd = %T, want tea.QuitMsg", cmd())
	}

	// Also verify q -> y quits from trace view.
	cloneForQuitY := m
	next, _ = cloneForQuitY.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
	cloneForQuitY = next.(Model)
	next, cmd = cloneForQuitY.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	cloneForQuitY = next.(Model)
	if !cloneForQuitY.Quitting() || cmd == nil {
		t.Fatal("q then y in trace view must quit")
	}

	// 6. Apply inner filter inside trace view (search "context" -> 2 INFO rows) + open & cancel search edit.
	next, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	m = next.(Model)
	for _, ch := range "context" {
		next, _ = m.Update(tea.KeyPressMsg{Code: ch, Text: string(ch)})
		m = next.(Model)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.TraceActive() || !m.ActiveSearch().Active() || m.Table().TotalRows() != 2 {
		t.Fatalf("inner trace search: trace=%v search=%v rows=%d, want true/true/2",
			m.TraceActive(), m.ActiveSearch().Active(), m.Table().TotalRows())
	}
	// Also toggle level 'e' inside trace view (0 ERROR entries match "context").
	next, _ = m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	m = next.(Model)
	if !m.TraceActive() || !m.ErrorsOnly() || m.Table().TotalRows() != 0 {
		t.Fatalf("inner trace search+e: trace=%v errOnly=%v rows=%d, want true/true/0",
			m.TraceActive(), m.ErrorsOnly(), m.Table().TotalRows())
	}
	// Footer indicates inner filter clearing first.
	if foot := ingest.StripControl(m.renderFooter(90)); !strings.Contains(foot, "esc clear filters") {
		t.Errorf("filtered trace footer = %q, want 'esc clear filters'", foot)
	}

	// 7. Two-step esc:
	//    Step 1: first esc clears inner trace filters, stays in trace view with all 6 entries restored.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if !m.TraceActive() || m.TraceID() != "tr-target" {
		t.Fatalf("after 1st esc (inner filter clear): trace=%v/%q, want true/tr-target", m.TraceActive(), m.TraceID())
	}
	if m.ActiveSearch().Active() || m.ActiveLevels().Active() || m.Table().TotalRows() != 6 {
		t.Fatalf("after 1st esc: search=%v levels=%v rows=%d, want false/false/6",
			m.ActiveSearch().Active(), m.ActiveLevels().Active(), m.Table().TotalRows())
	}
	if m.Table().SelectedSeq() != 12 {
		t.Fatalf("after 1st esc: inner scroll restore seq=%d, want 12", m.Table().SelectedSeq())
	}

	//    Step 2: second esc exits trace view and restores pre-trace search ("boom"), errors-only ('e'),
	//    and exact pre-trace scroll position (seq 12, cursor, offset, follow).
	next, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd != nil {
		t.Fatalf("restoring complete cached filter should be synchronous without rescan cmd")
	}
	m = next.(Model)
	if m.TraceActive() {
		t.Fatal("after 2nd esc: expected TraceActive() == false")
	}
	if !m.ActiveSearch().Active() || m.ActiveSearch().Query() != "boom" || !m.ErrorsOnly() {
		t.Fatalf("restored filters = (search=%q, errOnly=%v), want ('boom', true)",
			m.ActiveSearch().Query(), m.ErrorsOnly())
	}
	if m.Table().TotalRows() != preTraceRows || m.Table().SelectedSeq() != preTraceSeq ||
		m.Table().Cursor() != preTraceCursor || m.Table().Offset() != preTraceOffset ||
		m.Table().Follow() != preTraceFollow {
		t.Fatalf("restored table state = (rows=%d seq=%d cur=%d off=%d follow=%v), want (%d %d %d %d %v)",
			m.Table().TotalRows(), m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Table().Follow(),
			preTraceRows, preTraceSeq, preTraceCursor, preTraceOffset, preTraceFollow)
	}

	//    Step 3: a third esc clears the restored pre-trace filters and restores the original unfiltered scroll position!
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.ActiveSearch().Active() || m.ActiveLevels().Active() {
		t.Fatal("3rd esc should clear restored pre-trace filters")
	}
	if m.Table().SelectedSeq() != origSeq || m.Table().Cursor() != origCursor ||
		m.Table().Offset() != origOffset || m.Table().Follow() != origFollow {
		t.Fatalf("3rd esc unfiltered restore = (seq=%d cur=%d off=%d follow=%v), want (%d %d %d %v)",
			m.Table().SelectedSeq(), m.Table().Cursor(), m.Table().Offset(), m.Table().Follow(),
			origSeq, origCursor, origOffset, origFollow)
	}
}

func TestModelTraceNoCorrelationIDNoticeAndNoOp(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 20})
	st.Append(parser.ParseLine(ingest.Line{Text: "plain raw nginx log without correlation", Raw: "plain raw nginx log without correlation", LineNum: 1}))

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	next, cmd := m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	if cmd != nil {
		t.Fatalf("t on entry without trace ID returned unexpected cmd")
	}
	m = next.(Model)
	if m.TraceActive() {
		t.Fatal("should not enter trace view when selected entry has no correlation ID")
	}
	if m.Notice() == "" {
		t.Fatal("expected footer notice when pivoting on entry without correlation ID")
	}

	// Render shows notice in footer with explicit background on every cell.
	lines := strings.Split(m.View().Content, "\n")
	footerLine := lines[len(lines)-2]
	assertLineHasExplicitBackgroundEveryCell(t, "notice-footer", footerLine, 80)
	if !strings.Contains(ingest.StripControl(footerLine), "No correlation ID") {
		t.Errorf("footer missing notice: %q", ingest.StripControl(footerLine))
	}

	// Next key press clears the transient notice.
	next, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	m = next.(Model)
	if m.Notice() != "" {
		t.Fatalf("notice not cleared on next key press: %q", m.Notice())
	}

	// Empty store is also a safe no-op with notice.
	emptyM := NewModel(Config{Store: store.New(store.Config{}), Mode: ModeStdin})
	next, _ = emptyM.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	emptyM = next.(Model)
	next, _ = emptyM.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	emptyM = next.(Model)
	if emptyM.TraceActive() || emptyM.Notice() == "" {
		t.Fatalf("empty store t: active=%v notice=%q, want false/non-empty", emptyM.TraceActive(), emptyM.Notice())
	}
}

func TestModelTraceLiveUpdatesEvictionInspectorAndThemes(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	st := store.New(store.Config{MaxEntries: 10})
	st.AppendBatch([]parser.Entry{
		{Time: base.Add(100 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "gw", Message: "first", TraceID: "tr-live\x1b[31m-clean"},
		{Time: base.Add(300 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "pay", Message: "second", TraceID: "tr-live\x1b[31m-clean"},
	})

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Select seq 2 ("second") and pivot.
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() || m.Table().SelectedSeq() != 2 {
		t.Fatalf("pivot failed: active=%v seq=%d", m.TraceActive(), m.Table().SelectedSeq())
	}

	// Pressing t again while already on same trace is a no-op.
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() || m.Table().SelectedSeq() != 2 {
		t.Fatalf("repeat t mutated state: active=%v seq=%d", m.TraceActive(), m.Table().SelectedSeq())
	}

	// Live arrival with an earlier timestamp inserts chronologically before seq 2 while keeping seq 2 anchored!
	st.Append(parser.Entry{
		Time:    base.Add(200 * time.Millisecond),
		HasTime: true,
		Level:   parser.LevelWarn,
		Service: "auth",
		Message: "middle-live",
		TraceID: "tr-live\x1b[31m-clean",
	})
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.Table().TotalRows() != 3 || m.Table().SelectedSeq() != 2 || m.Table().Cursor() != 2 {
		t.Fatalf("live arrival anchor: rows=%d seq=%d cur=%d, want 3/2/2",
			m.Table().TotalRows(), m.Table().SelectedSeq(), m.Table().Cursor())
	}

	// Open inspector inside trace view -> esc closes inspector only, leaving trace view intact.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if !m.InspectorOpen() || !m.TraceActive() || m.Inspector().Entry().Seq != 2 {
		t.Fatalf("inspector in trace view: open=%v trace=%v seq=%d", m.InspectorOpen(), m.TraceActive(), m.Inspector().Entry().Seq)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.InspectorOpen() || !m.TraceActive() {
		t.Fatalf("esc from inspector should stay in trace view: open=%v trace=%v", m.InspectorOpen(), m.TraceActive())
	}

	// Verify full-cell explicit backgrounds across dark, light, 80x24, 180x50, and narrow widths,
	// and zero ANSI leakage from untrusted TraceID control codes.
	for _, bg := range []struct {
		name string
		c    tea.BackgroundColorMsg
	}{
		{"dark", tea.BackgroundColorMsg{Color: lipgloss.Color("#201F26")}},
		{"light", tea.BackgroundColorMsg{Color: lipgloss.Color("#FAF4ED")}},
	} {
		next, _ = m.Update(bg.c)
		m = next.(Model)
		for _, sz := range [][2]int{{80, 24}, {180, 50}, {24, 10}, {18, 10}, {80, 2}} {
			next, _ = m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			m = next.(Model)
			v := m.View()
			lines := strings.Split(v.Content, "\n")
			if len(lines) != sz[1] {
				t.Fatalf("%s %dx%d: rendered %d lines, want %d", bg.name, sz[0], sz[1], len(lines), sz[1])
			}
			for i, line := range lines {
				assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("trace-%s-%dx%d[%d]", bg.name, sz[0], sz[1], i), line, sz[0])
			}
			plain := ingest.StripControl(v.Content)
			if strings.Contains(plain, "[31m") {
				t.Errorf("untrusted control sequence leaked into trace view: %q", plain)
			}
		}
	}

	// Zero-size fallback renders plain trace summary cleanly.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	m = next.(Model)
	zeroView := m.View().Content
	if !strings.Contains(zeroView, "trace #tr-live-clean (3 events)") || !strings.Contains(zeroView, "esc back") {
		t.Errorf("unexpected zero-size trace fallback:\n%s", zeroView)
	}

	// NO_COLOR emits zero ANSI escape sequences in trace view.
	nc := theme.NoColor()
	ncM := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &nc})
	next, _ = ncM.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	ncM = next.(Model)
	next, _ = ncM.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	ncM = next.(Model)
	ncView := ncM.View().Content
	if strings.Contains(ncView, "\x1b") {
		t.Fatalf("NO_COLOR trace view emitted ANSI sequences: %q", ncView)
	}
	if !strings.Contains(ncView, "TRACE") || !strings.Contains(ncView, "3 events") {
		t.Errorf("NO_COLOR trace view missing trace bar text:\n%s", ncView)
	}

	// Ring eviction of all trace entries shows clear empty message and esc recovers cleanly.
	next, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)
	for i := 1; i <= 15; i++ {
		st.Append(parser.Entry{Message: fmt.Sprintf("evict-%d", i), TraceID: "other"})
	}
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	next, _ = m.Update(BatchTickMsg{Gen: m.batchGen})
	m = next.(Model)
	if m.Table().TotalRows() != 0 {
		t.Fatalf("expected 0 trace rows after eviction, got %d", m.Table().TotalRows())
	}
	if !strings.Contains(ingest.StripControl(m.View().Content), "no live entries in buffer") {
		t.Errorf("expected eviction empty text in trace view:\n%s", ingest.StripControl(m.View().Content))
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.TraceActive() || m.Table().TotalRows() != 10 {
		t.Fatalf("after esc from evicted trace: active=%v rows=%d, want false/10", m.TraceActive(), m.Table().TotalRows())
	}
}

func TestModelTraceExitRescansWhenPreTraceFilterCacheIncomplete(t *testing.T) {
	st := store.New(store.Config{MaxEntries: 50})
	for i := 1; i <= 10; i++ {
		lvl := parser.LevelInfo
		if i%2 == 0 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Level:   lvl,
			Service: "svc",
			Message: fmt.Sprintf("m-%d", i),
			TraceID: "tr-1",
		})
	}

	m := NewModel(Config{Store: st, Mode: ModeStdin})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m = next.(Model)

	// Start errors-only filter WITHOUT pumping FilterResultMsg yet (filter.pending == true).
	next, scanCmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	if scanCmd == nil {
		t.Fatal("expected async scan cmd for errors-only")
	}
	m = next.(Model)
	if !m.FilterPending() {
		t.Fatal("expected FilterPending() == true")
	}

	// Pivot while scan is still in flight (table still has rows from before scan finished).
	next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	m = next.(Model)
	if !m.TraceActive() {
		t.Fatal("expected trace active")
	}
	// Stale FilterResultMsg from pre-trace scan must be ignored while in trace view.
	next, _ = m.Update(scanCmd())
	m = next.(Model)
	if !m.TraceActive() || m.Table().TotalRows() != 10 {
		t.Fatalf("stale FilterResultMsg disrupted trace view: active=%v rows=%d", m.TraceActive(), m.Table().TotalRows())
	}

	// Exiting trace view dispatches a fresh filter scan since pre-trace cache was incomplete.
	next, rescanCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = next.(Model)
	if m.TraceActive() || !m.ErrorsOnly() || rescanCmd == nil {
		t.Fatalf("exit trace with incomplete cache: active=%v errOnly=%v cmd=%v, want false/true/non-nil",
			m.TraceActive(), m.ErrorsOnly(), rescanCmd != nil)
	}
	next, _ = m.Update(rescanCmd())
	m = next.(Model)
	if m.Table().TotalRows() != 5 {
		t.Fatalf("after rescan: rows = %d, want 5 errors", m.Table().TotalRows())
	}
}

func TestTraceAndWaterfallBarBadgesConsistencyNarrowASCIIAndNoColor(t *testing.T) {
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	const longTrace = "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2"
	st := store.New(store.Config{MaxEntries: 50})
	st.AppendBatch([]parser.Entry{
		{
			Time: base, HasTime: true, Level: parser.LevelInfo, Service: "gateway",
			TraceID: longTrace, SpanID: "sp-root", Duration: 120 * time.Millisecond, HasDuration: true,
			Message: "root request",
		},
		{
			Time: base.Add(40 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments",
			TraceID: longTrace, SpanID: "sp-pay", ParentSpanID: "sp-root", Duration: 80 * time.Millisecond, HasDuration: true,
			Message: "charge failed",
		},
	})

	sgrFG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
	sgrBG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}

	th := theme.Default(true)
	badgeBG := sgrBG(th.Palette.BgLessVisible)
	badgeFG := sgrFG(th.TraceColor(longTrace))
	barBG := sgrBG(th.Palette.BgLeastVisible)

	for _, mode := range []struct {
		name string
		key  tea.KeyPressMsg
	}{
		{"trace", tea.KeyPressMsg{Code: 't', Text: "t"}},
		{"waterfall", tea.KeyPressMsg{Code: 'w', Text: "w"}},
	} {
		t.Run(mode.name, func(t *testing.T) {
			m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th})
			m.table.SetLocation(time.UTC)
			next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
			m = next.(Model)
			next, _ = m.Update(mode.key)
			m = next.(Model)

			// Wide bar (120 cols): single full expanded #<trace-id> with deterministic
			// trace foreground color on the bar background (no wide BgLessVisible fill,
			// and no duplicated short badge).
			barWide := m.renderTraceBar(118)
			if gotW := lipgloss.Width(barWide); gotW != 118 {
				t.Fatalf("wide trace bar width = %d, want 118", gotW)
			}
			plainWide := ingest.StripControl(barWide)
			if !strings.Contains(plainWide, "#"+longTrace) {
				t.Errorf("wide bar missing '#%s': %q", longTrace, plainWide)
			}
			if strings.Contains(plainWide, "#a94f…c2") {
				t.Errorf("wide bar should not duplicate short badge alongside full ID: %q", plainWide)
			}
			if !strings.Contains(barWide, badgeFG) || !strings.Contains(barWide, barBG) {
				t.Errorf("wide bar missing deterministic TraceColor FG / bar BG: %q", barWide)
			}
			if strings.Contains(barWide, badgeBG) {
				t.Errorf("wide bar should not paint a wide BgLessVisible fill on full ID: %q", barWide)
			}

			// Narrow bar where full ID does not fit: degrades to plain grapheme-safe
			// truncation using plain Trace.ID (no BgLessVisible, no TraceColor).
			barNarrow := m.renderTraceBar(24)
			if gotW := lipgloss.Width(barNarrow); gotW != 24 {
				t.Fatalf("narrow bar width = %d, want 24", gotW)
			}
			if strings.Contains(barNarrow, badgeBG) || strings.Contains(barNarrow, badgeFG) {
				t.Errorf("narrow bar should degrade to plain truncation, got styled ID: %q", barNarrow)
			}
			if !strings.Contains(ingest.StripControl(barNarrow), "…") {
				t.Errorf("narrow bar missing ellipsis in plain truncation: %q", ingest.StripControl(barNarrow))
			}

			// ASCII + NO_COLOR checks across the full view.
			for _, tc := range []struct {
				label string
				th    theme.Theme
			}{
				{"color_ascii", theme.Default(true).WithASCII(true)},
				{"nocolor_unicode", theme.NoColor()},
				{"nocolor_ascii", theme.NoColor().WithASCII(true)},
			} {
				tm := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &tc.th, ASCII: tc.th.IsASCII()})
				tm.table.SetLocation(time.UTC)
				n, _ := tm.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
				tm = n.(Model)
				n, _ = tm.Update(mode.key)
				tm = n.(Model)

				view := tm.View().Content
				if tc.th.IsNoColor() && strings.Contains(view, "\x1b") {
					t.Fatalf("%s/%s emitted ANSI: %q", mode.name, tc.label, view)
				}
				plain := ingest.StripControl(view)
				if tc.th.IsASCII() {
					for i := 0; i < len(plain); i++ {
						if plain[i] > 0x7e {
							t.Fatalf("%s/%s emitted non-ASCII byte 0x%02x:\n%s", mode.name, tc.label, plain[i], plain)
						}
					}
					if narrowBar := ingest.StripControl(tm.renderTraceBar(24)); !strings.Contains(narrowBar, "...") {
						t.Errorf("%s/%s narrow ASCII bar missing '...' truncation: %q", mode.name, tc.label, narrowBar)
					}
				}
				if !strings.Contains(plain, "#"+longTrace) {
					t.Errorf("%s/%s missing full trace ID '#%s':\n%s", mode.name, tc.label, longTrace, plain)
				}
				// Table rows inside trace view still use the short badge (#a94f…c2 / #a94..c2).
				if mode.name == "trace" {
					wantTableBadge := "#a94f…c2"
					if tc.th.IsASCII() {
						wantTableBadge = "#a94..c2"
					}
					if !strings.Contains(plain, wantTableBadge) {
						t.Errorf("%s/%s missing table short badge %q:\n%s", mode.name, tc.label, wantTableBadge, plain)
					}
				}
			}
		})
	}
}

func appendTimedTrace(st *store.Store, traceID string, base time.Time, totalDur time.Duration, errRoot bool) {
	authDur := 10 * time.Millisecond
	if authDur > totalDur/2 {
		authDur = totalDur / 4
	}
	rootLevel := parser.LevelInfo
	if errRoot {
		rootLevel = parser.LevelError
	}
	st.AppendBatch([]parser.Entry{
		{
			Time:         base.Add(authDur),
			HasTime:      true,
			Duration:     authDur,
			HasDuration:  true,
			Level:        parser.LevelInfo,
			Service:      "auth",
			Message:      "verify token",
			TraceID:      traceID,
			SpanID:       traceID + "-auth",
			ParentSpanID: traceID + "-root",
		},
		{
			Time:         base.Add(totalDur),
			HasTime:      true,
			StartTime:    base,
			HasStartTime: true,
			Duration:     totalDur,
			HasDuration:  true,
			Level:        rootLevel,
			Service:      "api-gateway",
			Message:      "POST /checkout",
			TraceID:      traceID,
			SpanID:       traceID + "-root",
		},
	})
}

func TestModelSlowTraceFlagThresholdViewsThemesAndHeaderBudget(t *testing.T) {
	base := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	t.Run("below_20_traces_and_20_identical_never_slow", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 500, Now: func() time.Time { return base }})
		// 18 fast (100ms) + 1 huge outlier (900ms) = 19 traces -> still below 20, NEVER slow!
		for i := 1; i <= 18; i++ {
			appendTimedTrace(st, fmt.Sprintf("tr-fast-%02d", i), base.Add(time.Duration(i)*time.Second), 100*time.Millisecond, false)
		}
		appendTimedTrace(st, "tr-huge-19", base.Add(19*time.Second), 900*time.Millisecond, true)

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		m = next.(Model)

		// Follow sits on tr-huge-19. Neither trace view nor waterfall may show SLOW.
		next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		m = next.(Model)
		if m.TraceSlow() {
			t.Fatal("19 traces must not flag SLOW in trace view")
		}
		if strings.Contains(ingest.StripControl(m.View().Content), "SLOW") {
			t.Errorf("19-trace view unexpectedly contained SLOW:\n%s", ingest.StripControl(m.View().Content))
		}
		next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		m = next.(Model)
		if m.TraceSlow() || m.ActiveTrace().Slow {
			t.Fatal("19 traces must not flag SLOW in waterfall view")
		}
		if strings.Contains(ingest.StripControl(m.View().Content), "SLOW") {
			t.Errorf("19-trace waterfall unexpectedly contained SLOW:\n%s", ingest.StripControl(m.View().Content))
		}

		// Fresh store with 20 identical 100ms traces -> p95 == 100ms, NO trace flagged SLOW.
		stEq := store.New(store.Config{MaxEntries: 500, Now: func() time.Time { return base }})
		for i := 1; i <= 20; i++ {
			appendTimedTrace(stEq, fmt.Sprintf("tr-eq-%02d", i), base.Add(time.Duration(i)*time.Second), 100*time.Millisecond, false)
		}
		mEq := NewModel(Config{Store: stEq, Mode: ModeStdin})
		next, _ = mEq.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
		mEq = next.(Model)
		next, _ = mEq.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		mEq = next.(Model)
		if mEq.TraceSlow() || mEq.TraceSlowP95() != 100*time.Millisecond {
			t.Fatalf("20 identical traces: slow=%v p95=%v, want false/100ms", mEq.TraceSlow(), mEq.TraceSlowP95())
		}
		if strings.Contains(ingest.StripControl(mEq.View().Content), "SLOW") {
			t.Errorf("20 identical traces should not render SLOW:\n%s", ingest.StripControl(mEq.View().Content))
		}
	})

	t.Run("outlier_above_p95_surfaces_in_trace_waterfall_and_caches_in_update", func(t *testing.T) {
		st := store.New(store.Config{MaxEntries: 500, Now: func() time.Time { return base }})
		for i := 1; i <= 20; i++ {
			appendTimedTrace(st, fmt.Sprintf("tr-base-%02d", i), base.Add(time.Duration(i)*time.Second), 100*time.Millisecond, false)
		}
		appendTimedTrace(st, "tr-slow-outlier", base.Add(25*time.Second), 800*time.Millisecond, true)

		m := NewModel(Config{Store: st, Mode: ModeStdin})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
		m = next.(Model)

		// Open trace view on tr-slow-outlier (selected in follow mode).
		next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		m = next.(Model)
		if !m.TraceSlow() || m.TraceSlowP95() != 100*time.Millisecond {
			t.Fatalf("slow trace view: slow=%v p95=%v, want true/100ms", m.TraceSlow(), m.TraceSlowP95())
		}
		tracePlain := ingest.StripControl(m.View().Content)
		for _, want := range []string{"TRACE", "SLOW", "#tr-slow-outlier", ">p95:100ms"} {
			if !strings.Contains(tracePlain, want) {
				t.Errorf("slow trace view missing %q:\n%s", want, tracePlain)
			}
		}

		// Zero-size trace fallback includes [SLOW >p95:100ms].
		mZero := m
		next, _ = mZero.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
		mZero = next.(Model)
		if z := mZero.View().Content; !strings.Contains(z, "[SLOW >p95:100ms]") {
			t.Errorf("zero-size slow trace fallback missing [SLOW >p95:100ms]:\n%s", z)
		}

		// Open waterfall on tr-slow-outlier.
		next, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
		m = next.(Model)
		if !m.TraceSlow() || m.ActiveTrace() == nil || !m.ActiveTrace().Slow {
			t.Fatalf("slow waterfall: TraceSlow=%v tree=%+v, want slow=true", m.TraceSlow(), m.ActiveTrace())
		}
		wfPlain := ingest.StripControl(m.View().Content)
		for _, want := range []string{"WATERFALL", "SLOW", "#tr-slow-outlier", ">p95:100ms", "[SLOW] 800ms exceeds rolling p95 100ms (21 traces)"} {
			if !strings.Contains(wfPlain, want) {
				t.Errorf("slow waterfall view missing %q:\n%s", want, wfPlain)
			}
		}

		// Caching invariant: View() must NOT recompute slow stats when Store mutates
		// without an Update() sync. Reset the store behind the model's back and
		// verify View() still renders purely from cached model state!
		st.Reset()
		cachedView := ingest.StripControl(m.View().Content)
		if !strings.Contains(cachedView, "SLOW") || !strings.Contains(cachedView, ">p95:100ms") {
			t.Errorf("View() recomputed from Store instead of using cached state:\n%s", cachedView)
		}
	})

	t.Run("themes_ascii_nocolor_explicit_backgrounds_and_80x24_header_budget", func(t *testing.T) {
		now := base
		st := store.New(store.Config{MaxEntries: 500, Now: func() time.Time { return now }})
		for i := 1; i <= 20; i++ {
			appendTimedTrace(st, fmt.Sprintf("tr-bg-%02d", i), base.Add(time.Duration(i)*time.Second), 100*time.Millisecond, false)
		}
		appendTimedTrace(st, "tr-slow-budget", base.Add(25*time.Second), 850*time.Millisecond, true)

		// 1. Verify dark, light, colored ASCII, NO_COLOR, and NO_COLOR+ASCII
		//    in both trace and waterfall views at 80x24 and 180x50.
		for _, tc := range []struct {
			name string
			th   theme.Theme
		}{
			{"dark", theme.Default(true)},
			{"light", theme.Default(false)},
			{"color_ascii", theme.Default(true).WithASCII(true)},
			{"nocolor", theme.NoColor()},
			{"nocolor_ascii", theme.NoColor().WithASCII(true)},
		} {
			t.Run(tc.name, func(t *testing.T) {
				th := tc.th
				m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &th, ASCII: th.IsASCII()})
				next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
				m = next.(Model)
				next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
				m = next.(Model)

				for _, modeKey := range []struct {
					label string
					enter func(Model) Model
				}{
					{"trace", func(cur Model) Model { return cur }},
					{"waterfall", func(cur Model) Model {
						n, _ := cur.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
						return n.(Model)
					}},
				} {
					cur := modeKey.enter(m)
					for _, sz := range [][2]int{{80, 24}, {180, 50}} {
						n, _ := cur.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
						cur = n.(Model)

						view := cur.View().Content
						if th.IsNoColor() && strings.Contains(view, "\x1b") {
							t.Fatalf("%s/%s %dx%d emitted ANSI escapes:\n%q", tc.name, modeKey.label, sz[0], sz[1], view)
						}
						lines := strings.Split(view, "\n")
						if len(lines) != sz[1] {
							t.Fatalf("%s/%s %dx%d lines = %d, want %d", tc.name, modeKey.label, sz[0], sz[1], len(lines), sz[1])
						}
						for i, line := range lines {
							if w := lipgloss.Width(line); w != sz[0] {
								t.Errorf("%s/%s %dx%d line %d width = %d, want %d", tc.name, modeKey.label, sz[0], sz[1], i, w, sz[0])
							}
							if !th.IsNoColor() {
								assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s-%s-%dx%d[%d]", tc.name, modeKey.label, sz[0], sz[1], i), line, sz[0])
							}
						}

						plain := ingest.StripControl(view)
						if th.IsASCII() {
							for i := 0; i < len(plain); i++ {
								if plain[i] > 0x7e {
									t.Fatalf("%s/%s %dx%d emitted non-ASCII byte 0x%02x:\n%s", tc.name, modeKey.label, sz[0], sz[1], plain[i], plain)
								}
							}
						}

						wantBadge := "SLOW"
						if th.IsNoColor() || th.IsASCII() {
							wantBadge = "[SLOW]"
						}
						if !strings.Contains(plain, wantBadge) {
							t.Errorf("%s/%s %dx%d missing %q:\n%s", tc.name, modeKey.label, sz[0], sz[1], wantBadge, plain)
						}
						if !strings.Contains(plain, ">p95:100ms") {
							t.Errorf("%s/%s %dx%d missing >p95:100ms:\n%s", tc.name, modeKey.label, sz[0], sz[1], plain)
						}
						if modeKey.label == "waterfall" {
							if !strings.Contains(plain, "[SLOW] 850ms exceeds rolling p95 100ms (21 traces)") {
								t.Errorf("%s/%s %dx%d missing slow warning banner:\n%s", tc.name, modeKey.label, sz[0], sz[1], plain)
							}
						}
					}
				}
			})
		}

		// 2. 80x24 header budget with SLOW, PAUSED +N, matches, and sparkline all visible!
		dark := theme.Default(true)
		m := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &dark})
		next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		m = next.(Model)

		// Enter slow trace view, apply inner filter ('e' -> matches:1/2), pause,
		// and ingest 3 new entries so PAUSED +3 new, matches:1/2, sparkline,
		// and TRACE + SLOW + >p95:100ms are all active simultaneously at 80x24.
		next, _ = m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
		m = next.(Model)
		next, _ = m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
		m = next.(Model)
		next, _ = m.Update(spaceKeyMsg())
		m = next.(Model)

		for i := 0; i < 3; i++ {
			st.Append(parser.Entry{
				Time:        base.Add(30*time.Second + time.Duration(i)*time.Millisecond),
				HasTime:     true,
				Duration:    40 * time.Millisecond,
				HasDuration: true,
				Level:       parser.LevelInfo,
				Service:     "auth",
				Message:     "post-pause event",
				TraceID:     fmt.Sprintf("tr-post-%d", i),
			})
		}
		next, _ = m.Update(StoreUpdatedMsg{})
		m = next.(Model)

		if !m.Paused() || m.PausedNew() != 3 || !m.TraceSlow() || !m.Sparkline().HasActivity() {
			t.Fatalf("80x24 budget preconditions: paused=%v new=%d slow=%v spark=%v",
				m.Paused(), m.PausedNew(), m.TraceSlow(), m.Sparkline().HasActivity())
		}

		view := m.View().Content
		lines := strings.Split(view, "\n")
		if len(lines) != 24 {
			t.Fatalf("80x24 lines = %d, want 24", len(lines))
		}
		for i, line := range lines {
			assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("80x24-budget[%d]", i), line, 80)
		}

		headerPlain := ingest.StripControl(lines[1])
		for _, want := range []string{"PAUSED", "+3 new", "matches:1/2"} {
			if !strings.Contains(headerPlain, want) {
				t.Errorf("80x24 header missing %q: %q", want, headerPlain)
			}
		}
		sparkPlain := ingest.StripControl(m.Sparkline().View())
		if sparkPlain == "" || !strings.Contains(headerPlain, sparkPlain) {
			t.Errorf("80x24 header missing sparkline %q: %q", sparkPlain, headerPlain)
		}

		traceBarPlain := ingest.StripControl(lines[3])
		for _, want := range []string{"TRACE", "SLOW", "#tr-slow-", "1/2 events", ">p95:100ms"} {
			if !strings.Contains(traceBarPlain, want) {
				t.Errorf("80x24 trace bar missing %q: %q", want, traceBarPlain)
			}
		}
	})
}
