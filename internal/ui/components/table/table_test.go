package table

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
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

func TestTableZebraStripeStableAcrossEviction(t *testing.T) {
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

	m := New(true)
	m.SetLocation(time.UTC)
	m.SetSize(80, 5) // 1 header + 4 body rows

	// Before eviction: live seqs [1, 2, 3, 4], cursor at last row (seq 4).
	// Seq 2 is at logical index 1; Seq 3 is at logical index 2.
	beforeRows := []store.StoredEntry{entryAt(1), entryAt(2), entryAt(3), entryAt(4)}
	m.SetWindow(4, 1, 0, beforeRows, time.Time{}, false)
	beforeLines := strings.Split(m.View(), "\n")
	seq2Before := beforeLines[2] // logical index 1, Seq 2
	seq3Before := beforeLines[3] // logical index 2, Seq 3

	// Confirm Seq 2 (even) and Seq 3 (odd) actually have different zebra styling.
	if strings.ReplaceAll(seq2Before, "msg-2", "msg-X") == strings.ReplaceAll(seq3Before, "msg-3", "msg-X") {
		t.Fatal("expected distinct zebra styling between adjacent even/odd Seq rows")
	}

	// Evict oldest entry (seq 1) and append seq 5: live seqs [2, 3, 4, 5], cursor at seq 5.
	// Seq 2 shifts from logical index 1 -> 0; Seq 3 shifts from logical index 2 -> 1.
	// Neither is selected, and both have identical deltas (10ms) except seq 2 now has no prev row,
	// so compare seq 3 whose delta (10ms from seq 2) AND content are identical before/after eviction.
	afterRows := []store.StoredEntry{entryAt(2), entryAt(3), entryAt(4), entryAt(5)}
	m.SetWindow(4, 2, 0, afterRows, time.Time{}, false)
	afterLines := strings.Split(m.View(), "\n")
	seq3After := afterLines[2] // logical index 1, Seq 3

	if seq3After != seq3Before {
		t.Fatalf("Seq 3 styling/zebra changed after eviction:\nbefore: %q\nafter:  %q", seq3Before, seq3After)
	}

	// Also verify an even Seq (seq 4) keeps its non-zebra style when shifted from odd to even index.
	// Before: seqs [1..5] with height 5 -> window [1, 5) = seqs [2, 3, 4, 5], prev=seq 1; seq 4 is at logical index 3 (odd).
	m2 := New(true)
	m2.SetLocation(time.UTC)
	m2.SetSize(80, 5)
	m2.SetWindow(5, 1, 1, []store.StoredEntry{entryAt(2), entryAt(3), entryAt(4), entryAt(5)}, entryAt(1).Entry.Time, true)
	seq4OddIdx := strings.Split(m2.View(), "\n")[3]

	// After 1 eviction + 1 append: seqs [2..6] -> window [1, 5) = seqs [3, 4, 5, 6], prev=seq 2; seq 4 is at logical index 2 (even).
	m2.SetWindow(5, 2, 1, []store.StoredEntry{entryAt(3), entryAt(4), entryAt(5), entryAt(6)}, entryAt(2).Entry.Time, true)
	seq4EvenIdx := strings.Split(m2.View(), "\n")[2]

	if seq4EvenIdx != seq4OddIdx {
		t.Fatalf("Seq 4 styling/zebra changed after eviction:\nbefore: %q\nafter:  %q", seq4OddIdx, seq4EvenIdx)
	}
}
