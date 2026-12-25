package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"sort"
	"time"
)

const (
	// DefaultInitialTraces is the number of historical traces emitted
	// immediately on startup so the UI opens populated with errors and slow
	// spans well under 100 ms.
	DefaultInitialTraces = 22

	// MaxInitialTraces caps the initial backfill so startup stays bounded and
	// fast even if a caller passes a large InitialTraces value.
	MaxInitialTraces = 200

	// DefaultInterval is the base cadence between live generated traces after
	// the initial backfill completes.
	DefaultInterval = 450 * time.Millisecond

	// backfillSlotSpacing separates consecutive backfill trace windows so every
	// generated trace (max duration <= 1050ms) finishes strictly before the
	// next trace starts, keeping the entire initial backfill chronologically
	// ordered.
	backfillSlotSpacing = 1200 * time.Millisecond
)

// Services lists the five microservice names emitted by the demo generator.
var Services = []string{
	"api-gateway",
	"auth",
	"orders",
	"postgres",
	"payment",
}

// Config configures a demo log Generator.
type Config struct {
	// Seed initializes the PRNG deterministically when non-zero. When zero, a
	// fresh time-based seed is chosen.
	Seed uint64

	// Now supplies the current wall-clock time. When nil, time.Now is used.
	Now func() time.Time

	// InitialTraces controls how many completed traces are emitted immediately
	// in the chronological backfill. Values <= 0 default to DefaultInitialTraces
	// unless NoBackfill is true. Values above MaxInitialTraces are clamped.
	InitialTraces int

	// NoBackfill disables the initial historical backfill when true.
	NoBackfill bool

	// Interval is the base delay between live traces after backfill. Values
	// <= 0 default to DefaultInterval.
	Interval time.Duration

	// MaxLiveTraces optionally stops Run after emitting this many live traces
	// post-backfill. Values <= 0 stream indefinitely until ctx is cancelled.
	MaxLiveTraces int
}

// Generator produces realistic mixed-service JSONL logs (slog, zap, zerolog,
// logrus, and pino) plus occasional Go panic stack traces across API Gateway,
// Auth, Orders, Postgres, and Payment.
type Generator struct {
	rng           *rand.Rand
	nowFn         func() time.Time
	initialTraces int
	noBackfill    bool
	interval      time.Duration
	maxLiveTraces int

	orderSeq uint64
	traceSeq uint64
}

// New creates a Generator configured with cfg.
func New(cfg Config) *Generator {
	seed := cfg.Seed
	if seed == 0 {
		seed = uint64(time.Now().UnixNano())
		if seed == 0 {
			seed = 1
		}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	initTraces := cfg.InitialTraces
	if !cfg.NoBackfill {
		if initTraces <= 0 {
			initTraces = DefaultInitialTraces
		}
		if initTraces > MaxInitialTraces {
			initTraces = MaxInitialTraces
		}
	} else {
		initTraces = 0
	}

	interval := cfg.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}

	return &Generator{
		rng:           rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		nowFn:         nowFn,
		initialTraces: initTraces,
		noBackfill:    cfg.NoBackfill,
		interval:      interval,
		maxLiveTraces: cfg.MaxLiveTraces,
		orderSeq:      1040,
	}
}

type scenarioKind uint8

const (
	scenarioHealthyCheckout scenarioKind = iota
	scenarioHealthyRead
	scenarioSlowPaymentTimeout
	scenarioSlowPostgresLock
	scenarioAuthRejected
	scenarioSlowDegradedScan
	scenarioBackgroundEvent
)

// InitialBatches generates the bounded, chronologically ordered initial
// backfill ending shortly before Now(). Each returned slice is one trace (or
// background event) batch of raw log lines ready for multiline grouping and
// parsing.
func (g *Generator) InitialBatches() [][]string {
	if g.noBackfill || g.initialTraces <= 0 {
		return nil
	}

	n := g.initialTraces
	anchorEnd := g.nowFn().UTC().Truncate(time.Millisecond).Add(-100 * time.Millisecond)
	schedule := g.backfillSchedule(n)

	batches := make([][]string, 0, n)
	for i, kind := range schedule {
		// Space trace end times by backfillSlotSpacing so each trace completes
		// strictly before the next begins.
		slotEnd := anchorEnd.Add(-time.Duration(n-1-i) * backfillSlotSpacing)
		// Guarantee the panic stack appears on the lock-timeout error trace in
		// the recent tail (and also on earlier lock-timeout traces).
		withPanic := kind == scenarioSlowPostgresLock
		batches = append(batches, g.buildScenario(kind, slotEnd, withPanic))
	}
	return batches
}

// NextBatch generates one live trace (or occasional background event) finishing
// at now (truncated to millisecond precision).
func (g *Generator) NextBatch(now time.Time) []string {
	end := now.UTC().Truncate(time.Millisecond)
	kind := g.pickLiveScenario()
	withPanic := kind == scenarioSlowPostgresLock && g.rng.IntN(2) == 0
	return g.buildScenario(kind, end, withPanic)
}

// Run immediately emits all initial backfill batches and then streams live
// traces until ctx is cancelled, MaxLiveTraces is reached, or emit returns an
// error.
func (g *Generator) Run(ctx context.Context, emit func(lines []string) error) error {
	if ctx == nil {
		ctx = context.Background()
	}

	for _, batch := range g.InitialBatches() {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(batch) == 0 {
			continue
		}
		if err := emit(batch); err != nil {
			return err
		}
	}

	return g.RunLive(ctx, emit)
}

// RunLive streams live traces (without initial backfill) until ctx is
// cancelled, MaxLiveTraces is reached, or emit returns an error.
func (g *Generator) RunLive(ctx context.Context, emit func(lines []string) error) error {
	if ctx == nil {
		ctx = context.Background()
	}

	emittedLive := 0
	timer := time.NewTimer(g.jitteredInterval())
	defer timer.Stop()

	for {
		if g.maxLiveTraces > 0 && emittedLive >= g.maxLiveTraces {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			batch := g.NextBatch(g.nowFn())
			if len(batch) > 0 {
				if err := emit(batch); err != nil {
					return err
				}
			}
			emittedLive++
			if g.maxLiveTraces > 0 && emittedLive >= g.maxLiveTraces {
				return nil
			}
			timer.Reset(g.jitteredInterval())
		}
	}
}

func (g *Generator) jitteredInterval() time.Duration {
	base := g.interval
	if base <= 5*time.Millisecond {
		return base
	}
	// +/- 20% jitter for natural live traffic rhythm.
	span := int64(base / 5)
	if span <= 0 {
		return base
	}
	offset := g.rng.Int64N(2*span+1) - span
	d := base + time.Duration(offset)
	if d < time.Millisecond {
		return time.Millisecond
	}
	return d
}

// backfillSchedule chooses a deterministic mix of scenarios for n backfill
// traces that guarantees:
//   - All 5 services and all 4 log levels across all 5 logger shapes appear.
//   - A healthy baseline of fast traces precedes slow/error traces.
//   - The most recent backfill traces end with a prominent ERROR + >500ms
//     critical-path span (slow payment timeout) right after a slow Postgres
//     lock timeout with a Go panic stack so a new user spots an error and can
//     inspect/waterfall it immediately.
func (g *Generator) backfillSchedule(n int) []scenarioKind {
	if n == 1 {
		return []scenarioKind{scenarioSlowPaymentTimeout}
	}
	if n == 2 {
		return []scenarioKind{scenarioSlowPostgresLock, scenarioSlowPaymentTimeout}
	}

	out := make([]scenarioKind, n)
	for i := 0; i < n; i++ {
		if i%3 == 1 {
			out[i] = scenarioHealthyRead
		} else {
			out[i] = scenarioHealthyCheckout
		}
	}

	// Place required showcase scenarios across the backfill, ensuring the tail
	// always highlights recent errors with >500ms critical-path spans.
	out[n-1] = scenarioSlowPaymentTimeout
	out[n-2] = scenarioSlowPostgresLock
	if n >= 3 {
		out[n-3] = scenarioHealthyCheckout
	}
	if n >= 4 {
		out[n-4] = scenarioAuthRejected
	}
	if n >= 5 {
		out[n-5] = scenarioSlowDegradedScan
	}
	if n >= 6 {
		out[n-6] = scenarioBackgroundEvent
	}
	if n >= 10 {
		out[3] = scenarioSlowPaymentTimeout
		out[6] = scenarioAuthRejected
	}
	if n >= 15 {
		out[9] = scenarioSlowDegradedScan
		out[12] = scenarioBackgroundEvent
	}
	return out
}

func (g *Generator) pickLiveScenario() scenarioKind {
	roll := g.rng.IntN(100)
	switch {
	case roll < 40:
		return scenarioHealthyCheckout
	case roll < 62:
		return scenarioHealthyRead
	case roll < 74:
		return scenarioSlowPaymentTimeout
	case roll < 83:
		return scenarioSlowPostgresLock
	case roll < 90:
		return scenarioAuthRejected
	case roll < 96:
		return scenarioSlowDegradedScan
	default:
		return scenarioBackgroundEvent
	}
}

type emittedEvent struct {
	endTime time.Time
	// order breaks equal-timestamp ties so children precede parents and point
	// markers keep their intended sequence.
	order int
	lines []string
}

func sortAndFlatten(events []emittedEvent) []string {
	sort.Slice(events, func(i, j int) bool {
		if !events[i].endTime.Equal(events[j].endTime) {
			return events[i].endTime.Before(events[j].endTime)
		}
		return events[i].order < events[j].order
	})
	total := 0
	for i := range events {
		total += len(events[i].lines)
	}
	out := make([]string, 0, total)
	for i := range events {
		out = append(out, events[i].lines...)
	}
	return out
}

func (g *Generator) buildScenario(kind scenarioKind, end time.Time, withPanic bool) []string {
	switch kind {
	case scenarioHealthyCheckout:
		return g.buildHealthyCheckout(end)
	case scenarioHealthyRead:
		return g.buildHealthyRead(end)
	case scenarioSlowPaymentTimeout:
		return g.buildSlowPaymentTimeout(end)
	case scenarioSlowPostgresLock:
		return g.buildSlowPostgresLock(end, withPanic)
	case scenarioAuthRejected:
		return g.buildAuthRejected(end)
	case scenarioSlowDegradedScan:
		return g.buildSlowDegradedScan(end)
	case scenarioBackgroundEvent:
		return g.buildBackgroundEvent(end)
	default:
		return g.buildHealthyCheckout(end)
	}
}

// buildHealthyCheckout creates a fast (~80-130ms) 5-service checkout trace.
func (g *Generator) buildHealthyCheckout(end time.Time) []string {
	traceID := g.nextTraceID()
	rootID := g.nextSpanID()
	authID := g.nextSpanID()
	ordersID := g.nextSpanID()
	pgSelectID := g.nextSpanID()
	pgInsertID := g.nextSpanID()
	payPrepID := g.nextSpanID()
	payChargeID := g.nextSpanID()

	orderID := g.nextOrderID()
	userID := g.pickUser()
	sku := g.pickSKU()
	amountCents := g.pickAmountCents()
	provider := g.pickProvider()
	region := g.pickRegion()
	clientIP := g.pickClientIP()

	authDur := g.randMs(10, 22)
	pgSelectDur := g.randMs(6, 14)
	pgInsertDur := g.randMs(8, 18)
	payPrepDur := g.randMs(3, 7)
	payChargeDur := g.randMs(24, 48)

	ordersDur := pgSelectDur + pgInsertDur + payPrepDur + payChargeDur + 14*time.Millisecond
	totalDur := authDur + ordersDur + 10*time.Millisecond
	start := end.Add(-totalDur)

	authEnd := start.Add(3*time.Millisecond + authDur)
	ordersStart := authEnd.Add(2 * time.Millisecond)
	ordersEnd := ordersStart.Add(ordersDur)

	traceEntryTime := ordersStart.Add(1 * time.Millisecond)
	pgSelectEnd := ordersStart.Add(3*time.Millisecond + pgSelectDur)
	pgInsertEnd := pgSelectEnd.Add(2*time.Millisecond + pgInsertDur)
	payPrepEnd := pgInsertEnd.Add(2*time.Millisecond + payPrepDur)
	payChargeEnd := payPrepEnd.Add(2*time.Millisecond + payChargeDur)

	events := []emittedEvent{
		{
			endTime: authEnd,
			order:   1,
			lines:   []string{g.zapAuth("info", authEnd, traceID, authID, rootID, authDur, "verify jwt", userID, "orders:write", 0)},
		},
		{
			endTime: traceEntryTime,
			order:   2,
			lines:   []string{g.zerologOrders("trace", traceEntryTime, traceID, g.nextSpanID(), ordersID, 0, "entering checkout handler", orderID, sku, 2, amountCents)},
		},
		{
			endTime: pgSelectEnd,
			order:   3,
			lines:   []string{g.logrusPostgres("debug", pgSelectEnd, traceID, pgSelectID, ordersID, pgSelectDur, "SELECT stock FROM inventory WHERE sku = $1 FOR UPDATE", 1, "shard-01", "")},
		},
		{
			endTime: pgInsertEnd,
			order:   4,
			lines:   []string{g.logrusPostgres("debug", pgInsertEnd, traceID, pgInsertID, ordersID, pgInsertDur, "INSERT INTO orders (id, user_id, total_cents) VALUES ($1, $2, $3)", 1, "shard-01", "")},
		},
		{
			endTime: payPrepEnd,
			order:   5,
			lines:   []string{g.pinoPayment(20, payPrepEnd, traceID, payPrepID, ordersID, payPrepDur, "preparing idempotent charge payload", provider, amountCents, 0)},
		},
		{
			endTime: payChargeEnd,
			order:   6,
			lines:   []string{g.pinoPayment(30, payChargeEnd, traceID, payChargeID, ordersID, payChargeDur, "payment charge captured", provider, amountCents, 200)},
		},
		{
			endTime: ordersEnd,
			order:   7,
			lines:   []string{g.zerologOrders("info", ordersEnd, traceID, ordersID, rootID, ordersDur, "order created", orderID, sku, 2, amountCents)},
		},
		{
			endTime: end,
			order:   8,
			lines:   []string{g.slogGateway("INFO", start, end, traceID, rootID, totalDur, "POST", "/v1/checkout", 200, "POST /v1/checkout completed", region, clientIP)},
		},
	}
	return sortAndFlatten(events)
}

// buildHealthyRead creates a fast (~25-55ms) read trace with auth debug cache hit.
func (g *Generator) buildHealthyRead(end time.Time) []string {
	traceID := g.nextTraceID()
	rootID := g.nextSpanID()
	authID := g.nextSpanID()
	ordersID := g.nextSpanID()
	pgID := g.nextSpanID()

	orderID := g.nextOrderID()
	userID := g.pickUser()
	sku := g.pickSKU()
	amountCents := g.pickAmountCents()
	region := g.pickRegion()
	clientIP := g.pickClientIP()

	authDur := g.randMs(5, 13)
	pgDur := g.randMs(7, 20)
	ordersDur := pgDur + 8*time.Millisecond
	totalDur := authDur + ordersDur + 7*time.Millisecond
	start := end.Add(-totalDur)

	authEnd := start.Add(2*time.Millisecond + authDur)
	ordersStart := authEnd.Add(2 * time.Millisecond)
	pgEnd := ordersStart.Add(3*time.Millisecond + pgDur)
	ordersEnd := ordersStart.Add(ordersDur)

	events := []emittedEvent{
		{
			endTime: authEnd,
			order:   1,
			lines:   []string{g.zapAuth("debug", authEnd, traceID, authID, rootID, authDur, "session token cache hit", userID, "orders:read", 0)},
		},
		{
			endTime: pgEnd,
			order:   2,
			lines:   []string{g.logrusPostgres("debug", pgEnd, traceID, pgID, ordersID, pgDur, "SELECT id, status, total_cents FROM orders WHERE id = $1", 1, "shard-02", "")},
		},
		{
			endTime: ordersEnd,
			order:   3,
			lines:   []string{g.zerologOrders("info", ordersEnd, traceID, ordersID, rootID, ordersDur, "order fetched", orderID, sku, 1, amountCents)},
		},
		{
			endTime: end,
			order:   4,
			lines:   []string{g.slogGateway("INFO", start, end, traceID, rootID, totalDur, "GET", "/v1/orders/"+orderID, 200, "GET /v1/orders/"+orderID+" completed", region, clientIP)},
		},
	}
	return sortAndFlatten(events)
}

// buildSlowPaymentTimeout creates a prominent ERROR trace (~720-980ms) where
// payment's upstream charge gateway timeout (>500ms) dominates the critical
// path, accompanied by a retry warning and a point-marker event.
func (g *Generator) buildSlowPaymentTimeout(end time.Time) []string {
	traceID := g.nextTraceID()
	rootID := g.nextSpanID()
	authID := g.nextSpanID()
	ordersID := g.nextSpanID()
	pgID := g.nextSpanID()
	payRetryID := g.nextSpanID()
	payTimeoutID := g.nextSpanID()
	pointID := g.nextSpanID()

	orderID := g.nextOrderID()
	userID := g.pickUser()
	sku := g.pickSKU()
	amountCents := g.pickAmountCents()
	provider := g.pickProvider()
	region := g.pickRegion()
	clientIP := g.pickClientIP()

	authDur := g.randMs(14, 24)
	pgDur := g.randMs(18, 34)
	payRetryDur := g.randMs(32, 52)
	payTimeoutDur := g.randMs(580, 820) // strictly > 500ms critical-path span

	ordersDur := pgDur + payRetryDur + payTimeoutDur + 26*time.Millisecond
	totalDur := authDur + ordersDur + 14*time.Millisecond
	start := end.Add(-totalDur)

	authEnd := start.Add(4*time.Millisecond + authDur)
	ordersStart := authEnd.Add(4 * time.Millisecond)
	pgEnd := ordersStart.Add(4*time.Millisecond + pgDur)
	payRetryEnd := pgEnd.Add(4*time.Millisecond + payRetryDur)
	payTimeoutEnd := payRetryEnd.Add(4*time.Millisecond + payTimeoutDur)
	pointTime := payTimeoutEnd.Add(4 * time.Millisecond)
	ordersEnd := ordersStart.Add(ordersDur)

	events := []emittedEvent{
		{
			endTime: authEnd,
			order:   1,
			lines:   []string{g.zapAuth("info", authEnd, traceID, authID, rootID, authDur, "verify jwt", userID, "orders:write", 0)},
		},
		{
			endTime: pgEnd,
			order:   2,
			lines:   []string{g.logrusPostgres("debug", pgEnd, traceID, pgID, ordersID, pgDur, "INSERT INTO orders (id, user_id, status) VALUES ($1, $2, 'pending')", 1, "shard-01", "")},
		},
		{
			endTime: payRetryEnd,
			order:   3,
			lines:   []string{g.pinoPayment(40, payRetryEnd, traceID, payRetryID, ordersID, payRetryDur, "retrying upstream payment gateway", provider, amountCents, 502)},
		},
		{
			endTime: payTimeoutEnd,
			order:   4,
			lines:   []string{g.pinoPayment(50, payTimeoutEnd, traceID, payTimeoutID, ordersID, payTimeoutDur, "charge gateway timeout", provider, amountCents, 504)},
		},
		{
			endTime: pointTime,
			order:   5,
			lines:   []string{g.zerologOrders("warn", pointTime, traceID, pointID, ordersID, 0, "order marked pending_retry", orderID, sku, 3, amountCents)},
		},
		{
			endTime: ordersEnd,
			order:   6,
			lines:   []string{g.zerologOrders("error", ordersEnd, traceID, ordersID, rootID, ordersDur, "create order failed: payment timeout", orderID, sku, 3, amountCents)},
		},
		{
			endTime: end,
			order:   7,
			lines:   []string{g.slogGateway("ERROR", start, end, traceID, rootID, totalDur, "POST", "/v1/checkout", 504, "POST /v1/checkout failed: upstream timeout", region, clientIP)},
		},
	}
	return sortAndFlatten(events)
}

// buildSlowPostgresLock creates an ERROR trace (~740-980ms) where Postgres
// connection pool wait and row lock timeout (>500ms) dominate the critical
// path, optionally attaching a realistic Go panic stack onto the orders ERROR
// entry so multiline grouping and the Inspector stack view are exercised.
func (g *Generator) buildSlowPostgresLock(end time.Time, withPanic bool) []string {
	traceID := g.nextTraceID()
	rootID := g.nextSpanID()
	authID := g.nextSpanID()
	ordersID := g.nextSpanID()
	pgPoolID := g.nextSpanID()
	pgLockID := g.nextSpanID()

	orderID := g.nextOrderID()
	userID := g.pickUser()
	sku := g.pickSKU()
	amountCents := g.pickAmountCents()
	region := g.pickRegion()
	clientIP := g.pickClientIP()

	authDur := g.randMs(12, 22)
	pgPoolDur := g.randMs(140, 210)
	pgLockDur := g.randMs(540, 700) // strictly > 500ms critical-path span

	ordersDur := pgPoolDur + pgLockDur + 20*time.Millisecond
	totalDur := authDur + ordersDur + 14*time.Millisecond
	start := end.Add(-totalDur)

	authEnd := start.Add(4*time.Millisecond + authDur)
	ordersStart := authEnd.Add(4 * time.Millisecond)
	pgPoolEnd := ordersStart.Add(4*time.Millisecond + pgPoolDur)
	pgLockEnd := pgPoolEnd.Add(4*time.Millisecond + pgLockDur)
	ordersEnd := ordersStart.Add(ordersDur)

	orderErrLines := []string{
		g.zerologOrders("error", ordersEnd, traceID, ordersID, rootID, ordersDur, "inventory reservation aborted: db lock timeout", orderID, sku, 1, amountCents),
	}
	if withPanic {
		orderErrLines = append(orderErrLines,
			"panic: sql: transaction has already been rolled back",
			"goroutine 142 [running]:",
			"github.com/acme/orders/internal/checkout.(*Service).ReserveStock(0xc0003a4080, {0x10a2f40, 0xc00048c120})",
			"\t/srv/orders/internal/checkout/reserve.go:118 +0x245",
			"github.com/acme/orders/internal/checkout.(*Handler).CreateOrder(0xc0001e2000, {0x109f1c0, 0xc0005100e0})",
			"\t/srv/orders/internal/checkout/http.go:74 +0x118",
		)
	}

	events := []emittedEvent{
		{
			endTime: authEnd,
			order:   1,
			lines:   []string{g.zapAuth("info", authEnd, traceID, authID, rootID, authDur, "verify jwt", userID, "orders:write", 0)},
		},
		{
			endTime: pgPoolEnd,
			order:   2,
			lines:   []string{g.logrusPostgres("warning", pgPoolEnd, traceID, pgPoolID, ordersID, pgPoolDur, "connection pool wait exceeded 100ms", 0, "shard-01", "")},
		},
		{
			endTime: pgLockEnd,
			order:   3,
			lines:   []string{g.logrusPostgres("error", pgLockEnd, traceID, pgLockID, ordersID, pgLockDur, "lock timeout on table inventory_locks", 0, "shard-01", "55P03")},
		},
		{
			endTime: ordersEnd,
			order:   4,
			lines:   orderErrLines,
		},
		{
			endTime: end,
			order:   5,
			lines:   []string{g.slogGateway("ERROR", start, end, traceID, rootID, totalDur, "POST", "/v1/checkout", 503, "POST /v1/checkout failed: service unavailable", region, clientIP)},
		},
	}
	return sortAndFlatten(events)
}

// buildAuthRejected creates a fast (~20-40ms) 401 unauthorized trace.
func (g *Generator) buildAuthRejected(end time.Time) []string {
	traceID := g.nextTraceID()
	rootID := g.nextSpanID()
	authID := g.nextSpanID()

	userID := g.pickUser()
	region := g.pickRegion()
	clientIP := g.pickClientIP()

	authDur := g.randMs(10, 24)
	totalDur := authDur + 8*time.Millisecond
	start := end.Add(-totalDur)
	authEnd := start.Add(4*time.Millisecond + authDur)

	events := []emittedEvent{
		{
			endTime: authEnd,
			order:   1,
			lines:   []string{g.zapAuth("error", authEnd, traceID, authID, rootID, authDur, "jwt signature expired", userID, "orders:write", 401)},
		},
		{
			endTime: end,
			order:   2,
			lines:   []string{g.slogGateway("WARN", start, end, traceID, rootID, totalDur, "POST", "/v1/orders", 401, "POST /v1/orders rejected: unauthorized", region, clientIP)},
		},
	}
	return sortAndFlatten(events)
}

// buildSlowDegradedScan creates a slow-but-successful (~650-880ms) trace with a
// >500ms Postgres sequential scan warning so slow non-error waterfalls appear.
func (g *Generator) buildSlowDegradedScan(end time.Time) []string {
	traceID := g.nextTraceID()
	rootID := g.nextSpanID()
	authID := g.nextSpanID()
	ordersID := g.nextSpanID()
	pgID := g.nextSpanID()
	payID := g.nextSpanID()

	orderID := g.nextOrderID()
	userID := g.pickUser()
	sku := g.pickSKU()
	amountCents := g.pickAmountCents()
	provider := g.pickProvider()
	region := g.pickRegion()
	clientIP := g.pickClientIP()

	authDur := g.randMs(12, 22)
	pgDur := g.randMs(540, 740) // strictly > 500ms slow span
	payDur := g.randMs(30, 52)
	ordersDur := pgDur + payDur + 18*time.Millisecond
	totalDur := authDur + ordersDur + 12*time.Millisecond
	start := end.Add(-totalDur)

	authEnd := start.Add(4*time.Millisecond + authDur)
	ordersStart := authEnd.Add(3 * time.Millisecond)
	pgEnd := ordersStart.Add(4*time.Millisecond + pgDur)
	payEnd := pgEnd.Add(4*time.Millisecond + payDur)
	ordersEnd := ordersStart.Add(ordersDur)

	events := []emittedEvent{
		{
			endTime: authEnd,
			order:   1,
			lines:   []string{g.zapAuth("warn", authEnd, traceID, authID, rootID, authDur, "jwks cache stale, refreshed keyset", userID, "orders:write", 0)},
		},
		{
			endTime: pgEnd,
			order:   2,
			lines:   []string{g.logrusPostgres("warning", pgEnd, traceID, pgID, ordersID, pgDur, "slow seq scan on order_items (missing index)", 4820, "shard-02", "")},
		},
		{
			endTime: payEnd,
			order:   3,
			lines:   []string{g.pinoPayment(30, payEnd, traceID, payID, ordersID, payDur, "payment charge captured", provider, amountCents, 200)},
		},
		{
			endTime: ordersEnd,
			order:   4,
			lines:   []string{g.zerologOrders("warn", ordersEnd, traceID, ordersID, rootID, ordersDur, "checkout completed with degraded latency", orderID, sku, 4, amountCents)},
		},
		{
			endTime: end,
			order:   5,
			lines:   []string{g.slogGateway("WARN", start, end, traceID, rootID, totalDur, "POST", "/v1/checkout", 200, "POST /v1/checkout slow response", region, clientIP)},
		},
	}
	return sortAndFlatten(events)
}

// buildBackgroundEvent emits non-trace operational logs from api-gateway and
// postgres (useful for service-scoped context view and level coverage).
func (g *Generator) buildBackgroundEvent(end time.Time) []string {
	t1 := end.Add(-25 * time.Millisecond)
	t2 := end
	return []string{
		g.slogGateway("DEBUG", time.Time{}, t1, "", "", 0, "", "", 0, "reloaded upstream route table", g.pickRegion(), ""),
		g.logrusPostgres("info", t2, "", "", "", g.randMs(18, 42), "wal checkpoint complete", 128, "shard-01", ""),
	}
}

// --- Logger-specific JSON encoders ---

type slogGatewayRecord struct {
	Time       string          `json:"time"`
	StartTime  string          `json:"start_time,omitempty"`
	Level      string          `json:"level"`
	Service    string          `json:"service"`
	Msg        string          `json:"msg"`
	TraceID    string          `json:"trace_id,omitempty"`
	SpanID     string          `json:"span_id,omitempty"`
	DurationMs int64           `json:"duration_ms,omitempty"`
	HTTP       *slogHTTPFields `json:"http,omitempty"`
	Status     int             `json:"status,omitempty"`
	Region     string          `json:"region,omitempty"`
	ClientIP   string          `json:"client_ip,omitempty"`
}

type slogHTTPFields struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

func (g *Generator) slogGateway(
	level string,
	start time.Time,
	end time.Time,
	traceID, spanID string,
	dur time.Duration,
	method, path string,
	status int,
	msg, region, clientIP string,
) string {
	rec := slogGatewayRecord{
		Time:       end.UTC().Format(time.RFC3339Nano),
		Level:      level,
		Service:    "api-gateway",
		Msg:        msg,
		TraceID:    traceID,
		SpanID:     spanID,
		DurationMs: dur.Milliseconds(),
		Status:     status,
		Region:     region,
		ClientIP:   clientIP,
	}
	if !start.IsZero() {
		rec.StartTime = start.UTC().Format(time.RFC3339Nano)
	}
	if method != "" || path != "" {
		rec.HTTP = &slogHTTPFields{Method: method, Path: path}
	}
	return mustMarshalJSON(rec)
}

type zapAuthRecord struct {
	Level        string          `json:"level"`
	TS           json.RawMessage `json:"ts"`
	Logger       string          `json:"logger"`
	Caller       string          `json:"caller"`
	Msg          string          `json:"msg"`
	TraceID      string          `json:"traceId,omitempty"`
	SpanID       string          `json:"spanId,omitempty"`
	ParentSpanID string          `json:"parentSpanId,omitempty"`
	LatencyMs    int64           `json:"latency_ms,omitempty"`
	UserID       string          `json:"user_id,omitempty"`
	Scope        string          `json:"scope,omitempty"`
	Status       int             `json:"status,omitempty"`
}

func (g *Generator) zapAuth(
	level string,
	end time.Time,
	traceID, spanID, parentSpanID string,
	dur time.Duration,
	msg, userID, scope string,
	status int,
) string {
	utc := end.UTC()
	tsRaw := json.RawMessage(fmt.Sprintf("%d.%03d", utc.Unix(), utc.Nanosecond()/1e6))
	caller := "auth/verify.go:64"
	if level == "error" {
		caller = "auth/verify.go:91"
	} else if level == "debug" {
		caller = "auth/cache.go:38"
	}
	rec := zapAuthRecord{
		Level:        level,
		TS:           tsRaw,
		Logger:       "auth",
		Caller:       caller,
		Msg:          msg,
		TraceID:      traceID,
		SpanID:       spanID,
		ParentSpanID: parentSpanID,
		LatencyMs:    dur.Milliseconds(),
		UserID:       userID,
		Scope:        scope,
		Status:       status,
	}
	return mustMarshalJSON(rec)
}

type zerologOrdersRecord struct {
	Level        string `json:"level"`
	Service      string `json:"service"`
	Time         string `json:"time"`
	Message      string `json:"message"`
	TraceID      string `json:"trace_id,omitempty"`
	SpanID       string `json:"span_id,omitempty"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	Duration     string `json:"duration,omitempty"`
	OrderID      string `json:"order_id,omitempty"`
	SKU          string `json:"sku,omitempty"`
	Items        int    `json:"items,omitempty"`
	TotalCents   int    `json:"total_cents,omitempty"`
}

func (g *Generator) zerologOrders(
	level string,
	end time.Time,
	traceID, spanID, parentSpanID string,
	dur time.Duration,
	message, orderID, sku string,
	items, totalCents int,
) string {
	rec := zerologOrdersRecord{
		Level:        level,
		Service:      "orders",
		Time:         end.UTC().Format(time.RFC3339Nano),
		Message:      message,
		TraceID:      traceID,
		SpanID:       spanID,
		ParentSpanID: parentSpanID,
		OrderID:      orderID,
		SKU:          sku,
		Items:        items,
		TotalCents:   totalCents,
	}
	if dur > 0 {
		rec.Duration = fmt.Sprintf("%dms", dur.Milliseconds())
	}
	return mustMarshalJSON(rec)
}

type logrusPostgresRecord struct {
	Level        string `json:"level"`
	Msg          string `json:"msg"`
	Time         string `json:"time"`
	App          string `json:"app"`
	TraceID      string `json:"trace_id,omitempty"`
	SpanID       string `json:"span_id,omitempty"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	ElapsedMs    int64  `json:"elapsed_ms,omitempty"`
	Rows         int    `json:"rows,omitempty"`
	Shard        string `json:"shard,omitempty"`
	PGCode       string `json:"pg_code,omitempty"`
}

func (g *Generator) logrusPostgres(
	level string,
	end time.Time,
	traceID, spanID, parentSpanID string,
	dur time.Duration,
	msg string,
	rows int,
	shard, pgCode string,
) string {
	rec := logrusPostgresRecord{
		Level:        level,
		Msg:          msg,
		Time:         end.UTC().Format(time.RFC3339Nano),
		App:          "postgres",
		TraceID:      traceID,
		SpanID:       spanID,
		ParentSpanID: parentSpanID,
		ElapsedMs:    dur.Milliseconds(),
		Rows:         rows,
		Shard:        shard,
		PGCode:       pgCode,
	}
	return mustMarshalJSON(rec)
}

type pinoPaymentRecord struct {
	Level        int    `json:"level"`
	Time         int64  `json:"time"`
	PID          int    `json:"pid"`
	Hostname     string `json:"hostname"`
	Service      string `json:"service"`
	Msg          string `json:"msg"`
	TraceID      string `json:"trace_id,omitempty"`
	SpanID       string `json:"span_id,omitempty"`
	ParentSpanID string `json:"parent_span_id,omitempty"`
	DurationMs   int64  `json:"duration_ms,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Currency     string `json:"currency,omitempty"`
	AmountCents  int    `json:"amount_cents,omitempty"`
	Status       int    `json:"status,omitempty"`
}

func (g *Generator) pinoPayment(
	level int,
	end time.Time,
	traceID, spanID, parentSpanID string,
	dur time.Duration,
	msg, provider string,
	amountCents, status int,
) string {
	rec := pinoPaymentRecord{
		Level:        level,
		Time:         end.UTC().UnixMilli(),
		PID:          4120,
		Hostname:     "pay-worker-02",
		Service:      "payment",
		Msg:          msg,
		TraceID:      traceID,
		SpanID:       spanID,
		ParentSpanID: parentSpanID,
		DurationMs:   dur.Milliseconds(),
		Provider:     provider,
		Currency:     "USD",
		AmountCents:  amountCents,
		Status:       status,
	}
	return mustMarshalJSON(rec)
}

func mustMarshalJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		// All demo structs contain only primitive strings, ints, and valid
		// json.RawMessage values; fallback guarantees no panic on any input.
		return fmt.Sprintf(`{"level":"error","msg":%q}`, err.Error())
	}
	return string(b)
}

func (g *Generator) nextTraceID() string {
	g.traceSeq++
	hi := g.rng.Uint64()
	lo := g.rng.Uint64()
	return fmt.Sprintf("%016x%016x", hi, lo)
}

func (g *Generator) nextSpanID() string {
	return fmt.Sprintf("%016x", g.rng.Uint64())
}

func (g *Generator) nextOrderID() string {
	g.orderSeq++
	return fmt.Sprintf("ord-%d", g.orderSeq)
}

func (g *Generator) randMs(minMs, maxMs int) time.Duration {
	if maxMs <= minMs {
		return time.Duration(minMs) * time.Millisecond
	}
	return time.Duration(minMs+g.rng.IntN(maxMs-minMs+1)) * time.Millisecond
}

var (
	demoUsers     = []string{"usr-1042", "usr-2891", "usr-4410", "usr-7734", "usr-9182"}
	demoSKUs      = []string{"SKU-MECH-KB", "SKU-USB4-HUB", "SKU-4K-MON", "SKU-NVME-2T", "SKU-DAC-PRO"}
	demoProviders = []string{"stripe", "adyen", "braintree"}
	demoRegions   = []string{"us-east-1", "us-west-2", "eu-central-1"}
	demoClientIPs = []string{"198.51.100.14", "198.51.100.42", "203.0.113.7", "203.0.113.88"}
	demoAmounts   = []int{2499, 4900, 12900, 24950, 38900}
)

func (g *Generator) pickUser() string     { return demoUsers[g.rng.IntN(len(demoUsers))] }
func (g *Generator) pickSKU() string      { return demoSKUs[g.rng.IntN(len(demoSKUs))] }
func (g *Generator) pickProvider() string { return demoProviders[g.rng.IntN(len(demoProviders))] }
func (g *Generator) pickRegion() string   { return demoRegions[g.rng.IntN(len(demoRegions))] }
func (g *Generator) pickClientIP() string { return demoClientIPs[g.rng.IntN(len(demoClientIPs))] }
func (g *Generator) pickAmountCents() int { return demoAmounts[g.rng.IntN(len(demoAmounts))] }
