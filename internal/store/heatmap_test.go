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

func TestHeatmapServiceRankingPerRowScalingAndBurstSummary(t *testing.T) {
	base := time.Date(2026, 12, 28, 15, 0, 59, 0, time.UTC)
	acc := NewHeatmapAccumulatorWithConfig(HeatmapConfig{
		Mode:       HeatmapModeService,
		Resolution: HeatmapResolution60s,
		WindowEnd:  base,
	})

	add := func(offSec int, svc string, lvl logparser.Level, n int) {
		ts := base.Add(time.Duration(offSec) * time.Second)
		for i := 0; i < n; i++ {
			acc.Add(StoredEntry{
				ReceivedAt: ts,
				Entry:      logparser.Entry{Service: svc, Level: lvl},
			})
		}
	}

	// 5 services to verify ranking: errors desc -> volume desc -> name asc.
	// 1. postgres: 4 errors, 5 total
	add(-5, "postgres", logparser.LevelError, 4)
	add(-4, "postgres", logparser.LevelInfo, 1)
	// 2. payment: 2 errors, 3 total
	add(-10, "payment", logparser.LevelError, 2)
	add(-10, "payment", logparser.LevelWarn, 1)
	// 3. auth: 0 errors, 20 total (beats api-gateway on tie-break by name after volume)
	add(0, "auth", logparser.LevelInfo, 20)
	// 4. orders: 0 errors, 20 total (tied with auth on 0 err / 20 vol -> auth < orders)
	add(0, "orders", logparser.LevelInfo, 20)
	// 5. worker: 0 errors, 10 total (5th place -> truncated out of top 4)
	add(-1, "worker", logparser.LevelInfo, 10)
	// Untagged entry (empty service) must not create a blank service row.
	add(0, "", logparser.LevelInfo, 3)
	// LevelUnknown with a service is counted in service mode.
	add(-20, "postgres", logparser.LevelUnknown, 1)

	snap := acc.Snapshot()
	if snap.EffectiveMode() != HeatmapModeService {
		t.Fatalf("EffectiveMode() = %q, want service", snap.EffectiveMode())
	}
	if snap.ServiceRowCount != HeatmapMaxServiceRows {
		t.Fatalf("ServiceRowCount = %d, want %d", snap.ServiceRowCount, HeatmapMaxServiceRows)
	}
	wantOrder := []string{"postgres", "payment", "auth", "orders"}
	for i, want := range wantOrder {
		if snap.ServiceRows[i].Label != want {
			t.Errorf("ServiceRows[%d].Label = %q, want %q", i, snap.ServiceRows[i].Label, want)
		}
	}
	if snap.ServiceRows[0].ErrorCount != 4 || snap.ServiceRows[0].Total != 6 {
		t.Errorf("postgres err/total = %d/%d, want 4/6", snap.ServiceRows[0].ErrorCount, snap.ServiceRows[0].Total)
	}
	// Per-row auto-scaling: payment peak=3 reaches intensity 4 despite auth having 20.
	if got := snap.ServiceRows[1].Intensity(59 - 10); got != 4 {
		t.Errorf("payment peak bucket intensity = %d, want 4", got)
	}
	// Burst Summary picks top ranked service with error count when errors > 0.
	if snap.BurstService != "postgres" || snap.BurstServiceCount != 4 || !snap.BurstIsError {
		t.Fatalf("Burst = (%q, %d, isErr=%v), want (postgres, 4, true)",
			snap.BurstService, snap.BurstServiceCount, snap.BurstIsError)
	}

	// On an error-free stream, Burst Summary falls back to volume count.
	accNoErr := NewHeatmapAccumulatorWithConfig(HeatmapConfig{
		Mode:       HeatmapModeSeverity,
		Resolution: HeatmapResolution60s,
		WindowEnd:  base,
	})
	for i := 0; i < 7; i++ {
		accNoErr.Add(StoredEntry{ReceivedAt: base, Entry: logparser.Entry{Service: "gateway", Level: logparser.LevelInfo}})
	}
	for i := 0; i < 3; i++ {
		accNoErr.Add(StoredEntry{ReceivedAt: base, Entry: logparser.Entry{Service: "auth", Level: logparser.LevelInfo}})
	}
	noErrSnap := accNoErr.Snapshot()
	if noErrSnap.BurstService != "gateway" || noErrSnap.BurstServiceCount != 7 || noErrSnap.BurstIsError {
		t.Fatalf("error-free Burst = (%q, %d, isErr=%v), want (gateway, 7, false)",
			noErrSnap.BurstService, noErrSnap.BurstServiceCount, noErrSnap.BurstIsError)
	}
}

func TestHeatmap60mLogTimeBucketsExplicitAndAutoAnchor(t *testing.T) {
	// Historical static file timestamps from a previous day.
	newest := time.Date(2026, 12, 20, 10, 59, 42, 0, time.UTC)
	recvNow := time.Date(2026, 12, 28, 22, 0, 0, 0, time.UTC)

	// 1. Auto-anchor (zero WindowEnd) anchors to newest log minute (10:59).
	autoAcc := NewHeatmapAccumulatorWithConfig(HeatmapConfig{
		Mode:       HeatmapModeSeverity,
		Resolution: HeatmapResolution60m,
	})
	// Missing log time is ignored in 60m mode.
	if autoAcc.Add(StoredEntry{ReceivedAt: recvNow, Entry: logparser.Entry{HasTime: false, Level: logparser.LevelError, Service: "db"}}) {
		t.Fatal("entry without HasTime should be ignored in 60m mode")
	}
	// Out-of-order entries across a multi-hour span (>256 minutes to exercise pruning).
	for h := 0; h < 6; h++ {
		for m := 0; m < 60; m++ {
			ts := newest.Add(-time.Duration(h)*time.Hour - time.Duration(m)*time.Minute)
			autoAcc.Add(StoredEntry{
				ReceivedAt: recvNow,
				Entry:      logparser.Entry{Time: ts, HasTime: true, Level: logparser.LevelInfo, Service: "api"},
			})
		}
	}
	// Add 3 errors at newest-15m (10:44) and 2 warns at newest (10:59).
	for i := 0; i < 3; i++ {
		autoAcc.Add(StoredEntry{
			ReceivedAt: recvNow,
			Entry:      logparser.Entry{Time: newest.Add(-15 * time.Minute), HasTime: true, Level: logparser.LevelError, Service: "postgres"},
		})
	}
	for i := 0; i < 2; i++ {
		autoAcc.Add(StoredEntry{
			ReceivedAt: recvNow,
			Entry:      logparser.Entry{Time: newest, HasTime: true, Level: logparser.LevelWarn, Service: "payment"},
		})
	}

	snap := autoAcc.Snapshot()
	wantEnd := time.Date(2026, 12, 20, 10, 59, 0, 0, time.UTC)
	if !snap.WindowEnd().Equal(wantEnd) {
		t.Fatalf("auto-anchor WindowEnd = %v, want %v", snap.WindowEnd(), wantEnd)
	}
	if snap.EffectiveResolution() != HeatmapResolution60m || snap.BucketDuration() != time.Minute {
		t.Fatalf("resolution/duration = %q/%v, want 60m/1m", snap.EffectiveResolution(), snap.BucketDuration())
	}
	// Exactly 60 INFO (1 per minute in trailing 60m) + 3 ERR + 2 WRN = 65.
	if snap.Total != 65 {
		t.Fatalf("60m auto-anchor Total = %d, want 65", snap.Total)
	}
	if snap.Rows[HeatmapRowError].Counts[59-15] != 3 {
		t.Fatalf("ERR[44] = %d, want 3", snap.Rows[HeatmapRowError].Counts[59-15])
	}
	if snap.Rows[HeatmapRowWarn].Counts[59] != 2 {
		t.Fatalf("WRN[59] = %d, want 2", snap.Rows[HeatmapRowWarn].Counts[59])
	}
	bStart, bEnd, ok := snap.BucketRange(59 - 15)
	if !ok || !bStart.Equal(time.Date(2026, 12, 20, 10, 44, 0, 0, time.UTC)) || !bEnd.Equal(bStart.Add(time.Minute)) {
		t.Fatalf("BucketRange(44) = (%v, %v, %v)", bStart, bEnd, ok)
	}

	// 2. Explicit WindowEnd pins the 60m window strictly.
	fixedAcc := NewHeatmapAccumulatorWithConfig(HeatmapConfig{
		Mode:       HeatmapModeSeverity,
		Resolution: HeatmapResolution60m,
		WindowEnd:  newest,
	})
	if fixedAcc.Add(StoredEntry{Entry: logparser.Entry{Time: newest.Add(-60 * time.Minute), HasTime: true, Level: logparser.LevelError}}) {
		t.Fatal("entry 60m behind explicit WindowEnd should be excluded")
	}
	if !fixedAcc.Add(StoredEntry{Entry: logparser.Entry{Time: newest.Add(-59 * time.Minute), HasTime: true, Level: logparser.LevelError}}) {
		t.Fatal("entry 59m behind explicit WindowEnd should be included in bucket 0")
	}
	fixedSnap := fixedAcc.Snapshot()
	if fixedSnap.Rows[HeatmapRowError].Counts[0] != 1 {
		t.Fatalf("fixed 60m bucket 0 ERR = %d, want 1", fixedSnap.Rows[HeatmapRowError].Counts[0])
	}
}

func TestStoreFindFirstInHeatmapBucketAndSeqs(t *testing.T) {
	var nowUnix atomic.Int64
	base := time.Date(2026, 12, 28, 16, 0, 0, 0, time.UTC)
	nowUnix.Store(base.Unix())

	st := New(Config{
		MaxEntries: 20,
		Now:        func() time.Time { return time.Unix(nowUnix.Load(), 0).UTC() },
	})

	st.Append(logparser.Entry{Time: base.Add(-10 * time.Minute), HasTime: true, Level: logparser.LevelInfo, Service: "api", Message: "m1"})
	nowUnix.Store(base.Add(5 * time.Second).Unix())
	e2 := st.Append(logparser.Entry{Time: base.Add(-5 * time.Minute), HasTime: true, Level: logparser.LevelError, Service: "db", Message: "m2"})
	e3 := st.Append(logparser.Entry{Time: base.Add(-5*time.Minute + 20*time.Second), HasTime: true, Level: logparser.LevelWarn, Service: "db", Message: "m3"})
	nowUnix.Store(base.Add(10 * time.Second).Unix())
	e4 := st.Append(logparser.Entry{Time: base, HasTime: true, Level: logparser.LevelInfo, Service: "api", Message: "m4"})

	// 60s receive-time lookup at base+5s finds e2 (index 1) with count 2.
	idx, seq, cnt, found := st.FindFirstInHeatmapBucket(HeatmapResolution60s, base.Add(5*time.Second), base.Add(6*time.Second), 0)
	if !found || idx != 1 || seq != e2.Seq || cnt != 2 {
		t.Fatalf("60s lookup = (idx=%d seq=%d cnt=%d found=%v), want (1, %d, 2, true)", idx, seq, cnt, found, e2.Seq)
	}
	// Pause maxSeq cap excludes e4 at base+10s.
	if _, _, _, found := st.FindFirstInHeatmapBucket(HeatmapResolution60s, base.Add(10*time.Second), base.Add(11*time.Second), e3.Seq); found {
		t.Fatal("maxSeq cap should exclude e4")
	}

	// 60m log-time lookup in filtered seqs [e3.Seq, e4.Seq] at minute -5m finds e3 at index 0.
	minStart := time.Date(2026, 12, 28, 15, 55, 0, 0, time.UTC)
	idx, seq, cnt, found = st.FindFirstInHeatmapBucketSeqs([]uint64{e3.Seq, e4.Seq}, HeatmapResolution60m, minStart, minStart.Add(time.Minute))
	if !found || idx != 0 || seq != e3.Seq || cnt != 1 {
		t.Fatalf("60m seq lookup = (idx=%d seq=%d cnt=%d found=%v), want (0, %d, 1, true)", idx, seq, cnt, found, e3.Seq)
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
