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
