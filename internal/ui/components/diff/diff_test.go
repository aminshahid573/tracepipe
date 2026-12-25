package diff

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
	"github.com/aminshahid573/tracepipe/internal/trace"
)

func sampleEntry(
	seq uint64,
	traceID, spanID, parentID string,
	svc, msg string,
	lvl parser.Level,
	endOffset, dur time.Duration,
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

func buildSampleDiff() *trace.TraceDiff {
	trA := trace.Build("trace-aaaa-0001", []store.StoredEntry{
		sampleEntry(1, "trace-aaaa-0001", "a-auth", "a-root", "auth", "verify jwt", parser.LevelInfo, 20*time.Millisecond, 15*time.Millisecond, true),
		sampleEntry(2, "trace-aaaa-0001", "a-pg", "a-ord", "postgres", "SELECT stock", parser.LevelDebug, 35*time.Millisecond, 10*time.Millisecond, true),
		sampleEntry(3, "trace-aaaa-0001", "a-pay", "a-ord", "payment", "charge ok", parser.LevelInfo, 80*time.Millisecond, 35*time.Millisecond, true),
		sampleEntry(4, "trace-aaaa-0001", "a-ord", "a-root", "orders", "order ok", parser.LevelInfo, 90*time.Millisecond, 65*time.Millisecond, true),
		sampleEntry(5, "trace-aaaa-0001", "a-root", "", "api-gateway", "POST /checkout", parser.LevelInfo, 100*time.Millisecond, 100*time.Millisecond, true),
	})
	trB := trace.Build("trace-bbbb-0002", []store.StoredEntry{
		sampleEntry(11, "trace-bbbb-0002", "b-auth", "b-root", "auth", "verify jwt", parser.LevelInfo, 18*time.Millisecond, 12*time.Millisecond, true),
		sampleEntry(12, "trace-bbbb-0002", "b-pay", "b-ord", "payment", "charge timeout", parser.LevelError, 690*time.Millisecond, 650*time.Millisecond, true),
		sampleEntry(13, "trace-bbbb-0002", "b-pt", "b-ord", "orders", "retry queued", parser.LevelWarn, 695*time.Millisecond, 0, false),
		sampleEntry(14, "trace-bbbb-0002", "b-ord", "b-root", "orders", "order failed", parser.LevelError, 710*time.Millisecond, 680*time.Millisecond, true),
		sampleEntry(15, "trace-bbbb-0002", "b-root", "", "api-gateway", "POST /checkout", parser.LevelError, 720*time.Millisecond, 720*time.Millisecond, true),
	})
	return trace.Diff(trA, trB)
}

func assertAllCellsHaveExplicitBG(t *testing.T, label, line string, wantWidth int) {
	t.Helper()
	if gotW := lipgloss.Width(line); gotW != wantWidth {
		t.Errorf("%s: width = %d, want %d (plain=%q)", label, gotW, wantWidth, ingest.StripControl(line))
	}
	if !strings.Contains(line, "48;2;") {
		t.Errorf("%s: missing explicit 24-bit background SGR: %q", label, line)
	}
	bgActive := false
	i := 0
	for i < len(line) {
		if line[i] == 0x1b && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j >= len(line) {
				break
			}
			if line[j] == 'm' {
				params := line[i+2 : j]
				if params == "" {
					bgActive = false
				} else {
					parts := strings.Split(params, ";")
					for k := 0; k < len(parts); k++ {
						switch parts[k] {
						case "", "0", "49":
							bgActive = false
						case "48":
							if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
								bgActive = true
								k += 4
							} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
								bgActive = true
								k += 2
							}
						case "38":
							if k+1 < len(parts) && parts[k+1] == "2" && k+4 < len(parts) {
								k += 4
							} else if k+1 < len(parts) && parts[k+1] == "5" && k+2 < len(parts) {
								k += 2
							}
						}
					}
				}
			}
			i = j + 1
			continue
		}
		if !bgActive {
			t.Errorf("%s: unstyled cell at byte %d in %q", label, i, line)
			return
		}
		i++
	}
}

func TestDiffComponentRenderSizesExplicitBGAndContent(t *testing.T) {
	d := buildSampleDiff()
	sizes := [][2]int{
		{180, 44},
		{78, 18},
		{54, 12},
		{36, 10},
		{18, 6},
		{8, 4},
		{1, 1},
	}

	for _, isDark := range []bool{true, false} {
		for _, sz := range sizes {
			m := New(isDark)
			m.SetSize(sz[0], sz[1])
			m.ResetDiff(d)

			view := m.View()
			lines := strings.Split(view, "\n")
			if len(lines) != sz[1] {
				t.Fatalf("dark=%v %dx%d: line count = %d, want %d", isDark, sz[0], sz[1], len(lines), sz[1])
			}
			for i, line := range lines {
				assertAllCellsHaveExplicitBG(t, fmt.Sprintf("dark=%v %dx%d[%d]", isDark, sz[0], sz[1], i), line, sz[0])
			}

			if sz[0] >= 78 && sz[1] >= 18 {
				plain := ingest.StripControl(view)
				for _, want := range []string{"SPAN", "DELTA", "api-gateway", "auth", "orders", "postgres", "payment", "+615ms", "-3ms", "only A", "only B", "[ERR+]", "Selected Diff"} {
					if !strings.Contains(plain, want) {
						t.Errorf("dark=%v %dx%d missing %q:\n%s", isDark, sz[0], sz[1], want, plain)
					}
				}
			}
		}
	}

	// Zero-size fallback returns readable plain text without panicking.
	zero := New(true)
	zero.ResetDiff(d)
	if pt := zero.View(); !strings.Contains(pt, "Diff #trace-aaaa-0001 vs #trace-bbbb-0002") || !strings.Contains(pt, "+615ms") {
		t.Fatalf("unexpected zero-size View():\n%s", pt)
	}
}

func TestDiffComponentNoColorAndASCII(t *testing.T) {
	d := buildSampleDiff()

	// NO_COLOR emits zero ANSI escape bytes while preserving all non-color cues.
	nc := NewWithTheme(theme.NoColor())
	nc.SetSize(78, 18)
	nc.ResetDiff(d)
	out := nc.View()
	if strings.Contains(out, "\x1b") {
		t.Fatalf("NO_COLOR View() emitted ANSI sequences: %q", out)
	}
	for _, want := range []string{"~", "-", "+", "[ERR+]", "+615ms", "only A", "only B"} {
		if !strings.Contains(out, want) {
			t.Errorf("NO_COLOR View() missing non-color cue %q:\n%s", want, out)
		}
	}

	// ASCII + NO_COLOR emits pure 7-bit printable ASCII (no bytes >= 0x80).
	asc := NewWithTheme(theme.NoColor().WithASCII(true))
	asc.SetSize(78, 18)
	asc.ResetDiff(d)
	ascOut := asc.View()
	if strings.Contains(ascOut, "\x1b") {
		t.Fatalf("ASCII+NO_COLOR emitted ANSI: %q", ascOut)
	}
	for i := 0; i < len(ascOut); i++ {
		if ascOut[i] >= 0x80 {
			t.Fatalf("ASCII output contained non-ASCII byte 0x%02x at %d:\n%s", ascOut[i], i, ascOut)
		}
	}
	for _, want := range []string{"|- ", "`- ", "->", "[ERR+]"} {
		if !strings.Contains(ascOut, want) {
			t.Errorf("ASCII View() missing %q:\n%s", want, ascOut)
		}
	}
}

func TestDiffComponentEvictedAndCyclicBanners(t *testing.T) {
	trB := trace.Build("live-b-0002", []store.StoredEntry{
		sampleEntry(1, "live-b-0002", "s1", "s2", "orders", "cycle A", parser.LevelError, 20*time.Millisecond, 10*time.Millisecond, true),
		sampleEntry(2, "live-b-0002", "s2", "s1", "orders", "cycle B", parser.LevelInfo, 30*time.Millisecond, 15*time.Millisecond, true),
	})

	// Trace A evicted, Trace B cyclic and live.
	d := trace.DiffWithIDs("evicted-a-0001", nil, "live-b-0002", trB)
	m := NewWithTheme(theme.NoColor().WithASCII(true))
	m.SetSize(80, 18)
	m.ResetDiff(d)

	plain := m.View()
	for _, want := range []string{"Trace A", "evicted or absent", "showing Trace B only", "1 cycle broken", "cycle A", "cycle B", "only B"} {
		if !strings.Contains(plain, want) {
			t.Errorf("evicted+cyclic diff missing %q:\n%s", want, plain)
		}
	}
	if m.RowCount() != 2 {
		t.Fatalf("RowCount = %d, want 2 live rows from Trace B", m.RowCount())
	}
	entry, side, ok := m.SelectedEntry()
	if !ok || side != SideB || entry.Seq != 1 {
		t.Fatalf("SelectedEntry = (seq=%d, side=%v, ok=%v), want (1, B, true)", entry.Seq, side, ok)
	}

	// Both traces evicted -> empty state with explicit banner.
	bothEvicted := trace.DiffWithIDs("evicted-a", nil, "evicted-b", nil)
	m.ResetDiff(bothEvicted)
	m.SetEmptyText("Both marked traces were evicted from buffer. Press esc to go back.")
	emptyView := m.View()
	if !strings.Contains(emptyView, "Traces A") || !strings.Contains(emptyView, "evicted or absent") || !strings.Contains(emptyView, "Press esc to go back.") {
		t.Errorf("both-evicted view missing expected notices:\n%s", emptyView)
	}
}

func TestDiffComponentNavigationErrorJumpSideToggleAndSanitization(t *testing.T) {
	trA := trace.Build("a", []store.StoredEntry{
		sampleEntry(1, "a", "a1", "", "api", "\x1b[31mhello\x1b]0;evil\x07\nworld", parser.LevelInfo, 10*time.Millisecond, 10*time.Millisecond, true),
		sampleEntry(2, "a", "a2", "", "db", "query 日本語", parser.LevelError, 30*time.Millisecond, 20*time.Millisecond, true),
		sampleEntry(3, "a", "a3", "", "pay", "charge", parser.LevelInfo, 60*time.Millisecond, 30*time.Millisecond, true),
	})
	trB := trace.Build("b", []store.StoredEntry{
		sampleEntry(11, "b", "b1", "", "api", "hello world", parser.LevelInfo, 10*time.Millisecond, 10*time.Millisecond, true),
		sampleEntry(12, "b", "b2", "", "db", "query 日本語", parser.LevelInfo, 25*time.Millisecond, 15*time.Millisecond, true),
		sampleEntry(13, "b", "b3", "", "pay", "charge fail", parser.LevelError, 630*time.Millisecond, 600*time.Millisecond, true),
	})

	m := New(true)
	m.SetSize(78, 12)
	m.ResetDiff(trace.Diff(trA, trB))

	// Sanitization: no BEL or OSC title injection leaked.
	rendered := m.View()
	if strings.Contains(rendered, "\x07") || strings.Contains(rendered, "\x1b]0;") || strings.Contains(rendered, "evil") {
		t.Fatalf("leaked untrusted control sequence in %q", rendered)
	}

	// Default inspect side on matched row 0 is SideB (seq 11).
	e, side, ok := m.SelectedEntry()
	if !ok || side != SideB || e.Seq != 11 {
		t.Fatalf("initial SelectedEntry = (seq=%d, side=%v, ok=%v), want (11, B, true)", e.Seq, side, ok)
	}
	m.ToggleSide()
	e, side, ok = m.SelectedEntry()
	if !ok || side != SideA || e.Seq != 1 {
		t.Fatalf("after ToggleSide SelectedEntry = (seq=%d, side=%v, ok=%v), want (1, A, true)", e.Seq, side, ok)
	}

	// JumpError forward: row 0 -> row 1 (ErrorResolved), then row 2 (ErrorAdded), then wrap to row 1.
	moved, wrapped, found := m.JumpError(true)
	if !found || !moved || wrapped || m.Cursor() != 1 {
		t.Fatalf("JumpError(true) #1 = (moved=%v, wrapped=%v, found=%v, cur=%d), want (true, false, true, 1)", moved, wrapped, found, m.Cursor())
	}
	moved, wrapped, found = m.JumpError(true)
	if !found || !moved || wrapped || m.Cursor() != 2 {
		t.Fatalf("JumpError(true) #2 = (moved=%v, wrapped=%v, found=%v, cur=%d), want (true, false, true, 2)", moved, wrapped, found, m.Cursor())
	}
	moved, wrapped, found = m.JumpError(true)
	if !found || !moved || !wrapped || m.Cursor() != 1 {
		t.Fatalf("JumpError(true) #3 wrap = (moved=%v, wrapped=%v, found=%v, cur=%d), want (true, true, true, 1)", moved, wrapped, found, m.Cursor())
	}

	// ClickRow selects body row and ignores header/detail clicks.
	lay := m.Layout()
	if m.ClickRow(lay.HeaderRow) {
		t.Fatal("ClickRow on header should return false")
	}
	if !m.ClickRow(lay.BodyStartRow) || m.Cursor() != 0 {
		t.Fatalf("ClickRow(bodyStart) did not select row 0: cursor=%d", m.Cursor())
	}
}
