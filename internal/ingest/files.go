package ingest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"
	"unicode/utf8"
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

const (
	// DefaultFollowPollInterval is the default polling interval for FileFollower
	// after the initial chronological merge reaches EOF.
	DefaultFollowPollInterval = 100 * time.Millisecond

	// DefaultFollowIdleFlush is how long FileFollower waits after the most recent
	// line in a file before flushing a pending multiline-grouped record.
	DefaultFollowIdleFlush = 100 * time.Millisecond
)

// FollowOptions configures FileFollower polling, multiline idle-flush, and
// per-line truncation limits.
type FollowOptions struct {
	// PollInterval controls how often followed files are checked for appended
	// lines, truncation, or rotation. Values <= 0 default to DefaultFollowPollInterval.
	PollInterval time.Duration

	// IdleFlush controls how long a pending grouped record waits for a
	// multiline continuation before being emitted. Values <= 0 default to
	// DefaultFollowIdleFlush.
	IdleFlush time.Duration

	// MaxLineBytes caps retained bytes per line. Values <= 0 default to
	// DefaultMaxLineBytes (1 MiB).
	MaxLineBytes int
}

type tailFile struct {
	path             string
	f                *os.File
	info             os.FileInfo
	offset           int64
	buf              []byte
	bufStart         int
	bufEnd           int
	partial          []byte
	partialDiscarded bool
	maxLineBytes     int
	lineNum          int64
}

func newTailFile(path string, f *os.File, info os.FileInfo, maxLineBytes int) *tailFile {
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}
	return &tailFile{
		path:         path,
		f:            f,
		info:         info,
		buf:          make([]byte, defaultReadBufSize),
		maxLineBytes: maxLineBytes,
	}
}

// nextLine returns the next newline-terminated line from the currently open
// file handle. When no complete line is currently available (at EOF), it
// retains any trailing partial bytes for future reads and returns (Line{}, false, nil).
func (tf *tailFile) nextLine() (Line, bool, error) {
	if tf == nil || tf.f == nil {
		return Line{}, false, nil
	}

	capLimit := tf.maxLineBytes + utf8.UTFMax
	for {
		if tf.bufStart < tf.bufEnd {
			slice := tf.buf[tf.bufStart:tf.bufEnd]
			if nl := bytes.IndexByte(slice, '\n'); nl >= 0 {
				tf.partial, tf.partialDiscarded = appendCapped(tf.partial, slice[:nl], capLimit, tf.partialDiscarded)
				tf.bufStart += nl + 1
				return tf.finishPartial(true), true, nil
			}
			tf.partial, tf.partialDiscarded = appendCapped(tf.partial, slice, capLimit, tf.partialDiscarded)
			tf.bufStart = 0
			tf.bufEnd = 0
		}

		n, err := tf.f.Read(tf.buf)
		if n > 0 {
			tf.offset += int64(n)
			tf.bufStart = 0
			tf.bufEnd = n
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return Line{}, false, nil
			}
			return Line{}, false, err
		}
		return Line{}, false, nil
	}
}

func (tf *tailFile) finishPartial(hasNewline bool) Line {
	if hasNewline && !tf.partialDiscarded && len(tf.partial) > 0 && tf.partial[len(tf.partial)-1] == '\r' {
		tf.partial = tf.partial[:len(tf.partial)-1]
	}

	truncated := tf.partialDiscarded || len(tf.partial) > tf.maxLineBytes
	out := tf.partial
	if truncated {
		out = truncateUTF8(out, tf.maxLineBytes)
	}

	raw := string(out)
	text := StripLineControl(raw)

	if cap(tf.partial) > defaultReadBufSize {
		tf.partial = nil
	} else {
		tf.partial = tf.partial[:0]
	}
	tf.partialDiscarded = false

	tf.lineNum++
	return Line{
		Text:      text,
		Raw:       raw,
		LineNum:   tf.lineNum,
		Truncated: truncated,
	}
}

func (tf *tailFile) flushPartial() (Line, bool) {
	if tf == nil || (len(tf.partial) == 0 && !tf.partialDiscarded) {
		return Line{}, false
	}
	return tf.finishPartial(false), true
}

func (tf *tailFile) resetState() {
	tf.offset = 0
	tf.bufStart = 0
	tf.bufEnd = 0
	if cap(tf.partial) > defaultReadBufSize {
		tf.partial = nil
	} else {
		tf.partial = tf.partial[:0]
	}
	tf.partialDiscarded = false
	tf.lineNum = 0
}

func (tf *tailFile) close() error {
	if tf == nil || tf.f == nil {
		return nil
	}
	err := tf.f.Close()
	tf.f = nil
	tf.info = nil
	return err
}

type followSource[T any] struct {
	index        int
	name         string
	tf           *tailFile
	grouper      *Grouper
	queue        []Record
	initialEOF   bool
	head         T
	hasKeyTime   bool
	keyTime      time.Time
	hasLastTime  bool
	lastTime     time.Time
	lastActivity time.Time
}

type followEmitted[T any] struct {
	item       T
	hasKeyTime bool
	keyTime    time.Time
	sourceIdx  int
	seq        int
}

// FileFollower merges records from multiple input files chronologically to
// initial EOF and then keeps tailing all supplied files for appended lines,
// in-place truncation, and rename/replace rotation until the context is
// canceled or Close is called.
//
// Ownership and lifecycle:
//   - The caller owns Close() and must call it to release underlying file handles.
//   - Close() is idempotent and joins any close errors with errors.Join.
//   - Calling Run() after Close() returns ErrClosed.
type FileFollower[T any] struct {
	mu           sync.Mutex
	sources      []*followSource[T]
	transform    RecordTransform[T]
	pollInterval time.Duration
	idleFlush    time.Duration
	closed       bool
}

// OpenFilesFollow opens every path in paths and returns a FileFollower that
// first merges their existing records chronologically and then tails all files
// for appended lines, truncation, and rotation. If any path fails to open or is
// a directory, all files opened earlier in the call are closed before returning
// the error.
//
// The caller owns Close() on the returned FileFollower.
func OpenFilesFollow[T any](paths []string, transform RecordTransform[T], opts FollowOptions) (*FileFollower[T], error) {
	if transform == nil {
		return nil, ErrNilTransform
	}

	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = DefaultFollowPollInterval
	}
	idleFlush := opts.IdleFlush
	if idleFlush <= 0 {
		idleFlush = DefaultFollowIdleFlush
	}
	maxLineBytes := opts.MaxLineBytes
	if maxLineBytes <= 0 {
		maxLineBytes = DefaultMaxLineBytes
	}

	sources := make([]*followSource[T], 0, len(paths))
	closeOpened := func() {
		for _, src := range sources {
			_ = src.tf.close()
		}
	}

	for i, path := range paths {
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
		sources = append(sources, &followSource[T]{
			index:   i,
			name:    path,
			tf:      newTailFile(path, f, info, maxLineBytes),
			grouper: NewGrouper(),
		})
	}

	return &FileFollower[T]{
		sources:      sources,
		transform:    transform,
		pollInterval: pollInterval,
		idleFlush:    idleFlush,
	}, nil
}

// Run drains all files in chronological order to initial EOF and then polls all
// files for appended lines, truncation, and rotation until ctx is canceled,
// emit returns an error, or Close is called.
func (f *FileFollower[T]) Run(ctx context.Context, emit func(T) error) error {
	if f == nil {
		return ErrNilReader
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if f.isClosed() {
		return ErrClosed
	}

	if err := f.runInitialMerge(ctx, emit); err != nil {
		return err
	}

	ticker := time.NewTicker(f.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-ticker.C:
			if f.isClosed() {
				return ErrClosed
			}
			if err := f.pollOnce(ctx, now, emit); err != nil {
				return err
			}
		}
	}
}

// Close releases all open file handles. It is safe to call multiple times;
// subsequent calls are no-ops returning nil.
func (f *FileFollower[T]) Close() error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	sources := f.sources
	f.mu.Unlock()

	var zero T
	var errs []error
	for _, src := range sources {
		src.head = zero
		if err := src.tf.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (f *FileFollower[T]) isClosed() bool {
	f.mu.Lock()
	closed := f.closed
	f.mu.Unlock()
	return closed
}

func (f *FileFollower[T]) runInitialMerge(ctx context.Context, emit func(T) error) error {
	heap := make([]*followSource[T], 0, len(f.sources))
	for _, src := range f.sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := f.advanceInitial(src)
		if err != nil {
			return wrapSourceErr(src.name, err)
		}
		if ok {
			heap = followHeapPush(heap, src)
		}
	}

	var zero T
	for len(heap) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var src *followSource[T]
		heap, src = followHeapPop(heap)
		item := src.head
		src.head = zero
		if emit != nil {
			if err := emit(item); err != nil {
				return err
			}
		}
		ok, err := f.advanceInitial(src)
		if err != nil {
			return wrapSourceErr(src.name, err)
		}
		if ok {
			heap = followHeapPush(heap, src)
		}
	}
	return nil
}

func (f *FileFollower[T]) advanceInitial(src *followSource[T]) (bool, error) {
	for len(src.queue) == 0 {
		if src.initialEOF {
			return false, nil
		}
		line, ok, err := src.tf.nextLine()
		if err != nil {
			return false, err
		}
		if !ok {
			src.initialEOF = true
			src.queue = append(src.queue, src.grouper.Flush()...)
			continue
		}
		src.queue = append(src.queue, src.grouper.Push(line)...)
	}

	rec := src.queue[0]
	src.queue[0] = Record{}
	src.queue = src.queue[1:]
	if len(src.queue) == 0 {
		src.queue = src.queue[:0]
	}

	rec.Source = src.name
	item, ts, hasTime := f.transform(rec)
	src.head = item
	if hasTime {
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

func (f *FileFollower[T]) pollOnce(ctx context.Context, now time.Time, emit func(T) error) error {
	var batch []followEmitted[T]
	seq := 0

	appendRecs := func(src *followSource[T], recs []Record) {
		for _, rec := range recs {
			rec.Source = src.name
			item, ts, hasTime := f.transform(rec)
			var keyTime time.Time
			var hasKeyTime bool
			if hasTime {
				ts = ts.Round(0)
				src.lastTime = ts
				src.hasLastTime = true
				keyTime = ts
				hasKeyTime = true
			} else {
				keyTime = src.lastTime
				hasKeyTime = src.hasLastTime
			}
			batch = append(batch, followEmitted[T]{
				item:       item,
				hasKeyTime: hasKeyTime,
				keyTime:    keyTime,
				sourceIdx:  src.index,
				seq:        seq,
			})
			seq++
		}
	}

	for _, src := range f.sources {
		if err := ctx.Err(); err != nil {
			return err
		}
		recs, readAny := pollFollowSource(ctx, src, now, f.idleFlush)
		if len(recs) > 0 {
			appendRecs(src, recs)
		}
		if readAny {
			src.lastActivity = now
		}
	}

	if len(batch) == 0 {
		return nil
	}

	if len(batch) > 1 {
		sort.SliceStable(batch, func(i, j int) bool {
			a, b := batch[i], batch[j]
			if a.hasKeyTime != b.hasKeyTime {
				return !a.hasKeyTime
			}
			if a.hasKeyTime {
				if cmp := a.keyTime.Compare(b.keyTime); cmp != 0 {
					return cmp < 0
				}
			}
			if a.sourceIdx != b.sourceIdx {
				return a.sourceIdx < b.sourceIdx
			}
			return a.seq < b.seq
		})
	}

	for _, entry := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		if emit != nil {
			if err := emit(entry.item); err != nil {
				return err
			}
		}
	}
	return nil
}

func pollFollowSource[T any](ctx context.Context, src *followSource[T], now time.Time, idleFlush time.Duration) ([]Record, bool) {
	var recs []Record
	readAny := false

	drainOpen := func() {
		for ctx.Err() == nil && src.tf.f != nil {
			line, ok, err := src.tf.nextLine()
			if err != nil || !ok {
				break
			}
			readAny = true
			recs = append(recs, src.grouper.Push(line)...)
		}
	}

	drainOpen()
	if ctx.Err() != nil {
		return recs, readAny
	}

	pathInfo, pathErr := os.Stat(src.tf.path)
	if src.tf.f == nil {
		// Previously unavailable file: attempt to open if it now exists.
		if pathErr == nil && !pathInfo.IsDir() {
			if reopenTailFile(src.tf) {
				drainOpen()
			}
		}
	} else if pathErr == nil && !os.SameFile(src.tf.info, pathInfo) {
		// File was rotated / replaced at path: drain any final lines from the
		// old descriptor, flush pending partial and grouper state, then switch
		// to the replacement file at offset 0.
		if !pathInfo.IsDir() {
			drainOpen()
			if line, ok := src.tf.flushPartial(); ok {
				readAny = true
				recs = append(recs, src.grouper.Push(line)...)
			}
			recs = append(recs, src.grouper.Flush()...)
			if reopenTailFile(src.tf) {
				drainOpen()
			}
		}
	} else if pathErr == nil {
		// Same file: detect in-place truncation (e.g. copytruncate / > file).
		if fdInfo, fdErr := src.tf.f.Stat(); fdErr == nil && fdInfo.Size() < src.tf.offset {
			if line, ok := src.tf.flushPartial(); ok {
				readAny = true
				recs = append(recs, src.grouper.Push(line)...)
			}
			recs = append(recs, src.grouper.Flush()...)
			if _, seekErr := src.tf.f.Seek(0, io.SeekStart); seekErr == nil {
				src.tf.resetState()
				drainOpen()
			}
		}
	}
	// If pathErr != nil (for example os.ErrNotExist during rename-based
	// rotation), keep the old descriptor open so any final writes to the
	// unlinked inode are still drained until the new file appears at path.

	if !readAny && src.grouper.HasPending() && now.Sub(src.lastActivity) >= idleFlush {
		recs = append(recs, src.grouper.Flush()...)
	}

	return recs, readAny
}

func reopenTailFile(tf *tailFile) bool {
	newF, err := os.Open(tf.path)
	if err != nil {
		return false
	}
	newInfo, err := newF.Stat()
	if err != nil || newInfo.IsDir() {
		_ = newF.Close()
		return false
	}
	if tf.info != nil && os.SameFile(tf.info, newInfo) {
		_ = newF.Close()
		return false
	}
	if tf.f != nil {
		_ = tf.f.Close()
	}
	tf.f = newF
	tf.info = newInfo
	tf.resetState()
	return true
}

func followHeapPush[T any](h []*followSource[T], src *followSource[T]) []*followSource[T] {
	h = append(h, src)
	i := len(h) - 1
	for i > 0 {
		parent := (i - 1) / 2
		if !lessFollowSource(h[i], h[parent]) {
			break
		}
		h[i], h[parent] = h[parent], h[i]
		i = parent
	}
	return h
}

func followHeapPop[T any](h []*followSource[T]) ([]*followSource[T], *followSource[T]) {
	n := len(h) - 1
	top := h[0]
	h[0] = h[n]
	h[n] = nil
	h = h[:n]

	i := 0
	for {
		left := 2*i + 1
		if left >= n {
			break
		}
		smallest := left
		if right := left + 1; right < n && lessFollowSource(h[right], h[left]) {
			smallest = right
		}
		if !lessFollowSource(h[smallest], h[i]) {
			break
		}
		h[i], h[smallest] = h[smallest], h[i]
		i = smallest
	}
	return h, top
}

func lessFollowSource[T any](a, b *followSource[T]) bool {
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
