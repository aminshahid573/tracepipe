package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aminshahid573/tracepipe/internal/store"
)

func TestFloodStress(t *testing.T) {
	if os.Getenv("TRACEPIPE_STRESS") != "1" {
		t.Skip("set TRACEPIPE_STRESS=1 to run headless flood/memory stress test")
	}

	t.Run("default_bounds", func(t *testing.T) {
		runFloodScenario(t, floodScenario{
			lines:      400_000,
			maxEntries: store.DefaultMaxEntries,
			maxBytes:   store.DefaultMaxBytes,
			largeEvery: 200,
			largeSize:  2048,
			wantCount:  true,
		})
	})

	t.Run("tight_max_bytes", func(t *testing.T) {
		runFloodScenario(t, floodScenario{
			lines:      400_000,
			maxEntries: store.DefaultMaxEntries,
			maxBytes:   16 << 20, // 16 MiB
			largeEvery: 25,
			largeSize:  4096,
			wantBytes:  true,
		})
	})
}

type floodScenario struct {
	lines      int
	maxEntries int
	maxBytes   int64
	largeEvery int
	largeSize  int
	wantCount  bool
	wantBytes  bool
}

func runFloodScenario(t *testing.T, sc floodScenario) {
	t.Helper()

	runtime.GC()

	st := store.New(store.Config{
		MaxEntries: sc.maxEntries,
		MaxBytes:   sc.maxBytes,
	})
	q, err := store.NewIngestQueue(st, store.QueueConfig{
		Overflow: store.OverflowBlock,
	})
	if err != nil {
		t.Fatalf("NewIngestQueue: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	doneCh := make(chan error, 1)
	exited := make(chan struct{})

	var (
		peakHeapAlloc uint64
		peakHeapInuse uint64
		peakRSSBytes  uint64
		maxLiveCount  int
		maxLiveBytes  int64
		boundViolated string
	)

	stopSample := make(chan struct{})
	sampleDone := make(chan struct{})
	go func() {
		defer close(sampleDone)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		var ms runtime.MemStats
		sample := func() {
			runtime.ReadMemStats(&ms)
			if ms.HeapAlloc > peakHeapAlloc {
				peakHeapAlloc = ms.HeapAlloc
			}
			if ms.HeapInuse > peakHeapInuse {
				peakHeapInuse = ms.HeapInuse
			}
			if rss := readProcRSSBytes(); rss > peakRSSBytes {
				peakRSSBytes = rss
			}
			stats := st.Stats()
			if stats.LiveEntries > maxLiveCount {
				maxLiveCount = stats.LiveEntries
			}
			if stats.LiveBytes > maxLiveBytes {
				maxLiveBytes = stats.LiveBytes
			}
			if boundViolated == "" {
				if stats.LiveEntries > sc.maxEntries {
					boundViolated = fmt.Sprintf("live entries %d > max entries %d", stats.LiveEntries, sc.maxEntries)
				} else if stats.LiveBytes > sc.maxBytes {
					boundViolated = fmt.Sprintf("live bytes %d > max bytes %d", stats.LiveBytes, sc.maxBytes)
				}
			}
		}
		sample()
		for {
			select {
			case <-stopSample:
				sample()
				return
			case <-ticker.C:
				sample()
			}
		}
	}()

	start := time.Now()
	go ingestStdin(ctx, pr, q, doneCh, exited)

	prodErrCh := make(chan error, 1)
	go func() {
		bw := bufio.NewWriterSize(pw, 256*1024)
		err := writeFloodLines(bw, sc.lines, sc.largeEvery, sc.largeSize)
		if flushErr := bw.Flush(); err == nil {
			err = flushErr
		}
		_ = pw.Close()
		prodErrCh <- err
	}()

	prodErr := <-prodErrCh
	ingestErr := <-doneCh
	<-exited
	elapsed := time.Since(start)
	_ = pr.Close()

	close(stopSample)
	<-sampleDone

	if prodErr != nil {
		t.Fatalf("producer error: %v", prodErr)
	}
	if ingestErr != nil {
		t.Fatalf("ingest error: %v", ingestErr)
	}
	if boundViolated != "" {
		t.Fatalf("ring buffer bound violated during flood: %s", boundViolated)
	}

	stats := st.Stats()
	if stats.TotalIngested != uint64(sc.lines) {
		t.Fatalf("TotalIngested = %d, want %d", stats.TotalIngested, sc.lines)
	}
	if stats.Dropped != 0 {
		t.Fatalf("Dropped = %d, want 0 under OverflowBlock", stats.Dropped)
	}
	if stats.LiveEntries > sc.maxEntries {
		t.Fatalf("final LiveEntries = %d > maxEntries = %d", stats.LiveEntries, sc.maxEntries)
	}
	if stats.LiveBytes > sc.maxBytes {
		t.Fatalf("final LiveBytes = %d > maxBytes = %d", stats.LiveBytes, sc.maxBytes)
	}
	if sc.wantCount && stats.EvictedByCount == 0 {
		t.Fatalf("expected count-based evictions > 0, got 0")
	}
	if sc.wantBytes && stats.EvictedByBytes == 0 {
		t.Fatalf("expected byte-based evictions > 0, got 0")
	}

	runtime.GC()
	var liveAfterGC runtime.MemStats
	runtime.ReadMemStats(&liveAfterGC)
	runtime.KeepAlive(st)
	vmHWM := readProcHWMBytes()

	linesPerSec := float64(sc.lines) / elapsed.Seconds()
	t.Logf(
		"lines=%d elapsed=%s rate=%.0f lines/s dropped=%d evicted_count=%d evicted_bytes=%d "+
			"final_entries=%d (cap=%d, max_seen=%d) final_live_bytes=%.2f MiB (cap=%.2f MiB, max_seen=%.2f MiB) "+
			"peak_heap_alloc=%.2f MiB peak_heap_inuse=%.2f MiB live_post_gc_heap=%.2f MiB peak_rss=%.2f MiB proc_vmhwm=%.2f MiB active_traces=%d",
		sc.lines,
		elapsed.Round(time.Millisecond),
		linesPerSec,
		stats.Dropped,
		stats.EvictedByCount,
		stats.EvictedByBytes,
		stats.LiveEntries, sc.maxEntries, maxLiveCount,
		mib(uint64(stats.LiveBytes)), mib(uint64(sc.maxBytes)), mib(uint64(maxLiveBytes)),
		mib(peakHeapAlloc), mib(peakHeapInuse), mib(liveAfterGC.HeapAlloc), mib(peakRSSBytes), mib(vmHWM),
		stats.ActiveTraces,
	)
}

func writeFloodLines(w *bufio.Writer, count, largeEvery, largeSize int) error {
	pad := strings.Repeat("x", largeSize)
	baseTime := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

	for i := 0; i < count; i++ {
		ts := baseTime.Add(time.Duration(i) * time.Microsecond)
		traceNum := i / 8
		spanNum := i % 8
		lvl := "info"
		pinoLvl := 30
		if i%40 == 0 {
			lvl = "error"
			pinoLvl = 50
		} else if i%15 == 0 {
			lvl = "warn"
			pinoLvl = 40
		} else if i%7 == 0 {
			lvl = "debug"
			pinoLvl = 20
		}

		var err error
		if largeEvery > 0 && i%largeEvery == 0 {
			_, err = fmt.Fprintf(w,
				`{"time":"%s","level":"%s","service":"orders","msg":"large payload #%d","trace_id":"tr-%06d","span_id":"sp-%d","duration_ms":%d,"payload":"%s"}`+"\n",
				ts.Format(time.RFC3339Nano), lvl, i, traceNum, spanNum, 12+(i%900), pad,
			)
		} else {
			switch i % 6 {
			case 0: // slog
				_, err = fmt.Fprintf(w,
					`{"time":"%s","level":"%s","service":"api-gateway","msg":"handled request %d","trace_id":"tr-%06d","span_id":"sp-%d","duration_ms":%d,"status":200}`+"\n",
					ts.Format(time.RFC3339Nano), lvl, i, traceNum, spanNum, 5+(i%250),
				)
			case 1: // zap
				_, err = fmt.Fprintf(w,
					`{"ts":%.6f,"level":"%s","logger":"auth","msg":"token verified %d","traceId":"tr-%06d","spanId":"sp-%d","parentSpanId":"sp-0","latency_ms":%d}`+"\n",
					float64(ts.UnixNano())/1e9, lvl, i, traceNum, spanNum, 2+(i%80),
				)
			case 2: // zerolog
				_, err = fmt.Fprintf(w,
					`{"time":"%s","level":"%s","service":"payments","message":"charge settled %d","request_id":"tr-%06d","span_id":"sp-%d","duration":"%dms"}`+"\n",
					ts.Format(time.RFC3339Nano), lvl, i, traceNum, spanNum, 15+(i%400),
				)
			case 3: // pino
				_, err = fmt.Fprintf(w,
					`{"time":%d,"level":%d,"app":"postgres","msg":"query finished %d","reqId":"tr-%06d","span_id":"sp-%d","elapsed_ms":%d}`+"\n",
					ts.UnixMilli(), pinoLvl, i, traceNum, spanNum, 1+(i%120),
				)
			case 4: // logrus with Compose prefix + ANSI escape
				_, err = fmt.Fprintf(w,
					"worker-1 | \x1b[32m{\"timestamp\":\"%s\",\"level\":\"%s\",\"msg\":\"job completed %d\",\"correlation_id\":\"tr-%06d\",\"span_id\":\"sp-%d\",\"elapsed\":\"%dms\"}\x1b[0m\n",
					ts.Format(time.RFC3339Nano), lvl, i, traceNum, spanNum, 8+(i%180),
				)
			case 5: // Bunyan with Kubernetes timestamp prefix
				_, err = fmt.Fprintf(w,
					"%s {\"time\":\"%s\",\"level\":%d,\"service\":\"checkout\",\"msg\":\"cart updated %d\",\"x-request-id\":\"tr-%06d\",\"span_id\":\"sp-%d\",\"duration_ms\":%d}\n",
					ts.Format(time.RFC3339Nano), ts.Format(time.RFC3339Nano), pinoLvl, i, traceNum, spanNum, 4+(i%300),
				)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func mib(b uint64) float64 {
	return float64(b) / (1024 * 1024)
}

func readProcRSSBytes() uint64 {
	return readProcStatusKB("VmRSS:") * 1024
}

func readProcHWMBytes() uint64 {
	return readProcStatusKB("VmHWM:") * 1024
}

func readProcStatusKB(prefix string) uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				v, err := strconv.ParseUint(fields[1], 10, 64)
				if err == nil {
					return v
				}
			}
		}
	}
	return 0
}
