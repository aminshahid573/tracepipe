package waterfall

import (
	"fmt"
	"math"
	"time"
)

// BarGeometry describes the half-open column range [StartCol, EndCol) of a
// span bar or point marker within a barWidth-column timeline track.
// Whenever Visible is true, 0 <= StartCol < EndCol <= barWidth always holds.
type BarGeometry struct {
	Visible  bool
	IsPoint  bool
	StartCol int
	EndCol   int
}

// ComputeBar maps a span's resolved offset and duration onto [0, barWidth).
//
// Rules:
//   - Untimed spans (!hasTiming) or barWidth <= 0 produce Visible == false.
//   - Clock skew (offset < 0, offset >= traceDur, or offset+dur > traceDur) is
//     clamped strictly within [0, barWidth).
//   - Point markers (isPoint || dur <= 0) occupy a single cell [StartCol, StartCol+1).
//   - Positive-duration spans (!isPoint && dur > 0) always occupy at least 1
//     cell (StartCol < EndCol) even when dur << traceDur.
func ComputeBar(
	traceDur time.Duration,
	offset time.Duration,
	dur time.Duration,
	hasTiming bool,
	isPoint bool,
	barWidth int,
) BarGeometry {
	if !hasTiming || barWidth <= 0 {
		return BarGeometry{}
	}

	if dur < 0 {
		dur = 0
	}
	point := isPoint || dur == 0

	if traceDur <= 0 {
		return BarGeometry{
			Visible:  true,
			IsPoint:  point,
			StartCol: 0,
			EndCol:   1,
		}
	}

	// Clamp start/end instants to [0, traceDur] to guard against clock skew.
	startOff := offset
	endOff := offset + dur
	if startOff < 0 {
		startOff = 0
	}
	if endOff < startOff {
		endOff = startOff
	}
	if startOff > traceDur {
		startOff = traceDur
	}
	if endOff > traceDur {
		endOff = traceDur
	}

	totalF := float64(traceDur)
	widthF := float64(barWidth)

	startCol := int(math.Floor((float64(startOff) / totalF) * widthF))
	if startCol < 0 {
		startCol = 0
	}
	if startCol >= barWidth {
		startCol = barWidth - 1
	}

	if point {
		return BarGeometry{
			Visible:  true,
			IsPoint:  true,
			StartCol: startCol,
			EndCol:   startCol + 1,
		}
	}

	endCol := int(math.Ceil((float64(endOff) / totalF) * widthF))
	if endCol <= startCol {
		endCol = startCol + 1
	}
	if endCol > barWidth {
		endCol = barWidth
	}
	if startCol >= endCol {
		startCol = endCol - 1
	}

	return BarGeometry{
		Visible:  true,
		IsPoint:  false,
		StartCol: startCol,
		EndCol:   endCol,
	}
}

// FormatDuration formats a span or trace duration compactly for waterfall
// columns and rulers.
func FormatDuration(d time.Duration) string {
	if d == 0 {
		return "0ms"
	}

	neg := false
	if d < 0 {
		neg = true
		if d == math.MinInt64 {
			d = math.MaxInt64
		} else {
			d = -d
		}
	}

	var out string
	switch {
	case d < time.Microsecond:
		out = "<1us"
	case d < time.Millisecond:
		out = fmt.Sprintf("%dus", d/time.Microsecond)
	case d < 10*time.Millisecond:
		tenths := (d + 50*time.Microsecond) / (100 * time.Microsecond)
		if tenths >= 100 {
			out = "10ms"
		} else if tenths%10 == 0 {
			out = fmt.Sprintf("%dms", tenths/10)
		} else {
			out = fmt.Sprintf("%d.%dms", tenths/10, tenths%10)
		}
	case d < time.Second:
		ms := (d + 500*time.Microsecond) / time.Millisecond
		if ms >= 1000 {
			out = "1.0s"
		} else {
			out = fmt.Sprintf("%dms", ms)
		}
	case d < time.Minute:
		tenths := (d + 50*time.Millisecond) / (100 * time.Millisecond)
		if tenths >= 600 {
			out = "1m00s"
		} else {
			out = fmt.Sprintf("%d.%ds", tenths/10, tenths%10)
		}
	case d < time.Hour:
		mins := d / time.Minute
		secs := (d % time.Minute) / time.Second
		out = fmt.Sprintf("%dm%02ds", mins, secs)
	default:
		hrs := d / time.Hour
		mins := (d % time.Hour) / time.Minute
		out = fmt.Sprintf("%dh%02dm", hrs, mins)
	}

	if neg {
		return "-" + out
	}
	return out
}

// FormatOffset formats a span's start offset relative to trace start.
func FormatOffset(d time.Duration) string {
	if d < 0 {
		return FormatDuration(d)
	}
	return "+" + FormatDuration(d)
}

// FormatTimeRuler renders an ASCII time-axis header of exact width cells for
// the timeline bar column (0ms at left, optional midpoint, total duration at
// right).
func FormatTimeRuler(traceDur time.Duration, hasTimeline bool, width int) string {
	if width <= 0 {
		return ""
	}
	if !hasTimeline {
		return padRight("TIMELINE", width)
	}
	if traceDur <= 0 {
		return padRight("0ms", width)
	}

	left := "0ms"
	right := FormatDuration(traceDur)
	if len(left)+1+len(right) > width {
		return padRight(right, width)
	}

	buf := make([]byte, width)
	for i := range buf {
		buf[i] = ' '
	}
	copy(buf[0:], left)
	rightStart := width - len(right)
	copy(buf[rightStart:], right)

	// Place a midpoint label when there is comfortable breathing room on both sides.
	if width >= 22 {
		mid := FormatDuration(traceDur / 2)
		midStart := (width - len(mid)) / 2
		if midStart >= len(left)+2 && midStart+len(mid)+2 <= rightStart {
			copy(buf[midStart:], mid)
		}
	}

	return string(buf)
}
