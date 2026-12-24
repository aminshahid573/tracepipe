package store

import (
	"math"
	"time"
)

const (
	// SparklineWindow is the trailing window duration in 1-second buckets.
	SparklineWindow = 60

	// SparklineMaxLevel is the highest normalized non-zero bar height level.
	// Level 0 is reserved strictly for empty buckets (Total == 0).
	SparklineMaxLevel = 8
)

// SparklineBucket holds volume and error counts for a single 1-second slice.
type SparklineBucket struct {
	Total  uint64
	Errors uint64
}

// SparklineSnapshot is a point-in-time view of the trailing 60-second
// ingestion window ordered oldest (index 0) to newest (index 59).
type SparklineSnapshot struct {
	Buckets     [SparklineWindow]SparklineBucket
	WindowTotal uint64
	WindowError uint64
	MaxTotal    uint64
	MaxError    uint64
}

// SparklineBin holds aggregated counts and normalized display intensity for a
// single rendered sparkline column.
type SparklineBin struct {
	Total     uint64
	Errors    uint64
	Level     uint8 // 0 = empty, 1..SparklineMaxLevel = scaled non-zero volume
	HasErrors bool
}

// Bin aggregates the 60 one-second buckets into width columns (clamped to
// [1, SparklineWindow]; returns nil when width <= 0) and scales each column's
// Level into 0..8 where 0 is strictly reserved for Total == 0 and 1..8 scales
// non-zero totals proportionally against the peak binned Total.
func (s SparklineSnapshot) Bin(width int) []SparklineBin {
	if width <= 0 {
		return nil
	}
	if width > SparklineWindow {
		width = SparklineWindow
	}

	bins := make([]SparklineBin, width)
	for i := 0; i < SparklineWindow; i++ {
		idx := (i * width) / SparklineWindow
		bins[idx].Total += s.Buckets[i].Total
		bins[idx].Errors += s.Buckets[i].Errors
	}

	var maxTotal uint64
	for i := range bins {
		if bins[i].Total > maxTotal {
			maxTotal = bins[i].Total
		}
		if bins[i].Errors > 0 {
			bins[i].HasErrors = true
		}
	}

	if maxTotal == 0 {
		return bins
	}

	for i := range bins {
		if bins[i].Total == 0 {
			continue
		}
		lvl := int(math.Ceil(float64(bins[i].Total) * float64(SparklineMaxLevel) / float64(maxTotal)))
		if lvl < 1 {
			lvl = 1
		}
		if lvl > SparklineMaxLevel {
			lvl = SparklineMaxLevel
		}
		bins[i].Level = uint8(lvl)
	}
	return bins
}

// SparklineSampler records per-second total and error counts across a fixed
// 60-second circular ring buffer with zero allocations after construction.
//
// SparklineSampler is not safe for concurrent use on its own; callers should
// synchronize Record/Clear with a write lock and may call Snapshot under a
// read lock because Snapshot is strictly read-only and never mutates sampler
// state.
type SparklineSampler struct {
	buckets     [SparklineWindow]SparklineBucket
	headIdx     int
	headSec     int64
	initialized bool
}

// NewSparklineSampler returns an empty SparklineSampler.
func NewSparklineSampler() *SparklineSampler {
	return &SparklineSampler{}
}

// Record increments the 1-second bucket containing at. Forward jumps advance
// and clear aged-out buckets in O(min(delta, SparklineWindow)); small backward
// clock jitter within the trailing 60 s updates the matching historical bucket
// without panicking, and timestamps older than 60 s behind headSec are ignored.
func (s *SparklineSampler) Record(at time.Time, isError bool) {
	if s == nil {
		return
	}
	sec := at.Unix()
	if !s.initialized {
		s.buckets = [SparklineWindow]SparklineBucket{}
		s.headIdx = 0
		s.headSec = sec
		s.initialized = true
		s.addAt(0, isError)
		return
	}

	if sec > s.headSec {
		delta := sec - s.headSec
		if delta >= SparklineWindow {
			s.buckets = [SparklineWindow]SparklineBucket{}
			s.headIdx = 0
		} else {
			for step := int64(1); step <= delta; step++ {
				s.headIdx = (s.headIdx + 1) % SparklineWindow
				s.buckets[s.headIdx] = SparklineBucket{}
			}
		}
		s.headSec = sec
		s.addAt(s.headIdx, isError)
		return
	}

	age := s.headSec - sec
	if age < 0 || age >= SparklineWindow {
		return
	}
	idx := (s.headIdx - int(age) + SparklineWindow) % SparklineWindow
	s.addAt(idx, isError)
}

func (s *SparklineSampler) addAt(idx int, isError bool) {
	s.buckets[idx].Total++
	if isError {
		s.buckets[idx].Errors++
	}
}

// Snapshot computes the decayed trailing 60-second window ending at now as a
// pure read-only copy without mutating sampler state. Safe to invoke under an
// RLock.
func (s *SparklineSampler) Snapshot(now time.Time) SparklineSnapshot {
	if s == nil || !s.initialized {
		return SparklineSnapshot{}
	}

	nowSec := now.Unix()
	if nowSec < s.headSec {
		nowSec = s.headSec
	}
	shift := nowSec - s.headSec
	if shift >= SparklineWindow {
		return SparklineSnapshot{}
	}

	var snap SparklineSnapshot
	for i := 0; i < SparklineWindow; i++ {
		bucketSec := nowSec - int64(SparklineWindow-1-i)
		if bucketSec > s.headSec {
			continue
		}
		age := s.headSec - bucketSec
		if age < 0 || age >= SparklineWindow {
			continue
		}
		srcIdx := (s.headIdx - int(age) + SparklineWindow) % SparklineWindow
		b := s.buckets[srcIdx]
		snap.Buckets[i] = b
		snap.WindowTotal += b.Total
		snap.WindowError += b.Errors
		if b.Total > snap.MaxTotal {
			snap.MaxTotal = b.Total
		}
		if b.Errors > snap.MaxError {
			snap.MaxError = b.Errors
		}
	}
	return snap
}

// Clear resets all buckets and marks the sampler uninitialized.
func (s *SparklineSampler) Clear() {
	if s == nil {
		return
	}
	s.buckets = [SparklineWindow]SparklineBucket{}
	s.headIdx = 0
	s.headSec = 0
	s.initialized = false
}
