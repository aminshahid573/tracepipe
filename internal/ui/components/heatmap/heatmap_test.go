package heatmap

import (
	"fmt"
	"go/parser"
	"go/token"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	logparser "github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func sampleHeatmapSnapshot() store.HeatmapSnapshot {
	base := time.Date(2026, 12, 28, 12, 0, 59, 0, time.UTC)
	acc := store.NewHeatmapAccumulator(base)
	add := func(offSec int, lvl logparser.Level, n int) {
		ts := base.Add(time.Duration(offSec) * time.Second)
		for i := 0; i < n; i++ {
			acc.Add(store.StoredEntry{
				ReceivedAt: ts,
				Entry:      logparser.Entry{Level: lvl},
			})
		}
	}
	// ERR: small spike of 1 at now (must render max intensity █ / # even next to 400 INF).
	add(0, logparser.LevelError, 1)
	// INF: 4 distinct quartile levels (100 -> ░, 200 -> ▒, 300 -> ▓, 400 -> █).
	add(-45, logparser.LevelInfo, 100)
	add(-30, logparser.LevelInfo, 200)
	add(-15, logparser.LevelInfo, 300)
	add(0, logparser.LevelInfo, 400)
	// WRN: 1 and 2.
	add(-10, logparser.LevelWarn, 1)
	add(-5, logparser.LevelWarn, 2)
	// DBG: 1 at oldest bucket (-59s).
	add(-59, logparser.LevelDebug, 1)
	return acc.Snapshot()
}

func bgRGBSeq(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("48;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

func TestHeatmapComponentGlyphScalingUnicodeAndASCII(t *testing.T) {
	snap := sampleHeatmapSnapshot()

	// Unicode mode at 120-col content width (118 -> 1 cell per bucket).
	m := NewWithTheme(theme.Default(true))
	m.SetWidth(118)
	m.SetSnapshot(snap)

	if m.Height() != CardHeight {
		t.Fatalf("Height() = %d, want %d", m.Height(), CardHeight)
	}
	lines := strings.Split(m.View(), "\n")
	if len(lines) != CardHeight {
		t.Fatalf("rendered %d lines, want %d", len(lines), CardHeight)
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 118 {
			t.Errorf("line[%d] width = %d, want 118", i, w)
		}
	}

	plain := m.PlainText()
	for _, want := range []string{"╭", "╰", "ERR", "WRN", "INF", "DBG", "·", "░", "▒", "▓", "█", "-60s", "-45s", "-30s", "-15s", "now"} {
		if !strings.Contains(plain, want) {
			t.Errorf("Unicode heatmap missing %q:\n%s", want, plain)
		}
	}
	// Verify ERR row contains █ (per-row auto-scaling against peak=1, not INF's 400).
	plainLines := strings.Split(plain, "\n")
	if !strings.Contains(plainLines[1], "ERR") || !strings.Contains(plainLines[1], "█") {
		t.Errorf("ERR row should render max glyph █ for 1/1 peak:\n%s", plainLines[1])
	}

	// Determinism: View() returns cached state without mutation.
	if m.View() != m.View() {
		t.Fatal("View() is not deterministic")
	}

	// ASCII mode: pure 7-bit ASCII (- . : + #), zero bytes > 0x7e.
	mASCII := NewWithTheme(theme.Default(true).WithASCII(true))
	mASCII.SetWidth(118)
	mASCII.SetSnapshot(snap)
	asciiPlain := mASCII.PlainText()
	for i := 0; i < len(asciiPlain); i++ {
		if asciiPlain[i] > 0x7e {
			t.Fatalf("ASCII heatmap emitted non-ASCII byte 0x%02x:\n%s", asciiPlain[i], asciiPlain)
		}
	}
	for _, want := range []string{"+---", "ERR", "WRN", "INF", "DBG", "-", ".", ":", "+", "#", "-60s", "-45s", "-30s", "-15s", "now"} {
		if !strings.Contains(asciiPlain, want) {
			t.Errorf("ASCII heatmap missing %q:\n%s", want, asciiPlain)
		}
	}
}

func TestHeatmapComponentWide2CellModePausedAndNarrowFallback(t *testing.T) {
	snap := sampleHeatmapSnapshot()

	// Wide 180-col content width (178 -> 2 cells per bucket = 120 grid cols).
	m := NewWithTheme(theme.Default(true))
	m.SetWidth(178)
	m.SetPaused(true)
	m.SetSnapshot(snap)

	lines := strings.Split(m.View(), "\n")
	if len(lines) != CardHeight {
		t.Fatalf("wide rendered %d lines, want %d", len(lines), CardHeight)
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 178 {
			t.Errorf("wide line[%d] width = %d, want 178", i, w)
		}
	}
	plain := m.PlainText()
	if !strings.Contains(plain, "██") || !strings.Contains(plain, "PAUSED") {
		t.Errorf("wide paused heatmap missing 2-cell blocks or PAUSED tag:\n%s", plain)
	}

	// Narrow standalone fallback (<60 grid cols) uses Bin() without panicking or overflowing.
	m.SetWidth(40)
	narrowLines := strings.Split(m.View(), "\n")
	if len(narrowLines) != CardHeight {
		t.Fatalf("narrow rendered %d lines, want %d", len(narrowLines), CardHeight)
	}
	for i, line := range narrowLines {
		if w := lipgloss.Width(line); w != 40 {
			t.Errorf("narrow line[%d] width = %d, want 40", i, w)
		}
	}
	if !strings.Contains(m.PlainText(), "-60s") || !strings.Contains(m.PlainText(), "now") {
		t.Errorf("narrow heatmap missing boundary labels:\n%s", m.PlainText())
	}

	// Zero width clears output cleanly.
	m.SetWidth(0)
	if m.View() != "" || m.Height() != 0 {
		t.Fatalf("zero width: view=%q height=%d, want empty/0", m.View(), m.Height())
	}
}

func TestHeatmapComponentThemesNoColorAndTransparent(t *testing.T) {
	snap := sampleHeatmapSnapshot()

	// NO_COLOR emits zero ANSI escape sequences.
	for _, ascii := range []bool{false, true} {
		nc := NewWithTheme(theme.NoColor().WithASCII(ascii))
		nc.SetWidth(118)
		nc.SetSnapshot(snap)
		if strings.Contains(nc.View(), "\x1b") {
			t.Fatalf("NO_COLOR ascii=%v emitted ANSI escapes: %q", ascii, nc.View())
		}
		if ascii {
			for i := 0; i < len(nc.View()); i++ {
				if nc.View()[i] > 0x7e {
					t.Fatalf("NO_COLOR+ASCII emitted non-ASCII byte 0x%02x", nc.View()[i])
				}
			}
		}
	}

	// All built-in themes: solid mode emits BgBase, transparent mode emits ZERO background SGR.
	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}

		solid := NewWithTheme(th)
		solid.SetWidth(118)
		solid.SetSnapshot(snap)
		solidOut := solid.View()
		bgSeq := bgRGBSeq(th.Palette.BgBase)
		if !strings.Contains(solidOut, bgSeq) {
			t.Errorf("solid %s missing BgBase (%s)", name, bgSeq)
		}

		trans := NewWithTheme(th.WithTransparent(true))
		trans.SetWidth(118)
		trans.SetSnapshot(snap)
		transOut := trans.View()
		if !strings.Contains(transOut, "\x1b[") {
			t.Errorf("transparent %s lost foreground/border styling", name)
		}
		if strings.Contains(transOut, "48;") {
			t.Errorf("transparent %s leaked background SGR: %q", name, transOut)
		}
		if ingest.StripControl(transOut) != ingest.StripControl(solidOut) {
			t.Errorf("transparent %s text content differs from solid", name)
		}
	}
}

func sampleServiceHeatmapSnapshot() store.HeatmapSnapshot {
	base := time.Date(2026, 12, 28, 22, 1, 51, 0, time.UTC)
	acc := store.NewHeatmapAccumulatorWithConfig(store.HeatmapConfig{
		Mode:       store.HeatmapModeService,
		Resolution: store.HeatmapResolution60s,
		WindowEnd:  base,
	})
	add := func(offSec int, svc string, lvl logparser.Level, n int) {
		ts := base.Add(time.Duration(offSec) * time.Second)
		for i := 0; i < n; i++ {
			acc.Add(store.StoredEntry{
				ReceivedAt: ts,
				Entry:      logparser.Entry{Service: svc, Level: lvl},
			})
		}
	}
	add(0, "postgres", logparser.LevelError, 3)
	add(0, "payment", logparser.LevelWarn, 2)
	add(-15, "orders", logparser.LevelInfo, 10)
	add(-30, "api-gateway", logparser.LevelDebug, 4)
	add(-45, "worker", logparser.LevelInfo, 1)
	return acc.Snapshot()
}

func fgRGBSeq(c color.Color) string {
	r, g, b, _ := c.RGBA()
	return fmt.Sprintf("38;2;%d;%d;%d", r>>8, g>>8, b>>8)
}

func TestHeatmapComponentServiceModeStableColorsAndPerRowScaling(t *testing.T) {
	th := theme.Default(true)
	snap := sampleServiceHeatmapSnapshot()

	m := NewWithTheme(th)
	m.SetWidth(178)
	m.SetSnapshot(snap)

	lines := strings.Split(m.View(), "\n")
	if len(lines) != CardHeight {
		t.Fatalf("rendered %d lines, want %d", len(lines), CardHeight)
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 178 {
			t.Errorf("service mode line[%d] width = %d, want 178", i, w)
		}
	}

	plain := m.PlainText()
	// Top 4 services visible (worker 5th excluded), ranked by errors then volume.
	for _, want := range []string{"postgres", "orders", "api-gateway", "payment", "PEAK 10/s", "BURST postgres (3)", "explain burst", "service · 60s"} {
		if !strings.Contains(plain, want) {
			t.Errorf("service heatmap missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "worker") {
		t.Errorf("5th-ranked service 'worker' should not appear in 4-row card:\n%s", plain)
	}
	// Stable service colors from theme.ServicePalette() appear in ANSI output.
	for _, svc := range []string{"postgres", "orders", "api-gateway", "payment"} {
		wantFG := fgRGBSeq(th.ServiceColor(svc))
		if !strings.Contains(m.View(), wantFG) {
			t.Errorf("service %q missing stable ServicePalette color %s", svc, wantFG)
		}
	}

	// Empty service mode snapshot still renders cleanly at CardHeight with no panic.
	emptySnap := store.NewHeatmapSnapshotWithConfig(store.HeatmapConfig{
		Mode:       store.HeatmapModeService,
		Resolution: store.HeatmapResolution60s,
		WindowEnd:  snap.WindowEnd(),
	})
	m.SetSnapshot(emptySnap)
	if len(strings.Split(m.View(), "\n")) != CardHeight {
		t.Fatalf("empty service mode line count != %d", CardHeight)
	}
	if !strings.Contains(m.PlainText(), "no services") {
		t.Errorf("empty service mode missing placeholder:\n%s", m.PlainText())
	}
}

func TestHeatmapComponent60mModeBurstSummaryAndHideSummary(t *testing.T) {
	end := time.Date(2026, 12, 28, 18, 45, 0, 0, time.UTC)
	acc := store.NewHeatmapAccumulatorWithConfig(store.HeatmapConfig{
		Mode:       store.HeatmapModeSeverity,
		Resolution: store.HeatmapResolution60m,
		WindowEnd:  end,
	})
	for i := 0; i < 6; i++ {
		acc.Add(store.StoredEntry{
			Entry: logparser.Entry{Time: end.Add(-10 * time.Minute), HasTime: true, Level: logparser.LevelError, Service: "postgres"},
		})
	}
	snap := acc.Snapshot()

	m := NewWithTheme(theme.Default(true))
	m.SetWidth(118)
	m.SetSnapshot(snap)

	if !m.ShowingSummary() {
		t.Fatal("expected ShowingSummary() == true at width 118 when hideSummary is false")
	}
	plain := m.PlainText()
	for _, want := range []string{"60m", "-60m", "-45m", "-30m", "-15m", "now", "PEAK 6/m", "BURST postgres (6)", "explain burst", "│"} {
		if !strings.Contains(plain, want) {
			t.Errorf("60m heatmap missing %q:\n%s", want, plain)
		}
	}

	// Hiding Burst Summary (AI sidebar open) removes the right box and divider.
	m.SetHideSummary(true)
	if !m.HideSummary() || m.ShowingSummary() {
		t.Fatalf("after SetHideSummary(true): HideSummary=%v ShowingSummary=%v", m.HideSummary(), m.ShowingSummary())
	}
	hiddenPlain := m.PlainText()
	for _, forbidden := range []string{"PEAK 6/m", "BURST postgres", "explain burst"} {
		if strings.Contains(hiddenPlain, forbidden) {
			t.Errorf("hidden Burst Summary should not contain %q:\n%s", forbidden, hiddenPlain)
		}
	}
	for i, line := range strings.Split(m.View(), "\n") {
		if w := lipgloss.Width(line); w != 118 {
			t.Errorf("hidden-summary line[%d] width = %d, want 118", i, w)
		}
	}
}

func TestHeatmapComponentScrubHairlineBadgeAlignmentAndBucketAt(t *testing.T) {
	snap := sampleServiceHeatmapSnapshot() // WindowEnd = 22:01:51 UTC; bucket 59 has 3 ERR, 2 WRN.
	m := NewWithTheme(theme.Default(true))
	m.SetLocation(time.UTC)
	m.SetWidth(178)
	m.SetSnapshot(snap)

	// Select bucket 59 (now = 22:01:51 UTC).
	m.SetSelectedBucket(59)
	if m.SelectedBucket() != 59 {
		t.Fatalf("SelectedBucket() = %d, want 59", m.SelectedBucket())
	}
	lines := strings.Split(m.View(), "\n")
	if len(lines) != CardHeight {
		t.Fatalf("scrub rendered %d lines, want %d", len(lines), CardHeight)
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 178 {
			t.Errorf("scrub line[%d] width = %d, want 178", i, w)
		}
	}
	plainLines := strings.Split(m.PlainText(), "\n")
	if !strings.Contains(plainLines[0], "▼ 22:01:51 · 3 ERR · 2 WRN") {
		t.Errorf("top cursor badge = %q, want '▼ 22:01:51 · 3 ERR · 2 WRN'", plainLines[0])
	}
	// Empty rows at column 59 must show vertical hairline '│'.
	if !strings.Contains(plainLines[2], "│") {
		t.Errorf("expected vertical hairline on scrubbed column:\n%s", m.PlainText())
	}

	// BucketAt hit-testing maps every column 0..59 accurately and rejects border/summary clicks.
	if _, ok := m.BucketAt(0, 1); ok {
		t.Fatal("left border click should not select a bucket")
	}
	if _, ok := m.BucketAt(170, 2); ok {
		t.Fatal("Burst Summary click should not select a bucket")
	}
	if _, ok := m.BucketAt(m.gridStartX, 0); ok {
		t.Fatal("top border click should not select a bucket")
	}
	for col := 0; col < store.HeatmapBuckets; col++ {
		startX := m.gridStartX + m.bucketOffset(col)
		endX := m.gridStartX + m.bucketOffset(col+1)
		if endX <= startX {
			t.Fatalf("bucket %d has non-positive span [%d, %d)", col, startX, endX)
		}
		for x := startX; x < endX; x++ {
			got, ok := m.BucketAt(x, 2)
			if !ok || got != col {
				t.Fatalf("BucketAt(x=%d for col %d) = (%d, %v), want (%d, true)", x, col, got, ok, col)
			}
		}
	}

	// ClearSelection removes top cursor badge.
	m.ClearSelection()
	if m.SelectedBucket() != -1 {
		t.Fatalf("SelectedBucket() after clear = %d, want -1", m.SelectedBucket())
	}
	if strings.Contains(strings.Split(m.PlainText(), "\n")[0], "▼") {
		t.Errorf("cleared selection still rendered cursor badge:\n%s", m.PlainText())
	}
}

func TestHeatmapComponentM92ASCIINoColorAndTransparentThemes(t *testing.T) {
	snap := sampleServiceHeatmapSnapshot()

	// ASCII + scrub + Burst Summary: pure 7-bit ASCII.
	mASCII := NewWithTheme(theme.Default(true).WithASCII(true))
	mASCII.SetLocation(time.UTC)
	mASCII.SetWidth(178)
	mASCII.SetSnapshot(snap)
	mASCII.SetSelectedBucket(59)
	asciiPlain := mASCII.PlainText()
	for i := 0; i < len(asciiPlain); i++ {
		if asciiPlain[i] > 0x7e {
			t.Fatalf("ASCII M9.2 heatmap emitted non-ASCII byte 0x%02x:\n%s", asciiPlain[i], asciiPlain)
		}
	}
	for _, want := range []string{"v 22:01:51 . 3 ERR . 2 WRN", "PEAK 10/s", "BURST postgres (3)", "explain burst", "|"} {
		if !strings.Contains(asciiPlain, want) {
			t.Errorf("ASCII M9.2 heatmap missing %q:\n%s", want, asciiPlain)
		}
	}

	// NO_COLOR: zero ANSI escapes.
	mNC := NewWithTheme(theme.NoColor())
	mNC.SetLocation(time.UTC)
	mNC.SetWidth(178)
	mNC.SetSnapshot(snap)
	mNC.SetSelectedBucket(59)
	if strings.Contains(mNC.View(), "\x1b") {
		t.Fatalf("NO_COLOR M9.2 heatmap emitted ANSI escapes: %q", mNC.View())
	}

	// Every built-in theme: solid emits BgBase, transparent emits ZERO background SGR ("48;").
	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		solid := NewWithTheme(th)
		solid.SetLocation(time.UTC)
		solid.SetWidth(178)
		solid.SetSnapshot(snap)
		solid.SetSelectedBucket(59)
		if !strings.Contains(solid.View(), bgRGBSeq(th.Palette.BgBase)) {
			t.Errorf("solid %s missing BgBase", name)
		}

		trans := NewWithTheme(th.WithTransparent(true))
		trans.SetLocation(time.UTC)
		trans.SetWidth(178)
		trans.SetSnapshot(snap)
		trans.SetSelectedBucket(59)
		if strings.Contains(trans.View(), "[48;") || strings.Contains(trans.View(), ";48;") {
			t.Errorf("transparent %s leaked background SGR: %q", name, trans.View())
		}
		if ingest.StripControl(trans.View()) != ingest.StripControl(solid.View()) {
			t.Errorf("transparent %s text content differs from solid", name)
		}
	}
}

func TestHeatmapComponentFluidGridWidthAcrossZoomLevels(t *testing.T) {
	snap := sampleServiceHeatmapSnapshot()

	// Terminal widths: 80, 100, 120, 140, 180, 200 (outer card width = termW - 2),
	// plus ultra-wide 320 cols to verify the 4-cell/bucket cap.
	cases := []struct {
		termW           int
		wantSummary     bool
		wantMinBucketW  int
		wantMaxBucketW  int
		wantFlushToDiv  bool
		wantCappedGridW int // 0 means must equal full available grid width
	}{
		{termW: 80, wantSummary: false, wantMinBucketW: 1, wantMaxBucketW: 2, wantFlushToDiv: false},
		{termW: 100, wantSummary: true, wantMinBucketW: 1, wantMaxBucketW: 2, wantFlushToDiv: true},
		{termW: 120, wantSummary: true, wantMinBucketW: 1, wantMaxBucketW: 2, wantFlushToDiv: true},
		{termW: 140, wantSummary: true, wantMinBucketW: 1, wantMaxBucketW: 2, wantFlushToDiv: true},
		{termW: 180, wantSummary: true, wantMinBucketW: 2, wantMaxBucketW: 3, wantFlushToDiv: true},
		{termW: 200, wantSummary: true, wantMinBucketW: 2, wantMaxBucketW: 3, wantFlushToDiv: true},
		{termW: 320, wantSummary: true, wantMinBucketW: 4, wantMaxBucketW: 4, wantFlushToDiv: false, wantCappedGridW: store.HeatmapBuckets * maxBucketColW},
	}

	for _, mode := range []store.HeatmapMode{store.HeatmapModeSeverity, store.HeatmapModeService} {
		modeSnap := snap
		modeSnap.Mode = mode

		prevGridW := 0
		prevSummary := false
		for _, tc := range cases {
			cardW := tc.termW - 2
			m := NewWithTheme(theme.Default(true))
			m.SetLocation(time.UTC)
			m.SetWidth(cardW)
			m.SetSnapshot(modeSnap)

			if m.ShowingSummary() != tc.wantSummary {
				t.Errorf("mode=%s termW=%d ShowingSummary()=%v, want %v", mode, tc.termW, m.ShowingSummary(), tc.wantSummary)
			}
			if m.gridBucketCols != store.HeatmapBuckets {
				t.Errorf("mode=%s termW=%d gridBucketCols=%d, want %d", mode, tc.termW, m.gridBucketCols, store.HeatmapBuckets)
			}
			if m.ShowingSummary() == prevSummary && m.gridW < prevGridW {
				t.Errorf("mode=%s termW=%d gridW=%d regressed below prev=%d", mode, tc.termW, m.gridW, prevGridW)
			}
			if tc.wantCappedGridW > 0 {
				if m.gridW != tc.wantCappedGridW {
					t.Errorf("mode=%s termW=%d capped gridW=%d, want %d", mode, tc.termW, m.gridW, tc.wantCappedGridW)
				}
			}
			prevGridW = m.gridW
			prevSummary = m.ShowingSummary()

			// Verify bucket widths are evenly distributed (differ by at most 1) and within bounds.
			sumW := 0
			minW, maxW := 999, 0
			for i := 0; i < store.HeatmapBuckets; i++ {
				w := bucketColWidth(i, m.gridBucketCols, m.gridW)
				sumW += w
				if w < minW {
					minW = w
				}
				if w > maxW {
					maxW = w
				}
				// Verify exact BucketAt inverse for every cell of bucket i.
				x0 := m.gridStartX + m.bucketOffset(i)
				for dx := 0; dx < w; dx++ {
					got, ok := m.BucketAt(x0+dx, 2)
					if !ok || got != i {
						t.Fatalf("mode=%s termW=%d BucketAt(bucket %d dx=%d) = (%d, %v)", mode, tc.termW, i, dx, got, ok)
					}
				}
			}
			if sumW != m.gridW {
				t.Errorf("mode=%s termW=%d sum(bucketW)=%d != gridW=%d", mode, tc.termW, sumW, m.gridW)
			}
			if maxW-minW > 1 {
				t.Errorf("mode=%s termW=%d uneven bucket widths: min=%d max=%d", mode, tc.termW, minW, maxW)
			}
			if minW < tc.wantMinBucketW || maxW > tc.wantMaxBucketW {
				t.Errorf("mode=%s termW=%d bucket width range [%d,%d] outside expected [%d,%d]",
					mode, tc.termW, minW, maxW, tc.wantMinBucketW, tc.wantMaxBucketW)
			}

			// Verify every line has exact outer width and zero empty gap between "now" and divider "│".
			lines := strings.Split(m.View(), "\n")
			if len(lines) != CardHeight {
				t.Fatalf("mode=%s termW=%d lines=%d, want %d", mode, tc.termW, len(lines), CardHeight)
			}
			for i, line := range lines {
				if w := lipgloss.Width(line); w != cardW {
					t.Errorf("mode=%s termW=%d line[%d] width=%d, want %d", mode, tc.termW, i, w, cardW)
				}
			}
			plainLines := strings.Split(m.PlainText(), "\n")
			axisLine := plainLines[5]
			if tc.wantFlushToDiv && !strings.Contains(axisLine, "now │") {
				t.Errorf("mode=%s termW=%d has empty gap between 'now' and divider:\n%s", mode, tc.termW, axisLine)
			}
		}
	}

	// Verify continuous, cliff-free monotonic progression across consecutive widths
	// in both severity mode (cardW 98..200) and service mode (cardW 102..200).
	for _, tc := range []struct {
		mode   store.HeatmapMode
		startW int
	}{
		{store.HeatmapModeSeverity, 98},
		{store.HeatmapModeService, 102},
	} {
		modeSnap := snap
		modeSnap.Mode = tc.mode
		var lastW int
		for cardW := tc.startW; cardW <= 200; cardW++ {
			m := NewWithTheme(theme.Default(true))
			m.SetWidth(cardW)
			m.SetSnapshot(modeSnap)
			if cardW > tc.startW {
				if m.gridW < lastW || m.gridW-lastW > 1 {
					t.Fatalf("mode=%s non-continuous gridW jump at cardW=%d: prev=%d cur=%d", tc.mode, cardW, lastW, m.gridW)
				}
			}
			lastW = m.gridW
		}
	}

	// Verify PAUSED badge renders cleanly even when Burst Summary is hidden (80-col or AI sidebar).
	mPaused := NewWithTheme(theme.Default(true))
	mPaused.SetWidth(78)
	mPaused.SetPaused(true)
	mPaused.SetSnapshot(snap)
	if !strings.Contains(mPaused.PlainText(), "PAUSED") {
		t.Errorf("80-col paused heatmap missing PAUSED indicator:\n%s", mPaused.PlainText())
	}
	for i, line := range strings.Split(mPaused.View(), "\n") {
		if w := lipgloss.Width(line); w != 78 {
			t.Errorf("80-col paused line[%d] width=%d, want 78", i, w)
		}
	}
	// With both scrub badge and PAUSED on 80-col card, line width stays exact.
	mPaused.SetLocation(time.UTC)
	mPaused.SetSelectedBucket(10)
	for i, line := range strings.Split(mPaused.View(), "\n") {
		if w := lipgloss.Width(line); w != 78 {
			t.Errorf("80-col paused+scrub line[%d] width=%d, want 78", i, w)
		}
	}
	if !strings.Contains(mPaused.PlainText(), "PAUSED") || !strings.Contains(mPaused.PlainText(), "▼") {
		t.Errorf("80-col paused+scrub missing PAUSED or cursor badge:\n%s", mPaused.PlainText())
	}
}

func TestHeatmapExplainBurstHintHitTesting(t *testing.T) {
	snap := sampleServiceHeatmapSnapshot()
	m := NewWithTheme(theme.Default(true))
	m.SetLocation(time.UTC)
	m.SetWidth(178)
	m.SetSnapshot(snap)

	if !strings.Contains(m.PlainText(), "a · explain burst") {
		t.Fatalf("expected 'a · explain burst' in Burst Summary:\n%s", m.PlainText())
	}
	if !m.ExplainBurstAt(165, 4) {
		t.Fatal("expected ExplainBurstAt(165, 4) == true on 'a · explain burst' hint")
	}
	if m.ExplainBurstAt(165, 2) || m.ExplainBurstAt(10, 4) || m.ExplainBurstAt(0, 0) {
		t.Fatal("ExplainBurstAt should be false outside line 3 of Burst Summary")
	}
	m.SetHideSummary(true)
	if m.ExplainBurstAt(165, 4) {
		t.Fatal("ExplainBurstAt should be false when Burst Summary is hidden")
	}
	mASCII := NewWithTheme(theme.Default(true).WithASCII(true))
	mASCII.SetWidth(178)
	mASCII.SetSnapshot(snap)
	if !strings.Contains(mASCII.PlainText(), "a: explain burst") {
		t.Fatalf("expected ASCII 'a: explain burst' hint:\n%s", mASCII.PlainText())
	}
}

func TestHeatmapComponentDoesNotImportRootUI(t *testing.T) {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", ent.Name()), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s): %v", ent.Name(), err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == "github.com/aminshahid573/tracepipe/internal/ui" {
				t.Errorf("component file %s illegally imports root internal/ui", ent.Name())
			}
		}
	}
}
