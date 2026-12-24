package ui

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/aminshahid573/tracepipe/internal/ingest"
	"github.com/aminshahid573/tracepipe/internal/parser"
	"github.com/aminshahid573/tracepipe/internal/store"
	"github.com/aminshahid573/tracepipe/internal/theme"
)

func TestModelSparklineDecayTickIdleStopPausedAndEOFFreeze(t *testing.T) {
	var nowUnix atomic.Int64
	base := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	nowUnix.Store(base.Unix())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st := store.New(store.Config{
		MaxEntries: 100,
		Now: func() time.Time {
			return time.Unix(nowUnix.Load(), 0).UTC()
		},
	})

	m := NewModel(Config{
		Ctx:               ctx,
		Store:             st,
		Mode:              ModeStdin,
		BatchInterval:     time.Millisecond,
		SparklineInterval: 5 * time.Millisecond,
	})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	m = next.(Model)

	// Initially empty: 20 idle dots with "60s " label, no activity.
	if m.Sparkline().HasActivity() || m.Sparkline().BarWidth() != 20 || !m.Sparkline().ShowLabel() {
		t.Fatalf("initial sparkline = (active=%v bars=%d label=%v), want (false, 20, true)",
			m.Sparkline().HasActivity(), m.Sparkline().BarWidth(), m.Sparkline().ShowLabel())
	}

	// Ingest 3 info + 2 error entries at t=0.
	st.AppendBatch([]parser.Entry{
		{Level: parser.LevelInfo, Service: "api", Message: "ok-1"},
		{Level: parser.LevelError, Service: "api", Message: "err-1"},
		{Level: parser.LevelInfo, Service: "api", Message: "ok-2"},
		{Level: parser.LevelError, Service: "api", Message: "err-2"},
		{Level: parser.LevelInfo, Service: "api", Message: "ok-3"},
	})
	// Drain notify token before driving Update so waitStoreOrSparklineCmd waits on timer.
	select {
	case <-st.Notify():
	default:
	}

	// StoreUpdatedMsg syncs immediately and starts single-flight BatchTickMsg.
	next, batchCmd := m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.Sparkline().WindowTotal() != 5 || m.Sparkline().WindowError() != 2 {
		t.Fatalf("after ingest sparkline = total:%d err:%d, want 5/2",
			m.Sparkline().WindowTotal(), m.Sparkline().WindowError())
	}
	if !strings.HasSuffix(m.Sparkline().PlainText(), " !2") {
		t.Fatalf("sparkline missing !2 error suffix: %q", m.Sparkline().PlainText())
	}

	// Quiet BatchTickMsg switches from batch loop to single-flight store/sparkline wait.
	batchMsg := batchCmd()
	next, waitCmd := m.Update(batchMsg)
	m = next.(Model)
	if m.BatchPending() || !m.SparklineTickPending() || waitCmd == nil {
		t.Fatalf("after quiet batch: batchPending=%v sparkPending=%v cmd=%v",
			m.BatchPending(), m.SparklineTickPending(), waitCmd != nil)
	}

	// Pause the UI: ingestion & sparkline decay ticks must CONTINUE while PAUSED.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	if !m.Paused() {
		t.Fatal("expected Paused() == true")
	}

	// Advance clock by 30 s while paused and fire SparklineTickMsg: spike shifts left.
	nowUnix.Store(base.Add(30 * time.Second).Unix())
	tickMsg := waitCmd()
	stm, ok := tickMsg.(SparklineTickMsg)
	if !ok {
		t.Fatalf("idle waitCmd returned %T, want SparklineTickMsg", tickMsg)
	}
	next, waitCmd2 := m.Update(stm)
	m = next.(Model)
	if m.Sparkline().WindowTotal() != 5 || m.Sparkline().WindowError() != 2 {
		t.Fatalf("t+30s paused sparkline = total:%d err:%d, want 5/2",
			m.Sparkline().WindowTotal(), m.Sparkline().WindowError())
	}
	if m.Sparkline().Snapshot().Buckets[29].Total != 5 || m.Sparkline().Snapshot().Buckets[59].Total != 0 {
		t.Fatalf("t+30s spike did not shift left: b[29]=%+v b[59]=%+v",
			m.Sparkline().Snapshot().Buckets[29], m.Sparkline().Snapshot().Buckets[59])
	}
	if !m.SparklineTickPending() || waitCmd2 == nil {
		t.Fatal("expected sparkline tick to remain armed while window still has activity")
	}

	// Stale SparklineTickMsg generation must be ignored without re-arming.
	next, staleCmd := m.Update(stm)
	m = next.(Model)
	if staleCmd != nil {
		t.Fatalf("stale SparklineTickMsg returned cmd %v, want nil", staleCmd)
	}

	// Advance clock past 60 s while still paused -> window decays to empty and ticker stops!
	nowUnix.Store(base.Add(65 * time.Second).Unix())
	tickMsg2 := waitCmd2()
	stm2, ok := tickMsg2.(SparklineTickMsg)
	if !ok {
		t.Fatalf("waitCmd2 returned %T, want SparklineTickMsg", tickMsg2)
	}
	next, idleWaitCmd := m.Update(stm2)
	m = next.(Model)
	if m.Sparkline().HasActivity() || m.Sparkline().WindowTotal() != 0 || m.Sparkline().WindowError() != 0 {
		t.Fatalf("t+65s sparkline should be empty, got total:%d err:%d",
			m.Sparkline().WindowTotal(), m.Sparkline().WindowError())
	}
	if m.SparklineTickPending() {
		t.Fatal("expected SparklineTickPending() == false once window decayed to empty")
	}
	if idleWaitCmd == nil {
		t.Fatal("expected store notification wait to remain armed after sparkline decays to empty")
	}

	// New paused entry arrives at t+70s -> idleWaitCmd wakes with StoreUpdatedMsg,
	// sparkline updates even while table stays frozen on pausedAtSeq.
	nowUnix.Store(base.Add(70 * time.Second).Unix())
	st.Append(parser.Entry{Level: parser.LevelError, Service: "pay", Message: "paused-err"})
	if woke := idleWaitCmd(); woke != (StoreUpdatedMsg{}) {
		t.Fatalf("idleWaitCmd returned %#v, want StoreUpdatedMsg{}", woke)
	}
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)
	if m.PausedNew() != 1 || m.Sparkline().WindowTotal() != 1 || m.Sparkline().WindowError() != 1 {
		t.Fatalf("paused new entry: pausedNew=%d sparkTotal=%d sparkErr=%d, want 1/1/1",
			m.PausedNew(), m.Sparkline().WindowTotal(), m.Sparkline().WindowError())
	}

	// Unpause and reach EOF: EOF captures final snapshot and freezes it permanently.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	next, eofCmd := m.Update(IngestDoneMsg{})
	m = next.(Model)
	if !m.EOF() || m.SparklineTickPending() || eofCmd != nil {
		t.Fatalf("after EOF: eof=%v sparkPending=%v cmd=%v", m.EOF(), m.SparklineTickPending(), eofCmd != nil)
	}
	frozenSnap := m.Sparkline().Snapshot()
	if frozenSnap.WindowTotal != 1 || frozenSnap.WindowError != 1 {
		t.Fatalf("EOF frozen snapshot = total:%d err:%d, want 1/1", frozenSnap.WindowTotal, frozenSnap.WindowError)
	}

	// Advance clock by 10 minutes after EOF, scroll, resize, switch themes, and
	// inject a late SparklineTickMsg: frozen EOF sparkline must NEVER decay!
	nowUnix.Store(base.Add(10 * time.Minute).Unix())
	next, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	m = next.(Model)
	next, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m = next.(Model)
	next, lateCmd := m.Update(SparklineTickMsg{Gen: m.sparklineGen})
	m = next.(Model)
	if lateCmd != nil {
		t.Fatalf("late SparklineTickMsg after EOF returned cmd %v, want nil", lateCmd)
	}
	if m.Sparkline().Snapshot() != frozenSnap {
		t.Fatalf("EOF frozen sparkline mutated after 10m + resize + scroll")
	}
	if m.Sparkline().BarWidth() != 15 || !strings.HasSuffix(m.Sparkline().PlainText(), " !1") {
		t.Fatalf("EOF frozen sparkline did not re-render at 100 cols: bars=%d plain=%q",
			m.Sparkline().BarWidth(), m.Sparkline().PlainText())
	}
}

func TestWaitStoreOrSparklineCmdRespectsContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	notify := make(chan struct{}, 1)

	cmd := waitStoreOrSparklineCmd(ctx, notify, 10*time.Second, 7, true)
	cancel()

	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()

	select {
	case msg := <-done:
		if msg != nil {
			t.Fatalf("cancelled waitStoreOrSparklineCmd returned %#v, want nil", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("waitStoreOrSparklineCmd did not cancel promptly on ctx.Done()")
	}
}

func TestModelHeaderSparklinePriorityAt70_100_140AndAllThemes(t *testing.T) {
	var nowUnix atomic.Int64
	base := time.Date(2026, 12, 24, 16, 0, 0, 0, time.UTC)
	nowUnix.Store(base.Unix())

	st := store.New(store.Config{
		MaxEntries: 10, // Small cap to generate evicted counts too.
		Now: func() time.Time {
			return time.Unix(nowUnix.Load(), 0).UTC()
		},
	})
	for i := 0; i < 25; i++ {
		nowUnix.Store(base.Add(time.Duration(i*2) * time.Second).Unix())
		lvl := parser.LevelInfo
		if i%5 == 0 {
			lvl = parser.LevelError
		}
		st.Append(parser.Entry{
			Level:   lvl,
			Service: "payments",
			TraceID: fmt.Sprintf("tr-%02d", i%3),
			Message: fmt.Sprintf("evt-%d", i),
		})
	}
	st.RecordDropped(7)

	m := NewModel(Config{Store: st, Mode: ModeStdin})

	// 1. Verify responsive width tiers: <70 hidden, 70 -> 10 bars, 100 -> 15 bars, 140 -> 60s + 20 bars.
	for _, tc := range []struct {
		width     int
		wantBars  int
		wantLabel bool
	}{
		{69, 0, false},
		{70, 10, false},
		{80, 10, false},
		{99, 10, false},
		{100, 15, false},
		{139, 15, false},
		{140, 20, true},
		{180, 20, true},
	} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: tc.width, Height: 24})
		m = next.(Model)
		if m.Sparkline().BarWidth() != tc.wantBars || m.Sparkline().ShowLabel() != tc.wantLabel {
			t.Errorf("width=%d: sparkline (bars=%d, label=%v), want (%d, %v)",
				tc.width, m.Sparkline().BarWidth(), m.Sparkline().ShowLabel(), tc.wantBars, tc.wantLabel)
		}
		bar := m.renderStatusBar()
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("spark-w%d", tc.width), bar, tc.width)
		if tc.wantBars > 0 {
			plain := ingest.StripControl(bar)
			if !strings.Contains(plain, m.Sparkline().PlainText()) {
				t.Errorf("width=%d: light-load header missing sparkline %q: %q",
					tc.width, m.Sparkline().PlainText(), plain)
			}
		}
	}

	// 2. Verify header inclusion priority under heavy load (PAUSED + +42 new +
	// level filter + service filter + matches + entries + dropped + evicted)
	// at 70, 100, and 140 cols: sparkline must NEVER displace +42 new or higher-priority
	// chips/core counts.
	next, _ := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	m = next.(Model)
	// Enable level filter (hide DEBUG -> lvl:INF,WRN,ERR) and service filter (svc:payments).
	m, _ = pressChar(t, m, '1', true)
	// Open service picker, move past "All services" to "payments", and apply.
	next, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, svcCmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = runFilterCmd(t, next.(Model), svcCmd)
	if !m.ActiveServices().Active() {
		t.Fatal("expected service filter (payments) to be active")
	}

	// Pause and ingest 42 more entries so "+42 new" appears on the left.
	next, _ = m.Update(spaceKeyMsg())
	m = next.(Model)
	for i := 0; i < 42; i++ {
		st.Append(parser.Entry{Level: parser.LevelInfo, Service: "payments", Message: "bg"})
	}
	next, _ = m.Update(StoreUpdatedMsg{})
	m = next.(Model)

	for _, w := range []int{70, 100, 140} {
		next, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		m = next.(Model)
		bar := m.renderStatusBar()
		if strings.Contains(bar, "\n") {
			t.Fatalf("width=%d: header wrapped: %q", w, bar)
		}
		assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("prio-w%d", w), bar, w)
		plain := ingest.StripControl(bar)

		// PAUSED and +42 new must ALWAYS remain visible at 70, 100, and 140 cols.
		if !strings.Contains(plain, "PAUSED") || !strings.Contains(plain, "+42 new") {
			t.Errorf("width=%d: sparkline displaced PAUSED or +42 new: %q", w, plain)
		}

		// Whenever sparkline IS rendered, every higher-priority item that is active
		// must also be present (sparkline can never displace lvl, svc, matches, entries,
		// dropped, or evicted).
		sparkPlain := m.Sparkline().PlainText()
		if sparkPlain != "" && strings.Contains(plain, sparkPlain) {
			for _, mustKeep := range []string{"lvl:INF,WRN,ERR", "svc:payments", "matches:", "entries:", "dropped:7", "evicted:"} {
				if !strings.Contains(plain, mustKeep) {
					t.Errorf("width=%d: sparkline %q rendered while higher-priority %q was missing: %q",
						w, sparkPlain, mustKeep, plain)
				}
			}
		}

		// At 70 cols with PAUSED +42 new + chips + counts, core counts must stay
		// prioritized over sparkline (sparkline yields instead of pushing entries out).
		if w == 70 {
			if !strings.Contains(plain, "lvl:INF,WRN,ERR") {
				t.Errorf("width=70: expected lvl chip to remain visible: %q", plain)
			}
			if strings.Contains(plain, sparkPlain) && !strings.Contains(plain, "entries:") {
				t.Errorf("width=70: sparkline displaced entries: %q", plain)
			}
		}
		// At 100 cols, chips + matches + entries must all remain visible; sparkline
		// only appears if all core counts (including dropped/evicted) already fit.
		if w == 100 {
			for _, mustKeep := range []string{"lvl:INF,WRN,ERR", "svc:payments", "matches:", "entries:"} {
				if !strings.Contains(plain, mustKeep) {
					t.Errorf("width=100: missing %q in %q", mustKeep, plain)
				}
			}
		}
		// At 140 cols, PAUSED +42 new + chips + core counts all fit alongside header content.
		if w == 140 {
			for _, mustKeep := range []string{"lvl:INF,WRN,ERR", "svc:payments", "matches:", "entries:", "dropped:7", "evicted:"} {
				if !strings.Contains(plain, mustKeep) {
					t.Errorf("width=140: missing %q in %q", mustKeep, plain)
				}
			}
		}
	}

	// 3. Verify all 7 color themes, NoColor, and ASCII mode render cleanly at 80x24 and 180x50.
	for _, name := range theme.BuiltinNames() {
		th, err := theme.ByName(name)
		if err != nil {
			t.Fatalf("ByName(%q): %v", name, err)
		}
		for _, ascii := range []bool{false, true} {
			cur := th.WithASCII(ascii)
			tm := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &cur, ASCII: ascii})
			for _, sz := range []struct{ w, h int }{{80, 24}, {180, 50}} {
				next, _ := tm.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
				tm = next.(Model)
				bar := tm.renderStatusBar()
				assertLineHasExplicitBackgroundEveryCell(t, fmt.Sprintf("%s-ascii%v-%dx%d", name, ascii, sz.w, sz.h), bar, sz.w)
				plain := ingest.StripControl(bar)
				if !strings.Contains(plain, tm.Sparkline().PlainText()) {
					t.Errorf("%s ascii=%v %dx%d: header missing sparkline %q: %q",
						name, ascii, sz.w, sz.h, tm.Sparkline().PlainText(), plain)
				}
				if ascii {
					for i := 0; i < len(plain); i++ {
						if plain[i] < 0x20 || plain[i] > 0x7e {
							t.Errorf("%s ascii=true %dx%d: non-ASCII byte 0x%02x in %q",
								name, sz.w, sz.h, plain[i], plain)
							break
						}
					}
				}
			}
		}
	}

	// NoColor header emits zero ANSI escape sequences and keeps !N error badge.
	ncTheme := theme.NoColor()
	ncM := NewModel(Config{Store: st, Mode: ModeStdin, Theme: &ncTheme})
	next, _ = ncM.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	ncM = next.(Model)
	ncBar := ncM.renderStatusBar()
	if strings.Contains(ncBar, "\x1b") {
		t.Fatalf("NoColor header emitted ANSI escape codes: %q", ncBar)
	}
	if !strings.Contains(ncBar, "60s ") || !strings.Contains(ncBar, " !5") {
		t.Fatalf("NoColor 140-col header missing 60s sparkline or !5 error badge: %q", ncBar)
	}
}
