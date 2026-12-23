package ingest

import (
	"bufio"
	"errors"
	"io"
	"unicode/utf8"
)

// DefaultMaxLineBytes is the default maximum byte length retained per line (1 MiB).
const DefaultMaxLineBytes = 1 << 20

const defaultReadBufSize = 64 * 1024

// ErrNilReader is returned when Next is called on a LineReader with a nil io.Reader.
var ErrNilReader = errors.New("ingest: nil reader")

// Line is a single line read from an input stream.
//
// Blank lines are returned (not skipped) with empty Text and Raw so downstream
// stages such as multiline grouping can observe line boundaries.
// LineNum starts at 1 and increments by 1 for each line returned.
type Line struct {
	// Text is the control-sequence-stripped line without trailing \r or \n.
	Text string
	// Raw is the original (possibly truncated) line before control-sequence
	// stripping, without trailing \r or \n. Callers must sanitize Raw before
	// rendering or copying it to a terminal.
	Raw string
	// LineNum is the 1-based line number in the input stream.
	LineNum int64
	// Truncated reports whether the raw line exceeded the reader's byte limit.
	Truncated bool
}

// LineReader reads lines of arbitrary length from an io.Reader with bounded
// memory, truncating lines that exceed its byte limit and stripping control
// sequences into Line.Text while retaining Line.Raw.
type LineReader struct {
	br           *bufio.Reader
	maxLineBytes int
	lineNum      int64
	eof          bool
	buf          []byte
}

// NewLineReader returns a LineReader using DefaultMaxLineBytes (1 MiB).
func NewLineReader(r io.Reader) *LineReader {
	return NewLineReaderWithLimit(r, DefaultMaxLineBytes)
}

// NewLineReaderWithLimit returns a LineReader that truncates lines longer than
// maxLineBytes. If maxLineBytes <= 0, DefaultMaxLineBytes is used.
func NewLineReaderWithLimit(r io.Reader, maxLineBytes int) *LineReader {
	return newLineReader(r, maxLineBytes, defaultReadBufSize)
}

func newLineReader(r io.Reader, maxLineBytes int, readBufSize int) *LineReader {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	if readBufSize <= 0 {
		readBufSize = defaultReadBufSize
	}
	var br *bufio.Reader
	if r != nil {
		br = bufio.NewReaderSize(r, readBufSize)
	}
	return &LineReader{
		br:           br,
		maxLineBytes: maxLineBytes,
	}
}

// Next reads and returns the next line from the stream.
//
// On a clean end-of-stream it returns Line{}, io.EOF. A final line without a
// trailing newline is returned with err == nil, and the subsequent call returns
// io.EOF. Blank lines are returned as empty Line values rather than skipped.
func (lr *LineReader) Next() (Line, error) {
	if lr == nil || lr.br == nil {
		return Line{}, ErrNilReader
	}
	if lr.eof {
		return Line{}, io.EOF
	}

	// Keep up to maxLineBytes + utf8.UTFMax bytes before discarding so we can
	// both trim a boundary-split \r\n accurately and avoid splitting a valid
	// multi-byte UTF-8 rune on truncation.
	capLimit := lr.maxLineBytes + utf8.UTFMax
	lr.buf = lr.buf[:0]
	discarded := false
	hasNewline := false

	for {
		chunk, err := lr.br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			lr.buf, discarded = appendCapped(lr.buf, chunk, capLimit, discarded)
			continue
		}

		if err == nil {
			// chunk ends with '\n'.
			chunk = chunk[:len(chunk)-1]
			hasNewline = true
			lr.buf, discarded = appendCapped(lr.buf, chunk, capLimit, discarded)
			break
		}

		if errors.Is(err, io.EOF) {
			lr.eof = true
			if len(chunk) > 0 {
				lr.buf, discarded = appendCapped(lr.buf, chunk, capLimit, discarded)
			}
			if len(lr.buf) == 0 && !discarded {
				return Line{}, io.EOF
			}
			break
		}

		return Line{}, err
	}

	if hasNewline && !discarded && len(lr.buf) > 0 && lr.buf[len(lr.buf)-1] == '\r' {
		lr.buf = lr.buf[:len(lr.buf)-1]
	}

	truncated := discarded || len(lr.buf) > lr.maxLineBytes
	out := lr.buf
	if truncated {
		out = truncateUTF8(out, lr.maxLineBytes)
	}

	raw := string(out)
	text := StripLineControl(raw)

	// Release oversized backing arrays after unusually large lines so one
	// giant line does not pin 1 MiB for the lifetime of the reader.
	if cap(lr.buf) > defaultReadBufSize {
		lr.buf = nil
	}

	lr.lineNum++
	return Line{
		Text:      text,
		Raw:       raw,
		LineNum:   lr.lineNum,
		Truncated: truncated,
	}, nil
}

func appendCapped(dst, src []byte, capLimit int, discarded bool) ([]byte, bool) {
	if discarded || len(src) == 0 {
		if len(src) > 0 {
			return dst, true
		}
		return dst, discarded
	}
	remain := capLimit - len(dst)
	if len(src) <= remain {
		return append(dst, src...), false
	}
	if remain > 0 {
		dst = append(dst, src[:remain]...)
	}
	return dst, true
}

func truncateUTF8(b []byte, limit int) []byte {
	if len(b) <= limit {
		return b
	}
	cut := b[:limit]
	for i := 1; i < utf8.UTFMax && i <= len(cut); i++ {
		start := len(cut) - i
		if utf8.RuneStart(cut[start]) {
			r, size := utf8.DecodeRune(cut[start:])
			if r == utf8.RuneError && size == 1 {
				if fullR, fullSize := utf8.DecodeRune(b[start:]); fullR != utf8.RuneError && fullSize > i {
					return cut[:start]
				}
			}
			break
		}
	}
	return cut
}
