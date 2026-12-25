package waterfall

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

func loadSpansFixtureTrace(t *testing.T, traceID string) *trace.Trace {
	t.Helper()
	path := filepath.Join("..", "..", "..", "..", "testdata", "spans.jsonl")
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

	_, entries := st.SnapshotTrace(traceID)
	if len(entries) == 0 {
		t.Fatalf("no entries for trace %q in spans.jsonl", traceID)
	}
	return trace.Build(traceID, entries)
}

func makeStoredEntries(entries ...parser.Entry) []store.StoredEntry {
	out := make([]store.StoredEntry, len(entries))
	for i, e := range entries {
		out[i] = store.StoredEntry{
			Seq:   uint64(i + 1),
			Entry: e,
		}
	}
	return out
}

func TestComputeBarGeometryAndClockSkew(t *testing.T) {
	const barW = 40

	tests := []struct {
		name      string
		traceDur  time.Duration
		offset    time.Duration
		dur       time.Duration
		hasTiming bool
		isPoint   bool
		barW      int
		wantVis   bool
		wantPoint bool
		wantStart int
		wantEnd   int
	}{
		{
			name:      "untimed_span_hidden",
			traceDur:  time.Second,
			offset:    0,
			dur:       100 * time.Millisecond,
			hasTiming: false,
			barW:      barW,
			wantVis:   false,
		},
		{
			name:      "zero_width_hidden",
			traceDur:  time.Second,
			offset:    0,
			dur:       100 * time.Millisecond,
			hasTiming: true,
			barW:      0,
			wantVis:   false,
		},
		{
			name:      "full_root_span",
			traceDur:  620 * time.Millisecond,
			offset:    0,
			dur:       620 * time.Millisecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 0,
			wantEnd:   barW,
		},
		{
			name:      "mid_span_proportional",
			traceDur:  1000 * time.Millisecond,
			offset:    250 * time.Millisecond,
			dur:       500 * time.Millisecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 10,
			wantEnd:   30,
		},
		{
			name:      "tiny_positive_span_minimum_one_cell_at_start",
			traceDur:  10 * time.Second,
			offset:    0,
			dur:       time.Microsecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 0,
			wantEnd:   1,
		},
		{
			name:      "tiny_positive_span_minimum_one_cell_at_middle",
			traceDur:  10 * time.Second,
			offset:    5 * time.Second,
			dur:       time.Nanosecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 20,
			wantEnd:   21,
		},
		{
			name:      "tiny_positive_span_clamped_at_end",
			traceDur:  10 * time.Second,
			offset:    10*time.Second - time.Nanosecond,
			dur:       time.Nanosecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: barW - 1,
			wantEnd:   barW,
		},
		{
			name:      "point_marker_middle",
			traceDur:  1000 * time.Millisecond,
			offset:    500 * time.Millisecond,
			dur:       0,
			hasTiming: true,
			isPoint:   true,
			barW:      barW,
			wantVis:   true,
			wantPoint: true,
			wantStart: 20,
			wantEnd:   21,
		},
		{
			name:      "point_marker_at_trace_end_clamped_within_bounds",
			traceDur:  1000 * time.Millisecond,
			offset:    1000 * time.Millisecond,
			dur:       0,
			hasTiming: true,
			isPoint:   true,
			barW:      barW,
			wantVis:   true,
			wantPoint: true,
			wantStart: barW - 1,
			wantEnd:   barW,
		},
		{
			name:      "clock_skew_negative_offset_crossing_zero",
			traceDur:  1000 * time.Millisecond,
			offset:    -100 * time.Millisecond,
			dur:       350 * time.Millisecond, // ends at +250ms -> col 10
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 0,
			wantEnd:   10,
		},
		{
			name:      "clock_skew_entirely_before_trace_start",
			traceDur:  1000 * time.Millisecond,
			offset:    -200 * time.Millisecond,
			dur:       50 * time.Millisecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 0,
			wantEnd:   1,
		},
		{
			name:      "clock_skew_overflows_past_trace_end",
			traceDur:  1000 * time.Millisecond,
			offset:    750 * time.Millisecond,
			dur:       500 * time.Millisecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: 30,
			wantEnd:   barW,
		},
		{
			name:      "clock_skew_starts_past_trace_end",
			traceDur:  1000 * time.Millisecond,
			offset:    1500 * time.Millisecond,
			dur:       100 * time.Millisecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantStart: barW - 1,
			wantEnd:   barW,
		},
		{
			name:      "clock_skew_negative_duration_treated_as_point",
			traceDur:  1000 * time.Millisecond,
			offset:    250 * time.Millisecond,
			dur:       -40 * time.Millisecond,
			hasTiming: true,
			barW:      barW,
			wantVis:   true,
			wantPoint: true,
			wantStart: 10,
			wantEnd:   11,
		},
		{
			name:      "zero_duration_trace_point",
			traceDur:  0,
			offset:    0,
			dur:       0,
			hasTiming: true,
			isPoint:   true,
			barW:      barW,
			wantVis:   true,
			wantPoint: true,
			wantStart: 0,
			wantEnd:   1,
		},
		{
			name:      "single_cell_bar_width",
			traceDur:  1000 * time.Millisecond,
			offset:    600 * time.Millisecond,
			dur:       100 * time.Millisecond,
			hasTiming: true,
			barW:      1,
			wantVis:   true,
			wantStart: 0,
			wantEnd:   1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			g := ComputeBar(tc.traceDur, tc.offset, tc.dur, tc.hasTiming, tc.isPoint, tc.barW)
			if g.Visible != tc.wantVis {
				t.Fatalf("Visible = %v, want %v (geom=%+v)", g.Visible, tc.wantVis, g)
			}
			if !tc.wantVis {
				return
			}
			if g.IsPoint != tc.wantPoint {
				t.Errorf("IsPoint = %v, want %v", g.IsPoint, tc.wantPoint)
			}
			if g.StartCol != tc.wantStart || g.EndCol != tc.wantEnd {
				t.Errorf("cols = [%d,%d), want [%d,%d)", g.StartCol, g.EndCol, tc.wantStart, tc.wantEnd)
			}
			if g.StartCol < 0 || g.EndCol > tc.barW || g.StartCol >= g.EndCol {
				t.Errorf("invariant violated: 0 <= %d < %d <= %d", g.StartCol, g.EndCol, tc.barW)
			}
		})
	}

	// Exhaustive invariant sweep across clock skew combinations and bar widths.
	offsets := []time.Duration{-500 * time.Millisecond, -1, 0, 1, 500 * time.Millisecond, 999 * time.Millisecond, time.Second, 2 * time.Second}
	durs := []time.Duration{-10 * time.Millisecond, 0, 1, time.Microsecond, 100 * time.Millisecond, 2 * time.Second}
	for _, bw := range []int{1, 2, 10, 37, 76} {
		for _, off := range offsets {
			for _, dur := range durs {
				for _, isPt := range []bool{false, true} {
					g := ComputeBar(time.Second, off, dur, true, isPt, bw)
					if !g.Visible {
						t.Fatalf("expected visible for bw=%d off=%v dur=%v pt=%v", bw, off, dur, isPt)
					}
					if g.StartCol < 0 || g.EndCol > bw || g.StartCol >= g.EndCol {
						t.Fatalf("out of bounds [%d,%d) for bw=%d off=%v dur=%v pt=%v", g.StartCol, g.EndCol, bw, off, dur, isPt)
					}
				}
			}
		}
	}
}

func TestFallbackLadderAndBanners(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	t.Run("rung1_full_waterfall", func(t *testing.T) {
		tr := loadSpansFixtureTrace(t, "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2")
		m := NewWithTheme(theme.NoColor())
		m.SetSize(120, 24)
		m.SetTraceWithAnchor(tr, 0)

		if m.FallbackMode() != ModeFull {
			t.Fatalf("FallbackMode = %v, want ModeFull", m.FallbackMode())
		}
		if len(m.BannerLines()) != 0 {
			t.Fatalf("expected no missing-field banner on complete trace, got %v", m.BannerLines())
		}
		out := m.View()
		if !strings.Contains(out, "├─ ") || !strings.Contains(out, "└─ ") || !strings.Contains(out, barGlyphCrit) {
			t.Errorf("full waterfall missing tree connectors or critical bar:\n%s", out)
		}
	})

	t.Run("rung1b_nested_timeline_missing_durations", func(t *testing.T) {
		entries := makeStoredEntries(
			parser.Entry{Time: base, HasTime: true, Service: "gw", Message: "req", TraceID: "tr-nd", SpanID: "sp-1"},
			parser.Entry{Time: base.Add(25 * time.Millisecond), HasTime: true, Service: "db", Message: "query", TraceID: "tr-nd", SpanID: "sp-2", ParentSpanID: "sp-1"},
		)
		tr := trace.Build("tr-nd", entries)
		m := NewWithTheme(theme.NoColor())
		m.SetSize(140, 20)
		m.SetTraceWithAnchor(tr, 0)

		if m.FallbackMode() != ModeNestedTimeline {
			t.Fatalf("FallbackMode = %v, want ModeNestedTimeline", m.FallbackMode())
		}
		banners := strings.Join(m.BannerLines(), "\n")
		for _, want := range []string{"duration_ms", "latency_ms", "elapsed_ms", "duration", "critical path"} {
			if !strings.Contains(banners, want) {
				t.Errorf("nested-timeline banner missing %q: %q", want, banners)
			}
		}
		out := m.View()
		if !strings.Contains(out, "└─ ") || !strings.Contains(out, pointGlyph) {
			t.Errorf("nested-timeline view missing tree connector or point marker:\n%s", out)
		}
	})

	t.Run("rung2_flat_duration_bars_no_span_ids_banner", func(t *testing.T) {
		entries := makeStoredEntries(
			parser.Entry{Time: base.Add(100 * time.Millisecond), HasTime: true, Duration: 80 * time.Millisecond, HasDuration: true, Service: "api", Message: "handle", TraceID: "tr-fd"},
			parser.Entry{Time: base.Add(220 * time.Millisecond), HasTime: true, Duration: 120 * time.Millisecond, HasDuration: true, Service: "db", Message: "select", TraceID: "tr-fd"},
		)
		tr := trace.Build("tr-fd", entries)
		m := NewWithTheme(theme.NoColor())
		m.SetSize(140, 20)
		m.SetTraceWithAnchor(tr, 0)

		if m.FallbackMode() != ModeFlatDuration {
			t.Fatalf("FallbackMode = %v, want ModeFlatDuration", m.FallbackMode())
		}
		banners := strings.Join(m.BannerLines(), "\n")
		for _, want := range []string{"Flat duration bars", "span_id/spanId", "parent_span_id/parentSpanId"} {
			if !strings.Contains(banners, want) {
				t.Errorf("no-span-IDs flat-duration banner missing %q: %q", want, banners)
			}
		}
		out := m.View()
		if strings.Contains(out, "├─ ") || strings.Contains(out, "└─ ") {
			t.Errorf("flat duration mode should not render tree connectors:\n%s", out)
		}
		if !strings.Contains(out, "80ms") || !strings.Contains(out, "120ms") {
			t.Errorf("flat duration mode missing duration values:\n%s", out)
		}
	})

	t.Run("rung2b_flat_duration_bars_span_ids_without_parent_links", func(t *testing.T) {
		entries := makeStoredEntries(
			parser.Entry{Time: base.Add(100 * time.Millisecond), HasTime: true, Duration: 50 * time.Millisecond, HasDuration: true, Service: "api", Message: "a", TraceID: "tr-np", SpanID: "s1"},
			parser.Entry{Time: base.Add(200 * time.Millisecond), HasTime: true, Duration: 60 * time.Millisecond, HasDuration: true, Service: "db", Message: "b", TraceID: "tr-np", SpanID: "s2"},
		)
		tr := trace.Build("tr-np", entries)
		m := NewWithTheme(theme.NoColor())
		m.SetSize(140, 20)
		m.SetTraceWithAnchor(tr, 0)

		if m.FallbackMode() != ModeFlatDuration {
			t.Fatalf("FallbackMode = %v, want ModeFlatDuration", m.FallbackMode())
		}
		banners := strings.Join(m.BannerLines(), "\n")
		if !strings.Contains(banners, "parent_span_id/parentSpanId") {
			t.Errorf("missing parent link banner: %q", banners)
		}
	})

	t.Run("rung3_flat_event_timeline_no_span_ids_or_durations", func(t *testing.T) {
		entries := makeStoredEntries(
			parser.Entry{Time: base, HasTime: true, Service: "api", Message: "request received", TraceID: "tr-ev"},
			parser.Entry{Time: base.Add(45 * time.Millisecond), HasTime: true, Level: parser.LevelError, Service: "pay", Message: "declined", TraceID: "tr-ev"},
		)
		tr := trace.Build("tr-ev", entries)
		m := NewWithTheme(theme.NoColor())
		m.SetSize(150, 20)
		m.SetTraceWithAnchor(tr, 0)

		if m.FallbackMode() != ModeEventTimeline {
			t.Fatalf("FallbackMode = %v, want ModeEventTimeline", m.FallbackMode())
		}
		banners := strings.Join(m.BannerLines(), "\n")
		for _, want := range []string{"Flat event timeline", "span_id/spanId", "parent_span_id/parentSpanId", "duration_ms", "latency_ms", "elapsed_ms", "duration"} {
			if !strings.Contains(banners, want) {
				t.Errorf("event-timeline banner missing %q: %q", want, banners)
			}
		}
		out := m.View()
		if !strings.Contains(out, pointGlyph) || !strings.Contains(out, "+45ms") || !strings.Contains(out, "point") {
			t.Errorf("flat event timeline missing point marker or offset:\n%s", out)
		}
	})

	t.Run("rung4_arrival_order_list_missing_timestamps", func(t *testing.T) {
		entries := makeStoredEntries(
			parser.Entry{HasTime: false, Service: "worker", Message: "step one", TraceID: "tr-notime"},
			parser.Entry{HasTime: false, Level: parser.LevelError, Service: "worker", Message: "step two boom", TraceID: "tr-notime"},
		)
		tr := trace.Build("tr-notime", entries)
		m := NewWithTheme(theme.NoColor())
		m.SetSize(160, 20)
		m.SetTraceWithAnchor(tr, 0)

		if m.FallbackMode() != ModeArrivalList {
			t.Fatalf("FallbackMode = %v, want ModeArrivalList", m.FallbackMode())
		}
		banners := strings.Join(m.BannerLines(), "\n")
		for _, want := range []string{"Arrival-order list", "time", "ts", "timestamp", "@timestamp", "datetime", "start_time", "span_id/spanId", "duration_ms"} {
			if !strings.Contains(banners, want) {
				t.Errorf("arrival-list banner missing %q: %q", want, banners)
			}
		}
		out := m.View()
		if !strings.Contains(out, "EVENT (arrival order)") || !strings.Contains(out, "step one") || !strings.Contains(out, "step two boom") {
			t.Errorf("arrival-order list missing expected content:\n%s", out)
		}
	})

	t.Run("empty_trace", func(t *testing.T) {
		tr := trace.Build("tr-empty", nil)
		m := NewWithTheme(theme.NoColor())
		m.SetSize(80, 12)
		m.SetTrace(tr)

		if m.FallbackMode() != ModeEmpty || m.SpanCount() != 0 {
			t.Fatalf("mode=%v count=%d, want ModeEmpty/0", m.FallbackMode(), m.SpanCount())
		}
		if !strings.Contains(m.View(), "No spans to display.") {
			t.Errorf("empty waterfall missing empty text:\n%s", m.View())
		}
	})
}

func TestSpansFixtureMultiServiceOrderNestingOffsetsDurationsCriticalPath(t *testing.T) {
	tr := loadSpansFixtureTrace(t, "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2")

	m := NewWithTheme(theme.NoColor())
	m.SetSize(120, 20)
	m.SetTraceWithAnchor(tr, 0)

	if m.SpanCount() != 6 {
		t.Fatalf("SpanCount = %d, want 6", m.SpanCount())
	}

	// Verify exact pre-order span sequence, prefixes, offsets, durations, and flags.
	// In spans.jsonl, all 5 timed spans are sequential (auth 10..45ms < orders 60..600ms,
	// postgres 70..112ms < payment 115..595ms), so internal/trace's approximate
	// critical-path walk marks all 5 timed spans Critical and leaves the point marker non-critical.
	wantRows := []struct {
		svc    string
		prefix string
		dur    string
		offset string
		crit   bool
		err    bool
	}{
		{"api-gateway", "", "620ms", "+0ms", true, true},
		{"auth", "├─ ", "35ms", "+10ms", true, false},
		{"orders", "└─ ", "540ms", "+60ms", true, true},
		{"postgres", "   ├─ ", "42ms", "+70ms", true, false},
		{"payment", "   ├─ ", "480ms", "+115ms", true, true},
		{"orders", "   └─ ", "point", "+598ms", false, false},
	}

	for i, w := range wantRows {
		r := m.rows[i]
		if r.service != w.svc {
			t.Errorf("row %d service = %q, want %q", i, r.service, w.svc)
		}
		if r.treePrefix != w.prefix {
			t.Errorf("row %d prefix = %q, want %q", i, r.treePrefix, w.prefix)
		}
		if r.durText != w.dur {
			t.Errorf("row %d dur = %q, want %q", i, r.durText, w.dur)
		}
		if r.offsetText != w.offset {
			t.Errorf("row %d offset = %q, want %q", i, r.offsetText, w.offset)
		}
		if r.span.Critical != w.crit || r.span.IsError != w.err {
			t.Errorf("row %d crit/err = (%v,%v), want (%v,%v)", i, r.span.Critical, r.span.IsError, w.crit, w.err)
		}
	}

	out := m.View()
	lines := strings.Split(out, "\n")
	if len(lines) != 20 {
		t.Fatalf("rendered lines = %d, want 20", len(lines))
	}
	// Ruler line at index 0 displays 0ms, midpoint (310ms), and 620ms.
	if !strings.Contains(lines[0], "0ms") || !strings.Contains(lines[0], "620ms") {
		t.Errorf("ruler line missing time ticks: %q", lines[0])
	}
	// Detail strip at bottom shows selected root span's self-time (45ms) and [CRIT~]/[ERR].
	detailLine := lines[len(lines)-1]
	for _, want := range []string{"api-gateway", "span:sp-root", "dur:620ms", "self:45ms", "offset:+0ms", "[CRIT~]", "[ERR]"} {
		if !strings.Contains(detailLine, want) {
			t.Errorf("detail strip missing %q: %q", want, detailLine)
		}
	}

	// Verify UI does NOT recompute critical path: altering span.Critical on the
	// pre-built *trace.Trace directly changes rendered glyphs/flags (━ vs █).
	tr.Spans[1].Critical = false // auth -> non-critical normal bar (━)
	tr.Spans[0].Critical = false // root -> non-critical error bar (▓)
	m.SetTrace(tr)
	if strings.Contains(m.rows[1].flagsText, "*") || strings.Contains(m.rows[0].flagsText, "*") {
		t.Fatalf("expected waterfall to reflect pre-computed Critical flags without recomputing: row0=%q row1=%q",
			m.rows[0].flagsText, m.rows[1].flagsText)
	}
	mutOut := m.View()
	if !strings.Contains(mutOut, barGlyphNormal) || !strings.Contains(mutOut, barGlyphErr) || !strings.Contains(mutOut, barGlyphCrit) {
		t.Errorf("expected normal (%s), error (%s), and critical (%s) bar glyphs in output:\n%s",
			barGlyphNormal, barGlyphErr, barGlyphCrit, mutOut)
	}
}

func TestSpansFixtureAnomaliesOrphansDuplicatesCycles(t *testing.T) {
	tr := loadSpansFixtureTrace(t, "b102deadbeef0001")

	m := NewWithTheme(theme.NoColor())
	m.SetSize(120, 20)
	m.SetTraceWithAnchor(tr, 0)

	if m.SpanCount() != 5 {
		t.Fatalf("SpanCount = %d, want 5", m.SpanCount())
	}
	banners := strings.Join(m.BannerLines(), "\n")
	for _, want := range []string{"1 orphan promoted to root", "1 duplicate span_id", "1 cycle broken"} {
		if !strings.Contains(banners, want) {
			t.Errorf("anomaly banner missing %q: %q", want, banners)
		}
	}

	out := m.View()
	for _, want := range []string{"[orphan]", "[dup]", "[cycle]"} {
		if !strings.Contains(out, want) {
			t.Errorf("waterfall output missing anomaly badge %q:\n%s", want, out)
		}
	}
}

func TestClickRowExactPositions(t *testing.T) {
	t.Run("short_trace_with_banner_ruler_padding_and_detail_strip", func(t *testing.T) {
		base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		// 3 spans without span_id -> 1 banner line, 1 ruler row, body rows, padding rows, 2 detail rows.
		entries := makeStoredEntries(
			parser.Entry{Time: base.Add(10 * time.Millisecond), HasTime: true, Duration: 10 * time.Millisecond, HasDuration: true, Service: "a", Message: "first", TraceID: "tr-c"},
			parser.Entry{Time: base.Add(30 * time.Millisecond), HasTime: true, Duration: 15 * time.Millisecond, HasDuration: true, Service: "b", Message: "second", TraceID: "tr-c"},
			parser.Entry{Time: base.Add(60 * time.Millisecond), HasTime: true, Duration: 20 * time.Millisecond, HasDuration: true, Service: "c", Message: "third", TraceID: "tr-c"},
		)
		tr := trace.Build("tr-c", entries)

		m := NewWithTheme(theme.NoColor())
		m.SetSize(100, 12)
		m.SetTraceWithAnchor(tr, 0)

		// Layout for height 12 with 1 banner, 3 spans:
		// row 0: banner
		// row 1: ruler
		// row 2..9: body (bodyH = 8; spans occupy rows 2, 3, 4; blank padding occupies rows 5, 6, 7, 8, 9)
		// row 10: detail section rule
		// row 11: detail metadata line
		lay := m.Layout()
		if lay.BannerCount != 1 || lay.RulerRow != 1 || lay.BodyStartRow != 2 || lay.BodyHeight != 8 || !lay.ShowDetail || lay.DetailRow != 10 {
			t.Fatalf("unexpected layout = %+v", lay)
		}

		// Move selection to span 1 first so we can verify ignored clicks preserve cursor=1.
		if !m.ClickRow(3) || m.Cursor() != 1 || m.SelectedSeq() != 2 {
			t.Fatalf("click span row 3: cursor=%d seq=%d, want 1/2", m.Cursor(), m.SelectedSeq())
		}

		// Valid clicks on exact span rows 2, 3, 4.
		if !m.ClickRow(4) || m.Cursor() != 2 || m.SelectedSeq() != 3 {
			t.Fatalf("click span row 4: cursor=%d seq=%d, want 2/3", m.Cursor(), m.SelectedSeq())
		}
		if !m.ClickRow(2) || m.Cursor() != 0 || m.SelectedSeq() != 1 {
			t.Fatalf("click span row 2: cursor=%d seq=%d, want 0/1", m.Cursor(), m.SelectedSeq())
		}
		// Clicking already-selected span row returns false without changing cursor.
		if m.ClickRow(2) || m.Cursor() != 0 {
			t.Fatalf("clicking already-selected row should return false")
		}

		// Ignored exact positions: out-of-bounds, banner, ruler, blank padding, detail rule, detail text.
		ignored := []struct {
			name string
			row  int
		}{
			{"above_top", -1},
			{"banner", 0},
			{"ruler", 1},
			{"padding_first", 5},
			{"padding_mid", 7},
			{"padding_last", 9},
			{"detail_rule", 10},
			{"detail_line", 11},
			{"below_bottom", 12},
		}
		for _, tc := range ignored {
			if m.ClickRow(tc.row) {
				t.Errorf("click on %s (row %d) should be ignored", tc.name, tc.row)
			}
			if m.Cursor() != 0 || m.SelectedSeq() != 1 {
				t.Fatalf("click on %s mutated cursor=%d seq=%d", tc.name, m.Cursor(), m.SelectedSeq())
			}
		}
	})

	t.Run("scrolled_long_trace_with_scrollbar", func(t *testing.T) {
		base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
		entries := make([]parser.Entry, 15)
		for i := range entries {
			entries[i] = parser.Entry{
				Time:        base.Add(time.Duration(i+1) * 10 * time.Millisecond),
				HasTime:     true,
				Duration:    5 * time.Millisecond,
				HasDuration: true,
				Service:     "svc",
				Message:     fmt.Sprintf("op-%02d", i),
				TraceID:     "tr-long",
				SpanID:      fmt.Sprintf("sp-%02d", i),
			}
			if i > 0 {
				entries[i].ParentSpanID = "sp-00"
			}
		}
		tr := trace.Build("tr-long", makeStoredEntries(entries...))

		m := NewWithTheme(theme.NoColor())
		m.SetSize(90, 9) // no banner -> ruler=0, body=1..6 (bodyH=6), detail=7..8
		m.SetTraceWithAnchor(tr, 0)

		lay := m.Layout()
		if !lay.ShowScrollbar || lay.RulerRow != 0 || lay.BodyStartRow != 1 || lay.BodyHeight != 6 || lay.DetailRow != 7 {
			t.Fatalf("scrolled layout = %+v", lay)
		}

		// Scroll down so offset > 0.
		m.ScrollDown(4)
		if m.Offset() != 4 {
			t.Fatalf("offset = %d, want 4", m.Offset())
		}
		// Clicking ruler (0) or detail (7, 8) is ignored.
		for _, r := range []int{0, 7, 8} {
			if m.ClickRow(r) {
				t.Errorf("click at row %d should be ignored when scrolled", r)
			}
		}
		// Clicking visible body row 2 (relY = 1 + 2 = 3) selects span index offset+2 = 6.
		if !m.ClickRow(3) || m.Cursor() != 6 {
			t.Fatalf("click scrolled row 3: cursor=%d, want 6", m.Cursor())
		}
	})
}

func TestNavigationAnchoringResizeNoColorAndSanitization(t *testing.T) {
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	entries := makeStoredEntries(
		parser.Entry{
			Time: base.Add(200 * time.Millisecond), HasTime: true,
			Duration: 200 * time.Millisecond, HasDuration: true,
			Level: parser.LevelError, Service: "\x1b[31m日本語svc\x1b[0m\n",
			Message: "checkout \x1b]52;c;evil\x07🚀 日本語メッセージ",
			TraceID: "tr-s", SpanID: "sp-\x1b[1mroot\x1b[0m",
		},
		parser.Entry{
			Time: base.Add(150 * time.Millisecond), HasTime: true,
			Duration: 50 * time.Millisecond, HasDuration: true,
			Service: "db", Message: "query", TraceID: "tr-s", SpanID: "sp-db", ParentSpanID: "sp-\x1b[1mroot\x1b[0m",
		},
	)
	tr := trace.Build("tr-s", entries)

	// Anchor on explicit Seq 2 -> selects row 1; anchor on 0 or missing Seq -> selects row 0.
	m := NewWithTheme(theme.NoColor())
	m.SetSize(80, 24)
	m.SetTraceWithAnchor(tr, 2)
	if m.Cursor() != 1 || m.SelectedSeq() != 2 {
		t.Fatalf("anchor seq 2: cur=%d seq=%d, want 1/2", m.Cursor(), m.SelectedSeq())
	}
	m.SetTraceWithAnchor(tr, 999)
	if m.Cursor() != 0 || m.SelectedSeq() != 1 {
		t.Fatalf("missing anchor seq 999: cur=%d seq=%d, want 0/1", m.Cursor(), m.SelectedSeq())
	}
	m.SetTraceWithAnchor(tr, 0)
	if m.Cursor() != 0 || m.SelectedSeq() != 1 {
		t.Fatalf("anchor seq 0: cur=%d seq=%d, want 0/1", m.Cursor(), m.SelectedSeq())
	}

	// Navigation methods.
	if !m.MoveDown(1) || m.Cursor() != 1 {
		t.Fatalf("MoveDown failed: cur=%d", m.Cursor())
	}
	if m.MoveDown(1) {
		t.Fatal("MoveDown at bottom should return false")
	}
	if !m.MoveUp(1) || m.Cursor() != 0 {
		t.Fatalf("MoveUp failed: cur=%d", m.Cursor())
	}
	if !m.GotoBottom() || m.Cursor() != 1 {
		t.Fatalf("GotoBottom failed: cur=%d", m.Cursor())
	}
	if !m.GotoTop() || m.Cursor() != 0 {
		t.Fatalf("GotoTop failed: cur=%d", m.Cursor())
	}
	if !m.HalfPageDown() || m.Cursor() != 1 {
		t.Fatalf("HalfPageDown failed: cur=%d", m.Cursor())
	}
	if !m.PageUp() || m.Cursor() != 0 {
		t.Fatalf("PageUp failed: cur=%d", m.Cursor())
	}

	// NO_COLOR must emit zero ANSI/control escapes, even with hostile log input,
	// and fit strictly within every tested size (80x24, 180x50, narrow, tiny, zero).
	for _, sz := range [][2]int{{80, 24}, {180, 50}, {42, 10}, {16, 4}, {4, 2}} {
		m.SetSize(sz[0], sz[1])
		out := m.View()
		if strings.Contains(out, "\x1b") || strings.Contains(out, "\x07") {
			t.Fatalf("NO_COLOR at %dx%d leaked escape/control bytes:\n%q", sz[0], sz[1], out)
		}
		lines := strings.Split(out, "\n")
		if len(lines) != sz[1] {
			t.Errorf("size %dx%d line count = %d, want %d", sz[0], sz[1], len(lines), sz[1])
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w != sz[0] {
				t.Errorf("size %dx%d line %d width = %d, want %d (%q)", sz[0], sz[1], i, w, sz[0], line)
			}
		}
	}

	// Zero-size fallback returns PlainText safely without ANSI/control escapes.
	m.SetSize(0, 0)
	pt := m.View()
	if !strings.Contains(pt, "Waterfall #tr-s") || strings.Contains(pt, "\x1b") {
		t.Fatalf("unexpected zero-size PlainText: %q", pt)
	}

	// Colored dark and light themes also maintain exact widths and strip untrusted escapes.
	for _, dark := range []bool{true, false} {
		cm := New(dark)
		cm.SetTraceWithAnchor(tr, 1)
		for _, sz := range [][2]int{{80, 24}, {180, 50}} {
			cm.SetSize(sz[0], sz[1])
			lines := strings.Split(cm.View(), "\n")
			if len(lines) != sz[1] {
				t.Fatalf("dark=%v %dx%d lines=%d, want %d", dark, sz[0], sz[1], len(lines), sz[1])
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w != sz[0] {
					t.Errorf("dark=%v %dx%d line %d width=%d, want %d", dark, sz[0], sz[1], i, w, sz[0])
				}
				if strings.Contains(line, "\x1b]52;") {
					t.Errorf("dark=%v leaked OSC 52 from untrusted log", dark)
				}
			}
		}
	}
}

func TestWaterfallJumpErrorPreOrderWrapAndViewport(t *testing.T) {
	base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	entries := makeStoredEntries(
		parser.Entry{Time: base.Add(300 * time.Millisecond), HasTime: true, Duration: 300 * time.Millisecond, HasDuration: true, Level: parser.LevelInfo, Service: "gw", TraceID: "tr-e", SpanID: "s0", Message: "root"},
		parser.Entry{Time: base.Add(50 * time.Millisecond), HasTime: true, Duration: 40 * time.Millisecond, HasDuration: true, Level: parser.LevelError, Service: "auth", TraceID: "tr-e", SpanID: "s1", ParentSpanID: "s0", Message: "err-1"},
		parser.Entry{Time: base.Add(100 * time.Millisecond), HasTime: true, Duration: 40 * time.Millisecond, HasDuration: true, Level: parser.LevelInfo, Service: "ord", TraceID: "tr-e", SpanID: "s2", ParentSpanID: "s0", Message: "ok-2"},
		parser.Entry{Time: base.Add(200 * time.Millisecond), HasTime: true, Duration: 40 * time.Millisecond, HasDuration: true, Level: parser.LevelError, Service: "pay", TraceID: "tr-e", SpanID: "s3", ParentSpanID: "s0", Message: "err-3"},
	)
	tr := trace.Build("tr-e", entries)

	m := NewWithTheme(theme.NoColor())
	m.SetSize(80, 10)
	m.SetTraceWithAnchor(tr, 0) // starts at row 0 (root, INFO)

	// Forward: row 0 -> row 1 (err-1, no wrap) -> row 3 (err-3, no wrap) -> row 1 (wrapped).
	moved, wrapped, found := m.JumpError(true)
	if !found || !moved || wrapped || m.Cursor() != 1 || m.SelectedSeq() != 2 {
		t.Fatalf("1st next error = (%v, %v, %v) cur=%d seq=%d, want (true, false, true) cur=1 seq=2", moved, wrapped, found, m.Cursor(), m.SelectedSeq())
	}
	moved, wrapped, found = m.JumpError(true)
	if !found || !moved || wrapped || m.Cursor() != 3 || m.SelectedSeq() != 4 {
		t.Fatalf("2nd next error = (%v, %v, %v) cur=%d seq=%d, want (true, false, true) cur=3 seq=4", moved, wrapped, found, m.Cursor(), m.SelectedSeq())
	}
	moved, wrapped, found = m.JumpError(true)
	if !found || !moved || !wrapped || m.Cursor() != 1 || m.SelectedSeq() != 2 {
		t.Fatalf("3rd next error (wrap) = (%v, %v, %v) cur=%d seq=%d, want (true, true, true) cur=1 seq=2", moved, wrapped, found, m.Cursor(), m.SelectedSeq())
	}

	// Backward from row 1 wraps to row 3.
	moved, wrapped, found = m.JumpError(false)
	if !found || !moved || !wrapped || m.Cursor() != 3 || m.SelectedSeq() != 4 {
		t.Fatalf("prev error (wrap) = (%v, %v, %v) cur=%d seq=%d, want (true, true, true) cur=3 seq=4", moved, wrapped, found, m.Cursor(), m.SelectedSeq())
	}

	// Single error trace reports found=true, moved=false when already on that error.
	single := trace.Build("tr-one", makeStoredEntries(
		parser.Entry{Time: base, HasTime: true, Level: parser.LevelError, Service: "api", TraceID: "tr-one", SpanID: "only", Message: "boom"},
	))
	m.SetTraceWithAnchor(single, 0)
	moved, wrapped, found = m.JumpError(true)
	if !found || moved || wrapped {
		t.Fatalf("sole error JumpError = (%v, %v, %v), want (false, false, true)", moved, wrapped, found)
	}

	// Error-free trace reports found=false.
	noErr := trace.Build("tr-ok", makeStoredEntries(
		parser.Entry{Time: base, HasTime: true, Level: parser.LevelInfo, Service: "api", TraceID: "tr-ok", SpanID: "ok", Message: "fine"},
	))
	m.SetTraceWithAnchor(noErr, 0)
	moved, wrapped, found = m.JumpError(true)
	if found || moved || wrapped {
		t.Fatalf("no-error JumpError = (%v, %v, %v), want (false, false, false)", moved, wrapped, found)
	}
}

func TestWaterfallServiceColorsSelectionAndASCIIFallback(t *testing.T) {
	tr := loadSpansFixtureTrace(t, "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2")

	sgrBG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
	sgrFG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}

	// Verify consistent service colors and selection styling across all built-in themes.
	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		st := StylesFromTheme(th)
		if got, want := st.normalRow.serviceStyle("payments").GetForeground(), th.ServiceColor("payments"); got != want {
			t.Errorf("theme %q waterfall service color = %v, want %v", name, got, want)
		}

		m := NewWithTheme(th)
		m.SetSize(120, 20)
		m.SetTraceWithAnchor(tr, 0)
		lines := strings.Split(m.View(), "\n")
		lay := m.Layout()
		selLine := lines[lay.BodyStartRow]
		if !strings.HasPrefix(ingest.StripControl(selLine), "> ") {
			t.Errorf("theme %q selected span missing '> ' marker: %q", name, ingest.StripControl(selLine))
		}
		if !strings.Contains(selLine, sgrBG(th.Palette.Primary)) || !strings.Contains(selLine, sgrFG(th.Palette.OnPrimary)) {
			t.Errorf("theme %q selected span missing Primary/OnPrimary styling: %q", name, selLine)
		}
	}

	// ASCII fallback on full waterfall + dynamic SetTheme toggle + banner mode, both colored and NO_COLOR.
	for _, tc := range []struct {
		name string
		th   theme.Theme
	}{
		{"color_ascii", theme.Default(true).WithASCII(true)},
		{"nocolor_ascii", theme.NoColor().WithASCII(true)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Start in Unicode mode, load trace, then switch to ASCII via SetTheme to verify cache rebuild.
			m := NewWithTheme(theme.Default(true))
			m.SetSize(120, 20)
			m.SetTraceWithAnchor(tr, 0)
			m.SetTheme(tc.th)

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
			for _, want := range []string{"|- ", "`- ", "# crit~", "! err", "= span", "* point", " | "} {
				if !strings.Contains(plain, want) {
					t.Errorf("%s missing ASCII token %q:\n%s", tc.name, want, plain)
				}
			}

			// Fallback mode with diagnostic banner and point markers also emits pure ASCII.
			base := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
			pts := trace.Build("tr-pt", makeStoredEntries(
				parser.Entry{Time: base, HasTime: true, Service: "gw", Message: "start", TraceID: "tr-pt"},
				parser.Entry{Time: base.Add(30 * time.Millisecond), HasTime: true, Service: "db", Message: "end", TraceID: "tr-pt"},
			))
			m.SetTraceWithAnchor(pts, 0)
			banners := strings.Join(m.BannerLines(), "\n")
			if !strings.Contains(banners, " - point markers only") || strings.Contains(banners, "—") {
				t.Errorf("%s event-timeline banner should use ASCII dash: %q", tc.name, banners)
			}
			ptOut := ingest.StripControl(m.View())
			for i := 0; i < len(ptOut); i++ {
				if ptOut[i] > 0x7e {
					t.Fatalf("%s event-timeline emitted non-ASCII byte 0x%02x in:\n%s", tc.name, ptOut[i], ptOut)
				}
			}
			if !strings.Contains(ptOut, "*") || !strings.Contains(ptOut, "...") {
				t.Errorf("%s event-timeline missing ASCII point/ellipsis:\n%s", tc.name, ptOut)
			}
		})
	}
}

func TestWaterfallSlowBannerThemesASCIINoColorAndTinySizes(t *testing.T) {
	sgrBG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}
	sgrFG := func(c interface {
		RGBA() (uint32, uint32, uint32, uint32)
	}) string {
		r, g, b, _ := c.RGBA()
		return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
	}

	tr := loadSpansFixtureTrace(t, "a94f1c8e2b0d4f7a91c3e5b7d9f1a2c2")
	tr.ApplySlow(store.SlowStats{
		CompletedTraces: 21,
		P95:             120 * time.Millisecond,
		Ready:           true,
	})
	if !tr.Slow {
		t.Fatal("expected fixture trace (620ms) to be flagged slow above 120ms p95")
	}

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
			m := NewWithTheme(tc.th)
			m.SetSize(100, 18)
			m.SetTraceWithAnchor(tr, 0)

			banners := m.BannerLines()
			if len(banners) == 0 || !strings.Contains(banners[0], "[SLOW] 620ms exceeds rolling p95 120ms (21 traces)") {
				t.Fatalf("%s banners = %v, want [SLOW] 620ms exceeds rolling p95 120ms (21 traces)", tc.name, banners)
			}

			out := m.View()
			if tc.th.IsNoColor() && strings.Contains(out, "\x1b") {
				t.Fatalf("%s emitted ANSI: %q", tc.name, out)
			}
			lines := strings.Split(out, "\n")
			if len(lines) != 18 {
				t.Fatalf("%s lines = %d, want 18", tc.name, len(lines))
			}

			bannerLine := lines[0]
			if w := lipgloss.Width(bannerLine); w != 100 {
				t.Errorf("%s banner line width = %d, want 100", tc.name, w)
			}
			if !tc.th.IsNoColor() {
				if !strings.Contains(bannerLine, sgrBG(tc.th.Palette.BgLeastVisible)) || !strings.Contains(bannerLine, sgrFG(tc.th.Palette.Warning)) {
					t.Errorf("%s warning banner missing explicit BgLeastVisible/Warning styling: %q", tc.name, bannerLine)
				}
			}

			plain := ingest.StripControl(out)
			if !strings.Contains(plain, "[SLOW] 620ms exceeds rolling p95 120ms (21 traces)") {
				t.Errorf("%s view missing slow banner:\n%s", tc.name, plain)
			}
			if tc.th.IsASCII() {
				for i := 0; i < len(plain); i++ {
					if plain[i] > 0x7e {
						t.Fatalf("%s emitted non-ASCII byte 0x%02x:\n%s", tc.name, plain[i], plain)
					}
				}
			}

			// PlainText fallback includes [SLOW] header + banner line.
			pt := m.PlainText()
			if !strings.Contains(pt, "[SLOW] >p95:120ms") || !strings.Contains(pt, "[SLOW] 620ms exceeds rolling p95 120ms (21 traces)") {
				t.Errorf("%s PlainText missing slow info:\n%s", tc.name, pt)
			}

			// Tiny height drops banner cleanly without losing body row or panicking.
			m.SetSize(40, 2)
			tiny := strings.Split(m.View(), "\n")
			if len(tiny) != 2 {
				t.Fatalf("%s tiny height lines = %d, want 2", tc.name, len(tiny))
			}
			if m.Layout().BodyHeight < 1 {
				t.Errorf("%s tiny height BodyHeight = %d, want >= 1", tc.name, m.Layout().BodyHeight)
			}
		})
	}
}
