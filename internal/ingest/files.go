package ingest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

var (
	// ErrNilTransform is returned when OpenFiles or NewFileMerger is called
	// with a nil RecordTransform function.
	ErrNilTransform = errors.New("ingest: nil transform")

	// ErrClosed is returned when Next is called on a FileMerger after Close.
	ErrClosed = errors.New("ingest: merger closed")
)

// FileSource describes a named input stream for multi-file chronological merge.
//
// Name is attached verbatim to each Record.Source before invoking the
// RecordTransform callback and is treated as untrusted input; downstream
// consumers (such as parser.Entry) must sanitize it before rendering or
// copying to a terminal.
type FileSource struct {
	Name   string
	Reader io.Reader
	Closer io.Closer
}

// RecordTransform converts a Record produced by a per-file RecordReader into
// a caller-defined item T and returns the item's resolved timestamp (and
// whether one was present) for chronological merge ordering.
type RecordTransform[T any] func(Record) (item T, ts time.Time, hasTime bool)

type mergeSource[T any] struct {
	index       int
	name        string
	rr          *RecordReader
	closer      io.Closer
	head        T
	hasKeyTime  bool
	keyTime     time.Time
	hasLastTime bool
	lastTime    time.Time
}

// FileMerger merges records from multiple input files or streams in
// chronological order using a streaming k-way min-heap with O(K) memory for K
// sources. Each source uses its own RecordReader so prefix stripping and
// multiline grouping stay isolated per file.
//
// Ordering rules:
//   - Timestamped entries are ordered chronologically by UTC instant.
//   - Equal timestamps break ties deterministically by input file order.
//   - Entries without a timestamp after a previous entry of the same file
//     inherit that previous entry's sort key and stay immediately after it.
//   - Leading entries without a timestamp (before any timestamped entry has
//     been seen in that file) sort before timestamped entries, ordered by
//     input file order and intra-file line order.
//
// Ownership and lifecycle:
//   - The caller owns Close() and must call it to release underlying resources.
//   - Close() is idempotent and closes all source closers, joining any close
//     errors with errors.Join.
//   - Calling Next() after Close() returns ErrClosed.
type FileMerger[T any] struct {
	sources       []*mergeSource[T]
	transform     RecordTransform[T]
	heap          []*mergeSource[T]
	nextPrimeIdx  int
	pendingRefill *mergeSource[T]
	closed        bool
}

// OpenFiles opens every path in paths and returns a FileMerger that merges
// their records chronologically. If any path fails to open or is a directory,
// all files opened earlier in the call are closed before returning the error.
//
// The caller owns Close() on the returned FileMerger.
func OpenFiles[T any](paths []string, transform RecordTransform[T]) (*FileMerger[T], error) {
	if transform == nil {
		return nil, ErrNilTransform
	}
	if len(paths) == 0 {
		return NewFileMerger[T](nil, transform)
	}

	sources := make([]FileSource, 0, len(paths))
	opened := make([]*os.File, 0, len(paths))
	closeOpened := func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}

	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			closeOpened()
			return nil, fmt.Errorf("ingest: open %s: %w", path, err)
		}
		info, err := f.Stat()
		if err != nil {
			_ = f.Close()
			closeOpened()
			return nil, fmt.Errorf("ingest: stat %s: %w", path, err)
		}
		if info.IsDir() {
			_ = f.Close()
			closeOpened()
			return nil, fmt.Errorf("ingest: %s is a directory", path)
		}
		opened = append(opened, f)
		sources = append(sources, FileSource{
			Name:   path,
			Reader: f,
			Closer: f,
		})
	}

	merger, err := NewFileMerger(sources, transform)
	if err != nil {
		closeOpened()
		return nil, err
	}
	return merger, nil
}

// NewFileMerger returns a FileMerger over sources. If transform is nil it
// returns ErrNilTransform; if any source has a nil Reader it returns
// ErrNilReader (leaving ownership of any closers with the caller on error).
//
// Once NewFileMerger succeeds, the caller owns Close() on the returned merger.
func NewFileMerger[T any](sources []FileSource, transform RecordTransform[T]) (*FileMerger[T], error) {
	if transform == nil {
		return nil, ErrNilTransform
	}

	ms := make([]*mergeSource[T], 0, len(sources))
	for i, src := range sources {
		if src.Reader == nil {
			return nil, ErrNilReader
		}
		ms = append(ms, &mergeSource[T]{
			index:  i,
			name:   src.Name,
			rr:     NewRecordReader(src.Reader),
			closer: src.Closer,
		})
	}

	return &FileMerger[T]{
		sources:   ms,
		transform: transform,
		heap:      make([]*mergeSource[T], 0, len(ms)),
	}, nil
}

// Next returns the next chronologically merged item across all sources.
//
// On clean exhaustion of all sources, Next returns the zero value of T and
// io.EOF. Calling Next after Close returns ErrClosed. If a source returns a
// read error, that source is retired and the wrapped error is returned; any
// remaining healthy sources can still be drained by subsequent Next calls.
func (m *FileMerger[T]) Next() (T, error) {
	var zero T
	if m == nil {
		return zero, ErrNilReader
	}
	if m.closed {
		return zero, ErrClosed
	}

	for m.nextPrimeIdx < len(m.sources) {
		src := m.sources[m.nextPrimeIdx]
		m.nextPrimeIdx++
		ok, err := m.advanceSource(src)
		if err != nil {
			return zero, wrapSourceErr(src.name, err)
		}
		if ok {
			m.heapPush(src)
		}
	}

	if m.pendingRefill != nil {
		src := m.pendingRefill
		m.pendingRefill = nil
		ok, err := m.advanceSource(src)
		if err != nil {
			return zero, wrapSourceErr(src.name, err)
		}
		if ok {
			m.heapPush(src)
		}
	}

	if len(m.heap) == 0 {
		return zero, io.EOF
	}

	src := m.heapPop()
	item := src.head
	src.head = zero
	m.pendingRefill = src
	return item, nil
}

// Close releases all underlying source closers. It is safe to call multiple
// times; subsequent calls are no-ops returning nil. Calling Next after Close
// returns ErrClosed.
func (m *FileMerger[T]) Close() error {
	if m == nil || m.closed {
		return nil
	}
	m.closed = true
	m.pendingRefill = nil
	m.heap = nil

	var zero T
	var errs []error
	for _, src := range m.sources {
		src.head = zero
		if src.closer != nil {
			if err := src.closer.Close(); err != nil {
				errs = append(errs, err)
			}
			src.closer = nil
		}
	}
	return errors.Join(errs...)
}

func (m *FileMerger[T]) advanceSource(src *mergeSource[T]) (bool, error) {
	rec, err := src.rr.Next()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		return false, err
	}

	rec.Source = src.name
	item, ts, hasTime := m.transform(rec)
	src.head = item
	if hasTime {
		// Strip monotonic clock readings so wall-clock UTC instants define a
		// strict total order even if callers mix time.Now() with parsed times.
		ts = ts.Round(0)
		src.lastTime = ts
		src.hasLastTime = true
		src.keyTime = ts
		src.hasKeyTime = true
	} else {
		src.keyTime = src.lastTime
		src.hasKeyTime = src.hasLastTime
	}
	return true, nil
}

func (m *FileMerger[T]) heapPush(src *mergeSource[T]) {
	m.heap = append(m.heap, src)
	i := len(m.heap) - 1
	for i > 0 {
		parent := (i - 1) / 2
		if !lessSource(m.heap[i], m.heap[parent]) {
			break
		}
		m.heap[i], m.heap[parent] = m.heap[parent], m.heap[i]
		i = parent
	}
}

func (m *FileMerger[T]) heapPop() *mergeSource[T] {
	n := len(m.heap) - 1
	top := m.heap[0]
	m.heap[0] = m.heap[n]
	m.heap[n] = nil
	m.heap = m.heap[:n]

	i := 0
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && lessSource(m.heap[right], m.heap[left]) {
			smallest = right
		}
		if !lessSource(m.heap[smallest], m.heap[i]) {
			break
		}
		m.heap[i], m.heap[smallest] = m.heap[smallest], m.heap[i]
		i = smallest
	}
	return top
}

func lessSource[T any](a, b *mergeSource[T]) bool {
	if a.hasKeyTime != b.hasKeyTime {
		return !a.hasKeyTime
	}
	if a.hasKeyTime {
		if cmp := a.keyTime.Compare(b.keyTime); cmp != 0 {
			return cmp < 0
		}
	}
	return a.index < b.index
}

func wrapSourceErr(name string, err error) error {
	if name == "" {
		return fmt.Errorf("ingest: read source: %w", err)
	}
	return fmt.Errorf("ingest: read %s: %w", name, err)
}
