package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
)

func TestStoreAppendBatchEvictionSafeIndex(t *testing.T) {
	s := New(Config{MaxEntries: 5, MaxBytes: DefaultMaxBytes})

	// Empty batch is a safe no-op.
	if first, last := s.AppendBatch(nil); first != 0 || last != 0 {
		t.Fatalf("empty AppendBatch = (%d, %d), want (0, 0)", first, last)
	}

	// Trace A spans seqs 1, 3, 6; Trace B spans seqs 2, 4; Trace C spans seqs 5, 7, 8.
	batch := []parser.Entry{
		{Message: "a1", TraceID: "trace-a"},
		{Message: "b1", TraceID: "trace-b"},
		{Message: "a2", TraceID: "trace-a"},
		{Message: "b2", TraceID: "trace-b"},
		{Message: "c1", TraceID: "trace-c"},
		{Message: "a3", TraceID: "trace-a"},
		{Message: "c2", TraceID: "trace-c"},
		{Message: "c3", TraceID: "trace-c"},
	}
	first, last := s.AppendBatch(batch)
	if first != 1 || last != 8 {
		t.Fatalf("AppendBatch range = (%d, %d), want (1, 8)", first, last)
	}

	// Live entries should be seqs [4, 5, 6, 7, 8] -> seqs 1, 2, 3 evicted.
	st := s.Stats()
	if st.TotalIngested != 8 || st.LiveEntries != 5 || st.EvictedByCount != 3 || st.EvictedByBytes != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if st.OldestSeq != 4 || st.NewestSeq != 8 || st.ActiveTraces != 3 {
		t.Fatalf("unexpected seq/trace stats: %+v", st)
	}

	// trace-a had 1, 3 evicted -> only seq 6 remains live.
	if got := s.TraceSeqs("trace-a"); !slices.Equal(got, []uint64{6}) {
		t.Fatalf("TraceSeqs(trace-a) = %v, want [6]", got)
	}
	aEntries := s.TraceEntries("trace-a")
	if len(aEntries) != 1 || aEntries[0].Seq != 6 || aEntries[0].Entry.Message != "a3" {
		t.Fatalf("TraceEntries(trace-a) = %+v, want [seq 6 a3]", aEntries)
	}

	// Push 3 more entries without trace IDs -> evicts seqs 4 (trace-b), 5 (trace-c), 6 (trace-a).
	s.Append(parser.Entry{Message: "n1"})
	s.Append(parser.Entry{Message: "n2"})
	s.Append(parser.Entry{Message: "n3"})

	// trace-a and trace-b are completely evicted and removed from the index.
	if s.TraceLen("trace-a") != 0 || s.TraceEntries("trace-a") != nil {
		t.Fatalf("trace-a should be completely evicted, got len=%d entries=%+v",
			s.TraceLen("trace-a"), s.TraceEntries("trace-a"))
	}
	if s.TraceLen("trace-b") != 0 || s.TraceEntries("trace-b") != nil {
		t.Fatalf("trace-b should be completely evicted")
	}
	if got := s.TraceSeqs("trace-c"); !slices.Equal(got, []uint64{7, 8}) {
		t.Fatalf("TraceSeqs(trace-c) = %v, want [7 8]", got)
	}
	if got := s.Stats().ActiveTraces; got != 1 {
		t.Fatalf("ActiveTraces = %d, want 1", got)
	}
}

func TestStoreOversizedSingleEntryStats(t *testing.T) {
	small := parser.Entry{Message: "ok", TraceID: "t-small", Raw: "ok"}
	smallBytes := EstimateEntryBytes(small)
	maxBytes := smallBytes*2 + 20

	s := New(Config{MaxEntries: 50, MaxBytes: maxBytes})
	s.Append(small)
	s.Append(small)

	before := s.Stats()
	if before.TotalIngested != 2 || before.LiveEntries != 2 || before.LiveBytes != smallBytes*2 ||
		before.EvictedByCount != 0 || before.EvictedByBytes != 0 || before.ActiveTraces != 1 ||
		before.OldestSeq != 1 || before.NewestSeq != 2 {
		t.Fatalf("before oversized: unexpected stats %+v", before)
	}

	// Single oversized entry (> maxBytes) evicts both prior entries by bytes
	// and remains as the sole live entry.
	huge := parser.Entry{
		Message: strings.Repeat("X", int(maxBytes)+500),
		TraceID: "t-huge",
		Raw:     "huge",
	}
	hugeBytes := EstimateEntryBytes(huge)
	storedHuge := s.Append(huge)
	if storedHuge.Seq != 3 {
		t.Fatalf("oversized Seq = %d, want 3", storedHuge.Seq)
	}

	during := s.Stats()
	if during.TotalIngested != 3 || during.LiveEntries != 1 || during.LiveBytes != hugeBytes ||
		during.EvictedByCount != 0 || during.EvictedByBytes != 2 || during.Dropped != 0 ||
		during.OldestSeq != 3 || during.NewestSeq != 3 || during.ActiveTraces != 1 {
		t.Fatalf("during oversized: unexpected stats %+v", during)
	}
	if s.TraceLen("t-small") != 0 || s.TraceLen("t-huge") != 1 {
		t.Fatalf("unexpected trace lens during oversized: small=%d huge=%d",
			s.TraceLen("t-small"), s.TraceLen("t-huge"))
	}

	// Next normal entry evicts the oversized entry by bytes and restores LiveBytes <= maxBytes.
	s.Append(small)
	after := s.Stats()
	if after.TotalIngested != 4 || after.LiveEntries != 1 || after.LiveBytes != smallBytes ||
		after.EvictedByCount != 0 || after.EvictedByBytes != 3 || after.Dropped != 0 ||
		after.OldestSeq != 4 || after.NewestSeq != 4 || after.ActiveTraces != 1 {
		t.Fatalf("after oversized recovery: unexpected stats %+v", after)
	}
	if after.LiveBytes > maxBytes {
		t.Fatalf("LiveBytes = %d exceeds maxBytes = %d after recovery", after.LiveBytes, maxBytes)
	}
	if s.TraceLen("t-huge") != 0 || s.TraceLen("t-small") != 1 {
		t.Fatalf("unexpected trace lens after recovery: small=%d huge=%d",
			s.TraceLen("t-small"), s.TraceLen("t-huge"))
	}
}

func TestStoreSinceEdgeCases(t *testing.T) {
	s := New(Config{MaxEntries: 4, MaxBytes: DefaultMaxBytes})

	// Empty store: always (nil, false).
	if got, gap := s.Since(0, 0); got != nil || gap {
		t.Fatalf("empty Since(0, 0) = (%v, %v), want (nil, false)", got, gap)
	}
	if got, gap := s.Since(10, 5); got != nil || gap {
		t.Fatalf("empty Since(10, 5) = (%v, %v), want (nil, false)", got, gap)
	}

	// Push 3 entries (no eviction yet): live [1, 2, 3].
	for i := 1; i <= 3; i++ {
		s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i)})
	}

	got, gap := s.Since(0, 0)
	if gap || len(got) != 3 || got[0].Seq != 1 || got[2].Seq != 3 {
		t.Fatalf("Since(0, 0) live [1..3] = (len %d, gap %v)", len(got), gap)
	}

	// Push 5 more entries -> live [5, 6, 7, 8], seqs 1..4 evicted.
	for i := 4; i <= 8; i++ {
		s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i)})
	}

	// afterSeq == 0 when oldest is 5 -> gap = true, returns [5, 6, 7, 8].
	got, gap = s.Since(0, 0)
	if !gap || len(got) != 4 || got[0].Seq != 5 || got[3].Seq != 8 {
		t.Fatalf("Since(0, 0) live [5..8] = (%+v, gap=%v), want [5..8], gap=true", got, gap)
	}

	// afterSeq older than oldest (afterSeq = 2, oldest = 5) with limit = 2 -> gap = true, returns [5, 6].
	got, gap = s.Since(2, 2)
	if !gap || len(got) != 2 || got[0].Seq != 5 || got[1].Seq != 6 {
		t.Fatalf("Since(2, 2) = (%+v, gap=%v), want [5 6], gap=true", got, gap)
	}

	// afterSeq == oldest - 1 (4) -> no gap, returns [5, 6, 7, 8].
	got, gap = s.Since(4, 0)
	if gap || len(got) != 4 || got[0].Seq != 5 || got[3].Seq != 8 {
		t.Fatalf("Since(4, 0) = (%+v, gap=%v), want [5..8], gap=false", got, gap)
	}

	// afterSeq inside live window (6) -> no gap, returns [7, 8].
	got, gap = s.Since(6, 0)
	if gap || len(got) != 2 || got[0].Seq != 7 || got[1].Seq != 8 {
		t.Fatalf("Since(6, 0) = (%+v, gap=%v), want [7 8], gap=false", got, gap)
	}

	// afterSeq == newest (8) -> (nil, false).
	if got, gap = s.Since(8, 0); got != nil || gap {
		t.Fatalf("Since(8, 0) = (%+v, gap=%v), want (nil, false)", got, gap)
	}

	// afterSeq newer than newest (999 and MaxUint64) -> (nil, false), no overflow.
	if got, gap = s.Since(999, 0); got != nil || gap {
		t.Fatalf("Since(999, 0) = (%+v, gap=%v), want (nil, false)", got, gap)
	}
	if got, gap = s.Since(math.MaxUint64, 0); got != nil || gap {
		t.Fatalf("Since(MaxUint64, 0) = (%+v, gap=%v), want (nil, false)", got, gap)
	}
}

func TestStoreResetClearsStatsAndKeepsSeqMonotonic(t *testing.T) {
	s := New(Config{MaxEntries: 3, MaxBytes: DefaultMaxBytes})
	for i := 0; i < 5; i++ {
		s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i), TraceID: "t1"})
	}
	s.RecordDropped(7)

	before := s.Stats()
	if before.TotalIngested != 5 || before.EvictedByCount != 2 || before.Dropped != 7 || before.NewestSeq != 5 {
		t.Fatalf("unexpected pre-reset stats: %+v", before)
	}

	// Drain any pending notify before Reset.
	select {
	case <-s.Notify():
	default:
	}

	s.Reset()

	// Notify should fire on Reset.
	select {
	case <-s.Notify():
	default:
		t.Fatal("expected Notify() signal on Reset")
	}

	after := s.Stats()
	if after != (Stats{}) {
		t.Fatalf("Stats after Reset = %+v, want all zeroes", after)
	}
	if s.Len() != 0 || s.TraceLen("t1") != 0 {
		t.Fatalf("store not empty after Reset: len=%d traceLen=%d", s.Len(), s.TraceLen("t1"))
	}
	// Previously issued Seq must return false.
	if _, ok := s.Get(5); ok {
		t.Fatal("Get(5) should return false after Reset")
	}

	// Next appended entry gets Seq 6 (monotonic, never colliding with 1..5).
	stored := s.Append(parser.Entry{Message: "fresh", TraceID: "t1"})
	if stored.Seq != 6 {
		t.Fatalf("first Seq after Reset = %d, want 6", stored.Seq)
	}
	if st := s.Stats(); st.TotalIngested != 1 || st.LiveEntries != 1 || st.OldestSeq != 6 || st.NewestSeq != 6 {
		t.Fatalf("unexpected stats after post-Reset append: %+v", st)
	}
}

func TestIngestQueueValidationAndNilSafety(t *testing.T) {
	if _, err := NewIngestQueue(nil, QueueConfig{}); !errors.Is(err, ErrNilStore) {
		t.Fatalf("NewIngestQueue(nil) err = %v, want ErrNilStore", err)
	}

	var nilQ *IngestQueue
	if ok, err := nilQ.Submit(context.Background(), parser.Entry{}); ok || !errors.Is(err, ErrClosed) {
		t.Fatalf("nil Submit = (%v, %v), want (false, ErrClosed)", ok, err)
	}
	if err := nilQ.Close(); err != nil {
		t.Fatalf("nil Close err = %v, want nil", err)
	}
}

func TestIngestQueueBlockBackpressureCancelAndCloseUnblock(t *testing.T) {
	s := New(Config{MaxEntries: 100, MaxBytes: DefaultMaxBytes})
	q, err := NewIngestQueue(s, QueueConfig{
		Capacity:  2,
		BatchSize: 1,
		Overflow:  OverflowBlock,
	})
	if err != nil {
		t.Fatalf("NewIngestQueue: %v", err)
	}

	// Pause drainLoop deterministically by holding the store read lock so
	// AppendBatch blocks after pulling the first item from q.ch.
	s.mu.RLock()

	// Item 1 enters q.ch and is picked up by drainLoop, which then blocks on s.mu.Lock().
	if ok, err := q.Submit(context.Background(), parser.Entry{Message: "1"}); !ok || err != nil {
		t.Fatalf("submit 1 = (%v, %v)", ok, err)
	}
	// Wait until drainLoop has pulled item 1 from q.ch (so len(q.ch) == 0).
	deadline := time.Now().Add(2 * time.Second)
	for len(q.ch) != 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}

	// Fill q.ch to capacity (2 items).
	if ok, err := q.Submit(context.Background(), parser.Entry{Message: "2"}); !ok || err != nil {
		t.Fatalf("submit 2 = (%v, %v)", ok, err)
	}
	if ok, err := q.Submit(context.Background(), parser.Entry{Message: "3"}); !ok || err != nil {
		t.Fatalf("submit 3 = (%v, %v)", ok, err)
	}

	// Queue is now full: Submit with a short-timeout ctx must return DeadlineExceeded.
	ctxShort, cancelShort := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelShort()
	if ok, err := q.Submit(ctxShort, parser.Entry{Message: "timeout"}); ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked Submit with timeout = (%v, %v), want (false, DeadlineExceeded)", ok, err)
	}

	// Pre-cancelled context must fail immediately even if queue weren't full.
	ctxDone, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	if ok, err := q.Submit(ctxDone, parser.Entry{Message: "cancelled"}); ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Submit = (%v, %v), want (false, Canceled)", ok, err)
	}

	// Launch a submitter that blocks waiting for queue space; Close() must
	// unblock it with ErrClosed via q.closing without closing q.ch under it.
	blockedResult := make(chan error, 1)
	go func() {
		_, serr := q.Submit(context.Background(), parser.Entry{Message: "blocked-until-close"})
		blockedResult <- serr
	}()

	// Give the goroutine a moment to enter select.
	time.Sleep(15 * time.Millisecond)

	// Start Close() in a goroutine (drainLoop needs s.mu.RUnlock() to finish draining).
	closeDone := make(chan error, 1)
	go func() {
		closeDone <- q.Close()
	}()

	// Blocked submitter must unblock promptly with ErrClosed even BEFORE s.mu.RUnlock().
	select {
	case serr := <-blockedResult:
		if !errors.Is(serr, ErrClosed) {
			t.Fatalf("blocked submitter err = %v, want ErrClosed", serr)
		}
	case <-time.After(2 * time.Second):
		s.mu.RUnlock()
		t.Fatal("blocked submitter was not unblocked by Close()")
	}

	// Release store lock so drainLoop flushes all 3 accepted entries.
	s.mu.RUnlock()

	select {
	case cerr := <-closeDone:
		if cerr != nil {
			t.Fatalf("Close() err = %v, want nil", cerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close() did not complete after releasing store lock")
	}

	// Idempotent second Close() and Submit-after-Close returns ErrClosed.
	if err := q.Close(); err != nil {
		t.Fatalf("second Close() err = %v, want nil", err)
	}
	if ok, err := q.Submit(context.Background(), parser.Entry{Message: "after-close"}); ok || !errors.Is(err, ErrClosed) {
		t.Fatalf("Submit after Close = (%v, %v), want (false, ErrClosed)", ok, err)
	}

	// All 3 accepted entries must be persisted with zero loss.
	st := s.Stats()
	if st.TotalIngested != 3 || st.LiveEntries != 3 || st.Dropped != 0 {
		t.Fatalf("stats after drain = %+v, want 3 ingested / 3 live / 0 dropped", st)
	}
}

func TestIngestQueueDropNewestPolicy(t *testing.T) {
	s := New(Config{MaxEntries: 100, MaxBytes: DefaultMaxBytes})
	q, err := NewIngestQueue(s, QueueConfig{
		Capacity:  2,
		BatchSize: 1,
		Overflow:  OverflowDropNewest,
	})
	if err != nil {
		t.Fatalf("NewIngestQueue: %v", err)
	}

	// Pause drainLoop by holding s.mu.RLock().
	s.mu.RLock()

	if ok, err := q.Submit(context.Background(), parser.Entry{Message: "in-flight"}); !ok || err != nil {
		t.Fatalf("submit 1 = (%v, %v)", ok, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(q.ch) != 0 && time.Now().Before(deadline) {
		runtime.Gosched()
	}

	// Fill capacity (2 slots).
	for i := 0; i < 2; i++ {
		if ok, err := q.Submit(context.Background(), parser.Entry{Message: fmt.Sprintf("queued-%d", i)}); !ok || err != nil {
			t.Fatalf("fill submit %d = (%v, %v)", i, ok, err)
		}
	}

	// Next 5 submits must NOT block (even while s.mu.RLock is held!) and must
	// drop cleanly while incrementing Dropped.
	for i := 0; i < 5; i++ {
		ok, err := q.Submit(context.Background(), parser.Entry{Message: fmt.Sprintf("drop-%d", i)})
		if ok || err != nil {
			t.Fatalf("overflow submit %d = (%v, %v), want (false, nil)", i, ok, err)
		}
	}

	// Dropped counter is updated lock-free immediately.
	if got := s.dropped.Load(); got != 5 {
		t.Fatalf("dropped = %d, want 5", got)
	}

	s.mu.RUnlock()
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	st := s.Stats()
	if st.TotalIngested != 3 || st.LiveEntries != 3 || st.Dropped != 5 {
		t.Fatalf("stats = %+v, want TotalIngested=3 LiveEntries=3 Dropped=5", st)
	}
}

func TestIngestQueueConcurrentSubmitAndCloseNoPanicNoLoss(t *testing.T) {
	for _, policy := range []OverflowPolicy{OverflowBlock, OverflowDropNewest} {
		name := "block"
		if policy == OverflowDropNewest {
			name = "drop_newest"
		}
		t.Run(name, func(t *testing.T) {
			const (
				producers   = 8
				perProducer = 500
			)
			s := New(Config{MaxEntries: producers*perProducer + 100, MaxBytes: DefaultMaxBytes})
			q, err := NewIngestQueue(s, QueueConfig{
				Capacity:  16,
				BatchSize: 32,
				Overflow:  policy,
			})
			if err != nil {
				t.Fatalf("NewIngestQueue: %v", err)
			}

			var acceptedCount atomic.Uint64
			var droppedCount atomic.Uint64
			var acceptedMu sync.Mutex
			acceptedMsgs := make(map[string]struct{})

			var wg sync.WaitGroup
			start := make(chan struct{})
			for p := 0; p < producers; p++ {
				wg.Add(1)
				go func(pid int) {
					defer wg.Done()
					<-start
					for i := 0; i < perProducer; i++ {
						msg := fmt.Sprintf("p%d-m%d", pid, i)
						ok, serr := q.Submit(context.Background(), parser.Entry{
							Message: msg,
							TraceID: fmt.Sprintf("t-%d", pid),
						})
						if serr != nil {
							if !errors.Is(serr, ErrClosed) {
								t.Errorf("unexpected Submit error: %v", serr)
							}
							return
						}
						if ok {
							acceptedCount.Add(1)
							acceptedMu.Lock()
							acceptedMsgs[msg] = struct{}{}
							acceptedMu.Unlock()
						} else {
							droppedCount.Add(1)
						}
					}
				}(p)
			}

			close(start)
			// Trigger Close mid-flight while producers are actively submitting.
			time.Sleep(2 * time.Millisecond)
			if err := q.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			wg.Wait()

			// Every Submit that returned (true, nil) must be in Store with zero loss.
			st := s.Stats()
			wantAccepted := acceptedCount.Load()
			if st.TotalIngested != wantAccepted {
				t.Fatalf("TotalIngested = %d, want acceptedCount = %d", st.TotalIngested, wantAccepted)
			}
			if uint64(st.LiveEntries) != wantAccepted {
				t.Fatalf("LiveEntries = %d, want %d", st.LiveEntries, wantAccepted)
			}
			if st.Dropped != droppedCount.Load() {
				t.Fatalf("Stats.Dropped = %d, want droppedCount = %d", st.Dropped, droppedCount.Load())
			}

			stored := s.Slice(0, s.Len())
			if uint64(len(stored)) != wantAccepted {
				t.Fatalf("Slice len = %d, want %d", len(stored), wantAccepted)
			}
			for _, e := range stored {
				if _, ok := acceptedMsgs[e.Entry.Message]; !ok {
					t.Fatalf("unexpected stored message %q not in accepted set", e.Entry.Message)
				}
				delete(acceptedMsgs, e.Entry.Message)
			}
			if len(acceptedMsgs) != 0 {
				t.Fatalf("%d accepted entries were lost", len(acceptedMsgs))
			}

			// Post-close Submit always returns ErrClosed.
			if ok, err := q.Submit(context.Background(), parser.Entry{Message: "late"}); ok || !errors.Is(err, ErrClosed) {
				t.Fatalf("post-close Submit = (%v, %v), want (false, ErrClosed)", ok, err)
			}
		})
	}
}

func TestAllFixturesEndToEndPipelineNoLoss(t *testing.T) {
	fixtures := []string{
		"slog.jsonl",
		"zap.jsonl",
		"zerolog.jsonl",
		"pino.jsonl",
		"logrus.jsonl",
		"bunyan.jsonl",
		"docker-compose.log",
		"k8s-mixed.log",
		"go-panic.log",
		"python-traceback.log",
		"nginx-raw.log",
		"malformed.log",
		"over64k.jsonl",
		"ansi.log",
		"spans.jsonl",
	}

	dir := filepath.Join("..", "..", "testdata")
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			f, err := os.Open(path)
			if err != nil {
				t.Fatalf("open %s: %v", name, err)
			}
			defer func() {
				if cerr := f.Close(); cerr != nil {
					t.Errorf("close %s: %v", name, cerr)
				}
			}()

			s := New(Config{})
			q, err := NewIngestQueue(s, QueueConfig{
				Capacity:  64,
				BatchSize: 16,
				Overflow:  OverflowBlock,
			})
			if err != nil {
				t.Fatalf("NewIngestQueue: %v", err)
			}

			rr := ingest.NewRecordReader(f)
			var expected []parser.Entry
			wantByTrace := make(map[string]int)
			for {
				rec, rerr := rr.Next()
				if errors.Is(rerr, io.EOF) {
					break
				}
				if rerr != nil {
					t.Fatalf("read %s: %v", name, rerr)
				}
				entry := parser.ParseRecord(rec)
				expected = append(expected, entry)
				if entry.TraceID != "" {
					wantByTrace[entry.TraceID]++
				}
				ok, serr := q.Submit(context.Background(), entry)
				if !ok || serr != nil {
					t.Fatalf("Submit %s entry %d = (%v, %v)", name, len(expected), ok, serr)
				}
			}

			if err := q.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}

			if len(expected) == 0 {
				t.Fatalf("%s produced 0 entries", name)
			}

			st := s.Stats()
			if st.TotalIngested != uint64(len(expected)) || st.LiveEntries != len(expected) ||
				st.EvictedByCount != 0 || st.EvictedByBytes != 0 || st.Dropped != 0 {
				t.Fatalf("%s stats = %+v, want %d entries with 0 evicted/dropped", name, st, len(expected))
			}
			if st.ActiveTraces != len(wantByTrace) {
				t.Fatalf("%s ActiveTraces = %d, want %d", name, st.ActiveTraces, len(wantByTrace))
			}

			// Verify order and content preserved verbatim.
			got := s.Slice(0, s.Len())
			if len(got) != len(expected) {
				t.Fatalf("%s Slice len = %d, want %d", name, len(got), len(expected))
			}
			for i, e := range got {
				if e.Seq != uint64(i+1) {
					t.Fatalf("%s entry %d Seq = %d, want %d", name, i, e.Seq, i+1)
				}
				if e.Entry.Raw != expected[i].Raw || e.Entry.Message != expected[i].Message || e.Entry.TraceID != expected[i].TraceID {
					t.Fatalf("%s entry %d mismatch", name, i)
				}
			}

			// Verify correlation index matches every trace ID in the fixture.
			for tid, wantCount := range wantByTrace {
				entries := s.TraceEntries(tid)
				if len(entries) != wantCount {
					t.Fatalf("%s TraceEntries(%q) len = %d, want %d", name, tid, len(entries), wantCount)
				}
				for _, te := range entries {
					if te.Entry.TraceID != tid {
						t.Fatalf("%s TraceEntries(%q) returned entry with TraceID %q", name, tid, te.Entry.TraceID)
					}
				}
			}
		})
	}
}

func TestStoreFloodRaceAndBoundedMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping flood and memory-bound test in short mode")
	}

	const (
		maxEntries = 4096
		maxBytes   = int64(4 << 20) // 4 MiB ring cap
		halfCount  = 50_000
		totalCount = halfCount * 2
	)

	s := New(Config{
		MaxEntries: maxEntries,
		MaxBytes:   maxBytes,
	})
	q, err := NewIngestQueue(s, QueueConfig{
		Capacity:  1024,
		BatchSize: 256,
		Overflow:  OverflowBlock,
	})
	if err != nil {
		t.Fatalf("NewIngestQueue: %v", err)
	}

	// Run concurrent readers throughout the flood to stress lock safety and
	// eviction-safe correlation lookups under -race.
	stopReaders := make(chan struct{})
	var readerWG sync.WaitGroup
	for r := 0; r < 3; r++ {
		readerWG.Add(1)
		go func(id int) {
			defer readerWG.Done()
			var lastSeq uint64
			for {
				select {
				case <-stopReaders:
					return
				default:
				}
				st := s.Stats()
				if st.LiveEntries > maxEntries {
					t.Errorf("reader %d saw LiveEntries=%d > maxEntries=%d", id, st.LiveEntries, maxEntries)
				}
				if st.ActiveTraces > maxEntries {
					t.Errorf("reader %d saw ActiveTraces=%d > maxEntries=%d", id, st.ActiveTraces, maxEntries)
				}
				if st.LiveEntries > 0 {
					win := s.Slice(0, 10)
					if len(win) > 0 {
						tid := win[0].Entry.TraceID
						for _, te := range s.TraceEntries(tid) {
							if te.Entry.TraceID != tid {
								t.Errorf("TraceEntries(%q) returned mismatched TraceID %q", tid, te.Entry.TraceID)
							}
						}
					}
					if newer, _ := s.Since(lastSeq, 50); len(newer) > 0 {
						lastSeq = newer[len(newer)-1].Seq
					}
				}
			}
		}(r)
	}

	payloadBase := strings.Repeat("p", 1500) // ~1.5 KiB distinct allocation per entry -> >150 MB pushed
	pushRange := func(start, end int) {
		for i := start; i < end; i++ {
			raw := fmt.Sprintf("%07d-%s", i, payloadBase)
			e := parser.Entry{
				Service: "api",
				Message: fmt.Sprintf("flood-%d", i),
				TraceID: fmt.Sprintf("trace-%d", i), // unique trace ID every entry
				Raw:     raw,
				Fields:  map[string]any{"seq_hint": i, "payload": raw},
			}
			ok, serr := q.Submit(context.Background(), e)
			if !ok || serr != nil {
				t.Fatalf("flood Submit %d = (%v, %v)", i, ok, serr)
			}
		}
	}

	// First half: fill ring buffer and reach steady-state eviction.
	pushRange(0, halfCount)
	// Wait until first half has been ingested before measuring midpoint heap.
	deadline := time.Now().Add(10 * time.Second)
	for s.Stats().TotalIngested < halfCount && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	runtime.GC()
	runtime.GC()
	var midMem runtime.MemStats
	runtime.ReadMemStats(&midMem)

	// Second half: push another ~100+ MB of unique-trace entries.
	pushRange(halfCount, totalCount)
	if err := q.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	close(stopReaders)
	readerWG.Wait()

	st := s.Stats()
	if st.TotalIngested != totalCount {
		t.Fatalf("TotalIngested = %d, want %d", st.TotalIngested, totalCount)
	}
	if st.LiveEntries > maxEntries {
		t.Fatalf("LiveEntries = %d > maxEntries = %d", st.LiveEntries, maxEntries)
	}
	if st.LiveBytes > maxBytes {
		t.Fatalf("LiveBytes = %d > maxBytes = %d", st.LiveBytes, maxBytes)
	}
	if st.ActiveTraces > st.LiveEntries {
		t.Fatalf("ActiveTraces = %d > LiveEntries = %d (index leaked evicted traces)", st.ActiveTraces, st.LiveEntries)
	}
	if st.EvictedByCount+st.EvictedByBytes != totalCount-uint64(st.LiveEntries) {
		t.Fatalf("eviction sum %d != expected %d",
			st.EvictedByCount+st.EvictedByBytes, totalCount-uint64(st.LiveEntries))
	}

	// Verify memory stayed bounded after pushing >150 MB through a 4 MiB ring.
	runtime.GC()
	runtime.GC()
	var endMem runtime.MemStats
	runtime.ReadMemStats(&endMem)

	// Generous upper bound (64 MiB ceiling and <= 32 MiB growth over midpoint)
	// to stay flake-free even with -race instrumentation overhead while still
	// catching unbounded ring/index retention.
	const maxAllowedHeap uint64 = 64 << 20
	const maxAllowedGrowth uint64 = 32 << 20
	if endMem.HeapAlloc > maxAllowedHeap {
		t.Fatalf("HeapAlloc after flood = %d bytes (%.2f MiB), exceeds bound %d MiB",
			endMem.HeapAlloc, float64(endMem.HeapAlloc)/(1<<20), maxAllowedHeap>>20)
	}
	if endMem.HeapAlloc > midMem.HeapAlloc+maxAllowedGrowth {
		t.Fatalf("HeapAlloc grew unboundedly during second half of flood: mid=%.2f MiB end=%.2f MiB",
			float64(midMem.HeapAlloc)/(1<<20), float64(endMem.HeapAlloc)/(1<<20))
	}
}

func TestStoreSnapshotWindowConsistent(t *testing.T) {
	s := New(Config{MaxEntries: 10, MaxBytes: DefaultMaxBytes})

	// Empty store and nil bounds are safe.
	st, rows := s.SnapshotWindow(func(st Stats) (int, int) {
		return 0, st.LiveEntries
	})
	if st != (Stats{}) || rows != nil {
		t.Fatalf("empty SnapshotWindow = (%+v, %v), want zero stats and nil rows", st, rows)
	}
	st, rows = s.SnapshotWindow(nil)
	if st != (Stats{}) || rows != nil {
		t.Fatalf("nil bounds SnapshotWindow = (%+v, %v), want zero stats and nil rows", st, rows)
	}

	// Push 15 entries into capacity-10 ring -> live seqs [6..15].
	for i := 1; i <= 15; i++ {
		s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i), TraceID: fmt.Sprintf("t%d", i%3)})
	}

	// Request last 4 entries (indices [6, 10) -> seqs 12..15).
	st, rows = s.SnapshotWindow(func(st Stats) (int, int) {
		return st.LiveEntries - 4, st.LiveEntries
	})
	if st.LiveEntries != 10 || st.OldestSeq != 6 || st.NewestSeq != 15 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if len(rows) != 4 || rows[0].Seq != 12 || rows[3].Seq != 15 {
		t.Fatalf("unexpected rows: %+v", rows)
	}

	// Concurrent writer causing continuous evictions while readers take snapshots:
	// every snapshot must have exact consistency between Stats and row Seqs.
	stop := make(chan struct{})
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for i := 16; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i), TraceID: "tr"})
		}
	}()

	for i := 0; i < 500; i++ {
		var reqStart, reqEnd int
		gotStats, gotRows := s.SnapshotWindow(func(st Stats) (int, int) {
			reqEnd = st.LiveEntries
			reqStart = st.LiveEntries - 5
			if reqStart < 0 {
				reqStart = 0
			}
			return reqStart, reqEnd
		})
		wantLen := reqEnd - reqStart
		if len(gotRows) != wantLen {
			close(stop)
			writerWG.Wait()
			t.Fatalf("iter %d: len(rows)=%d, want %d (stats=%+v)", i, len(gotRows), wantLen, gotStats)
		}
		if wantLen > 0 {
			wantFirst := gotStats.OldestSeq + uint64(reqStart)
			wantLast := gotStats.OldestSeq + uint64(reqEnd-1)
			if gotRows[0].Seq != wantFirst || gotRows[len(gotRows)-1].Seq != wantLast {
				close(stop)
				writerWG.Wait()
				t.Fatalf("iter %d: inconsistent snapshot seqs [%d..%d], want [%d..%d] (stats=%+v)",
					i, gotRows[0].Seq, gotRows[len(gotRows)-1].Seq, wantFirst, wantLast, gotStats)
			}
		}
	}

	close(stop)
	writerWG.Wait()
}

func TestStoreSnapshotSeqsConsistentAndSkipsEvicted(t *testing.T) {
	s := New(Config{MaxEntries: 10, MaxBytes: DefaultMaxBytes})

	// Empty store and nil selector are safe.
	st, rows := s.SnapshotSeqs(nil)
	if st != (Stats{}) || rows != nil {
		t.Fatalf("nil SnapshotSeqs = (%+v, %v), want zero/nil", st, rows)
	}
	st, rows = s.SnapshotSeqs(func(st Stats) []uint64 { return []uint64{1, 2} })
	if st != (Stats{}) || rows != nil {
		t.Fatalf("empty SnapshotSeqs = (%+v, %v), want zero/nil", st, rows)
	}

	// Push 15 entries into capacity-10 ring -> live seqs [6..15].
	for i := 1; i <= 15; i++ {
		s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i)})
	}

	// Request mix of evicted (2, 5), live non-contiguous (6, 9, 14), and future (99).
	st, rows = s.SnapshotSeqs(func(st Stats) []uint64 {
		return []uint64{2, 5, 6, 9, 14, 99}
	})
	if st.OldestSeq != 6 || st.NewestSeq != 15 || st.LiveEntries != 10 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if len(rows) != 3 || rows[0].Seq != 6 || rows[1].Seq != 9 || rows[2].Seq != 14 {
		t.Fatalf("unexpected rows: %+v", rows)
	}

	// Concurrent writer causing evictions while SnapshotSeqs picks live seqs from stats.
	stop := make(chan struct{})
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for i := 16; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i)})
		}
	}()

	for i := 0; i < 500; i++ {
		var want []uint64
		gotStats, gotRows := s.SnapshotSeqs(func(st Stats) []uint64 {
			want = nil
			if st.LiveEntries == 0 {
				return nil
			}
			for seq := st.OldestSeq; seq <= st.NewestSeq; seq += 2 {
				want = append(want, seq)
			}
			return want
		})
		if len(gotRows) != len(want) {
			close(stop)
			writerWG.Wait()
			t.Fatalf("iter %d: len(rows)=%d, want %d (stats=%+v)", i, len(gotRows), len(want), gotStats)
		}
		for idx, w := range want {
			if gotRows[idx].Seq != w {
				close(stop)
				writerWG.Wait()
				t.Fatalf("iter %d: row[%d].Seq=%d, want %d", i, idx, gotRows[idx].Seq, w)
			}
		}
	}

	close(stop)
	writerWG.Wait()
}

func TestStoreSnapshotTraceConsistentAndEvictionSafe(t *testing.T) {
	s := New(Config{MaxEntries: 6, MaxBytes: DefaultMaxBytes})

	// Empty store and empty/missing trace IDs are safe.
	st, rows := s.SnapshotTrace("")
	if st != (Stats{}) || rows != nil {
		t.Fatalf("empty SnapshotTrace('') = (%+v, %v), want zero/nil", st, rows)
	}
	st, rows = s.SnapshotTrace("missing")
	if st != (Stats{}) || rows != nil {
		t.Fatalf("empty SnapshotTrace('missing') = (%+v, %v), want zero/nil", st, rows)
	}

	// Push 8 entries into capacity-6 ring -> seqs 1, 2 evicted; live [3..8].
	entries := []parser.Entry{
		{Message: "t1-old", TraceID: "tr-1"},  // seq 1 (evicted)
		{Message: "t2-old", TraceID: "tr-2"},  // seq 2 (evicted)
		{Message: "t1-a", TraceID: "tr-1"},    // seq 3
		{Message: "other", TraceID: "tr-3"},   // seq 4
		{Message: "t1-b", TraceID: "tr-1"},    // seq 5
		{Message: "t2-only", TraceID: "tr-2"}, // seq 6
		{Message: "raw"},                      // seq 7
		{Message: "t1-c", TraceID: "tr-1"},    // seq 8
	}
	s.AppendBatch(entries)

	st, rows = s.SnapshotTrace("tr-1")
	if st.OldestSeq != 3 || st.NewestSeq != 8 || st.LiveEntries != 6 || st.ActiveTraces != 3 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if len(rows) != 3 || rows[0].Seq != 3 || rows[1].Seq != 5 || rows[2].Seq != 8 {
		t.Fatalf("SnapshotTrace(tr-1) = %+v, want seqs [3, 5, 8]", rows)
	}
	if rows[0].Entry.Message != "t1-a" || rows[1].Entry.Message != "t1-b" || rows[2].Entry.Message != "t1-c" {
		t.Fatalf("unexpected messages: %q, %q, %q", rows[0].Entry.Message, rows[1].Entry.Message, rows[2].Entry.Message)
	}

	// Unknown trace returns consistent live stats and nil rows.
	st, rows = s.SnapshotTrace("unknown")
	if st.LiveEntries != 6 || rows != nil {
		t.Fatalf("SnapshotTrace(unknown) = (%+v, %v), want LiveEntries=6 and nil", st, rows)
	}

	// Concurrent writer causing evictions: every returned entry must fall within
	// [st.OldestSeq, st.NewestSeq] and match the requested traceID.
	stop := make(chan struct{})
	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for i := 9; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			tid := "tr-1"
			if i%2 == 0 {
				tid = fmt.Sprintf("tr-%d", i%5)
			}
			s.Append(parser.Entry{Message: fmt.Sprintf("m%d", i), TraceID: tid})
		}
	}()

	for i := 0; i < 400; i++ {
		gotStats, gotRows := s.SnapshotTrace("tr-1")
		var prevSeq uint64
		for _, r := range gotRows {
			if r.Entry.TraceID != "tr-1" {
				close(stop)
				writerWG.Wait()
				t.Fatalf("iter %d: wrong traceID %q", i, r.Entry.TraceID)
			}
			if r.Seq < gotStats.OldestSeq || r.Seq > gotStats.NewestSeq {
				close(stop)
				writerWG.Wait()
				t.Fatalf("iter %d: seq %d outside live [%d, %d]", i, r.Seq, gotStats.OldestSeq, gotStats.NewestSeq)
			}
			if r.Seq <= prevSeq {
				close(stop)
				writerWG.Wait()
				t.Fatalf("iter %d: non-increasing seq %d after %d", i, r.Seq, prevSeq)
			}
			prevSeq = r.Seq
		}
	}

	close(stop)
	writerWG.Wait()
}

func TestStoreErrorJumpAndFindInSeqs(t *testing.T) {
	s := New(Config{MaxEntries: 6, MaxBytes: DefaultMaxBytes})

	if _, _, _, found := s.NextError(0, 0); found {
		t.Fatal("empty store NextError should not find error")
	}
	if _, _, _, found := s.PrevError(0, 0); found {
		t.Fatal("empty store PrevError should not find error")
	}

	// Append 8 entries into capacity-6 ring -> seqs 1, 2 evicted; live [3..8].
	// Errors at seq 1 (evicted), 4, 7.
	levels := []parser.Level{
		parser.LevelError, // 1 (evicted)
		parser.LevelInfo,  // 2 (evicted)
		parser.LevelInfo,  // 3
		parser.LevelError, // 4
		parser.LevelWarn,  // 5
		parser.LevelInfo,  // 6
		parser.LevelError, // 7
		parser.LevelDebug, // 8
	}
	for i, lvl := range levels {
		s.Append(parser.Entry{Level: lvl, Message: fmt.Sprintf("m%d", i+1)})
	}

	// Evicted seq 1 must not be returned.
	seq, oldest, wrapped, found := s.NextError(3, 0)
	if !found || wrapped || seq != 4 || oldest != 3 {
		t.Fatalf("NextError(3) = (%d, oldest=%d, %v, %v), want (4, 3, false, true)", seq, oldest, wrapped, found)
	}
	seq, _, wrapped, found = s.NextError(4, 0)
	if !found || wrapped || seq != 7 {
		t.Fatalf("NextError(4) = (%d, %v, %v), want (7, false, true)", seq, wrapped, found)
	}
	seq, _, wrapped, found = s.NextError(7, 0)
	if !found || !wrapped || seq != 4 {
		t.Fatalf("NextError(7) = (%d, %v, %v), want (4, true, true)", seq, wrapped, found)
	}
	seq, _, wrapped, found = s.PrevError(4, 0)
	if !found || !wrapped || seq != 7 {
		t.Fatalf("PrevError(4) = (%d, %v, %v), want (7, true, true)", seq, wrapped, found)
	}
	// Pause cap maxSeq = 5 hides error at seq 7 -> seq 4 is sole error.
	seq, _, wrapped, found = s.NextError(4, 5)
	if !found || wrapped || seq != 4 {
		t.Fatalf("NextError(4, max=5) = (%d, %v, %v), want (4, false, true)", seq, wrapped, found)
	}

	// FindErrorInSeqs over filtered subset [3, 4, 6, 7, 8].
	seqs := []uint64{3, 4, 6, 7, 8}
	idx, seq, wrapped, found := s.FindErrorInSeqs(seqs, 0, true)
	if !found || wrapped || idx != 1 || seq != 4 {
		t.Fatalf("FindErrorInSeqs(cur=0, fwd) = (%d, %d, %v, %v), want (1, 4, false, true)", idx, seq, wrapped, found)
	}
	idx, seq, wrapped, found = s.FindErrorInSeqs(seqs, 3, true)
	if !found || !wrapped || idx != 1 || seq != 4 {
		t.Fatalf("FindErrorInSeqs(cur=3, fwd) = (%d, %d, %v, %v), want (1, 4, true, true)", idx, seq, wrapped, found)
	}
	idx, seq, wrapped, found = s.FindErrorInSeqs(seqs, 1, false)
	if !found || !wrapped || idx != 3 || seq != 7 {
		t.Fatalf("FindErrorInSeqs(cur=1, back) = (%d, %d, %v, %v), want (3, 7, true, true)", idx, seq, wrapped, found)
	}
	// Subset with no errors.
	if _, _, _, found := s.FindErrorInSeqs([]uint64{3, 5, 6, 8}, 0, true); found {
		t.Fatal("FindErrorInSeqs on error-free subset should report found=false")
	}
	// Reset clears ErrorIndex.
	s.Reset()
	if _, _, _, found := s.NextError(0, 0); found {
		t.Fatal("after Reset, NextError should report found=false")
	}
}

func TestStoreContextSnapshotsServiceAndStreamWithPauseCap(t *testing.T) {
	s := New(Config{MaxEntries: 40, MaxBytes: DefaultMaxBytes})

	// Push 30 entries: alternating services ("api" on odd, "db" on even) plus
	// untagged lines on multiples of 5.
	for i := 1; i <= 30; i++ {
		svc := "api"
		if i%2 == 0 {
			svc = "db"
		}
		if i%5 == 0 {
			svc = ""
		}
		s.Append(parser.Entry{
			Level:   parser.LevelInfo,
			Service: svc,
			Message: fmt.Sprintf("line-%d", i),
		})
	}

	// Service context around seq 13 ("api") with radius 5:
	// api seqs are odd numbers not divisible by 5: 1,3,7,9,11, [13], 17,19,21,23,27,29.
	st, rows, ok := s.SnapshotContextByService(13, "api", 5, 0)
	if !ok || st.LiveEntries != 30 {
		t.Fatalf("SnapshotContextByService(13) ok=%v live=%d", ok, st.LiveEntries)
	}
	wantSvcSeqs := []uint64{1, 3, 7, 9, 11, 13, 17, 19, 21, 23, 27}
	if len(rows) != len(wantSvcSeqs) {
		t.Fatalf("service context len = %d, want %d", len(rows), len(wantSvcSeqs))
	}
	for i, want := range wantSvcSeqs {
		if rows[i].Seq != want {
			t.Fatalf("service context[%d].Seq = %d, want %d", i, rows[i].Seq, want)
		}
	}

	// Service context with pausedAtSeq = 19 must cap strictly at <= 19.
	_, pausedSvcRows, ok := s.SnapshotContextByService(13, "api", 5, 19)
	if !ok {
		t.Fatal("paused SnapshotContextByService(13, max=19) should succeed")
	}
	wantPausedSvc := []uint64{1, 3, 7, 9, 11, 13, 17, 19}
	if len(pausedSvcRows) != len(wantPausedSvc) {
		t.Fatalf("paused service context len = %d, want %d", len(pausedSvcRows), len(wantPausedSvc))
	}
	for i, want := range wantPausedSvc {
		if pausedSvcRows[i].Seq != want {
			t.Fatalf("paused service context[%d].Seq = %d, want %d", i, pausedSvcRows[i].Seq, want)
		}
	}
	// Anchor above maxSeq is not found.
	if _, _, ok := s.SnapshotContextByService(21, "api", 5, 19); ok {
		t.Fatal("anchor above pausedAtSeq should return found=false")
	}
	// Wrong service for anchor is not found.
	if _, _, ok := s.SnapshotContextByService(13, "db", 5, 0); ok {
		t.Fatal("mismatched service should return found=false")
	}

	// Stream context around seq 15 (untagged) with radius 5: [10..20].
	_, streamRows, ok := s.SnapshotContextStream(15, 5, 0)
	if !ok || len(streamRows) != 11 || streamRows[0].Seq != 10 || streamRows[10].Seq != 20 {
		t.Fatalf("stream context(15) = (ok=%v len=%d), want 11 rows [10..20]", ok, len(streamRows))
	}
	// Stream context with pausedAtSeq = 17 caps strictly at [10..17].
	_, pausedStream, ok := s.SnapshotContextStream(15, 5, 17)
	if !ok || len(pausedStream) != 8 || pausedStream[0].Seq != 10 || pausedStream[7].Seq != 17 {
		t.Fatalf("paused stream context(15, max=17) = (ok=%v len=%d), want 8 rows [10..17]", ok, len(pausedStream))
	}
	// Stream context near start boundary (seq 2, radius 5) -> [1..7].
	_, startStream, ok := s.SnapshotContextStream(2, 5, 0)
	if !ok || len(startStream) != 7 || startStream[0].Seq != 1 || startStream[6].Seq != 7 {
		t.Fatalf("start stream context(2) = (ok=%v len=%d), want 7 rows [1..7]", ok, len(startStream))
	}

	// Evict anchor seq 13 by filling a tiny ring -> both context methods report found=false.
	tiny := New(Config{MaxEntries: 4, MaxBytes: DefaultMaxBytes})
	for i := 1; i <= 10; i++ {
		tiny.Append(parser.Entry{Service: "api", Message: fmt.Sprintf("m%d", i)})
	}
	if _, _, ok := tiny.SnapshotContextByService(2, "api", 5, 0); ok {
		t.Fatal("evicted anchor in service context should return found=false")
	}
	if _, _, ok := tiny.SnapshotContextStream(2, 5, 0); ok {
		t.Fatal("evicted anchor in stream context should return found=false")
	}
}

func TestIngestQueueSubmitBatchOrderingOverflowAndClose(t *testing.T) {
	// 1. OverflowBlock: preserves FIFO order across batches and flushes on Close.
	st := New(Config{MaxEntries: 100})
	q, err := NewIngestQueue(st, QueueConfig{Capacity: 16, BatchSize: 8, Overflow: OverflowBlock})
	if err != nil {
		t.Fatalf("NewIngestQueue err = %v", err)
	}

	var batch []parser.Entry
	for i := 1; i <= 25; i++ {
		batch = append(batch, parser.Entry{Message: fmt.Sprintf("msg-%d", i)})
	}
	n, err := q.SubmitBatch(context.Background(), batch)
	if err != nil || n != 25 {
		t.Fatalf("SubmitBatch(block) = (%d, %v), want (25, nil)", n, err)
	}
	if n0, err := q.SubmitBatch(context.Background(), nil); err != nil || n0 != 0 {
		t.Fatalf("SubmitBatch(empty) = (%d, %v), want (0, nil)", n0, err)
	}
	if err := q.Close(); err != nil {
		t.Fatalf("Close err = %v", err)
	}

	got := st.Slice(0, st.Len())
	if len(got) != 25 {
		t.Fatalf("store.Len() = %d, want 25", len(got))
	}
	for i, se := range got {
		want := fmt.Sprintf("msg-%d", i+1)
		if se.Entry.Message != want {
			t.Fatalf("entry[%d].Message = %q, want %q", i, se.Entry.Message, want)
		}
	}

	// SubmitBatch after Close returns ErrClosed.
	if n, err := q.SubmitBatch(context.Background(), batch[:1]); !errors.Is(err, ErrClosed) || n != 0 {
		t.Fatalf("SubmitBatch after Close = (%d, %v), want (0, ErrClosed)", n, err)
	}

	// Nil queue returns ErrClosed.
	var nilQ *IngestQueue
	if n, err := nilQ.SubmitBatch(context.Background(), batch[:1]); !errors.Is(err, ErrClosed) || n != 0 {
		t.Fatalf("nil SubmitBatch = (%d, %v), want (0, ErrClosed)", n, err)
	}

	// 2. Cancelled context under OverflowBlock fails immediately.
	st2 := New(Config{MaxEntries: 100})
	q2, err := NewIngestQueue(st2, QueueConfig{Capacity: 8, Overflow: OverflowBlock})
	if err != nil {
		t.Fatalf("NewIngestQueue err = %v", err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if n, err := q2.SubmitBatch(cancelCtx, batch[:3]); !errors.Is(err, context.Canceled) || n != 0 {
		t.Fatalf("SubmitBatch(canceled) = (%d, %v), want (0, context.Canceled)", n, err)
	}
	_ = q2.Close()

	// 3. OverflowDropNewest: records dropped count when saturated and never blocks.
	st3 := New(Config{MaxEntries: 1000})
	q3, err := NewIngestQueue(st3, QueueConfig{Capacity: 1, BatchSize: 1, Overflow: OverflowDropNewest})
	if err != nil {
		t.Fatalf("NewIngestQueue err = %v", err)
	}
	large := make([]parser.Entry, 200)
	for i := range large {
		large[i] = parser.Entry{Message: fmt.Sprintf("drop-%d", i)}
	}
	accepted, err := q3.SubmitBatch(context.Background(), large)
	if err != nil {
		t.Fatalf("SubmitBatch(drop) err = %v", err)
	}
	_ = q3.Close()
	stats := st3.Stats()
	if uint64(accepted)+stats.Dropped != uint64(len(large)) {
		t.Fatalf("accepted(%d) + dropped(%d) != %d", accepted, stats.Dropped, len(large))
	}
	if int(stats.TotalIngested) != accepted {
		t.Fatalf("TotalIngested(%d) != accepted(%d)", stats.TotalIngested, accepted)
	}
}
