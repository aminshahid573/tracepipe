package trace

import (
	"sort"
	"time"
)

// resolveSpanTiming applies the timing rules from docs/spec.md to a single span:
//   - If an explicit span start exists (HasStartTime), Start = StartTime.
//     If HasDuration is also true, End = Start + Duration; otherwise the span
//     is a point marker at Start.
//   - Otherwise, if Entry.HasTime is true and HasDuration is true, the log is
//     assumed written when the span ended: End = Time, Start = Time - Duration.
//   - Otherwise, if Entry.HasTime is true without a duration, the span is a
//     point marker at Time (Start = End = Time, Duration = 0).
//   - Otherwise, HasTiming is false (Duration is preserved if present, clamped
//     to >= 0).
func resolveSpanTiming(s *Span) {
	e := s.Entry.Entry

	dur := time.Duration(0)
	if e.HasDuration {
		dur = e.Duration
		if dur < 0 {
			dur = 0
		}
		s.Duration = dur
		s.IsPoint = false
	} else {
		s.Duration = 0
		s.IsPoint = true
	}

	switch {
	case e.HasStartTime:
		s.Start = e.StartTime
		if e.HasDuration {
			s.End = s.Start.Add(dur)
		} else {
			s.End = s.Start
		}
		s.HasTiming = true

	case e.HasTime:
		if e.HasDuration {
			s.End = e.Time
			s.Start = e.Time.Add(-dur)
		} else {
			s.Start = e.Time
			s.End = e.Time
		}
		s.HasTiming = true

	default:
		s.HasTiming = false
	}
}

// computeTimeline computes trace-wide Start, End, and Duration bounds across
// all timed spans, sets each timed span's Offset from Trace.Start, and computes
// each span's SelfTime.
func computeTimeline(t *Trace) {
	var minStart, maxEnd time.Time
	hasTimeline := false

	for _, s := range t.Spans {
		if !s.HasTiming {
			continue
		}
		if !hasTimeline {
			minStart = s.Start
			maxEnd = s.End
			hasTimeline = true
			continue
		}
		if s.Start.Before(minStart) {
			minStart = s.Start
		}
		if s.End.After(maxEnd) {
			maxEnd = s.End
		}
	}

	t.HasTimeline = hasTimeline
	if hasTimeline {
		t.Start = minStart
		t.End = maxEnd
		d := maxEnd.Sub(minStart)
		if d < 0 {
			d = 0
		}
		t.Duration = d
	}

	for _, s := range t.Spans {
		if s.HasTiming && hasTimeline {
			off := s.Start.Sub(minStart)
			if off < 0 {
				off = 0
			}
			s.Offset = off
		} else {
			s.Offset = 0
		}
		s.SelfTime = computeSelfTime(s)
	}
}

type timeInterval struct {
	start time.Time
	end   time.Time
}

// computeSelfTime returns the portion of s.Duration not covered by direct timed
// children. Each direct child's interval is clamped to [s.Start, s.End] before
// computing the merged union so clock skew or overlapping siblings can never
// double-subtract or produce a negative SelfTime.
func computeSelfTime(s *Span) time.Duration {
	if s.IsPoint || s.Duration <= 0 {
		return 0
	}
	if !s.HasTiming || len(s.Children) == 0 {
		return s.Duration
	}

	var intervals []timeInterval
	for _, c := range s.Children {
		if !c.HasTiming || c.IsPoint || c.Duration <= 0 {
			continue
		}
		cs := c.Start
		if cs.Before(s.Start) {
			cs = s.Start
		}
		ce := c.End
		if ce.After(s.End) {
			ce = s.End
		}
		if !ce.After(cs) {
			continue
		}
		intervals = append(intervals, timeInterval{start: cs, end: ce})
	}

	if len(intervals) == 0 {
		return s.Duration
	}

	sort.Slice(intervals, func(i, j int) bool {
		if cmp := intervals[i].start.Compare(intervals[j].start); cmp != 0 {
			return cmp < 0
		}
		return intervals[i].end.Before(intervals[j].end)
	})

	var covered time.Duration
	curStart := intervals[0].start
	curEnd := intervals[0].end
	for i := 1; i < len(intervals); i++ {
		iv := intervals[i]
		if !iv.start.After(curEnd) {
			if iv.end.After(curEnd) {
				curEnd = iv.end
			}
			continue
		}
		covered += curEnd.Sub(curStart)
		curStart = iv.start
		curEnd = iv.end
	}
	covered += curEnd.Sub(curStart)

	self := s.Duration - covered
	if self < 0 {
		return 0
	}
	return self
}
