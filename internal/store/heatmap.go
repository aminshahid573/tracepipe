package store

import (
	"math"
	"sort"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	// HeatmapBuckets is the 60-bucket heatmap window (60 x 1s in 60s live mode,
	// or 60 x 1m in 60m session/file mode). Index 0 is the oldest bucket and
	// index 59 is the newest.
	HeatmapBuckets = 60

	// HeatmapSeverityRows is the fixed number of severity rows (ERR, WRN, INF, DBG).
	HeatmapSeverityRows = 4

	// HeatmapMaxServiceRows is the maximum number of ranked service rows shown
	// in service mode so the heatmap card keeps a fixed 7-line height.
	HeatmapMaxServiceRows = 4

	// HeatmapMaxIntensity is the highest normalized non-zero glyph intensity.
	// Level 0 is reserved strictly for empty buckets (count == 0); levels 1..4
	// correspond to ░ ▒ ▓ █ (Unicode) or . : + # (ASCII).
	HeatmapMaxIntensity = 4

	// HeatmapRowError is the row index for ERROR entries.
	HeatmapRowError = 0
	// HeatmapRowWarn is the row index for WARN entries.
	HeatmapRowWarn = 1
	// HeatmapRowInfo is the row index for INFO entries.
	HeatmapRowInfo = 2
	// HeatmapRowDebug is the row index for DEBUG entries.
	HeatmapRowDebug = 3
)

// HeatmapMode selects the heatmap Y-axis grouping.
type HeatmapMode string

const (
	// HeatmapModeSeverity groups rows by fixed log severity (ERR, WRN, INF, DBG).
	HeatmapModeSeverity HeatmapMode = "severity"
	// HeatmapModeService groups rows by top active services ranked by error count then volume.
	HeatmapModeService HeatmapMode = "service"
)

// Normalize returns a canonical HeatmapMode, defaulting to HeatmapModeSeverity.
func (m HeatmapMode) Normalize() HeatmapMode {
	if m == HeatmapModeService {
		return HeatmapModeService
	}
	return HeatmapModeSeverity
}

// HeatmapResolution selects the heatmap time bucket width and timestamp source.
type HeatmapResolution string

const (
	// HeatmapResolution60s uses 60 x 1-second buckets anchored to receive time.
	HeatmapResolution60s HeatmapResolution = "60s"
	// HeatmapResolution60m uses 60 x 1-minute buckets anchored to log time.
	HeatmapResolution60m HeatmapResolution = "60m"
)

// Normalize returns a canonical HeatmapResolution, defaulting to HeatmapResolution60s.
func (r HeatmapResolution) Normalize() HeatmapResolution {
	if r == HeatmapResolution60m {
		return HeatmapResolution60m
	}
	return HeatmapResolution60s
}

// HeatmapConfig configures a HeatmapAccumulator or empty HeatmapSnapshot.
type HeatmapConfig struct {
	Mode       HeatmapMode
	Resolution HeatmapResolution
	// WindowEnd pins the rightmost bucket when non-zero. In 60m mode, a zero
	// WindowEnd auto-anchors the window to the newest visible log timestamp.
	WindowEnd time.Time
}

var heatmapSeverityLabels = [HeatmapSeverityRows]string{
	HeatmapRowError: "ERR",
	HeatmapRowWarn:  "WRN",
	HeatmapRowInfo:  "INF",
	HeatmapRowDebug: "DBG",
}

// HeatmapRow holds per-bucket counts across the 60-bucket window for one
// heatmap row along with its per-row Peak, Total, and ErrorCount.
type HeatmapRow struct {
	Label      string
	Counts     [HeatmapBuckets]uint64
	Peak       uint64
	Total      uint64
	ErrorCount uint64
}

// HeatmapBin holds the aggregated count and per-row auto-scaled display
// intensity (0 = empty, 1..4 = scaled non-zero) for one rendered column.
type HeatmapBin struct {
	Count     uint64
	Intensity uint8
}

// Intensity returns the normalized 0..HeatmapMaxIntensity intensity for bucket
// index i scaled strictly against r.Peak so high-volume rows never mask spikes
// in quieter rows. Returns 0 when out of range or count == 0.
func (r HeatmapRow) Intensity(i int) uint8 {
	if i < 0 || i >= HeatmapBuckets {
		return 0
	}
	return ScaleHeatmapIntensity(r.Counts[i], r.Peak)
}

// Bin aggregates the 60 buckets into width columns (clamped to
// [1, HeatmapBuckets]; returns nil when width <= 0) and auto-scales each
// column's Intensity against the row's own binned peak.
func (r HeatmapRow) Bin(width int) []HeatmapBin {
	if width <= 0 {
		return nil
	}
	if width > HeatmapBuckets {
		width = HeatmapBuckets
	}

	bins := make([]HeatmapBin, width)
	for i := 0; i < HeatmapBuckets; i++ {
		idx := (i * width) / HeatmapBuckets
		bins[idx].Count += r.Counts[i]
	}

	var peak uint64
	for i := range bins {
		if bins[i].Count > peak {
			peak = bins[i].Count
		}
	}
	if peak == 0 {
		return bins
	}

	for i := range bins {
		bins[i].Intensity = ScaleHeatmapIntensity(bins[i].Count, peak)
	}
	return bins
}

// ScaleHeatmapIntensity maps count against peak into 0..HeatmapMaxIntensity:
// 0 is strictly reserved for count == 0 (or peak == 0), and non-zero counts
// map proportionally into 1..4 via ceil(count * 4 / peak).
func ScaleHeatmapIntensity(count, peak uint64) uint8 {
	if count == 0 || peak == 0 {
		return 0
	}
	lvl := int(math.Ceil(float64(count) * float64(HeatmapMaxIntensity) / float64(peak)))
	if lvl < 1 {
		lvl = 1
	}
	if lvl > HeatmapMaxIntensity {
		lvl = HeatmapMaxIntensity
	}
	return uint8(lvl)
}

// HeatmapSnapshot is a value-comparable point-in-time snapshot of the 60-bucket
// heatmap computed from a filtered visible sequence of stored entries.
type HeatmapSnapshot struct {
	// Mode is the active Y-axis grouping (severity or service).
	Mode HeatmapMode
	// Resolution is the active time resolution (60s receive time or 60m log time).
	Resolution HeatmapResolution
	// WindowEndUnix is the Unix second representing the start of the rightmost
	// bucket (truncated to whole seconds for 60s, whole minutes for 60m).
	WindowEndUnix int64
	// Rows always holds the 4 fixed severity rows in order: ERR, WRN, INF, DBG.
	Rows [HeatmapSeverityRows]HeatmapRow
	// ServiceRows holds up to HeatmapMaxServiceRows active services ranked by
	// error count descending, then volume descending, then name ascending.
	ServiceRows [HeatmapMaxServiceRows]HeatmapRow
	// ServiceRowCount is the number of populated entries in ServiceRows (0..4).
	ServiceRowCount int
	// ColTotals holds the total entry count per bucket across the window.
	ColTotals [HeatmapBuckets]uint64
	// Total is the sum of all bucketed entries inside the active window.
	Total uint64
	// MaxColTotal is the highest single-bucket total across the window.
	MaxColTotal uint64
	// PeakBucket is the index (0..59) of the highest-volume bucket, or -1 when empty.
	PeakBucket int
	// BurstService is the top-ranked service in the window (by errors then volume).
	BurstService string
	// BurstServiceCount is the BurstService error count when errors > 0, else its volume.
	BurstServiceCount uint64
	// BurstIsError reports whether BurstServiceCount represents errors (true) or volume (false).
	BurstIsError bool
}

// NewHeatmapSnapshot returns an empty 60s severity HeatmapSnapshot with
// canonical row labels and WindowEndUnix truncated to windowEnd.Unix().
func NewHeatmapSnapshot(windowEnd time.Time) HeatmapSnapshot {
	return NewHeatmapSnapshotWithConfig(HeatmapConfig{
		Mode:       HeatmapModeSeverity,
		Resolution: HeatmapResolution60s,
		WindowEnd:  windowEnd,
	})
}

// NewHeatmapSnapshotWithConfig returns an empty HeatmapSnapshot configured for cfg.
func NewHeatmapSnapshotWithConfig(cfg HeatmapConfig) HeatmapSnapshot {
	mode := cfg.Mode.Normalize()
	res := cfg.Resolution.Normalize()
	snap := HeatmapSnapshot{
		Mode:       mode,
		Resolution: res,
		PeakBucket: -1,
	}
	if !cfg.WindowEnd.IsZero() {
		if res == HeatmapResolution60m {
			snap.WindowEndUnix = floorUnixMinute(cfg.WindowEnd.Unix())
		} else {
			snap.WindowEndUnix = cfg.WindowEnd.Unix()
		}
	}
	for i := range snap.Rows {
		snap.Rows[i].Label = heatmapSeverityLabels[i]
	}
	return snap
}

// EffectiveMode returns snap.Mode normalized to severity or service.
func (s HeatmapSnapshot) EffectiveMode() HeatmapMode {
	return s.Mode.Normalize()
}

// EffectiveResolution returns snap.Resolution normalized to 60s or 60m.
func (s HeatmapSnapshot) EffectiveResolution() HeatmapResolution {
	return s.Resolution.Normalize()
}

// HasActivity reports whether at least one entry fell inside the 60-bucket window.
func (s HeatmapSnapshot) HasActivity() bool {
	return s.Total > 0
}

// WindowEnd returns the UTC instant corresponding to WindowEndUnix, or the
// zero time when WindowEndUnix == 0.
func (s HeatmapSnapshot) WindowEnd() time.Time {
	if s.WindowEndUnix == 0 {
		return time.Time{}
	}
	return time.Unix(s.WindowEndUnix, 0).UTC()
}

// BucketDuration returns 1s for 60s resolution and 1m for 60m resolution.
func (s HeatmapSnapshot) BucketDuration() time.Duration {
	if s.EffectiveResolution() == HeatmapResolution60m {
		return time.Minute
	}
	return time.Second
}

// BucketRange returns the half-open UTC interval [start, end) for bucket index
// i (0..HeatmapBuckets-1), returning ok=false when i is out of range or
// WindowEndUnix == 0.
func (s HeatmapSnapshot) BucketRange(i int) (start, end time.Time, ok bool) {
	if i < 0 || i >= HeatmapBuckets || s.WindowEndUnix == 0 {
		return time.Time{}, time.Time{}, false
	}
	offset := int64(HeatmapBuckets - 1 - i)
	if s.EffectiveResolution() == HeatmapResolution60m {
		endMin := floorUnixMinute(s.WindowEndUnix)
		start = time.Unix(endMin-offset*60, 0).UTC()
		return start, start.Add(time.Minute), true
	}
	start = time.Unix(s.WindowEndUnix-offset, 0).UTC()
	return start, start.Add(time.Second), true
}

// BucketSeverityCounts returns the (ERR, WRN, INF, DBG) counts in bucket i.
func (s HeatmapSnapshot) BucketSeverityCounts(i int) (errCount, warnCount, infoCount, debugCount uint64) {
	if i < 0 || i >= HeatmapBuckets {
		return 0, 0, 0, 0
	}
	return s.Rows[HeatmapRowError].Counts[i],
		s.Rows[HeatmapRowWarn].Counts[i],
		s.Rows[HeatmapRowInfo].Counts[i],
		s.Rows[HeatmapRowDebug].Counts[i]
}

// EntryInHeatmapBucket reports whether e belongs to the half-open time bucket
// [start, end) under resolution res (ReceivedAt for 60s, Entry.Time with
// HasTime for 60m).
func EntryInHeatmapBucket(e StoredEntry, res HeatmapResolution, start, end time.Time) bool {
	if res.Normalize() == HeatmapResolution60m {
		return e.Entry.HasTime && !e.Entry.Time.IsZero() &&
			!e.Entry.Time.Before(start) && e.Entry.Time.Before(end)
	}
	return !e.ReceivedAt.IsZero() &&
		!e.ReceivedAt.Before(start) && e.ReceivedAt.Before(end)
}

type heatmapServiceTallies struct {
	counts     [HeatmapBuckets]uint64
	peak       uint64
	total      uint64
	errorCount uint64
}

type minuteServiceCount struct {
	total uint64
	errs  uint64
}

type minuteBucketData struct {
	sev      [HeatmapSeverityRows]uint64
	colTotal uint64
	services map[string]*minuteServiceCount
}

// HeatmapAccumulator accumulates StoredEntry values into a 60-bucket
// HeatmapSnapshot (supporting severity/service modes and 60s receive-time /
// 60m log-time resolutions). It performs no I/O and imports no UI or CLI
// packages, allowing callers to stream chunks from the filtered visible
// sequence and discard stale runs via generation guards.
type HeatmapAccumulator struct {
	mode       HeatmapMode
	resolution HeatmapResolution
	autoAnchor bool
	endSec     int64
	hasEnd     bool
	snap       HeatmapSnapshot
	services   map[string]*heatmapServiceTallies

	// Used only in 60m auto-anchor mode when cfg.WindowEnd is zero.
	maxMin     int64
	hasMaxMin  bool
	minBuckets map[int64]*minuteBucketData
}

// NewHeatmapAccumulator constructs an empty 60s receive-time severity
// accumulator anchored at windowEnd (window spans [windowEnd-59s, windowEnd]).
func NewHeatmapAccumulator(windowEnd time.Time) HeatmapAccumulator {
	return NewHeatmapAccumulatorWithConfig(HeatmapConfig{
		Mode:       HeatmapModeSeverity,
		Resolution: HeatmapResolution60s,
		WindowEnd:  windowEnd,
	})
}

// NewHeatmapAccumulatorWithConfig constructs an empty accumulator for cfg.
func NewHeatmapAccumulatorWithConfig(cfg HeatmapConfig) HeatmapAccumulator {
	mode := cfg.Mode.Normalize()
	res := cfg.Resolution.Normalize()
	acc := HeatmapAccumulator{
		mode:       mode,
		resolution: res,
		snap:       NewHeatmapSnapshotWithConfig(cfg),
	}
	if !cfg.WindowEnd.IsZero() {
		if res == HeatmapResolution60m {
			acc.endSec = floorUnixMinute(cfg.WindowEnd.Unix())
		} else {
			acc.endSec = cfg.WindowEnd.Unix()
		}
		acc.hasEnd = true
	} else if res == HeatmapResolution60m {
		acc.autoAnchor = true
	}
	return acc
}

// Add folds a single StoredEntry into the accumulator. Entries outside the
// active window, missing their required timestamp (ReceivedAt for 60s,
// Entry.Time+HasTime for 60m), or untagged/unleveled in ways excluded by the
// active mode are ignored and return false.
func (a *HeatmapAccumulator) Add(e StoredEntry) bool {
	rowIdx, hasLevel := severityRowIndex(e.Entry.Level)
	svc := e.Entry.Service
	if !hasLevel {
		if a.mode == HeatmapModeSeverity || svc == "" {
			return false
		}
	}

	if a.resolution == HeatmapResolution60m {
		if !e.Entry.HasTime || e.Entry.Time.IsZero() {
			return false
		}
		entryMin := floorUnixMinute(e.Entry.Time.Unix())
		if a.autoAnchor {
			return a.addAutoAnchorMinute(entryMin, rowIdx, hasLevel, svc, e.Entry.Level == parser.LevelError)
		}
		if !a.hasEnd {
			return false
		}
		ageMin := (a.endSec - entryMin) / 60
		if ageMin < 0 || ageMin >= HeatmapBuckets {
			return false
		}
		bucketIdx := HeatmapBuckets - 1 - int(ageMin)
		a.recordBucket(bucketIdx, rowIdx, hasLevel, svc, e.Entry.Level == parser.LevelError)
		return true
	}

	if !a.hasEnd || e.ReceivedAt.IsZero() {
		return false
	}
	age := a.endSec - e.ReceivedAt.Unix()
	if age < 0 || age >= HeatmapBuckets {
		return false
	}
	bucketIdx := HeatmapBuckets - 1 - int(age)
	a.recordBucket(bucketIdx, rowIdx, hasLevel, svc, e.Entry.Level == parser.LevelError)
	return true
}

func (a *HeatmapAccumulator) recordBucket(bucketIdx int, rowIdx int, hasLevel bool, svc string, isErr bool) {
	if hasLevel {
		row := &a.snap.Rows[rowIdx]
		row.Counts[bucketIdx]++
		row.Total++
		if row.Counts[bucketIdx] > row.Peak {
			row.Peak = row.Counts[bucketIdx]
		}
	}
	a.snap.Total++
	a.snap.ColTotals[bucketIdx]++
	if a.snap.ColTotals[bucketIdx] > a.snap.MaxColTotal {
		a.snap.MaxColTotal = a.snap.ColTotals[bucketIdx]
	}
	if svc != "" {
		if a.services == nil {
			a.services = make(map[string]*heatmapServiceTallies)
		}
		st := a.services[svc]
		if st == nil {
			st = &heatmapServiceTallies{}
			a.services[svc] = st
		}
		st.counts[bucketIdx]++
		st.total++
		if st.counts[bucketIdx] > st.peak {
			st.peak = st.counts[bucketIdx]
		}
		if isErr {
			st.errorCount++
		}
	}
}

func (a *HeatmapAccumulator) addAutoAnchorMinute(entryMin int64, rowIdx int, hasLevel bool, svc string, isErr bool) bool {
	const windowSpanSec = int64(HeatmapBuckets-1) * 60
	if a.hasMaxMin && entryMin < a.maxMin-windowSpanSec {
		return false
	}
	if !a.hasMaxMin || entryMin > a.maxMin {
		a.maxMin = entryMin
		a.hasMaxMin = true
	}
	if a.minBuckets == nil {
		a.minBuckets = make(map[int64]*minuteBucketData)
	}
	mb := a.minBuckets[entryMin]
	if mb == nil {
		mb = &minuteBucketData{}
		a.minBuckets[entryMin] = mb
	}
	if hasLevel {
		mb.sev[rowIdx]++
	}
	mb.colTotal++
	if svc != "" {
		if mb.services == nil {
			mb.services = make(map[string]*minuteServiceCount)
		}
		sc := mb.services[svc]
		if sc == nil {
			sc = &minuteServiceCount{}
			mb.services[svc] = sc
		}
		sc.total++
		if isErr {
			sc.errs++
		}
	}

	// Keep memory bounded when scanning multi-hour files.
	if len(a.minBuckets) > 256 {
		cutoff := a.maxMin - windowSpanSec
		for k := range a.minBuckets {
			if k < cutoff {
				delete(a.minBuckets, k)
			}
		}
	}
	return true
}

// AddSlice folds every entry in entries into the accumulator.
func (a *HeatmapAccumulator) AddSlice(entries []StoredEntry) {
	for i := range entries {
		a.Add(entries[i])
	}
}

// Snapshot returns the accumulated HeatmapSnapshot with ranked service rows,
// peak bucket metadata, and Burst Summary fields populated.
func (a HeatmapAccumulator) Snapshot() HeatmapSnapshot {
	if a.autoAnchor {
		return a.snapshotAutoAnchor()
	}
	snap := a.snap
	finalizeHeatmapSnapshot(&snap, a.services)
	return snap
}

func (a HeatmapAccumulator) snapshotAutoAnchor() HeatmapSnapshot {
	var anchor time.Time
	if a.hasMaxMin {
		anchor = time.Unix(a.maxMin, 0).UTC()
	}
	snap := NewHeatmapSnapshotWithConfig(HeatmapConfig{
		Mode:       a.mode,
		Resolution: a.resolution,
		WindowEnd:  anchor,
	})
	if !a.hasMaxMin || len(a.minBuckets) == 0 {
		return snap
	}

	services := make(map[string]*heatmapServiceTallies)
	for minSec, mb := range a.minBuckets {
		ageMin := (a.maxMin - minSec) / 60
		if ageMin < 0 || ageMin >= HeatmapBuckets {
			continue
		}
		bucketIdx := HeatmapBuckets - 1 - int(ageMin)
		for r := 0; r < HeatmapSeverityRows; r++ {
			c := mb.sev[r]
			if c == 0 {
				continue
			}
			row := &snap.Rows[r]
			row.Counts[bucketIdx] += c
			row.Total += c
			if row.Counts[bucketIdx] > row.Peak {
				row.Peak = row.Counts[bucketIdx]
			}
		}
		snap.ColTotals[bucketIdx] += mb.colTotal
		snap.Total += mb.colTotal
		if snap.ColTotals[bucketIdx] > snap.MaxColTotal {
			snap.MaxColTotal = snap.ColTotals[bucketIdx]
		}
		for svc, sc := range mb.services {
			st := services[svc]
			if st == nil {
				st = &heatmapServiceTallies{}
				services[svc] = st
			}
			st.counts[bucketIdx] += sc.total
			st.total += sc.total
			if st.counts[bucketIdx] > st.peak {
				st.peak = st.counts[bucketIdx]
			}
			st.errorCount += sc.errs
		}
	}

	finalizeHeatmapSnapshot(&snap, services)
	return snap
}

func finalizeHeatmapSnapshot(snap *HeatmapSnapshot, services map[string]*heatmapServiceTallies) {
	snap.PeakBucket = -1
	if snap.MaxColTotal > 0 {
		bestIdx := -1
		var bestErr uint64
		for i := 0; i < HeatmapBuckets; i++ {
			if snap.ColTotals[i] != snap.MaxColTotal {
				continue
			}
			errCount := snap.Rows[HeatmapRowError].Counts[i]
			if bestIdx < 0 || errCount > bestErr || (errCount == bestErr && i > bestIdx) {
				bestIdx = i
				bestErr = errCount
			}
		}
		snap.PeakBucket = bestIdx
	}

	if len(services) == 0 {
		return
	}

	type rankedService struct {
		name    string
		tallies *heatmapServiceTallies
	}
	ranked := make([]rankedService, 0, len(services))
	for name, st := range services {
		if st.total == 0 {
			continue
		}
		ranked = append(ranked, rankedService{name: name, tallies: st})
	}
	if len(ranked) == 0 {
		return
	}

	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.tallies.errorCount != b.tallies.errorCount {
			return a.tallies.errorCount > b.tallies.errorCount
		}
		if a.tallies.total != b.tallies.total {
			return a.tallies.total > b.tallies.total
		}
		return a.name < b.name
	})

	limit := len(ranked)
	if limit > HeatmapMaxServiceRows {
		limit = HeatmapMaxServiceRows
	}
	snap.ServiceRowCount = limit
	for i := 0; i < limit; i++ {
		rs := ranked[i]
		snap.ServiceRows[i] = HeatmapRow{
			Label:      rs.name,
			Counts:     rs.tallies.counts,
			Peak:       rs.tallies.peak,
			Total:      rs.tallies.total,
			ErrorCount: rs.tallies.errorCount,
		}
	}

	top := ranked[0]
	snap.BurstService = top.name
	if top.tallies.errorCount > 0 {
		snap.BurstServiceCount = top.tallies.errorCount
		snap.BurstIsError = true
	} else {
		snap.BurstServiceCount = top.tallies.total
		snap.BurstIsError = false
	}
}

func floorUnixMinute(sec int64) int64 {
	rem := sec % 60
	if rem < 0 {
		rem += 60
	}
	return sec - rem
}

func severityRowIndex(lvl parser.Level) (int, bool) {
	switch lvl {
	case parser.LevelError:
		return HeatmapRowError, true
	case parser.LevelWarn:
		return HeatmapRowWarn, true
	case parser.LevelInfo:
		return HeatmapRowInfo, true
	case parser.LevelDebug:
		return HeatmapRowDebug, true
	default:
		return -1, false
	}
}
