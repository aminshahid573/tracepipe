package table

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestTableRenderColumnsAndFormatting(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				Time:    base,
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "gateway",
				TraceID: "a94f1234567890abcdef1234567890c2",
				Message: "request started",
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				Time:    base.Add(25 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelWarn,
				Service: "auth",
				TraceID: "tr-7",
				Message: "token near expiry",
			},
		},
		{
			Seq: 3,
			Entry: parser.Entry{
				Time:      base.Add(625 * time.Millisecond),
				HasTime:   true,
				Level:     parser.LevelError,
				Service:   "payments",
				TraceID:   "a94f1234567890abcdef1234567890c2",
				Message:   "charge failed",
				Truncated: true,
			},
		},
	}

	for _, dims := range []struct {
		name string
		w, h int
	}{
		{"80x24", 80, 24},
		{"180x50", 180, 50},
	} {
		t.Run(dims.name, func(t *testing.T) {
			m := New(true)
			m.SetLocation(time.UTC)
			m.SetSize(dims.w, dims.h)
			m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

			out := m.View()
			lines := strings.Split(out, "\n")
			if len(lines) != dims.h {
				t.Fatalf("rendered %d lines, want %d", len(lines), dims.h)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w != dims.w {
					t.Errorf("line %d visual width = %d, want %d (plain=%q)", i, w, dims.w, ingest.StripControl(line))
				}
			}

			header := ingest.StripControl(lines[0])
			for _, col := range []string{"TIME", "SVC", "LVL", "TRACE", "DELTA", "MESSAGE"} {
				if !strings.Contains(header, col) {
					t.Errorf("header missing %q: %q", col, header)
				}
			}

			row0 := ingest.StripControl(lines[1])
			if !strings.Contains(row0, "10:00:00.000") || !strings.Contains(row0, "gateway") ||
				!strings.Contains(row0, "INF") || !strings.Contains(row0, "#a94f") ||
				!strings.Contains(row0, "c2") || !strings.Contains(row0, "request started") {
				t.Errorf("unexpected row 0: %q", row0)
			}
			// Row 0 has no previous row -> DELTA must be blank (no "0ms").
			if strings.Contains(row0, "0ms") {
				t.Errorf("row 0 should have blank DELTA, got: %q", row0)
			}

			row1 := ingest.StripControl(lines[2])
			if !strings.Contains(row1, "25ms") || !strings.Contains(row1, "#tr-7") || !strings.Contains(row1, "WRN") {
				t.Errorf("unexpected row 1: %q", row1)
			}

			// Row 2 is selected (follow mode defaults to last row) -> has "> " prefix, 600ms delta, [trunc].
			row2 := ingest.StripControl(lines[3])
			if !strings.HasPrefix(row2, "> ") {
				t.Errorf("selected row 2 missing '> ' marker: %q", row2)
			}
			if !strings.Contains(row2, "600ms") || !strings.Contains(row2, "ERR") || !strings.Contains(row2, "[trunc]") {
				t.Errorf("unexpected row 2: %q", row2)
			}

			// Deterministic rendering: repeated View() returns identical string.
			if again := m.View(); again != out {
				t.Fatal("View() is not deterministic")
			}
		})
	}
}

func TestTableDeltaPreciseSemantics(t *testing.T) {
	base := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	// Window starts at logical index 5 with prevTime = base (index 4).
	// Row 5 (t = base + 30ms): DELTA = 30ms (from prevTime!).
	// Row 6 (no time): DELTA = blank.
	// Row 7 (t = base + 200ms): previous displayed row 6 has no time -> DELTA = blank.
	// Row 8 (t = base + 350ms): previous displayed row 7 has time -> DELTA = 150ms.
	// Row 9 (t = base + 340ms): negative clock skew -> DELTA = -10ms.
	rows := []store.StoredEntry{
		{Seq: 6, Entry: parser.Entry{Time: base.Add(30 * time.Millisecond), HasTime: true, Message: "r5"}},
		{Seq: 7, Entry: parser.Entry{HasTime: false, Message: "r6-notime"}},
		{Seq: 8, Entry: parser.Entry{Time: base.Add(200 * time.Millisecond), HasTime: true, Message: "r7"}},
		{Seq: 9, Entry: parser.Entry{Time: base.Add(350 * time.Millisecond), HasTime: true, Message: "r8"}},
		{Seq: 10, Entry: parser.Entry{Time: base.Add(340 * time.Millisecond), HasTime: true, Message: "r9-skew"}},
	}

	m := New(true)
	m.SetLocation(time.UTC)
	m.SetSize(90, 6) // 1 header + 5 body rows
	m.SetWindow(10, 1, 5, rows, base, true)

	lines := strings.Split(m.View(), "\n")
	if len(lines) != 6 {
		t.Fatalf("len(lines) = %d, want 6", len(lines))
	}

	cols := computeColumns(90)
	deltaColStart := markerWidth + cols.timeW + 1 + cols.svcW + 1 + cols.lvlW + 1 + cols.traceW + 1
	deltaSlice := func(line string) string {
		plain := ingest.StripControl(line)
		runes := []rune(plain)
		return strings.TrimSpace(string(runes[deltaColStart : deltaColStart+cols.deltaW]))
	}

	wantDeltas := []string{"30ms", "", "", "150ms", "-10ms"}
	for i, want := range wantDeltas {
		got := deltaSlice(lines[i+1])
		if got != want {
			t.Errorf("row %d delta = %q, want %q (line=%q)", i, got, want, ingest.StripControl(lines[i+1]))
		}
	}

	// Verify threshold styling buckets.
	if m.deltaStyle(-5*time.Millisecond).GetForeground() != m.styles.DeltaNeg.GetForeground() {
		t.Error("negative delta should use DeltaNeg style")
	}
	if m.deltaStyle(49*time.Millisecond).GetForeground() != m.styles.DeltaFast.GetForeground() {
		t.Error("<50ms delta should use DeltaFast style")
	}
	if m.deltaStyle(50*time.Millisecond).GetForeground() != m.styles.DeltaMedium.GetForeground() {
		t.Error("50ms delta should use DeltaMedium style")
	}
	if m.deltaStyle(500*time.Millisecond).GetForeground() != m.styles.DeltaMedium.GetForeground() {
		t.Error("500ms delta should use DeltaMedium style")
	}
	if m.deltaStyle(501*time.Millisecond).GetForeground() != m.styles.DeltaSlow.GetForeground() {
		t.Error(">500ms delta should use DeltaSlow style")
	}
}

func TestFormatEntryMessageRawFirstLineFallbackAndSanitization(t *testing.T) {
	// Empty Message falls back to first line of Raw only, sanitized.
	e := parser.Entry{
		Message: "",
		Raw:     "\x1b[31m{\"ok\":true}\x1b]0;evil-title\x07\x1b[0m\r\nsecond line\nthird line",
	}
	got := formatEntryMessage(e)
	if got != `{"ok":true}` {
		t.Fatalf("formatEntryMessage fallback = %q, want %q", got, `{"ok":true}`)
	}
	if strings.Contains(got, "second") || strings.Contains(got, "\x1b") || strings.Contains(got, "\x07") {
		t.Fatalf("fallback leaked second line or control chars: %q", got)
	}

	// Non-empty Message replaces newlines/tabs and strips controls.
	e2 := parser.Entry{
		Message:   "hello\t\x1b[31mworld\x1b[0m\nnext",
		Truncated: true,
	}
	got2 := formatEntryMessage(e2)
	if got2 != "hello world next [trunc]" {
		t.Fatalf("formatEntryMessage sanitized = %q, want %q", got2, "hello world next [trunc]")
	}
}

func TestFormatTraceIDAndFormatDelta(t *testing.T) {
	if got := formatTraceID("a94f1234567890abcdef1234567890c2", 8); got != "#a94f…c2" {
		t.Errorf("formatTraceID(32-char, 8) = %q, want #a94f…c2", got)
	}
	if got := formatTraceID("tr-1", 8); got != "#tr-1" {
		t.Errorf("formatTraceID(short, 8) = %q, want #tr-1", got)
	}
	if got := formatTraceID("", 8); got != "" {
		t.Errorf("formatTraceID(empty) = %q, want empty", got)
	}

	deltaCases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0ms"},
		{500 * time.Nanosecond, "<1us"},
		{450 * time.Microsecond, "450us"},
		{1200 * time.Microsecond, "1.2ms"},
		{5 * time.Millisecond, "5ms"},
		{42 * time.Millisecond, "42ms"},
		{999 * time.Millisecond, "999ms"},
		{1250 * time.Millisecond, "1.3s"},
		{2*time.Minute + 5*time.Second, "2m05s"},
		{3*time.Hour + 7*time.Minute, "3h07m"},
		{-15 * time.Millisecond, "-15ms"},
	}
	for _, tc := range deltaCases {
		if got := formatDelta(tc.d); got != tc.want {
			t.Errorf("formatDelta(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

func TestTableVirtualization100kRowsAndEvictionAnchor(t *testing.T) {
	m := New(true)
	m.SetSize(80, 21) // 1 header + 20 body rows

	// 100,000 total rows in follow mode -> FetchBounds requests only [99979, 100000)
	// (20 visible rows + 1 preceding row for DELTA).
	fetchStart, winStart, end := m.FetchBounds(100_000, 1)
	if fetchStart != 99_979 || winStart != 99_980 || end != 100_000 {
		t.Fatalf("FetchBounds(100k) = (%d, %d, %d), want (99979, 99980, 100000)", fetchStart, winStart, end)
	}

	fetched := make([]store.StoredEntry, end-fetchStart)
	for i := range fetched {
		seq := uint64(fetchStart + i + 1)
		fetched[i] = store.StoredEntry{
			Seq:   seq,
			Entry: parser.Entry{Message: fmt.Sprintf("msg-%d", seq)},
		}
	}
	m.ApplySnapshot(100_000, 1, fetchStart, winStart, fetched)

	if m.VisibleCount() != 20 {
		t.Fatalf("VisibleCount = %d, want 20 (virtualized)", m.VisibleCount())
	}
	if m.Cursor() != 99_999 || m.Offset() != 99_980 || m.SelectedSeq() != 100_000 {
		t.Fatalf("state = cursor:%d offset:%d seq:%d, want 99999/99980/100000",
			m.Cursor(), m.Offset(), m.SelectedSeq())
	}

	// Switch off follow mode and simulate 500 evictions from the ring buffer
	// (oldestSeq advances from 1 to 501, totalRows stays 100,000).
	// Cursor and offset must shift cleanly so SelectedSeq remains 100,000 at
	// the exact same visual row without jumping.
	m.SetFollow(false)
	fetchStart2, winStart2, end2 := m.FetchBounds(100_000, 501)
	if winStart2 != 99_480 || end2 != 99_500 || fetchStart2 != 99_479 {
		t.Fatalf("anchored FetchBounds = (%d, %d, %d), want (99479, 99480, 99500)", fetchStart2, winStart2, end2)
	}

	// Simulate eviction past SelectedSeq (oldestSeq = 150,000 > SelectedSeq 100,000):
	// clamps cleanly to index 0.
	fetchStart3, winStart3, end3 := m.FetchBounds(100_000, 150_000)
	if fetchStart3 != 0 || winStart3 != 0 || end3 != 20 {
		t.Fatalf("evicted-past FetchBounds = (%d, %d, %d), want (0, 0, 20)", fetchStart3, winStart3, end3)
	}
}

func TestTableNarrowAndZeroSizesSafe(t *testing.T) {
	rows := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{Service: "日本語サービス", Message: "こんにちは世界 🚀 hello"}},
	}

	for _, sz := range [][2]int{{0, 0}, {1, 1}, {3, 2}, {10, 3}, {25, 4}, {45, 5}, {60, 6}} {
		m := New(false)
		m.SetSize(sz[0], sz[1])
		m.SetWindow(1, 1, 0, rows, time.Time{}, false)
		out := m.View()
		if sz[0] > 0 && sz[1] > 0 {
			lines := strings.Split(out, "\n")
			if len(lines) != sz[1] {
				t.Errorf("size %dx%d: got %d lines, want %d", sz[0], sz[1], len(lines), sz[1])
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w > sz[0] {
					t.Errorf("size %dx%d line %d width %d > %d", sz[0], sz[1], i, w, sz[0])
				}
			}
		}
	}
}

func TestTableServiceColorDeterministicAndLightDarkSwitch(t *testing.T) {
	m := New(true)
	c1 := m.styles.ServiceStyle("payments").GetForeground()
	c2 := m.styles.ServiceStyle("payments").GetForeground()
	if c1 != c2 {
		t.Fatal("ServiceStyle is not deterministic")
	}

	m.SetDark(false)
	if m.isDark {
		t.Fatal("SetDark(false) did not update isDark")
	}
	if m.styles.SelectedBG == DefaultStyles(true).SelectedBG {
		t.Error("expected light mode SelectedBG to differ from dark mode")
	}
}

func TestTableZebraStripeFixedByScreenRowAcrossUpdates(t *testing.T) {
	base := time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)
	entryAt := func(seq uint64) store.StoredEntry {
		return store.StoredEntry{
			Seq: seq,
			Entry: parser.Entry{
				Time:    base.Add(time.Duration(seq) * 10 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "api",
				Message: fmt.Sprintf("msg-%d", seq),
			},
		}
	}

	const (
		wantNormalBG   = "48;2;32;31;38"   // #201F26 bgBase
		wantZebraBG    = "48;2;45;44;54"   // #2D2C36 bgLeastVisible
		wantSelectedBG = "48;2;107;80;255" // #6B50FF primary
	)

	m := New(true)
	m.SetLocation(time.UTC)
	m.SetSize(80, 5) // 1 header + 4 body rows

	// Frame 1: live seqs [1, 2, 3, 4], cursor on last row (i=3, Seq 4).
	// Screen row i=0 (lines[1], Seq 1) -> normal (BgBase).
	// Screen row i=1 (lines[2], Seq 2) -> zebra (BgLeastVisible).
	// Screen row i=2 (lines[3], Seq 3) -> normal (BgBase).
	// Screen row i=3 (lines[4], Seq 4) -> selected (Primary).
	m.SetWindow(4, 1, 0, []store.StoredEntry{entryAt(1), entryAt(2), entryAt(3), entryAt(4)}, time.Time{}, false)
	frame1 := strings.Split(m.View(), "\n")
	if !strings.Contains(frame1[1], wantNormalBG) || strings.Contains(frame1[1], wantZebraBG) {
		t.Fatalf("frame1 screen row 0 should use bgBase: %q", frame1[1])
	}
	if !strings.Contains(frame1[2], wantZebraBG) || strings.Contains(frame1[2], wantNormalBG) {
		t.Fatalf("frame1 screen row 1 should use bgLeastVisible: %q", frame1[2])
	}
	if !strings.Contains(frame1[3], wantNormalBG) || strings.Contains(frame1[3], wantZebraBG) {
		t.Fatalf("frame1 screen row 2 should use bgBase: %q", frame1[3])
	}
	if !strings.Contains(frame1[4], wantSelectedBG) {
		t.Fatalf("frame1 screen row 3 (selected) should use Primary: %q", frame1[4])
	}

	// Frame 2: evict Seq 1 and append Seq 5 -> live seqs [2, 3, 4, 5], cursor on i=3 (Seq 5).
	// Every screen row now displays a different entry parity, yet fixed screen
	// rows keep their exact same stripe (no strobing while scrolling!).
	m.SetWindow(4, 2, 0, []store.StoredEntry{entryAt(2), entryAt(3), entryAt(4), entryAt(5)}, time.Time{}, false)
	frame2 := strings.Split(m.View(), "\n")
	if !strings.Contains(frame2[1], wantNormalBG) || strings.Contains(frame2[1], wantZebraBG) {
		t.Fatalf("frame2 screen row 0 changed stripe after scroll/eviction: %q", frame2[1])
	}
	if !strings.Contains(frame2[2], wantZebraBG) || strings.Contains(frame2[2], wantNormalBG) {
		t.Fatalf("frame2 screen row 1 changed stripe after scroll/eviction: %q", frame2[2])
	}
	if !strings.Contains(frame2[3], wantNormalBG) || strings.Contains(frame2[3], wantZebraBG) {
		t.Fatalf("frame2 screen row 2 changed stripe after scroll/eviction: %q", frame2[3])
	}
	if !strings.Contains(frame2[4], wantSelectedBG) {
		t.Fatalf("frame2 screen row 3 (selected) should use Primary: %q", frame2[4])
	}

	// Frame 3: move selection up onto zebra screen row i=1 (Seq 3) -> selected
	// overrides zebra on row 1, while row 3 (previously selected) reveals zebra!
	m.MoveUp(2)
	frame3 := strings.Split(m.View(), "\n")
	if !strings.Contains(frame3[1], wantNormalBG) {
		t.Fatalf("frame3 screen row 0 should keep bgBase: %q", frame3[1])
	}
	if !strings.Contains(frame3[2], wantSelectedBG) || strings.Contains(frame3[2], wantZebraBG) {
		t.Fatalf("frame3 screen row 1 (selected) should override zebra with Primary: %q", frame3[2])
	}
	if !strings.Contains(frame3[3], wantNormalBG) {
		t.Fatalf("frame3 screen row 2 should keep bgBase: %q", frame3[3])
	}
	if !strings.Contains(frame3[4], wantZebraBG) {
		t.Fatalf("frame3 screen row 3 (unselected odd row) should use zebra bgLeastVisible: %q", frame3[4])
	}
}

func makeSequentialRows(startSeq uint64, count int) []store.StoredEntry {
	base := time.Date(2026, 12, 23, 16, 0, 0, 0, time.UTC)
	rows := make([]store.StoredEntry, count)
	for i := range rows {
		seq := startSeq + uint64(i)
		rows[i] = store.StoredEntry{
			Seq: seq,
			Entry: parser.Entry{
				Time:    base.Add(time.Duration(seq) * 10 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "api",
				Message: fmt.Sprintf("msg-%d", seq),
			},
		}
	}
	return rows
}

func applyVirtualWindow(m *Model, all []store.StoredEntry) {
	if len(all) == 0 {
		m.ApplySnapshot(0, 0, 0, 0, nil)
		return
	}
	oldestSeq := all[0].Seq
	fetchStart, winStart, end := m.FetchBounds(len(all), oldestSeq)
	m.ApplySnapshot(len(all), oldestSeq, fetchStart, winStart, all[fetchStart:end])
}

func TestTableNavigationFollowTransitions(t *testing.T) {
	all := makeSequentialRows(1, 50)
	m := New(true)
	m.SetSize(80, 11) // 1 header + 10 body rows
	applyVirtualWindow(&m, all)

	if !m.Follow() || m.Cursor() != 49 || m.Offset() != 40 || m.SelectedSeq() != 50 {
		t.Fatalf("initial state: follow=%v cursor=%d offset=%d seq=%d", m.Follow(), m.Cursor(), m.Offset(), m.SelectedSeq())
	}

	// MoveUp disables follow.
	if !m.MoveUp(1) {
		t.Fatal("MoveUp(1) should report change")
	}
	if m.Follow() || m.Cursor() != 48 || m.SelectedSeq() != 49 {
		t.Fatalf("after MoveUp(1): follow=%v cursor=%d seq=%d", m.Follow(), m.Cursor(), m.SelectedSeq())
	}

	// MoveDown to non-final row keeps follow disabled; reaching last row re-enables follow.
	if !m.MoveUp(1) {
		t.Fatal("second MoveUp(1) should report change")
	}
	if !m.MoveDown(1) || m.Follow() || m.Cursor() != 48 {
		t.Fatalf("MoveDown to 48: follow=%v cursor=%d, want false/48", m.Follow(), m.Cursor())
	}
	if !m.MoveDown(1) || !m.Follow() || m.Cursor() != 49 {
		t.Fatalf("MoveDown to last row: follow=%v cursor=%d, want true/49", m.Follow(), m.Cursor())
	}

	// HalfPageUp disables follow (step = 5); HalfPageDown onto last row re-enables follow.
	if !m.HalfPageUp() || m.Follow() || m.Cursor() != 44 || m.Offset() != 35 {
		t.Fatalf("HalfPageUp: follow=%v cursor=%d offset=%d, want false/44/35", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if !m.HalfPageDown() || !m.Follow() || m.Cursor() != 49 || m.Offset() != 40 {
		t.Fatalf("HalfPageDown to bottom: follow=%v cursor=%d offset=%d, want true/49/40", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)

	// PageUp disables follow (step = 10); PageDown to non-bottom stays unfollowed; next PageDown re-enables follow.
	if !m.PageUp() || m.Follow() || m.Cursor() != 39 || m.Offset() != 30 {
		t.Fatalf("PageUp #1: follow=%v cursor=%d offset=%d, want false/39/30", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if !m.PageUp() || m.Follow() || m.Cursor() != 29 || m.Offset() != 20 {
		t.Fatalf("PageUp #2: follow=%v cursor=%d offset=%d, want false/29/20", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if !m.PageDown() || m.Follow() || m.Cursor() != 39 || m.Offset() != 30 {
		t.Fatalf("PageDown #1: follow=%v cursor=%d offset=%d, want false/39/30", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if !m.PageDown() || !m.Follow() || m.Cursor() != 49 || m.Offset() != 40 {
		t.Fatalf("PageDown #2 to bottom: follow=%v cursor=%d offset=%d, want true/49/40", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)

	// ScrollUp disables follow; ScrollDown mid-list stays unfollowed; ScrollDown onto bottom re-enables follow.
	if !m.ScrollUp(DefaultWheelLines) || m.Follow() || m.Cursor() != 46 || m.Offset() != 37 {
		t.Fatalf("ScrollUp(3): follow=%v cursor=%d offset=%d, want false/46/37", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if !m.ScrollDown(1) || m.Follow() || m.Cursor() != 47 {
		t.Fatalf("ScrollDown(1): follow=%v cursor=%d, want false/47", m.Follow(), m.Cursor())
	}
	applyVirtualWindow(&m, all)
	if !m.ScrollDown(DefaultWheelLines) || !m.Follow() || m.Cursor() != 49 || m.Offset() != 40 {
		t.Fatalf("ScrollDown(3) to bottom: follow=%v cursor=%d offset=%d, want true/49/40", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)

	// GotoTop disables follow; GotoBottom jumps to bottom and re-enables follow.
	if !m.GotoTop() || m.Follow() || m.Cursor() != 0 || m.Offset() != 0 {
		t.Fatalf("GotoTop: follow=%v cursor=%d offset=%d, want false/0/0", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if m.SelectedSeq() != 1 {
		t.Fatalf("SelectedSeq at top = %d, want 1", m.SelectedSeq())
	}
	if !m.GotoBottom() || !m.Follow() || m.Cursor() != 49 || m.Offset() != 40 {
		t.Fatalf("GotoBottom: follow=%v cursor=%d offset=%d, want true/49/40", m.Follow(), m.Cursor(), m.Offset())
	}
	applyVirtualWindow(&m, all)
	if m.SelectedSeq() != 50 {
		t.Fatalf("SelectedSeq at bottom = %d, want 50", m.SelectedSeq())
	}

	// ClickRow disables follow even when clicking the bottom row.
	if !m.ClickRow(10) || m.Follow() || m.Cursor() != 49 || m.SelectedSeq() != 50 {
		t.Fatalf("ClickRow(last): follow=%v cursor=%d seq=%d, want false/49/50", m.Follow(), m.Cursor(), m.SelectedSeq())
	}
}

func TestTableNavigationBoundsAndEmptySafe(t *testing.T) {
	// Empty table: all moves are safe no-ops.
	empty := New(true)
	empty.SetSize(80, 10)
	if empty.MoveUp(1) || empty.MoveDown(1) || empty.HalfPageUp() || empty.HalfPageDown() ||
		empty.PageUp() || empty.PageDown() || empty.ScrollUp(3) || empty.ScrollDown(3) ||
		empty.GotoTop() || empty.ClickRow(1) {
		t.Fatal("expected all navigation calls on empty table to return false")
	}
	if empty.Cursor() != 0 || empty.Offset() != 0 {
		t.Fatalf("empty table mutated cursor=%d offset=%d", empty.Cursor(), empty.Offset())
	}

	// Single-row table: MoveUp disables follow while clamping cursor at 0.
	one := New(true)
	one.SetSize(80, 10)
	applyVirtualWindow(&one, makeSequentialRows(10, 1))
	if !one.Follow() || one.Cursor() != 0 {
		t.Fatalf("single-row initial: follow=%v cursor=%d", one.Follow(), one.Cursor())
	}
	if !one.MoveUp(1) || one.Follow() || one.Cursor() != 0 || one.SelectedSeq() != 10 {
		t.Fatalf("single-row MoveUp: follow=%v cursor=%d seq=%d", one.Follow(), one.Cursor(), one.SelectedSeq())
	}
	if one.MoveUp(1) {
		t.Fatal("second MoveUp on single-row table should return false")
	}
	if !one.MoveDown(1) || !one.Follow() || one.Cursor() != 0 {
		t.Fatalf("single-row MoveDown: follow=%v cursor=%d", one.Follow(), one.Cursor())
	}

	// Non-positive steps are no-ops.
	if one.MoveUp(0) || one.MoveUp(-2) || one.MoveDown(0) || one.MoveDown(-1) ||
		one.ScrollUp(0) || one.ScrollUp(-3) || one.ScrollDown(0) || one.ScrollDown(-3) {
		t.Fatal("non-positive step counts must be no-ops")
	}

	// Tiny viewport (BodyHeight == 0) remains safe and clamped.
	tiny := New(true)
	tiny.SetSize(80, 1) // header only, BodyHeight == 0
	applyVirtualWindow(&tiny, makeSequentialRows(1, 5))
	if !tiny.MoveUp(1) || tiny.Cursor() != 3 || tiny.Follow() {
		t.Fatalf("tiny MoveUp: cursor=%d follow=%v", tiny.Cursor(), tiny.Follow())
	}
	if !tiny.HalfPageUp() || tiny.Cursor() != 2 {
		t.Fatalf("tiny HalfPageUp: cursor=%d, want 2", tiny.Cursor())
	}
	if !tiny.GotoTop() || tiny.Cursor() != 0 {
		t.Fatalf("tiny GotoTop: cursor=%d, want 0", tiny.Cursor())
	}
	if !tiny.GotoBottom() || tiny.Cursor() != 4 || !tiny.Follow() {
		t.Fatalf("tiny GotoBottom: cursor=%d follow=%v", tiny.Cursor(), tiny.Follow())
	}
}

func TestTableClickRowMapping(t *testing.T) {
	// Table has height 8 (1 header + 7 body rows) but only 3 live entries -> 4 blank padding lines.
	short := New(true)
	short.SetSize(80, 8)
	applyVirtualWindow(&short, makeSequentialRows(101, 3))

	// Header (relY == 0), negative, padding (relY == 4..7), and out-of-bounds (relY >= 8) must be ignored.
	for _, badY := range []int{-5, -1, 0, 4, 5, 7, 8, 50} {
		if short.ClickRow(badY) {
			t.Errorf("ClickRow(%d) returned true, want false", badY)
		}
		if !short.Follow() || short.Cursor() != 2 || short.SelectedSeq() != 103 {
			t.Fatalf("ClickRow(%d) mutated state: follow=%v cursor=%d seq=%d",
				badY, short.Follow(), short.Cursor(), short.SelectedSeq())
		}
	}

	// Valid body rows: relY=1 -> idx 0 (Seq 101), relY=2 -> idx 1 (Seq 102), relY=3 -> idx 2 (Seq 103).
	if !short.ClickRow(1) || short.Cursor() != 0 || short.SelectedSeq() != 101 || short.Follow() {
		t.Fatalf("ClickRow(1): cursor=%d seq=%d follow=%v, want 0/101/false",
			short.Cursor(), short.SelectedSeq(), short.Follow())
	}
	// Clicking the already-selected row with follow=false returns false (no state change).
	if short.ClickRow(1) {
		t.Error("clicking already-selected unfollowed row should return false")
	}
	if !short.ClickRow(2) || short.Cursor() != 1 || short.SelectedSeq() != 102 || short.Follow() {
		t.Fatalf("ClickRow(2): cursor=%d seq=%d follow=%v, want 1/102/false",
			short.Cursor(), short.SelectedSeq(), short.Follow())
	}
	if !short.ClickRow(3) || short.Cursor() != 2 || short.SelectedSeq() != 103 || short.Follow() {
		t.Fatalf("ClickRow(3): cursor=%d seq=%d follow=%v, want 2/103/false",
			short.Cursor(), short.SelectedSeq(), short.Follow())
	}
}

func TestTableNavigationSelectedSeqAcrossWindowJumpAndEviction(t *testing.T) {
	all := makeSequentialRows(1, 100)
	m := New(true)
	m.SetSize(80, 11) // 1 header + 10 body rows
	applyVirtualWindow(&m, all)

	// Starting at cursor=99 (Seq 100), PageUp jumps 10 rows outside cached [90..100) to cursor=89 (Seq 90).
	if !m.PageUp() {
		t.Fatal("PageUp should move cursor")
	}
	if m.Cursor() != 89 || m.SelectedSeq() != 90 || m.Follow() {
		t.Fatalf("after PageUp: cursor=%d seq=%d follow=%v, want 89/90/false", m.Cursor(), m.SelectedSeq(), m.Follow())
	}

	// Simulate 15 evictions (Seq 1..15 evicted, Seq 101..115 appended) BEFORE ApplySnapshot runs.
	// FetchBounds must anchor onto Seq 90 -> new logical index 90 - 16 = 74.
	evicted := makeSequentialRows(16, 100)
	applyVirtualWindow(&m, evicted)
	if m.Cursor() != 74 || m.SelectedSeq() != 90 {
		t.Fatalf("after eviction sync: cursor=%d seq=%d, want 74/90", m.Cursor(), m.SelectedSeq())
	}
	sel, ok := m.SelectedEntry()
	if !ok || sel.Seq != 90 || sel.Entry.Message != "msg-90" {
		t.Fatalf("SelectedEntry = %+v (ok=%v), want Seq 90 / msg-90", sel, ok)
	}
}

func TestTableSelectedRowBackgroundDiffersFromZebraAndNormalInBothThemes(t *testing.T) {
	cases := []struct {
		name           string
		isDark         bool
		wantNormalBG   string // 24-bit SGR background sequence parameter "48;2;R;G;B"
		wantZebraBG    string
		wantSelectedBG string
		wantSelectedFG string // 24-bit SGR foreground sequence parameter "38;2;R;G;B"
	}{
		{
			name:           "dark-tracepipe-conduit",
			isDark:         true,
			wantNormalBG:   "48;2;32;31;38",    // #201F26 bgBase
			wantZebraBG:    "48;2;45;44;54",    // #2D2C36 bgLeastVisible
			wantSelectedBG: "48;2;107;80;255",  // #6B50FF primary
			wantSelectedFG: "38;2;255;250;241", // #FFFAF1 onPrimary
		},
		{
			name:           "light-rose-pine-dawn",
			isDark:         false,
			wantNormalBG:   "48;2;250;244;237", // #FAF4ED bgBase
			wantZebraBG:    "48;2;242;233;225", // #F2E9E1 bgLeastVisible
			wantSelectedBG: "48;2;144;122;169", // #907AA9 primary
			wantSelectedFG: "38;2;22;18;25",    // #161219 onPrimary
		},
	}

	base := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{Seq: 2, Entry: parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "row"}},
		{Seq: 3, Entry: parser.Entry{Time: base.Add(10 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "row"}},
		{Seq: 4, Entry: parser.Entry{Time: base.Add(20 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "api", Message: "row"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := New(tc.isDark)
			m.SetLocation(time.UTC)
			m.SetSize(80, 4) // 1 header + 3 body rows
			// Follow mode selects the last row (index 2, Seq 4).
			// Index 0 (Seq 2) = normal (even, unselected).
			// Index 1 (Seq 3) = zebra (odd, unselected).
			// Index 2 (Seq 4) = selected.
			m.SetWindow(len(rows), 2, 0, rows, base.Add(-10*time.Millisecond), true)

			if m.styles.SelectedBG == m.styles.ZebraBG || m.styles.SelectedBG == m.styles.NormalBG || m.styles.ZebraBG == m.styles.NormalBG {
				t.Fatalf("NormalBG (%v), ZebraBG (%v), and SelectedBG (%v) must all be distinct",
					m.styles.NormalBG, m.styles.ZebraBG, m.styles.SelectedBG)
			}

			lines := strings.Split(m.View(), "\n")
			if len(lines) != 4 {
				t.Fatalf("len(lines) = %d, want 4", len(lines))
			}

			headerLine := lines[0]
			normalLine := lines[1]
			zebraLine := lines[2]
			selectedLine := lines[3]

			// Marker check (never rely on color alone).
			if !strings.HasPrefix(ingest.StripControl(selectedLine), "> ") {
				t.Errorf("selected row missing '> ' marker: %q", ingest.StripControl(selectedLine))
			}
			if !strings.HasPrefix(ingest.StripControl(normalLine), "  ") {
				t.Errorf("normal row should not have '> ' marker: %q", ingest.StripControl(normalLine))
			}
			if !strings.HasPrefix(ingest.StripControl(zebraLine), "  ") {
				t.Errorf("zebra row should not have '> ' marker: %q", ingest.StripControl(zebraLine))
			}

			// Header uses bgLeastVisible.
			if !strings.Contains(headerLine, tc.wantZebraBG) {
				t.Errorf("header missing expected bgLeastVisible %q: %q", tc.wantZebraBG, headerLine)
			}

			// Rendered background/foreground checks:
			// selected has primary BG + onPrimary FG, zebra has bgLeastVisible, normal has bgBase.
			if !strings.Contains(selectedLine, tc.wantSelectedBG) {
				t.Errorf("selected row missing expected background %q: %q", tc.wantSelectedBG, selectedLine)
			}
			if !strings.Contains(selectedLine, tc.wantSelectedFG) {
				t.Errorf("selected row missing expected onPrimary foreground %q: %q", tc.wantSelectedFG, selectedLine)
			}
			if strings.Contains(selectedLine, tc.wantZebraBG) || strings.Contains(selectedLine, tc.wantNormalBG) {
				t.Errorf("selected row unexpectedly contains zebra or normal background: %q", selectedLine)
			}
			if !strings.Contains(zebraLine, tc.wantZebraBG) {
				t.Errorf("zebra row missing expected background %q: %q", tc.wantZebraBG, zebraLine)
			}
			if strings.Contains(zebraLine, tc.wantSelectedBG) || strings.Contains(zebraLine, tc.wantNormalBG) {
				t.Errorf("zebra row unexpectedly contains selected or normal background: %q", zebraLine)
			}
			if !strings.Contains(normalLine, tc.wantNormalBG) {
				t.Errorf("normal row missing expected bgBase background %q: %q", tc.wantNormalBG, normalLine)
			}
			if strings.Contains(normalLine, tc.wantSelectedBG) || strings.Contains(normalLine, tc.wantZebraBG) {
				t.Errorf("normal row unexpectedly contains selected or zebra background: %q", normalLine)
			}
		})
	}
}

func TestTableOptInFilteredAnchoringEvictionsClicksAndUnfilteredRegression(t *testing.T) {
	base := time.Date(2026, 12, 23, 19, 0, 0, 0, time.UTC)

	// Build a sparse non-contiguous filtered dataset: Seq = 10, 20, 30, ..., 200 (20 rows).
	makeSparse := func(seqs []uint64) []store.StoredEntry {
		out := make([]store.StoredEntry, len(seqs))
		for i, seq := range seqs {
			out[i] = store.StoredEntry{
				Seq: seq,
				Entry: parser.Entry{
					Time:    base.Add(time.Duration(seq) * time.Millisecond),
					HasTime: true,
					Level:   parser.LevelError,
					Service: "api",
					Message: fmt.Sprintf("err-%d", seq),
				},
			}
		}
		return out
	}

	syncFiltered := func(m *Model, dataset []store.StoredEntry) {
		anchorIdx := -1
		if !m.Follow() && m.SelectedSeq() != 0 && len(dataset) > 0 {
			// Binary search for m.SelectedSeq() in sorted non-contiguous dataset.
			lo, hi := 0, len(dataset)
			for lo < hi {
				mid := lo + (hi-lo)/2
				if dataset[mid].Seq < m.SelectedSeq() {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			if lo >= len(dataset) {
				lo = len(dataset) - 1
			}
			anchorIdx = lo
		}
		fetchStart, windowStart, end := m.FetchFilteredBounds(len(dataset), anchorIdx)
		var fetched []store.StoredEntry
		if fetchStart < end {
			fetched = dataset[fetchStart:end]
		}
		m.ApplyFilteredSnapshot(len(dataset), anchorIdx, fetchStart, windowStart, fetched)
	}

	var seqs []uint64
	for i := 1; i <= 20; i++ {
		seqs = append(seqs, uint64(i*10))
	}
	dataset := makeSparse(seqs)

	m := New(true)
	m.SetLocation(time.UTC)
	m.SetSize(80, 6) // 1 header + 5 body rows
	syncFiltered(&m, dataset)

	if !m.Follow() || m.Cursor() != 19 || m.SelectedSeq() != 200 {
		t.Fatalf("initial filtered tail: follow=%v cursor=%d seq=%d, want true/19/200",
			m.Follow(), m.Cursor(), m.SelectedSeq())
	}

	// Click body row 1 (relY=2 -> logical index 16, Seq 170): disables follow and anchors Seq 170.
	if !m.ClickRow(2) {
		t.Fatal("ClickRow(2) returned false")
	}
	if m.Follow() || m.Cursor() != 16 || m.SelectedSeq() != 170 {
		t.Fatalf("after ClickRow(2): follow=%v cursor=%d seq=%d, want false/16/170",
			m.Follow(), m.Cursor(), m.SelectedSeq())
	}
	relVisual := m.Cursor() - m.Offset()

	// Evict first 4 filtered rows (Seq 10..40) and append 3 new matches (Seq 210..230):
	// Seq 170 must remain selected at the exact same relative visual row (new cursor = 12).
	seqs2 := append(append([]uint64(nil), seqs[4:]...), 210, 220, 230)
	dataset2 := makeSparse(seqs2)
	syncFiltered(&m, dataset2)
	if m.Follow() || m.SelectedSeq() != 170 || m.Cursor() != 12 {
		t.Fatalf("after eviction+append: follow=%v cursor=%d seq=%d, want false/12/170",
			m.Follow(), m.Cursor(), m.SelectedSeq())
	}
	if gotRel := m.Cursor() - m.Offset(); gotRel != relVisual {
		t.Fatalf("relative visual row shifted from %d to %d", relVisual, gotRel)
	}

	// Out-of-window PageUp must NOT synthesize a bogus contiguous Seq (like 170-5=165);
	// after syncFiltered it must resolve to the exact sparse Seq at index 7 (Seq 120).
	if !m.PageUp() {
		t.Fatal("PageUp returned false")
	}
	if m.SelectedSeq() != 0 {
		t.Fatalf("out-of-window PageUp in filtered mode synthesized SelectedSeq=%d, want 0 before sync", m.SelectedSeq())
	}
	syncFiltered(&m, dataset2)
	if m.Cursor() != 7 || m.SelectedSeq() != 120 {
		t.Fatalf("after filtered PageUp sync: cursor=%d seq=%d, want 7/120", m.Cursor(), m.SelectedSeq())
	}

	// Evict past SelectedSeq 120 (keep only Seq 150..230): clamps cleanly to index 0 (Seq 150).
	dataset3 := makeSparse([]uint64{150, 160, 170, 180, 190, 200, 210, 220, 230})
	syncFiltered(&m, dataset3)
	if m.Cursor() != 0 || m.SelectedSeq() != 150 || m.Offset() != 0 {
		t.Fatalf("after eviction past selection: cursor=%d offset=%d seq=%d, want 0/0/150",
			m.Cursor(), m.Offset(), m.SelectedSeq())
	}

	// Regression: returning to unfiltered contiguous mode via ApplySnapshot restores
	// exact contiguous SelectedSeq arithmetic across out-of-window navigation.
	contig := make([]store.StoredEntry, 30)
	for i := range contig {
		contig[i] = store.StoredEntry{
			Seq: uint64(101 + i),
			Entry: parser.Entry{
				Time:    base.Add(time.Duration(i) * time.Millisecond),
				HasTime: true,
				Message: fmt.Sprintf("c-%d", 101+i),
			},
		}
	}
	m.GotoBottom()
	fs, ws, end := m.FetchBounds(len(contig), contig[0].Seq)
	m.ApplySnapshot(len(contig), contig[0].Seq, fs, ws, contig[fs:end])
	if !m.Follow() || m.Cursor() != 29 || m.SelectedSeq() != 130 {
		t.Fatalf("unfiltered regression tail: follow=%v cursor=%d seq=%d, want true/29/130",
			m.Follow(), m.Cursor(), m.SelectedSeq())
	}
	// PageUp 2x (out of window) in contiguous mode computes exact Seq arithmetically (130 - 10 = 120).
	m.PageUp()
	m.PageUp()
	if m.SelectedSeq() != 120 {
		t.Fatalf("unfiltered contiguous PageUp SelectedSeq = %d, want 120", m.SelectedSeq())
	}
	fs, ws, end = m.FetchBounds(len(contig), contig[0].Seq)
	m.ApplySnapshot(len(contig), contig[0].Seq, fs, ws, contig[fs:end])
	if m.Cursor() != 19 || m.SelectedSeq() != 120 {
		t.Fatalf("unfiltered contiguous after sync: cursor=%d seq=%d, want 19/120", m.Cursor(), m.SelectedSeq())
	}
}

// assertValidGraphemePrefix verifies that truncated is either the full input
// (when it fits) or an exact prefix of complete clusters from clusters plus "…",
// proving no multi-rune grapheme cluster was split.
func assertValidGraphemePrefix(t *testing.T, name string, clusters []string, maxW int, got string) {
	t.Helper()
	full := strings.Join(clusters, "")
	if gotW := lipgloss.Width(got); gotW > maxW {
		t.Fatalf("%s (maxW=%d): width %d > %d (got=%q)", name, maxW, gotW, maxW, got)
	}
	if maxW <= 0 {
		if got != "" {
			t.Fatalf("%s (maxW=%d): got %q, want empty", name, maxW, got)
		}
		return
	}
	if lipgloss.Width(full) <= maxW {
		if got != full {
			t.Fatalf("%s (maxW=%d): full fits (w=%d), got %q, want %q", name, maxW, lipgloss.Width(full), got, full)
		}
		return
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("%s (maxW=%d): truncated output %q missing trailing ellipsis", name, maxW, got)
	}
	prefix := strings.TrimSuffix(got, "…")
	// Check prefix equals concat(clusters[:k]) for some valid cluster boundary k.
	var built strings.Builder
	matchedBoundary := prefix == ""
	for _, c := range clusters {
		built.WriteString(c)
		if built.String() == prefix {
			matchedBoundary = true
			break
		}
	}
	if !matchedBoundary {
		t.Fatalf("%s (maxW=%d): prefix %q split a grapheme cluster (clusters=%q, got=%q)",
			name, maxW, prefix, clusters, got)
	}
}

func TestTruncateWidthAndPadGraphemeClusters(t *testing.T) {
	cases := []struct {
		name     string
		clusters []string
	}{
		{
			name:     "zwj-family",
			clusters: []string{"👨\u200d👩\u200d👧\u200d👦", " ", "f", "a", "m", "i", "l", "y"},
		},
		{
			name:     "zwj-mixed-emojis",
			clusters: []string{"👩\u200d💻", "🏳\ufe0f\u200d🌈", "o", "k"},
		},
		{
			name:     "regional-indicator-flags",
			clusters: []string{"🇺🇸", "🇯🇵", "🇫🇷"},
		},
		{
			name:     "skin-tone-modifiers",
			clusters: []string{"👍🏽", "👋🏿", "👌🏻"},
		},
		{
			name:     "combining-diacritics",
			clusters: []string{"C", "a", "f", "e\u0301", " ", "n", "a\u0308\u0323", "i", "v", "e"},
		},
		{
			name:     "variation-selectors",
			clusters: []string{"⚠\ufe0f", "❤\ufe0f", "o", "k"},
		},
		{
			name:     "cjk-double-width",
			clusters: []string{"日", "本", "語", "ロ", "グ", "한", "글"},
		},
		{
			name:     "mixed-wide-and-ascii",
			clusters: []string{"a", "日", "👨\u200d👩\u200d👧\u200d👦", "🇺🇸", "👍🏽", "e\u0301", "z"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			full := strings.Join(tc.clusters, "")
			fullW := lipgloss.Width(full)
			for w := 0; w <= fullW+2; w++ {
				got := truncateWidth(full, w)
				assertValidGraphemePrefix(t, tc.name, tc.clusters, w, got)

				pr := padRight(full, w)
				if pw := lipgloss.Width(pr); pw != w {
					t.Errorf("%s padRight(%d): width = %d, want %d (got=%q)", tc.name, w, pw, w, pr)
				}
				pl := padLeft(full, w)
				if pw := lipgloss.Width(pl); pw != w {
					t.Errorf("%s padLeft(%d): width = %d, want %d (got=%q)", tc.name, w, pw, w, pl)
				}
			}
		})
	}

	// Explicit regression checks on exact boundary expectations:
	// ZWJ family (width 2): at maxW=2 (limit=1) cannot fit the width-2 cluster, emits "…";
	// at maxW=3 (limit=2) keeps the entire family cluster + "…".
	fam := "👨‍👩‍👧‍👦ok"
	if got := truncateWidth(fam, 2); got != "…" {
		t.Errorf("truncateWidth(family, 2) = %q, want %q", got, "…")
	}
	if got := truncateWidth(fam, 3); got != "👨‍👩‍👧‍👦…" {
		t.Errorf("truncateWidth(family, 3) = %q, want %q", got, "👨‍👩‍👧‍👦…")
	}

	// Flags (2 cells each, total width 6): maxW=4 (limit=3) must keep full 🇺🇸 + "…" (width 3), never a lone 🇺.
	flags := "🇺🇸🇯🇵🇫🇷"
	if got := truncateWidth(flags, 4); got != "🇺🇸…" {
		t.Errorf("truncateWidth(flags, 4) = %q, want %q", got, "🇺🇸…")
	}
	if got := padRight(flags, 4); lipgloss.Width(got) != 4 || got != "🇺🇸… " {
		t.Errorf("padRight(flags, 4) = %q (w=%d), want %q", got, lipgloss.Width(got), "🇺🇸… ")
	}

	// Skin tones (2 cells each): maxW=3 keeps full 👍🏽 + "…".
	if got := truncateWidth("👍🏽👋🏿", 3); got != "👍🏽…" {
		t.Errorf("truncateWidth(skin tones, 3) = %q, want %q", got, "👍🏽…")
	}

	// Combining mark: "Cafe\u0301!" (width 5); maxW=5 fits whole; maxW=4 (limit=3) -> "Caf…";
	// "e\u0301xy" (width 3); maxW=2 (limit=1) -> keeps e\u0301 intact + "…".
	if got := truncateWidth("Cafe\u0301!", 4); got != "Caf…" {
		t.Errorf("truncateWidth(Cafe+acute!, 4) = %q, want %q", got, "Caf…")
	}
	if got := truncateWidth("e\u0301xy", 2); got != "e\u0301…" {
		t.Errorf("truncateWidth(e+acute+xy, 2) = %q, want %q", got, "e\u0301…")
	}

	// CJK odd/even truncation.
	if got := truncateWidth("日本語", 5); got != "日本…" {
		t.Errorf("truncateWidth(日本語, 5) = %q, want %q", got, "日本…")
	}
	if got := truncateWidth("日本語", 4); got != "日…" {
		t.Errorf("truncateWidth(日本語, 4) = %q, want %q", got, "日…")
	}

	// Non-ASCII trace IDs never split grapheme clusters and fit strictly within width.
	wideTraceClusters := []string{"#", "👨\u200d👩\u200d👧\u200d👦", "🇺🇸", "👍🏽", "日", "本"}
	wideTraceRaw := strings.Join(wideTraceClusters[1:], "")
	for w := 1; w <= 12; w++ {
		got := formatTraceID(wideTraceRaw, w)
		assertValidGraphemePrefix(t, "wide-trace", wideTraceClusters, w, got)
	}
}

func TestTableViewWideCharactersExactRowWidth(t *testing.T) {
	base := time.Date(2026, 12, 23, 21, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				Time:    base,
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "日本語サービス",
				TraceID: "👨‍👩‍👧‍👦🇺🇸👍🏽",
				Message: "Family 👨‍👩‍👧‍👦 flag 🇺🇸🇯🇵 skin 👍🏽👋🏿 Cafe\u0301 ⚠️ 日本語ログ",
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				Time:    base.Add(42 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelError,
				Service: "🇺🇸-edge-👍🏽",
				TraceID: "a94f1234567890abcdef1234567890c2",
				Message: "한글テスト a\u0308\u0323 👩‍💻 🏳️‍🌈 done",
			},
		},
	}

	for _, sz := range [][2]int{{180, 50}, {80, 24}, {45, 10}, {25, 8}, {12, 6}, {5, 4}} {
		m := New(true)
		m.SetLocation(time.UTC)
		m.SetSize(sz[0], sz[1])
		m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)
		out := m.View()
		lines := strings.Split(out, "\n")
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d: rendered %d lines, want %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, l := range lines {
			if gotW := lipgloss.Width(l); gotW != sz[0] {
				t.Errorf("%dx%d line %d width = %d, want %d (plain=%q)",
					sz[0], sz[1], i, gotW, sz[0], ingest.StripControl(l))
			}
		}
	}
}

func TestTableNoColorEmitsZeroANSI(t *testing.T) {
	base := time.Date(2026, 12, 23, 22, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "abc123456789", Message: "ok"}},
		{Seq: 2, Entry: parser.Entry{Time: base.Add(600 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "db", TraceID: "abc123456789", Message: "boom", Truncated: true}},
	}

	m := NewWithTheme(theme.NoColor())
	m.SetLocation(time.UTC)
	m.SetSize(80, 6)
	m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

	out := m.View()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("NO_COLOR table View() emitted ANSI sequences: %q", out)
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 6 {
		t.Fatalf("len(lines) = %d, want 6", len(lines))
	}
	if !strings.HasPrefix(lines[2], "> ") {
		t.Errorf("NO_COLOR selected row missing '> ' marker: %q", lines[2])
	}
	if !strings.Contains(lines[2], "ERR") || !strings.Contains(lines[2], "600ms") {
		t.Errorf("NO_COLOR selected row missing content: %q", lines[2])
	}
}

func TestTableJumpToAndAnchorMarkerAlignment(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	entries := make([]store.StoredEntry, 30)
	for i := range entries {
		entries[i] = store.StoredEntry{
			Seq: uint64(i + 1),
			Entry: parser.Entry{
				Time:    base.Add(time.Duration(i) * 10 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "api",
				TraceID: "tr-1",
				Message: fmt.Sprintf("row-%02d", i+1),
			},
		}
	}

	// 1. JumpTo disables follow, centers off-screen targets, and preserves offset for on-screen targets.
	m := NewWithTheme(theme.NoColor())
	m.SetLocation(time.UTC)
	m.SetSize(80, 7) // header + 6 body rows
	m.SetWindow(len(entries), 1, 24, entries[24:30], entries[23].Entry.Time, true)
	if !m.Follow() || m.Cursor() != 29 || m.Offset() != 24 {
		t.Fatalf("initial follow state = (follow=%v cur=%d off=%d)", m.Follow(), m.Cursor(), m.Offset())
	}

	// Off-screen jump to row 10 (seq 11) centers at offset 10 - 6/2 = 7.
	if !m.JumpTo(10, 11) {
		t.Fatal("JumpTo(10, 11) should return true")
	}
	if m.Follow() || m.Cursor() != 10 || m.SelectedSeq() != 11 || m.Offset() != 7 {
		t.Fatalf("after off-screen JumpTo: follow=%v cur=%d seq=%d off=%d, want false/10/11/7",
			m.Follow(), m.Cursor(), m.SelectedSeq(), m.Offset())
	}

	// On-screen jump to row 12 (seq 13) keeps offset at 7.
	if !m.JumpTo(12, 13) {
		t.Fatal("JumpTo(12, 13) should return true")
	}
	if m.Follow() || m.Cursor() != 12 || m.SelectedSeq() != 13 || m.Offset() != 7 {
		t.Fatalf("after on-screen JumpTo: follow=%v cur=%d seq=%d off=%d, want false/12/13/7",
			m.Follow(), m.Cursor(), m.SelectedSeq(), m.Offset())
	}

	// 2. Anchor markers (>* selected anchor, *  unselected anchor, >  selected non-anchor, "  " normal)
	// preserve exact 2-cell alignment and column positions in both themed and NO_COLOR modes.
	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"no_color", theme.NoColor()},
		{"dark", theme.Default(true)},
		{"light", theme.Default(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tm := NewWithTheme(tc.th)
			tm.SetLocation(time.UTC)
			tm.SetSize(80, 6) // header + 5 body rows
			tm.SetAnchorSeq(3)
			tm.SetFollow(false)
			tm.RestorePosition(false, 3, 2, 0)
			tm.ApplyFilteredSnapshot(5, 2, 0, 0, entries[:5])

			// Case A: cursor on anchor (row 2 -> seq 3) renders ">*".
			outSelectedAnchor := tm.View()
			if tc.th.IsNoColor() && strings.Contains(outSelectedAnchor, "\x1b") {
				t.Fatalf("NO_COLOR emitted ANSI: %q", outSelectedAnchor)
			}
			linesA := strings.Split(outSelectedAnchor, "\n")
			if len(linesA) != 6 {
				t.Fatalf("len(linesA) = %d, want 6", len(linesA))
			}
			for i, l := range linesA {
				if w := lipgloss.Width(l); w != 80 {
					t.Errorf("line %d width = %d, want 80", i, w)
				}
			}
			plainA := make([]string, len(linesA))
			for i, l := range linesA {
				plainA[i] = ingest.StripControl(l)
			}
			if !strings.HasPrefix(plainA[1], "  10:00:00.000") {
				t.Errorf("normal row prefix mismatch: %q", plainA[1])
			}
			if !strings.HasPrefix(plainA[3], ">*10:00:00.020") {
				t.Errorf("selected anchor row prefix mismatch: %q", plainA[3])
			}

			// Case B: move cursor away from anchor (to row 3 -> seq 4):
			// row 2 (anchor) renders "* " and row 3 (selected) renders "> ", both keeping TIME at col 2!
			tm.MoveDown(1)
			tm.ApplyFilteredSnapshot(5, 3, 0, 0, entries[:5])
			outMoved := tm.View()
			if tc.th.IsNoColor() && strings.Contains(outMoved, "\x1b") {
				t.Fatalf("NO_COLOR after move emitted ANSI: %q", outMoved)
			}
			linesB := strings.Split(outMoved, "\n")
			for i, l := range linesB {
				if w := lipgloss.Width(l); w != 80 {
					t.Errorf("moved line %d width = %d, want 80", i, w)
				}
			}
			anchorLine := ingest.StripControl(linesB[3])
			selectedLine := ingest.StripControl(linesB[4])
			normalLine := ingest.StripControl(linesB[1])
			if !strings.HasPrefix(anchorLine, "* 10:00:00.020") {
				t.Errorf("unselected anchor row prefix mismatch: %q", anchorLine)
			}
			if !strings.HasPrefix(selectedLine, "> 10:00:00.030") {
				t.Errorf("selected non-anchor row prefix mismatch: %q", selectedLine)
			}
			// Verify column alignment: "api" starts at identical rune offset on all rows.
			colNormal := strings.Index(normalLine, "api")
			colAnchor := strings.Index(anchorLine, "api")
			colSelected := strings.Index(selectedLine, "api")
			if colNormal <= 0 || colNormal != colAnchor || colNormal != colSelected {
				t.Errorf("SVC column misaligned: normal=%d anchor=%d selected=%d", colNormal, colAnchor, colSelected)
			}
		})
	}
}

func TestTableServiceDeltaSelectionAndASCIIAcrossAllThemes(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "gateway", TraceID: "a94f1234567890abcdef1234567890c2", Message: "first request with a very long message that gets truncated on 80 cols"}},
		{Seq: 2, Entry: parser.Entry{Time: base.Add(20 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "auth", TraceID: "a94f1234567890abcdef1234567890c2", Message: "fast delta"}},
		{Seq: 3, Entry: parser.Entry{Time: base.Add(170 * time.Millisecond), HasTime: true, Level: parser.LevelWarn, Service: "orders", TraceID: "a94f1234567890abcdef1234567890c2", Message: "medium delta"}},
		{Seq: 4, Entry: parser.Entry{Time: base.Add(870 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "payments", TraceID: "a94f1234567890abcdef1234567890c2", Message: "slow delta"}},
		{Seq: 5, Entry: parser.Entry{Time: base.Add(860 * time.Millisecond), HasTime: true, Level: parser.LevelDebug, Service: "postgres", TraceID: "a94f1234567890abcdef1234567890c2", Message: "negative delta"}},
	}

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

	allNames := append(append([]string(nil), theme.BuiltinNames()...), "no-color")
	for _, name := range allNames {
		t.Run(name, func(t *testing.T) {
			th, err := theme.ByName(name)
			if err != nil {
				t.Fatalf("ByName(%q): %v", name, err)
			}
			m := NewWithTheme(th)
			m.SetLocation(time.UTC)
			m.SetSize(80, 7) // header + 6 body rows
			m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

			// Verify service color matches theme engine directly.
			if !th.IsNoColor() {
				if got, want := m.styles.ServiceStyle("payments").GetForeground(), th.ServiceColor("payments"); got != want {
					t.Errorf("ServiceStyle(payments) FG = %v, want %v", got, want)
				}
			}

			out := m.View()
			lines := strings.Split(out, "\n")
			if len(lines) != 7 {
				t.Fatalf("len(lines) = %d, want 7", len(lines))
			}
			for i, l := range lines {
				if w := lipgloss.Width(l); w != 80 {
					t.Errorf("line %d width = %d, want 80", i, w)
				}
			}

			// Row 4 (Seq 5) is selected; non-color marker must be present in every theme.
			if !strings.HasPrefix(ingest.StripControl(lines[5]), "> ") {
				t.Errorf("selected row missing '> ' marker: %q", ingest.StripControl(lines[5]))
			}

			if th.IsNoColor() {
				if strings.Contains(out, "\x1b") {
					t.Fatalf("no-color emitted ANSI: %q", out)
				}
				return
			}

			p := th.Palette
			// Normal row (index 0 -> lines[1]): BgBase.
			if !strings.Contains(lines[1], sgrBG(p.BgBase)) {
				t.Errorf("normal row missing BgBase: %q", lines[1])
			}
			// Zebra row (index 1 -> lines[2]): BgLeastVisible + fast delta (<50ms) uses Success.
			if !strings.Contains(lines[2], sgrBG(p.BgLeastVisible)) {
				t.Errorf("zebra row missing BgLeastVisible: %q", lines[2])
			}
			if !strings.Contains(lines[2], sgrFG(p.Success)) {
				t.Errorf("fast delta row (20ms) missing Success FG %q: %q", sgrFG(p.Success), lines[2])
			}
			// Medium delta row (index 2 -> lines[3], 150ms): Warning.
			if !strings.Contains(lines[3], sgrFG(p.Warning)) {
				t.Errorf("medium delta row (150ms) missing Warning FG %q: %q", sgrFG(p.Warning), lines[3])
			}
			// Slow delta row (index 3 -> lines[4], 700ms): Destructive.
			if !strings.Contains(lines[4], sgrFG(p.Destructive)) {
				t.Errorf("slow delta row (700ms) missing Destructive FG %q: %q", sgrFG(p.Destructive), lines[4])
			}
			// Selected row (index 4 -> lines[5]): Primary BG + OnPrimary FG.
			if !strings.Contains(lines[5], sgrBG(p.Primary)) || !strings.Contains(lines[5], sgrFG(p.OnPrimary)) {
				t.Errorf("selected row missing Primary/OnPrimary (%q/%q): %q", sgrBG(p.Primary), sgrFG(p.OnPrimary), lines[5])
			}
		})
	}

	// ASCII fallback: both colored and combined with NO_COLOR.
	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"color_ascii", theme.Default(true).WithASCII(true)},
		{"nocolor_ascii", theme.NoColor().WithASCII(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewWithTheme(tc.th)
			m.SetLocation(time.UTC)
			m.SetSize(80, 7)
			m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

			out := m.View()
			if tc.th.IsNoColor() && strings.Contains(out, "\x1b") {
				t.Fatalf("%s emitted ANSI: %q", tc.name, out)
			}
			if !tc.th.IsNoColor() && !strings.Contains(out, "\x1b") {
				t.Fatalf("%s expected ANSI colors", tc.name)
			}
			plain := ingest.StripControl(out)
			for i := 0; i < len(plain); i++ {
				if plain[i] > 0x7e {
					t.Fatalf("%s emitted non-ASCII byte 0x%02x in:\n%s", tc.name, plain[i], plain)
				}
			}
			if !strings.Contains(plain, "#a94..c2") {
				t.Errorf("%s missing ASCII middle-truncated trace ID '#a94..c2':\n%s", tc.name, plain)
			}
			if !strings.Contains(plain, "...") {
				t.Errorf("%s missing ASCII ellipsis '...' on truncated message:\n%s", tc.name, plain)
			}
		})
	}
}

func TestTableTraceBadgesSelectedVsUnselectedAndNarrowDegradation(t *testing.T) {
	base := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)
	const (
		traceA = "a94f1234567890abcdef1234567890c2"
		traceB = "b102deadbeef00019988776655443311"
		traceS = "tr-7"
	)
	rows := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "gateway", TraceID: traceA, Message: "normal row trace A"}},
		{Seq: 2, Entry: parser.Entry{Time: base.Add(10 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "auth", TraceID: traceB, Message: "zebra row trace B"}},
		{Seq: 3, Entry: parser.Entry{Time: base.Add(20 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "orders", TraceID: traceS, Message: "short trace"}},
		{Seq: 4, Entry: parser.Entry{Time: base.Add(30 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "worker", TraceID: "", Message: "no trace id"}},
		{Seq: 5, Entry: parser.Entry{Time: base.Add(40 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "payments", TraceID: traceA, Message: "selected row trace A"}},
	}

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

	allNames := append(append([]string(nil), theme.BuiltinNames()...), "no-color")
	for _, name := range allNames {
		t.Run(name, func(t *testing.T) {
			th, err := theme.ByName(name)
			if err != nil {
				t.Fatalf("ByName(%q): %v", name, err)
			}
			for _, dims := range [][2]int{{80, 7}, {180, 7}} {
				m := NewWithTheme(th)
				m.SetLocation(time.UTC)
				m.SetSize(dims[0], dims[1])
				m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

				out := m.View()
				lines := strings.Split(out, "\n")
				if len(lines) != dims[1] {
					t.Fatalf("%dx%d: got %d lines, want %d", dims[0], dims[1], len(lines), dims[1])
				}
				for i, l := range lines {
					if w := lipgloss.Width(l); w != dims[0] {
						t.Errorf("%dx%d line %d width = %d, want %d", dims[0], dims[1], i, w, dims[0])
					}
				}

				// Consistent short badge #a94f…c2 at both 80x24 and 180x50.
				if !strings.Contains(ingest.StripControl(lines[1]), "#a94f…c2") {
					t.Errorf("%dx%d normal row missing #a94f…c2: %q", dims[0], dims[1], ingest.StripControl(lines[1]))
				}
				if !strings.Contains(ingest.StripControl(lines[3]), "#tr-7") {
					t.Errorf("%dx%d short trace row missing #tr-7: %q", dims[0], dims[1], ingest.StripControl(lines[3]))
				}

				if th.IsNoColor() {
					if strings.Contains(out, "\x1b") {
						t.Fatalf("%dx%d no-color emitted ANSI: %q", dims[0], dims[1], out)
					}
					continue
				}

				p := th.Palette
				badgeBG := sgrBG(p.BgLessVisible)
				// Styles.TraceStyle matches theme.TraceColor and BgLessVisible.
				if got, want := m.styles.TraceStyle(traceA).GetForeground(), th.TraceColor(traceA); got != want {
					t.Errorf("TraceStyle(traceA) FG = %v, want %v", got, want)
				}
				if got := m.styles.TraceStyle(traceA).GetBackground(); got != p.BgLessVisible {
					t.Errorf("TraceStyle(traceA) BG = %v, want BgLessVisible", got)
				}

				// Unselected normal (lines[1]) and zebra (lines[2]) rows render trace badge with BgLessVisible + TraceColor.
				if !strings.Contains(lines[1], badgeBG) || !strings.Contains(lines[1], sgrFG(th.TraceColor(traceA))) {
					t.Errorf("unselected normal row missing trace badge BG/FG: %q", lines[1])
				}
				if !strings.Contains(lines[2], badgeBG) || !strings.Contains(lines[2], sgrFG(th.TraceColor(traceB))) {
					t.Errorf("unselected zebra row missing trace badge BG/FG: %q", lines[2])
				}
				// Row with empty TraceID (lines[4]) must NOT paint a badge background.
				if strings.Contains(lines[4], badgeBG) {
					t.Errorf("empty-trace row unexpectedly contains BgLessVisible: %q", lines[4])
				}
				// Selected row (lines[5], traceA) stays uniform Primary/OnPrimary; badge BG must NOT override selection.
				if !strings.Contains(lines[5], sgrBG(p.Primary)) || !strings.Contains(lines[5], sgrFG(p.OnPrimary)) {
					t.Errorf("selected row missing Primary/OnPrimary: %q", lines[5])
				}
				if strings.Contains(lines[5], badgeBG) {
					t.Errorf("selected row badge BG overrode Primary selection: %q", lines[5])
				}

				// Moving selection up onto row 0 (traceA) swaps badge BG off row 0 and onto row 4.
				m.GotoTop()
				moved := strings.Split(m.View(), "\n")
				if strings.Contains(moved[1], badgeBG) {
					t.Errorf("newly selected row 0 still contains BgLessVisible: %q", moved[1])
				}
				if !strings.Contains(moved[1], sgrBG(p.Primary)) || !strings.Contains(moved[1], sgrFG(p.OnPrimary)) {
					t.Errorf("newly selected row 0 missing Primary/OnPrimary: %q", moved[1])
				}
				if !strings.Contains(moved[5], badgeBG) || !strings.Contains(moved[5], sgrFG(th.TraceColor(traceA))) {
					t.Errorf("unselected row 4 missing trace badge BG/FG after cursor moved away: %q", moved[5])
				}
			}
		})
	}

	// Degraded non-ASCII trace ID that cannot fit intact in traceW degrades to
	// plain grapheme-safe truncation (never paints a clipped BgLessVisible badge).
	th := theme.Default(true)
	wideRows := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "👨‍👩‍👧‍👦🇺🇸👍🏽日本語", Message: "wide trace"}},
		{Seq: 2, Entry: parser.Entry{Time: base.Add(10 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: traceA, Message: "selected"}},
	}
	wm := NewWithTheme(th)
	wm.SetLocation(time.UTC)
	wm.SetSize(80, 4)
	wm.SetWindow(len(wideRows), 1, 0, wideRows, time.Time{}, false)
	wLines := strings.Split(wm.View(), "\n")
	if strings.Contains(wLines[1], sgrBG(th.Palette.BgLessVisible)) {
		t.Errorf("degraded wide trace row should not paint a clipped badge background: %q", wLines[1])
	}
	if gotW := lipgloss.Width(wLines[1]); gotW != 80 {
		t.Errorf("degraded wide trace row width = %d, want 80", gotW)
	}
}

func TestTablePinnedFieldsRenderingAndLookup(t *testing.T) {
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				Time:    base,
				HasTime: true,
				Level:   parser.LevelError,
				Service: "gateway",
				TraceID: "tr-101",
				Message: "upstream failed",
				IsJSON:  true,
				Fields: map[string]any{
					"http": map[string]any{
						"status": json.Number("502"),
						"retry":  true,
					},
					"service.version": "v2.4.1",
					"userId":          "usr_42",
					"payload":         map[string]any{"a": 1, "b": 2},
					"tags":            []any{"x", "y", "z"},
					"emptyObj":        map[string]any{},
					"emptyArr":        []any{},
					"nullVal":         nil,
				},
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				Time:    base.Add(40 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "auth",
				Message: "raw fallback line",
				IsJSON:  false,
			},
		},
		{
			Seq: 3,
			Entry: parser.Entry{
				Time:    base.Add(80 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelWarn,
				Service: "orders",
				Message: "untrusted value",
				IsJSON:  true,
				Fields: map[string]any{
					"http": map[string]any{
						"status": "\x1b[31m429\x1b[0m\nretry\tsoon",
					},
					"userId": "日本語ユーザー🚀",
				},
			},
		},
	}

	m := New(true)
	m.SetLocation(time.UTC)
	m.SetPinnedFields([]string{" http.status ", "service.version", "http.status", "\x1b[31muserId\x1b[0m", "  ", "payload", "tags", "nullVal"})

	// Exact-case sanitized keys preserved in full, deduplicated, order kept.
	wantPins := []string{"http.status", "service.version", "userId", "payload", "tags", "nullVal"}
	if got := m.PinnedFields(); !slices.Equal(got, wantPins) {
		t.Fatalf("PinnedFields() = %v, want %v", got, wantPins)
	}
	// Defensive copy check.
	gotCopy := m.PinnedFields()
	gotCopy[0] = "mutated"
	if m.PinnedFields()[0] != "http.status" {
		t.Fatal("PinnedFields() did not return a defensive copy")
	}

	m.SetSize(178, 10)
	m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) != 10 {
		t.Fatalf("rendered %d lines, want 10", len(lines))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 178 {
			t.Errorf("line %d visual width = %d, want 178 (plain=%q)", i, w, ingest.StripControl(line))
		}
	}

	header := ingest.StripControl(lines[0])
	// Pinned headers sit before MESSAGE and preserve exact case.
	deltaPos := strings.Index(header, "DELTA")
	httpPos := strings.Index(header, "http.status")
	userPos := strings.Index(header, "userId")
	msgPos := strings.Index(header, "MESSAGE")
	if deltaPos < 0 || httpPos <= deltaPos || userPos <= httpPos || msgPos <= userPos {
		t.Errorf("unexpected header column order: %q", header)
	}
	// Long key ("service.version", 15 chars) is truncated in 14-cell header while PinnedFields() keeps full key.
	if !strings.Contains(header, "service.versi…") {
		t.Errorf("expected truncated exact-case header for service.version: %q", header)
	}

	row0 := ingest.StripControl(lines[1])
	for _, want := range []string{"502", "v2.4.1", "usr_42", "{2 keys}", "[3 items]", "null", "upstream failed"} {
		if !strings.Contains(row0, want) {
			t.Errorf("row 0 missing %q: %q", want, row0)
		}
	}

	// Row 1 is non-JSON -> pinned cells render blank, message intact.
	row1 := ingest.StripControl(lines[2])
	if !strings.Contains(row1, "raw fallback line") || strings.Contains(row1, "null") {
		t.Errorf("unexpected raw row 1: %q", row1)
	}

	// Row 2 has ANSI/newline/tab and wide CJK/emoji -> sanitized, single-line, exact width.
	row2 := ingest.StripControl(lines[3])
	if strings.ContainsAny(row2, "\x1b\r\n\t") {
		t.Errorf("row 2 leaked control/newline chars: %q", row2)
	}
	if !strings.Contains(row2, "429 retry") || !strings.Contains(row2, "日本語") {
		t.Errorf("unexpected sanitized row 2: %q", row2)
	}

	// Empty object/array formatting.
	if got := formatPinnedValue(map[string]any{}); got != "{}" {
		t.Errorf("empty map = %q, want {}", got)
	}
	if got := formatPinnedValue(map[string]any{"only": 1}); got != "{1 key}" {
		t.Errorf("1-key map = %q, want {1 key}", got)
	}
	if got := formatPinnedValue([]any{}); got != "[]" {
		t.Errorf("empty slice = %q, want []", got)
	}
	if got := formatPinnedValue([]any{"a"}); got != "[1 item]" {
		t.Errorf("1-item slice = %q, want [1 item]", got)
	}

	// Deterministic View().
	if again := m.View(); again != out {
		t.Fatal("View() is not deterministic with pinned fields")
	}
}

func TestTablePinnedFieldsWidthBudgeting(t *testing.T) {
	// At 80x24 (both 78 with app margins and 80 standalone), MESSAGE must stay >= 12 cells
	// even when many fields are pinned.
	for _, width := range []int{78, 80} {
		for _, pinCount := range []int{1, 2, 3, 5} {
			cols := computeColumnsWithPins(width, pinCount)
			if cols.msgW < 12 {
				t.Errorf("width=%d pins=%d: msgW=%d, want >= 12", width, pinCount, cols.msgW)
			}
			if len(cols.pinnedW) == 0 {
				t.Errorf("width=%d pins=%d: expected at least 1 pinned column visible", width, pinCount)
			}
			if pinCount >= 2 && len(cols.pinnedW) != 2 {
				t.Errorf("width=%d pins=%d: got %d visible pins, want 2", width, pinCount, len(cols.pinnedW))
			}
		}
	}

	// At 180x50 (178 with app margins and 180 standalone), wide pinned columns (14) fit with >= 16 MESSAGE cells.
	for _, width := range []int{178, 180} {
		for _, pinCount := range []int{1, 2, 4, 6} {
			cols := computeColumnsWithPins(width, pinCount)
			if len(cols.pinnedW) != pinCount {
				t.Errorf("width=%d pins=%d: got %d visible pins, want %d", width, pinCount, len(cols.pinnedW), pinCount)
			}
			if cols.msgW < 16 {
				t.Errorf("width=%d pins=%d: msgW=%d, want >= 16", width, pinCount, cols.msgW)
			}
			for i, w := range cols.pinnedW {
				if w != pinnedWidePrefW {
					t.Errorf("width=%d pins=%d col %d width = %d, want %d", width, pinCount, i, w, pinnedWidePrefW)
				}
			}
		}
	}

	// Narrow widths (< 60) drop pinned columns cleanly while preserving exact rendered widths.
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				Time:    base,
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "api",
				TraceID: "tr-abcdef123456",
				Message: "hello world message",
				IsJSON:  true,
				Fields: map[string]any{
					"status": json.Number("200"),
					"method": "POST",
					"region": "us-east-1",
				},
			},
		},
	}

	for _, width := range []int{1, 4, 10, 24, 40, 50, 59, 60, 78, 80, 120, 178, 180} {
		m := New(true)
		m.SetLocation(time.UTC)
		m.SetPinnedFields([]string{"status", "method", "region"})
		m.SetSize(width, 6)
		m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)
		out := m.View()
		lines := strings.Split(out, "\n")
		if len(lines) != 6 {
			t.Fatalf("width=%d: got %d lines, want 6", width, len(lines))
		}
		for i, line := range lines {
			if gotW := lipgloss.Width(line); gotW != width {
				t.Errorf("width=%d line %d visual width = %d, want %d (plain=%q)", width, i, gotW, width, ingest.StripControl(line))
			}
		}
		if width < 60 {
			cols := computeColumnsWithPins(width, 3)
			if len(cols.pinnedW) != 0 {
				t.Errorf("width=%d: expected 0 pinned cols on narrow terminal, got %v", width, cols.pinnedW)
			}
		}
	}
}

func TestTablePinnedFieldsThemesASCIIAndNoColor(t *testing.T) {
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

	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{
			Seq: 1,
			Entry: parser.Entry{
				Time:    base,
				HasTime: true,
				Level:   parser.LevelInfo,
				Service: "api",
				Message: "first row",
				IsJSON:  true,
				Fields:  map[string]any{"http.status": json.Number("200"), "long_field_name": "very_long_field_value"},
			},
		},
		{
			Seq: 2,
			Entry: parser.Entry{
				Time:    base.Add(10 * time.Millisecond),
				HasTime: true,
				Level:   parser.LevelError,
				Service: "payment",
				Message: "selected row",
				IsJSON:  true,
				Fields:  map[string]any{"http.status": json.Number("500"), "long_field_name": "another_long_value"},
			},
		},
	}

	themes := []struct {
		name string
		th   theme.Theme
	}{
		{"dark", theme.Default(true)},
		{"light", theme.Default(false)},
		{"no-color", theme.NoColor()},
		{"ascii-dark", theme.Default(true).WithASCII(true)},
		{"ascii-no-color", theme.NoColor().WithASCII(true)},
	}

	for _, tc := range themes {
		t.Run(tc.name, func(t *testing.T) {
			m := NewWithTheme(tc.th)
			m.SetLocation(time.UTC)
			m.SetPinnedFields([]string{"http.status", "long_field_name"})
			m.SetSize(78, 5)
			m.SetWindow(len(rows), 1, 0, rows, time.Time{}, false)

			out := m.View()
			lines := strings.Split(out, "\n")
			if len(lines) != 5 {
				t.Fatalf("got %d lines, want 5", len(lines))
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w != 78 {
					t.Errorf("line %d width = %d, want 78", i, w)
				}
			}

			if tc.th.IsNoColor() && strings.Contains(out, "\x1b") {
				t.Fatalf("no-color mode emitted ANSI escapes: %q", out)
			}
			if tc.th.IsASCII() {
				plain := ingest.StripControl(out)
				for _, r := range plain {
					if r > 0x7f {
						t.Fatalf("ASCII mode emitted non-ASCII rune %q in %q", r, plain)
					}
				}
				if !strings.Contains(plain, "...") {
					t.Errorf("ASCII mode expected '...' truncation for long field header/value: %q", plain)
				}
			}
			if !tc.th.IsNoColor() {
				p := tc.th.Palette
				// Selected row (lines[2]) must keep uniform Primary/OnPrimary fill.
				if !strings.Contains(lines[2], sgrBG(p.Primary)) || !strings.Contains(lines[2], sgrFG(p.OnPrimary)) {
					t.Errorf("selected row missing Primary/OnPrimary: %q", lines[2])
				}
				// Unselected row (lines[1]) uses Pinned FG (FgSubtle) on BgBase.
				if !strings.Contains(lines[1], sgrFG(p.FgSubtle)) {
					t.Errorf("unselected row missing Pinned FgSubtle style: %q", lines[1])
				}
			}
		})
	}
}

func TestTableMarkedTraceAndAnchorMarkersNonColliding(t *testing.T) {
	base := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	rows := []store.StoredEntry{
		{Seq: 1, Entry: parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "trace-a", Message: "row-a-unselected"}},
		{Seq: 2, Entry: parser.Entry{Time: base.Add(5 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "trace-a", Message: "row-a-anchor"}},
		{Seq: 3, Entry: parser.Entry{Time: base.Add(10 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "db", TraceID: "trace-b", Message: "row-b-unselected"}},
		{Seq: 4, Entry: parser.Entry{Time: base.Add(15 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "db", TraceID: "trace-b", Message: "row-b-selected"}},
		{Seq: 5, Entry: parser.Entry{Time: base.Add(20 * time.Millisecond), HasTime: true, Level: parser.LevelInfo, Service: "pay", TraceID: "trace-c", Message: "row-unmarked"}},
	}

	modes := []struct {
		name string
		th   theme.Theme
	}{
		{"dark", theme.Default(true)},
		{"light", theme.Default(false)},
		{"no-color", theme.NoColor()},
		{"ascii-no-color", theme.NoColor().WithASCII(true)},
	}

	for _, tc := range modes {
		t.Run(tc.name, func(t *testing.T) {
			m := NewWithTheme(tc.th)
			m.SetLocation(time.UTC)
			m.SetSize(80, 6) // header + 5 body rows
			m.SetMarkedTraces("trace-a", "trace-b")
			m.SetAnchorSeq(2) // Anchor sits on a trace-a row; anchor must take precedence.

			checkView := func(cursor int, wantPrefixes [5]string) {
				t.Helper()
				m.RestorePosition(false, rows[cursor].Seq, cursor, 0)
				m.ApplyFilteredSnapshot(len(rows), cursor, 0, 0, rows)
				out := m.View()
				if tc.th.IsNoColor() && strings.Contains(out, "\x1b") {
					t.Fatalf("NO_COLOR emitted ANSI: %q", out)
				}
				if tc.th.IsASCII() {
					plain := ingest.StripControl(out)
					for _, r := range plain {
						if r > 0x7f {
							t.Fatalf("ASCII emitted non-ASCII rune %q in %q", r, plain)
						}
					}
				}
				lines := strings.Split(out, "\n")
				if len(lines) != 6 {
					t.Fatalf("len(lines) = %d, want 6", len(lines))
				}
				for i, l := range lines {
					if w := lipgloss.Width(l); w != 80 {
						t.Errorf("line %d width = %d, want 80", i, w)
					}
				}
				for i, want := range wantPrefixes {
					plain := ingest.StripControl(lines[i+1])
					if !strings.HasPrefix(plain, want+"12:00:00.") {
						t.Errorf("cursor=%d row %d prefix = %q, want %q before timestamp", cursor, i, plain[:min(14, len(plain))], want)
					}
				}
			}

			// Cursor on row 3 (trace-b selected): exercises " A", "* ", " B", ">B", "  ".
			checkView(3, [5]string{" A", "* ", " B", ">B", "  "})
			// Cursor on row 1 (anchor on trace-a selected): exercises " A", ">*", " B", " B", "  ".
			checkView(1, [5]string{" A", ">*", " B", " B", "  "})
			// Cursor on row 0 (trace-a selected): exercises ">A", "* ", " B", " B", "  ".
			checkView(0, [5]string{">A", "* ", " B", " B", "  "})
			// Cursor on row 4 (unmarked selected): exercises " A", "* ", " B", " B", "> ".
			checkView(4, [5]string{" A", "* ", " B", " B", "> "})
		})
	}
}
