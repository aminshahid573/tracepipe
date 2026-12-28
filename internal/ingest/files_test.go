package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func recordByFallbackTime(rec Record) (Record, time.Time, bool) {
	return rec, rec.TimeFallback, rec.HasTimeFallback
}

func drainMerger[T any](t *testing.T, m *FileMerger[T]) []T {
	t.Helper()
	var items []T
	for {
		item, err := m.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("unexpected merger error after %d items: %v", len(items), err)
		}
		items = append(items, item)
	}
	return items
}

func TestFileMergerChronologicalInterleaving(t *testing.T) {
	// Mix UTC, positive/negative timezone offsets, and sub-millisecond instants.
	sources := []FileSource{
		{
			Name: "a.log",
			Reader: strings.NewReader(strings.Join([]string{
				"2026-12-23T10:00:01.500Z a1",
				"2026-12-23T10:00:03.000000200Z a2",
				"2026-12-23T15:45:05.000+05:45 a3", // 10:00:05.000Z
			}, "\n") + "\n"),
		},
		{
			Name: "b.log",
			Reader: strings.NewReader(strings.Join([]string{
				"2026-12-23T06:00:00.500-04:00 b1", // 10:00:00.500Z
				"2026-12-23T10:00:03.000000100Z b2",
				"2026-12-23T10:00:04.000Z b3",
			}, "\n") + "\n"),
		},
		{
			Name: "c.log",
			Reader: strings.NewReader(strings.Join([]string{
				"2026-12-23T10:00:02.000Z c1",
				"2026-12-23T10:00:06.000Z c2",
			}, "\n") + "\n"),
		},
	}

	m, err := NewFileMerger(sources, recordByFallbackTime)
	if err != nil {
		t.Fatalf("NewFileMerger: %v", err)
	}
	defer func() {
		if cerr := m.Close(); cerr != nil {
			t.Errorf("Close: %v", cerr)
		}
	}()

	got := drainMerger(t, m)
	want := []struct {
		text    string
		source  string
		lineNum int64
	}{
		{"b1", "b.log", 1},
		{"a1", "a.log", 1},
		{"c1", "c.log", 1},
		{"b2", "b.log", 2},
		{"a2", "a.log", 2},
		{"b3", "b.log", 3},
		{"a3", "a.log", 3},
		{"c2", "c.log", 2},
	}

	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Text != w.text || got[i].Source != w.source || got[i].LineNum != w.lineNum {
			t.Errorf("item %d = (%q, %q, line %d), want (%q, %q, line %d)",
				i, got[i].Text, got[i].Source, got[i].LineNum, w.text, w.source, w.lineNum)
		}
	}
}

func TestFileMergerEqualTimestampsBreakTiesByFileOrder(t *testing.T) {
	makeSources := func(order []string) []FileSource {
		lines := map[string]string{
			"f0": "2026-12-23T10:00:01.000Z f0-1\n2026-12-23T10:00:02.000Z f0-2\n",
			"f1": "2026-12-23T15:45:01.000+05:45 f1-1\n2026-12-23T10:00:02.000Z f1-2\n", // same instant as f0-1
			"f2": "2026-12-23T06:00:01.000-04:00 f2-1\n2026-12-23T10:00:02.000Z f2-2\n", // same instant as f0-1
		}
		out := make([]FileSource, len(order))
		for i, name := range order {
			out[i] = FileSource{Name: name, Reader: strings.NewReader(lines[name])}
		}
		return out
	}

	t.Run("forward order", func(t *testing.T) {
		m, err := NewFileMerger(makeSources([]string{"f0", "f1", "f2"}), recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}
		defer m.Close()

		got := drainMerger(t, m)
		want := []string{"f0-1", "f1-1", "f2-1", "f0-2", "f1-2", "f2-2"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Text != w {
				t.Errorf("item %d = %q, want %q", i, got[i].Text, w)
			}
		}
	})

	t.Run("reversed order", func(t *testing.T) {
		m, err := NewFileMerger(makeSources([]string{"f2", "f1", "f0"}), recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}
		defer m.Close()

		got := drainMerger(t, m)
		want := []string{"f2-1", "f1-1", "f0-1", "f2-2", "f1-2", "f0-2"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Text != w {
				t.Errorf("item %d = %q, want %q", i, got[i].Text, w)
			}
		}
	})
}

func TestFileMergerUntimestampedEntries(t *testing.T) {
	t.Run("mid-file untimestamped entries stay immediately after previous entry of same file", func(t *testing.T) {
		sources := []FileSource{
			{
				Name: "a.log",
				Reader: strings.NewReader(strings.Join([]string{
					"2026-12-23T10:00:01Z a0",
					"a1-no-ts",
					"a2-no-ts",
					"2026-12-23T10:00:05Z a3",
				}, "\n") + "\n"),
			},
			{
				Name: "b.log",
				Reader: strings.NewReader(strings.Join([]string{
					"2026-12-23T10:00:01Z b0", // exact tie with a0
					"b1-no-ts",
					"2026-12-23T10:00:02Z b2",
				}, "\n") + "\n"),
			},
			{
				Name: "c.log",
				Reader: strings.NewReader(strings.Join([]string{
					"2026-12-23T10:00:01Z c0", // exact tie with a0 and b0
					"2026-12-23T10:00:06Z c1",
				}, "\n") + "\n"),
			},
		}

		m, err := NewFileMerger(sources, recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}
		defer m.Close()

		got := drainMerger(t, m)
		want := []string{"a0", "a1-no-ts", "a2-no-ts", "b0", "b1-no-ts", "c0", "b2", "a3", "c1"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Text != w {
				t.Errorf("item %d = %q, want %q", i, got[i].Text, w)
			}
		}
	})

	t.Run("leading untimestamped entries sort first by file order then merge timestamped entries", func(t *testing.T) {
		sources := []FileSource{
			{
				Name: "a.log",
				Reader: strings.NewReader(strings.Join([]string{
					"a-banner-1",
					"a-banner-2",
					"2026-12-23T10:00:05Z a-ts",
				}, "\n") + "\n"),
			},
			{
				Name: "b.log",
				Reader: strings.NewReader(strings.Join([]string{
					"b-banner-1",
					"2026-12-23T10:00:01Z b-ts",
				}, "\n") + "\n"),
			},
			{
				Name: "c.log",
				Reader: strings.NewReader(strings.Join([]string{
					"c-only-1",
					"c-only-2",
				}, "\n") + "\n"),
			},
		}

		m, err := NewFileMerger(sources, recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}
		defer m.Close()

		got := drainMerger(t, m)
		want := []string{"a-banner-1", "a-banner-2", "b-banner-1", "c-only-1", "c-only-2", "b-ts", "a-ts"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Text != w {
				t.Errorf("item %d = %q, want %q", i, got[i].Text, w)
			}
		}
	})

	t.Run("intra-file backward timestamp followed by untimestamped entry stays anchored", func(t *testing.T) {
		sources := []FileSource{
			{
				Name: "skew.log",
				Reader: strings.NewReader(strings.Join([]string{
					"2026-12-23T10:00:05Z a0",
					"2026-12-23T10:00:02Z a1-skew",
					"a2-no-ts-after-skew",
				}, "\n") + "\n"),
			},
			{
				Name: "other.log",
				Reader: strings.NewReader(strings.Join([]string{
					"2026-12-23T10:00:05Z b0",
					"2026-12-23T10:00:06Z b1",
				}, "\n") + "\n"),
			},
		}

		m, err := NewFileMerger(sources, recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}
		defer m.Close()

		got := drainMerger(t, m)
		want := []string{"a0", "a1-skew", "a2-no-ts-after-skew", "b0", "b1"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Text != w {
				t.Errorf("item %d = %q, want %q", i, got[i].Text, w)
			}
		}
	})
}

func TestFileMergerMultilineIsolation(t *testing.T) {
	fileA := strings.Join([]string{
		"2026-12-23T10:00:01Z a-before",
		"2026-12-23T10:00:03Z a-panic-parent",
		"panic: nil pointer dereference",
		"",
		"goroutine 7 [running]:",
		"main.handle()",
		"\t/app/main.go:42 +0x10",
		"2026-12-23T10:00:05Z a-after",
	}, "\n") + "\n"

	fileB := strings.Join([]string{
		"2026-12-23T10:00:02Z b-before",
		"2026-12-23T10:00:04Z b-py-parent",
		"Traceback (most recent call last):",
		`  File "/app/worker.py", line 12, in run`,
		"    raise ValueError('bad')",
		"ValueError: bad",
		"2026-12-23T10:00:06Z b-after",
	}, "\n") + "\n"

	m, err := NewFileMerger([]FileSource{
		{Name: "a.log", Reader: strings.NewReader(fileA)},
		{Name: "b.log", Reader: strings.NewReader(fileB)},
	}, recordByFallbackTime)
	if err != nil {
		t.Fatalf("NewFileMerger: %v", err)
	}
	defer m.Close()

	got := drainMerger(t, m)
	if len(got) != 6 {
		t.Fatalf("len = %d, want 6", len(got))
	}
	wantTexts := []string{"a-before", "b-before", "a-panic-parent", "b-py-parent", "a-after", "b-after"}
	for i, w := range wantTexts {
		if got[i].Text != w {
			t.Errorf("item %d Text = %q, want %q", i, got[i].Text, w)
		}
	}
	if !strings.Contains(got[2].Stack, "panic: nil pointer") || !strings.Contains(got[2].Stack, "goroutine 7 [running]:") {
		t.Errorf("a-panic-parent missing Go stack: %q", got[2].Stack)
	}
	if strings.Contains(got[2].Stack, "Traceback") {
		t.Errorf("a-panic-parent contaminated with file B traceback: %q", got[2].Stack)
	}
	if got[2].LineCount != 6 {
		t.Errorf("a-panic-parent LineCount = %d, want 6", got[2].LineCount)
	}
	if !strings.Contains(got[3].Stack, "Traceback (most recent call last):") || !strings.Contains(got[3].Stack, "ValueError: bad") {
		t.Errorf("b-py-parent missing Python stack: %q", got[3].Stack)
	}
	if strings.Contains(got[3].Stack, "goroutine") {
		t.Errorf("b-py-parent contaminated with file A panic: %q", got[3].Stack)
	}
	if got[3].LineCount != 5 {
		t.Errorf("b-py-parent LineCount = %d, want 5", got[3].LineCount)
	}
}

func TestFileMergerEmptySingleZeroAndDuplicateFiles(t *testing.T) {
	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty.log")
	blankPath := filepath.Join(dir, "blank.log")
	onePath := filepath.Join(dir, "one.log")

	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blankPath, []byte("\n  \n\t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(onePath, []byte("2026-12-23T10:00:01Z alpha\n2026-12-23T10:00:02Z beta\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("zero files", func(t *testing.T) {
		m, err := OpenFiles[Record](nil, recordByFallbackTime)
		if err != nil {
			t.Fatalf("OpenFiles(nil): %v", err)
		}
		if _, err := m.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("Next = %v, want io.EOF", err)
		}
		if err := m.Close(); err != nil {
			t.Fatalf("Close = %v", err)
		}
	})

	t.Run("all empty and blank files", func(t *testing.T) {
		m, err := OpenFiles([]string{emptyPath, blankPath}, recordByFallbackTime)
		if err != nil {
			t.Fatalf("OpenFiles: %v", err)
		}
		defer m.Close()
		if _, err := m.Next(); !errors.Is(err, io.EOF) {
			t.Fatalf("Next = %v, want io.EOF", err)
		}
	})

	t.Run("single file with empty siblings", func(t *testing.T) {
		m, err := OpenFiles([]string{emptyPath, onePath, blankPath}, recordByFallbackTime)
		if err != nil {
			t.Fatalf("OpenFiles: %v", err)
		}
		defer m.Close()
		got := drainMerger(t, m)
		if len(got) != 2 || got[0].Text != "alpha" || got[1].Text != "beta" {
			t.Fatalf("unexpected records: %+v", got)
		}
		if got[0].Source != onePath || got[1].Source != onePath {
			t.Errorf("Source mismatch: %q, %q", got[0].Source, got[1].Source)
		}
	})

	t.Run("duplicate file path merges deterministically", func(t *testing.T) {
		m, err := OpenFiles([]string{onePath, onePath}, recordByFallbackTime)
		if err != nil {
			t.Fatalf("OpenFiles: %v", err)
		}
		defer m.Close()
		got := drainMerger(t, m)
		want := []string{"alpha", "alpha", "beta", "beta"}
		if len(got) != len(want) {
			t.Fatalf("len = %d, want %d", len(got), len(want))
		}
		for i, w := range want {
			if got[i].Text != w {
				t.Errorf("item %d = %q, want %q", i, got[i].Text, w)
			}
		}
	})
}

type trackingCloser struct {
	closed int
	err    error
}

func (c *trackingCloser) Close() error {
	c.closed++
	return c.err
}

type failingReader struct {
	chunks []string
	idx    int
	err    error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.idx < len(r.chunks) {
		n := copy(p, r.chunks[r.idx])
		r.chunks[r.idx] = r.chunks[r.idx][n:]
		if len(r.chunks[r.idx]) == 0 {
			r.idx++
		}
		return n, nil
	}
	return 0, r.err
}

func TestFileMergerErrorsAndLifecycle(t *testing.T) {
	t.Run("nil transform rejected", func(t *testing.T) {
		if _, err := OpenFiles[Record](nil, nil); !errors.Is(err, ErrNilTransform) {
			t.Errorf("OpenFiles err = %v, want ErrNilTransform", err)
		}
		if _, err := NewFileMerger[Record](nil, nil); !errors.Is(err, ErrNilTransform) {
			t.Errorf("NewFileMerger err = %v, want ErrNilTransform", err)
		}
	})

	t.Run("nil reader and nil receiver", func(t *testing.T) {
		_, err := NewFileMerger([]FileSource{{Name: "bad", Reader: nil}}, recordByFallbackTime)
		if !errors.Is(err, ErrNilReader) {
			t.Errorf("NewFileMerger(nil reader) err = %v, want ErrNilReader", err)
		}

		var nilMerger *FileMerger[Record]
		if _, err := nilMerger.Next(); !errors.Is(err, ErrNilReader) {
			t.Errorf("nilMerger.Next err = %v, want ErrNilReader", err)
		}
		if err := nilMerger.Close(); err != nil {
			t.Errorf("nilMerger.Close err = %v, want nil", err)
		}
	})

	t.Run("OpenFiles rejects missing file and directory", func(t *testing.T) {
		dir := t.TempDir()
		validPath := filepath.Join(dir, "ok.log")
		if err := os.WriteFile(validPath, []byte("2026-12-23T10:00:01Z ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		_, err := OpenFiles([]string{validPath, filepath.Join(dir, "missing.log")}, recordByFallbackTime)
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("missing file err = %v, want os.ErrNotExist", err)
		}

		_, err = OpenFiles([]string{validPath, dir}, recordByFallbackTime)
		if err == nil || !strings.Contains(err.Error(), "is a directory") {
			t.Errorf("directory err = %v, want directory error", err)
		}
	})

	t.Run("Close is idempotent, joins close errors, and Next after Close returns ErrClosed", func(t *testing.T) {
		errClose1 := errors.New("close failed 1")
		errClose2 := errors.New("close failed 2")
		c1 := &trackingCloser{err: errClose1}
		c2 := &trackingCloser{err: errClose2}

		m, err := NewFileMerger([]FileSource{
			{Name: "a", Reader: strings.NewReader("2026-12-23T10:00:01Z a\n"), Closer: c1},
			{Name: "b", Reader: strings.NewReader("2026-12-23T10:00:02Z b\n"), Closer: c2},
		}, recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}

		// Close before draining.
		cerr := m.Close()
		if !errors.Is(cerr, errClose1) || !errors.Is(cerr, errClose2) {
			t.Fatalf("Close err = %v, want both close errors joined", cerr)
		}
		if c1.closed != 1 || c2.closed != 1 {
			t.Errorf("close counts = (%d, %d), want (1, 1)", c1.closed, c2.closed)
		}

		// Second Close is a no-op.
		if err := m.Close(); err != nil {
			t.Errorf("second Close err = %v, want nil", err)
		}
		if c1.closed != 1 || c2.closed != 1 {
			t.Errorf("close counts after second Close = (%d, %d), want (1, 1)", c1.closed, c2.closed)
		}

		// Next after Close returns ErrClosed.
		if _, err := m.Next(); !errors.Is(err, ErrClosed) {
			t.Errorf("Next after Close err = %v, want ErrClosed", err)
		}
	})

	t.Run("priming and mid-stream read errors wrap source name and preserve healthy sibling", func(t *testing.T) {
		errBoom := errors.New("disk I/O error")
		// Source 0 fails during priming (anonymous source name).
		// Source 1 yields 1 record then fails mid-stream.
		// Source 2 is healthy and yields 2 records.
		m, err := NewFileMerger([]FileSource{
			{Name: "", Reader: &failingReader{err: errBoom}},
			{Name: "flaky.log", Reader: &failingReader{
				chunks: []string{"2026-12-23T10:00:01Z flaky-1\n"},
				err:    errBoom,
			}},
			{Name: "healthy.log", Reader: strings.NewReader("2026-12-23T10:00:02Z ok-1\n2026-12-23T10:00:03Z ok-2\n")},
		}, recordByFallbackTime)
		if err != nil {
			t.Fatalf("NewFileMerger: %v", err)
		}
		defer m.Close()

		// First call surfaces priming error from source 0.
		_, err = m.Next()
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "read source:") {
			t.Fatalf("call 1 err = %v, want wrapped errBoom for anonymous source", err)
		}

		// Continuing drains flaky-1 (buffered before read error).
		rec, err := m.Next()
		if err != nil || rec.Text != "flaky-1" {
			t.Fatalf("call 2 = (%q, %v), want (flaky-1, nil)", rec.Text, err)
		}

		// Next call refills flaky.log and surfaces its mid-stream error.
		_, err = m.Next()
		if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "flaky.log") {
			t.Fatalf("call 3 err = %v, want wrapped errBoom naming flaky.log", err)
		}

		// Continuing still drains all records from healthy.log cleanly.
		rest := drainMerger(t, m)
		if len(rest) != 2 || rest[0].Text != "ok-1" || rest[1].Text != "ok-2" {
			t.Fatalf("remaining = %+v, want [ok-1 ok-2]", rest)
		}
	})
}

type taggedItem struct {
	fileIdx int
	seq     int
	ts      time.Time
	hasTime bool
	leading bool // true if untimestamped and before any timestamp in its file
}

func checkMergeInvariants(t *testing.T, perFile [][]taggedItem, merged []taggedItem) {
	t.Helper()

	// 1. Multiset equality (no records lost or duplicated).
	wantCounts := make(map[[2]int]int)
	totalWant := 0
	for _, seq := range perFile {
		for _, item := range seq {
			wantCounts[[2]int{item.fileIdx, item.seq}]++
			totalWant++
		}
	}
	if len(merged) != totalWant {
		t.Fatalf("merged len = %d, want %d (records lost or duplicated)", len(merged), totalWant)
	}
	gotCounts := make(map[[2]int]int, len(merged))
	for _, item := range merged {
		gotCounts[[2]int{item.fileIdx, item.seq}]++
	}
	for key, wantN := range wantCounts {
		if gotCounts[key] != wantN {
			t.Fatalf("item %v count = %d, want %d", key, gotCounts[key], wantN)
		}
	}

	// 2. Per-file intra-file order strictly preserved.
	nextExpectedSeq := make([]int, len(perFile))
	for i, item := range merged {
		if item.seq != nextExpectedSeq[item.fileIdx] {
			t.Fatalf("at merged[%d]: file %d got seq %d, want %d", i, item.fileIdx, item.seq, nextExpectedSeq[item.fileIdx])
		}
		nextExpectedSeq[item.fileIdx]++
	}

	// 3. Leading untimestamped entries sort before timestamped entries and by file order.
	seenTimestamped := false
	lastLeadingFile := -1
	var lastTS time.Time
	hasLastTS := false

	for i, item := range merged {
		if item.leading {
			if seenTimestamped {
				t.Fatalf("at merged[%d]: leading untimestamped entry appeared after a timestamped entry", i)
			}
			if item.fileIdx < lastLeadingFile {
				t.Fatalf("at merged[%d]: leading file %d appeared after leading file %d", i, item.fileIdx, lastLeadingFile)
			}
			lastLeadingFile = item.fileIdx
			continue
		}

		if !item.hasTime {
			// Non-leading untimestamped entry must stay immediately after the
			// previous entry of the same file.
			if i == 0 || merged[i-1].fileIdx != item.fileIdx || merged[i-1].seq != item.seq-1 {
				t.Fatalf("at merged[%d]: untimestamped (file=%d, seq=%d) did not immediately follow its predecessor",
					i, item.fileIdx, item.seq)
			}
			continue
		}

		// 4. Merged timestamped output is non-decreasing.
		seenTimestamped = true
		if hasLastTS && item.ts.Before(lastTS) {
			t.Fatalf("at merged[%d]: timestamp %v < previous %v", i, item.ts, lastTS)
		}
		lastTS = item.ts
		hasLastTS = true
	}
}

func runTaggedMerge(t *testing.T, perFile [][]taggedItem) []taggedItem {
	t.Helper()
	sources := make([]FileSource, len(perFile))
	lookup := make(map[string]taggedItem)

	for fIdx, items := range perFile {
		var sb strings.Builder
		for _, item := range items {
			id := fmt.Sprintf("f%d-s%d", item.fileIdx, item.seq)
			lookup[id] = item
			if item.hasTime {
				sb.WriteString(item.ts.UTC().Format(time.RFC3339Nano))
				sb.WriteByte(' ')
			}
			sb.WriteString(id)
			sb.WriteByte('\n')
		}
		sources[fIdx] = FileSource{
			Name:   fmt.Sprintf("file-%d.log", fIdx),
			Reader: strings.NewReader(sb.String()),
		}
	}

	m, err := NewFileMerger(sources, func(rec Record) (taggedItem, time.Time, bool) {
		item, ok := lookup[rec.Text]
		if !ok {
			t.Fatalf("unknown record text %q", rec.Text)
		}
		return item, rec.TimeFallback, rec.HasTimeFallback
	})
	if err != nil {
		t.Fatalf("NewFileMerger: %v", err)
	}
	merged := drainMerger(t, m)
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := m.Next(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Next after Close = %v, want ErrClosed", err)
	}
	return merged
}

func TestFileMergerInvariantsStreaming(t *testing.T) {
	// 8 files x 2,000 records = 16,000 records with leading untimestamped lines,
	// mid-file untimestamped lines, and frequent timestamp ties across files.
	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	const (
		numFiles       = 8
		recordsPerFile = 2000
	)
	perFile := make([][]taggedItem, numFiles)
	for f := 0; f < numFiles; f++ {
		cur := base.Add(time.Duration(f*3) * time.Millisecond)
		seenTS := false
		items := make([]taggedItem, 0, recordsPerFile)
		for s := 0; s < recordsPerFile; s++ {
			var item taggedItem
			item.fileIdx = f
			item.seq = s
			// Put 2 leading untimestamped entries on even files, and periodic
			// mid-file untimestamped entries everywhere.
			isNoTS := (f%2 == 0 && s < 2) || (s > 0 && (s+f)%17 == 0)
			if isNoTS {
				item.hasTime = false
				item.leading = !seenTS
			} else {
				// Step by 0..9 ms so ties happen frequently across files.
				step := time.Duration((s*7+f*3)%10) * time.Millisecond
				cur = cur.Add(step)
				item.hasTime = true
				item.ts = cur
				seenTS = true
			}
			items = append(items, item)
		}
		perFile[f] = items
	}

	merged := runTaggedMerge(t, perFile)
	checkMergeInvariants(t, perFile, merged)
}

func FuzzFileMerger(f *testing.F) {
	f.Add([]byte{3, 0, 1, 2, 0, 5, 1, 0, 2, 10})
	f.Add([]byte{5, 0, 0, 0, 1, 0, 2, 0, 3, 0, 4, 0})
	f.Add([]byte{2, 255, 128, 64, 32, 16, 8, 4, 2, 1})
	f.Add([]byte{4, 10, 20, 30, 40, 50})

	base := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		numFiles := int(data[0]%6) + 1
		perFile := make([][]taggedItem, numFiles)
		curTime := make([]time.Time, numFiles)
		seenTS := make([]bool, numFiles)
		for i := range curTime {
			curTime[i] = base
		}

		// Each remaining byte generates one entry for one file.
		// Cap total records per fuzz case to keep execution fast.
		payload := data[1:]
		if len(payload) > 128 {
			payload = payload[:128]
		}
		for _, b := range payload {
			fIdx := int(b) % numFiles
			kind := (b >> 3) & 0x03
			deltaMs := int((b >> 5) & 0x07)

			item := taggedItem{
				fileIdx: fIdx,
				seq:     len(perFile[fIdx]),
			}
			if kind == 0 {
				item.hasTime = false
				item.leading = !seenTS[fIdx]
			} else {
				curTime[fIdx] = curTime[fIdx].Add(time.Duration(deltaMs) * time.Millisecond)
				item.hasTime = true
				item.ts = curTime[fIdx]
				seenTS[fIdx] = true
			}
			perFile[fIdx] = append(perFile[fIdx], item)
		}

		merged := runTaggedMerge(t, perFile)
		checkMergeInvariants(t, perFile, merged)
	})
}

func appendFileText(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatalf("open append %s: %v", path, err)
	}
	if _, err := f.WriteString(text); err != nil {
		_ = f.Close()
		t.Fatalf("write append %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close append %s: %v", path, err)
	}
}

func waitForRecords(t *testing.T, mu *sync.Mutex, records *[]Record, want int, timeout time.Duration) []Record {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(*records)
		if n >= want {
			cp := append([]Record(nil), (*records)...)
			mu.Unlock()
			return cp
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("timed out waiting for %d records; got %d (%+v)", want, len(*records), *records)
	return nil
}

func TestFileFollowerOpenErrorsAndClose(t *testing.T) {
	dir := t.TempDir()
	validPath := filepath.Join(dir, "valid.log")
	if err := os.WriteFile(validPath, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := OpenFilesFollow[Record]([]string{validPath}, nil, FollowOptions{}); !errors.Is(err, ErrNilTransform) {
		t.Fatalf("nil transform err = %v, want ErrNilTransform", err)
	}
	if _, err := OpenFilesFollow([]string{validPath, filepath.Join(dir, "missing.log")}, recordByFallbackTime, FollowOptions{}); err == nil {
		t.Fatal("expected error for missing file")
	}
	if _, err := OpenFilesFollow([]string{validPath, dir}, recordByFallbackTime, FollowOptions{}); err == nil {
		t.Fatal("expected error for directory")
	}

	ff, err := OpenFilesFollow([]string{validPath}, recordByFallbackTime, FollowOptions{})
	if err != nil {
		t.Fatalf("OpenFilesFollow: %v", err)
	}
	if err := ff.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := ff.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := ff.Run(context.Background(), func(Record) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatalf("Run after Close err = %v, want ErrClosed", err)
	}
}

func TestFileFollowerInitialMergeAppendsPartialLineAndMultiline(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.log")
	f2 := filepath.Join(dir, "b.log")

	if err := os.WriteFile(f1, []byte(strings.Join([]string{
		"2026-12-23T10:00:02Z a-init-2",
		"2026-12-23T10:00:04Z a-init-4",
	}, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte(strings.Join([]string{
		"2026-12-23T10:00:01Z b-init-1",
		"2026-12-23T10:00:03Z b-init-3",
	}, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ff, err := OpenFilesFollow([]string{f1, f2}, recordByFallbackTime, FollowOptions{
		PollInterval: 15 * time.Millisecond,
		IdleFlush:    20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("OpenFilesFollow: %v", err)
	}
	defer ff.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var got []Record
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- ff.Run(ctx, func(rec Record) error {
			mu.Lock()
			got = append(got, rec)
			mu.Unlock()
			return nil
		})
	}()

	// Verify initial chronological merge completes first.
	initial := waitForRecords(t, &mu, &got, 4, 3*time.Second)
	wantInit := []string{"b-init-1", "a-init-2", "b-init-3", "a-init-4"}
	for i, w := range wantInit {
		if initial[i].Text != w {
			t.Fatalf("initial[%d] = %q, want %q", i, initial[i].Text, w)
		}
	}

	// Append a partial line without newline first; verify it is NOT emitted prematurely.
	appendFileText(t, f1, "2026-12-23T10:00:05Z a-split-")
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	countDuringPartial := len(got)
	mu.Unlock()
	if countDuringPartial != 4 {
		t.Fatalf("partial line emitted prematurely: got %d records, want 4", countDuringPartial)
	}

	// Finish the partial line and append a multiline panic on f2.
	appendFileText(t, f1, "complete\n")
	appendFileText(t, f2, strings.Join([]string{
		"2026-12-23T10:00:06Z b-panic-parent",
		"panic: boom",
		"goroutine 1 [running]:",
		"main.handle()",
		"\t/app/main.go:42 +0x10",
	}, "\n")+"\n")

	all := waitForRecords(t, &mu, &got, 6, 3*time.Second)
	if all[4].Text != "a-split-complete" || all[4].Source != f1 {
		t.Errorf("record[4] = (%q, %q), want (%q, %q)", all[4].Text, all[4].Source, "a-split-complete", f1)
	}
	if all[5].Text != "b-panic-parent" || !strings.Contains(all[5].Stack, "panic: boom") || !strings.Contains(all[5].Stack, "/app/main.go:42") {
		t.Errorf("record[5] = (text=%q stack=%q), want b-panic-parent with grouped Go panic stack", all[5].Text, all[5].Stack)
	}

	cancel()
	select {
	case err := <-runErrCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run exit err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for FileFollower.Run to exit on cancel")
	}
}

func TestFileFollowerTruncationHandling(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	if err := os.WriteFile(path, []byte(
		"2026-12-23T10:00:01Z initial-long-line-padding-0000000000000000000000\n"+
			"2026-12-23T10:00:02Z initial-second-line-padding-00000000000000000000\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	ff, err := OpenFilesFollow([]string{path}, recordByFallbackTime, FollowOptions{
		PollInterval: 15 * time.Millisecond,
		IdleFlush:    15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("OpenFilesFollow: %v", err)
	}
	defer ff.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var got []Record
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- ff.Run(ctx, func(rec Record) error {
			mu.Lock()
			got = append(got, rec)
			mu.Unlock()
			return nil
		})
	}()

	waitForRecords(t, &mu, &got, 2, 3*time.Second)

	// Case 1: truncate and immediately write shorter content.
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	appendFileText(t, path, "2026-12-23T10:00:03Z after-trunc-1\n")

	recs := waitForRecords(t, &mu, &got, 3, 3*time.Second)
	if recs[2].Text != "after-trunc-1" {
		t.Fatalf("record[2] = %q, want %q", recs[2].Text, "after-trunc-1")
	}

	// Case 2: truncate to 0, let a poll observe empty file, then write longer content.
	if err := os.Truncate(path, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	appendFileText(t, path,
		"2026-12-23T10:00:04Z after-empty-trunc-1-with-lots-of-extra-bytes-0000000000000000\n"+
			"2026-12-23T10:00:05Z after-empty-trunc-2\n",
	)

	recs = waitForRecords(t, &mu, &got, 5, 3*time.Second)
	if recs[3].Text != "after-empty-trunc-1-with-lots-of-extra-bytes-0000000000000000" || recs[4].Text != "after-empty-trunc-2" {
		t.Fatalf("records[3:5] = (%q, %q), unexpected", recs[3].Text, recs[4].Text)
	}

	// Wait briefly and verify no duplicates were emitted.
	time.Sleep(60 * time.Millisecond)
	mu.Lock()
	total := len(got)
	mu.Unlock()
	if total != 5 {
		t.Fatalf("got %d records after idle, want 5 (no duplicates)", total)
	}

	cancel()
	<-runErrCh
}

func TestFileFollowerRotationAndTransientMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "service.log")
	rotated := filepath.Join(dir, "service.log.1")

	origWriter, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer origWriter.Close()
	if _, err := origWriter.WriteString("2026-12-23T10:00:01Z before-rotate\n"); err != nil {
		t.Fatal(err)
	}

	ff, err := OpenFilesFollow([]string{path}, recordByFallbackTime, FollowOptions{
		PollInterval: 15 * time.Millisecond,
		IdleFlush:    15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("OpenFilesFollow: %v", err)
	}
	defer ff.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var got []Record
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- ff.Run(ctx, func(rec Record) error {
			mu.Lock()
			got = append(got, rec)
			mu.Unlock()
			return nil
		})
	}()

	waitForRecords(t, &mu, &got, 1, 3*time.Second)

	// Rename away, keep writing one final line to the old inode while path is
	// transiently absent, then create the new file at path.
	if err := os.Rename(path, rotated); err != nil {
		t.Fatal(err)
	}
	if _, err := origWriter.WriteString("2026-12-23T10:00:02Z final-on-rotated\n"); err != nil {
		t.Fatal(err)
	}
	waitForRecords(t, &mu, &got, 2, 3*time.Second)

	// Wait a couple poll ticks while path does not exist to prove follower stays alive.
	time.Sleep(50 * time.Millisecond)

	if err := os.WriteFile(path, []byte("2026-12-23T10:00:03Z first-on-new\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recs := waitForRecords(t, &mu, &got, 3, 3*time.Second)

	// Append to the newly created file to confirm ongoing tailing.
	appendFileText(t, path, "2026-12-23T10:00:04Z second-on-new\n")
	recs = waitForRecords(t, &mu, &got, 4, 3*time.Second)

	want := []string{"before-rotate", "final-on-rotated", "first-on-new", "second-on-new"}
	if len(recs) != len(want) {
		t.Fatalf("got %d records, want %d", len(recs), len(want))
	}
	for i, w := range want {
		if recs[i].Text != w {
			t.Errorf("record[%d] = %q, want %q", i, recs[i].Text, w)
		}
	}

	cancel()
	<-runErrCh
}
