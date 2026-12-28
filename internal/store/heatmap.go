package store

import (
	"math"
	"time"

	"github.com/aminshahid573/tracepipe/internal/parser"
)

const (
	// HeatmapBuckets is the trailing 60-second live window in 1-second buckets.
	// Index 0 is the oldest second (-60s..-59s) and index 59 is the newest (now).
	HeatmapBuckets = 60

	// HeatmapSeverityRows is the fixed number of severity rows (ERR, WRN, INF, DBG).
	HeatmapSeverityRows = 4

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

var heatmapSeverityLabels = [HeatmapSeverityRows]string{
	HeatmapRowError: "ERR",
	HeatmapRowWarn:  "WRN",
	HeatmapRowInfo:  "INF",
	HeatmapRowDebug: "DBG",
}

// HeatmapRow holds per-second counts across the trailing 60-second window for
// one heatmap row along with its per-row Peak and Total.
type HeatmapRow struct {
	Label  string
	Counts [HeatmapBuckets]uint64
	Peak   uint64
	Total  uint64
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

// Bin aggregates the 60 one-second buckets into width columns (clamped to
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

// HeatmapSnapshot is a value-comparable point-in-time snapshot of the trailing
// 60-second receive-time severity heatmap computed from a filtered visible
// sequence of stored entries.
type HeatmapSnapshot struct {
	// WindowEndUnix is the Unix second representing the rightmost (`now`) bucket.
	WindowEndUnix int64
	// Rows holds the 4 fixed severity rows in order: ERR, WRN, INF, DBG.
	Rows [HeatmapSeverityRows]HeatmapRow
	// Total is the sum of all bucketed severity entries inside the 60s window.
	Total uint64
	// MaxColTotal is the highest single-second total across all 4 severity rows.
	MaxColTotal uint64
}

// NewHeatmapSnapshot returns an empty HeatmapSnapshot with canonical row labels
// and WindowEndUnix truncated to windowEnd.Unix().
func NewHeatmapSnapshot(windowEnd time.Time) HeatmapSnapshot {
	var snap HeatmapSnapshot
	if !windowEnd.IsZero() {
		snap.WindowEndUnix = windowEnd.Unix()
	}
	for i := range snap.Rows {
		snap.Rows[i].Label = heatmapSeverityLabels[i]
	}
	return snap
}

// HasActivity reports whether at least one entry fell inside the 60s window.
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

// HeatmapAccumulator accumulates StoredEntry values into a trailing 60-second
// receive-time severity HeatmapSnapshot. It performs no I/O and imports no UI
// or CLI packages, allowing callers to stream chunks from the filtered visible
// sequence (and discard stale runs via generation guards).
type HeatmapAccumulator struct {
	endSec int64
	hasEnd bool
	colSum [HeatmapBuckets]uint64
	snap   HeatmapSnapshot
}

// NewHeatmapAccumulator constructs an empty accumulator anchored at windowEnd
// (the newest 1-second `now` bucket; window spans [windowEnd-59s, windowEnd]).
func NewHeatmapAccumulator(windowEnd time.Time) HeatmapAccumulator {
	acc := HeatmapAccumulator{
		snap: NewHeatmapSnapshot(windowEnd),
	}
	if !windowEnd.IsZero() {
		acc.endSec = windowEnd.Unix()
		acc.hasEnd = true
	}
	return acc
}

// Add folds a single StoredEntry into the appropriate severity row and
// 1-second receive-time bucket. Entries with a zero ReceivedAt, outside the
// trailing 60-second window, or with parser.LevelUnknown are ignored and
// return false.
func (a *HeatmapAccumulator) Add(e StoredEntry) bool {
	if !a.hasEnd || e.ReceivedAt.IsZero() {
		return false
	}
	rowIdx, ok := severityRowIndex(e.Entry.Level)
	if !ok {
		return false
	}
	age := a.endSec - e.ReceivedAt.Unix()
	if age < 0 || age >= HeatmapBuckets {
		return false
	}
	bucketIdx := HeatmapBuckets - 1 - int(age)
	row := &a.snap.Rows[rowIdx]
	row.Counts[bucketIdx]++
	row.Total++
	if row.Counts[bucketIdx] > row.Peak {
		row.Peak = row.Counts[bucketIdx]
	}
	a.snap.Total++
	a.colSum[bucketIdx]++
	if a.colSum[bucketIdx] > a.snap.MaxColTotal {
		a.snap.MaxColTotal = a.colSum[bucketIdx]
	}
	return true
}

// AddSlice folds every entry in entries into the accumulator.
func (a *HeatmapAccumulator) AddSlice(entries []StoredEntry) {
	for i := range entries {
		a.Add(entries[i])
	}
}

// Snapshot returns the accumulated HeatmapSnapshot.
func (a HeatmapAccumulator) Snapshot() HeatmapSnapshot {
	return a.snap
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
