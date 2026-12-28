package store

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	logparser "github.com/aminshahid573/tracepipe/internal/parser"
)

func TestHeatmapAccumulatorBucketsAndPerRowScaling(t *testing.T) {
	base := time.Date(2026, 12, 28, 12, 0, 59, 0, time.UTC) // bucket 59 = now
	acc := NewHeatmapAccumulator(base)

	addAt := func(offsetSec int, lvl logparser.Level, count int) {
		ts := base.Add(time.Duration(offsetSec) * time.Second)
		for i := 0; i < count; i++ {
			acc.Add(StoredEntry{
				ReceivedAt: ts,
				Entry:      logparser.Entry{Level: lvl},
			})
		}
	}

	// Out-of-window entries (older than 59s behind base, or future, or zero ReceivedAt, or LevelUnknown).
	if acc.Add(StoredEntry{ReceivedAt: base.Add(-60 * time.Second), Entry: logparser.Entry{Level: logparser.LevelError}}) {
		t.Fatal("entry 60s old should be outside [now-59s, now]")
	}
	if acc.Add(StoredEntry{ReceivedAt: base.Add(time.Second), Entry: logparser.Entry{Level: logparser.LevelError}}) {
		t.Fatal("future entry should be ignored")
	}
	if acc.Add(StoredEntry{ReceivedAt: time.Time{}, Entry: logparser.Entry{Level: logparser.LevelError}}) {
		t.Fatal("zero ReceivedAt should be ignored")
	}
	if acc.Add(StoredEntry{ReceivedAt: base, Entry: logparser.Entry{Level: logparser.LevelUnknown}}) {
		t.Fatal("LevelUnknown should be ignored in severity mode")
	}

	// Oldest in-window bucket (index 0 = -59s) and newest bucket (index 59 = now).
	addAt(-59, logparser.LevelError, 1) // 1 error at oldest bucket
	addAt(0, logparser.LevelError, 1)   // 1 error at now
	// High-volume INF storm: 1000/s at now, 250/s at -15s, 500/s at -30s, 750/s at -45s.
	addAt(0, logparser.LevelInfo, 1000)
	addAt(-15, logparser.LevelInfo, 250)
	addAt(-30, logparser.LevelInfo, 500)
	addAt(-45, logparser.LevelInfo, 750)
	// Moderate WRN and DBG counts.
	addAt(-10, logparser.LevelWarn, 2)
	addAt(-5, logparser.LevelWarn, 4)
	addAt(-2, logparser.LevelDebug, 3)

	snap := acc.Snapshot()
	if !snap.HasActivity() {
		t.Fatal("expected HasActivity() == true")
	}
	if snap.WindowEndUnix != base.Unix() || !snap.WindowEnd().Equal(base) {
		t.Fatalf("WindowEnd = %v, want %v", snap.WindowEnd(), base)
	}
	if snap.Total != 2511 {
		t.Fatalf("Total = %d, want 2511", snap.Total)
	}
	if snap.MaxColTotal != 1001 {
		t.Fatalf("MaxColTotal = %d, want 1001", snap.MaxColTotal)
	}

	// Row labels and exact counts.
	wantLabels := [HeatmapSeverityRows]string{"ERR", "WRN", "INF", "DBG"}
	for i, want := range wantLabels {
		if snap.Rows[i].Label != want {
			t.Errorf("row[%d].Label = %q, want %q", i, snap.Rows[i].Label, want)
		}
	}

	// Per-row auto-scaling: 1 ERR must reach intensity 4 even beside 1000 INF!
	errRow := snap.Rows[HeatmapRowError]
	if errRow.Peak != 1 || errRow.Total != 2 {
		t.Fatalf("ERR peak/total = %d/%d, want 1/2", errRow.Peak, errRow.Total)
	}
	if got := errRow.Intensity(0); got != 4 {
		t.Errorf("ERR oldest bucket intensity = %d, want 4", got)
	}
	if got := errRow.Intensity(59); got != 4 {
		t.Errorf("ERR now bucket intensity = %d, want 4", got)
	}
	if got := errRow.Intensity(30); got != 0 {
		t.Errorf("ERR empty bucket intensity = %d, want 0", got)
	}

	// INF quartiles scale cleanly to 1, 2, 3, 4.
	infRow := snap.Rows[HeatmapRowInfo]
	if infRow.Peak != 1000 {
		t.Fatalf("INF peak = %d, want 1000", infRow.Peak)
	}
	if got := infRow.Intensity(59 - 15); got != 1 {
		t.Errorf("INF 250/1000 intensity = %d, want 1", got)
	}
	if got := infRow.Intensity(59 - 30); got != 2 {
		t.Errorf("INF 500/1000 intensity = %d, want 2", got)
	}
	if got := infRow.Intensity(59 - 45); got != 3 {
		t.Errorf("INF 750/1000 intensity = %d, want 3", got)
	}
	if got := infRow.Intensity(59); got != 4 {
		t.Errorf("INF 1000/1000 intensity = %d, want 4", got)
	}

	// WRN: 2/4 -> intensity 2, 4/4 -> intensity 4.
	wrnRow := snap.Rows[HeatmapRowWarn]
	if got := wrnRow.Intensity(59 - 10); got != 2 {
		t.Errorf("WRN 2/4 intensity = %d, want 2", got)
	}
	if got := wrnRow.Intensity(59 - 5); got != 4 {
		t.Errorf("WRN 4/4 intensity = %d, want 4", got)
	}

	// Narrow Bin() preserves row peak scaling and handles edge widths cleanly.
	if bins := errRow.Bin(0); bins != nil {
		t.Fatalf("Bin(0) = %v, want nil", bins)
	}
	bins30 := infRow.Bin(30)
	if len(bins30) != 30 {
		t.Fatalf("len(Bin(30)) = %d, want 30", len(bins30))
	}
	if bins30[29].Count != 1000 || bins30[29].Intensity != 4 {
		t.Errorf("Bin(30)[29] = %+v, want count=1000 intensity=4", bins30[29])
	}
	if bins30[0].Count != 0 || bins30[0].Intensity != 0 {
		t.Errorf("Bin(30)[0] = %+v, want empty", bins30[0])
	}
}

func TestStoreReceivedAtAndEvictionReflectInHeatmapAccumulator(t *testing.T) {
	var nowUnix atomic.Int64
	base := time.Date(2026, 12, 28, 13, 0, 0, 0, time.UTC)
	nowUnix.Store(base.Unix())

	st := New(Config{
		MaxEntries: 4,
		Now:        func() time.Time { return time.Unix(nowUnix.Load(), 0).UTC() },
	})

	// Append 3 errors at t=0, then 4 infos at t+5s -> evicts all 3 errors!
	for i := 0; i < 3; i++ {
		se := st.Append(logparser.Entry{Level: logparser.LevelError, Message: "old-err"})
		if !se.ReceivedAt.Equal(base) {
			t.Fatalf("ReceivedAt = %v, want %v", se.ReceivedAt, base)
		}
	}
	nowUnix.Store(base.Add(5 * time.Second).Unix())
	st.AppendBatch([]logparser.Entry{
		{Level: logparser.LevelInfo, Message: "inf-1"},
		{Level: logparser.LevelInfo, Message: "inf-2"},
		{Level: logparser.LevelInfo, Message: "inf-3"},
		{Level: logparser.LevelInfo, Message: "inf-4"},
	})

	acc := NewHeatmapAccumulator(st.Now())
	acc.AddSlice(st.Slice(0, st.Len()))
	snap := acc.Snapshot()
	if snap.Rows[HeatmapRowError].Total != 0 {
		t.Fatalf("evicted ERR entries still counted: %d", snap.Rows[HeatmapRowError].Total)
	}
	if snap.Rows[HeatmapRowInfo].Total != 4 || snap.Rows[HeatmapRowInfo].Counts[59] != 4 {
		t.Fatalf("INF row = total:%d now:%d, want 4/4", snap.Rows[HeatmapRowInfo].Total, snap.Rows[HeatmapRowInfo].Counts[59])
	}
}

func TestDomainPackagesNeverImportUICLIFrameworks(t *testing.T) {
	domainDirs := []string{
		"../ingest",
		"../parser",
		"../store",
		"../trace",
		"../filter",
	}
	forbiddenPrefixes := []string{
		"charm.land/bubbletea",
		"charm.land/bubbles",
		"charm.land/lipgloss",
		"github.com/charmbracelet/bubbletea",
		"github.com/charmbracelet/bubbles",
		"github.com/charmbracelet/lipgloss",
		"github.com/spf13/cobra",
	}

	fset := token.NewFileSet()
	for _, relDir := range domainDirs {
		entries, err := os.ReadDir(relDir)
		if err != nil {
			t.Fatalf("ReadDir(%q): %v", relDir, err)
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
				continue
			}
			full := filepath.Join(relDir, ent.Name())
			f, err := parser.ParseFile(fset, full, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("ParseFile(%q): %v", full, err)
			}
			for _, imp := range f.Imports {
				path := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbiddenPrefixes {
					if path == bad || strings.HasPrefix(path, bad+"/") {
						t.Errorf("domain file %s illegally imports %q", full, path)
					}
				}
			}
		}
	}
}
