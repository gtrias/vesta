package deploy

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/telemetry"
)

func startWatch(t *testing.T, m *Manager) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Watch(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != context.Canceled {
			t.Errorf("Watch = %v, want context.Canceled", err)
		}
	})
}

// drainedDetail returns the detail of the first drained event in the store at dbPath, or "" if there is none yet.
func drainedDetail(t *testing.T, dbPath string) string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var detail string
	err = db.QueryRow(`SELECT detail FROM events WHERE kind = ? ORDER BY id LIMIT 1`, telemetry.KindDrained).Scan(&detail)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return detail
}

func TestWatchDrainsOnClaimAndResumes(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	waitFor(t, "drained by claim", func() bool {
		st := m.statusOf(name)
		return st.State == Drained && st.Cause == "claim:steam-game"
	})

	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	waitFor(t, "resumed after claim", func() bool {
		return ex.startCount() == 2 && m.statusOf(name).State == Ready
	})
}

func TestWatchDoesNotResumeWhileHeld(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	waitFor(t, "drained by claim", func() bool { return m.statusOf(name).State == Drained })

	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatal(err)
	}
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	time.Sleep(200 * time.Millisecond)

	if got := ex.startCount(); got != 1 {
		t.Fatalf("startCount = %d, want 1: Free must prevent the resume", got)
	}
	if _, ok := m.Active(); ok {
		t.Fatal("Active = true after Free, want false")
	}
}

func TestDownDuringClaimPreventsResume(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	waitFor(t, "drained by claim", func() bool {
		st := m.statusOf(name)
		return st.State == Drained && st.Cause == "claim:steam-game"
	})

	if _, err := m.Down(context.Background(), "coder-3d"); err != nil {
		t.Fatal(err)
	}
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	time.Sleep(200 * time.Millisecond)

	if got := ex.startCount(); got != 1 {
		t.Fatalf("startCount = %d, want 1: Down must prevent the resume", got)
	}
}

func TestOverlappingClaimsResumeOnceAllEnd(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "a"}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "b"}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	waitFor(t, "drained by claim b", func() bool { return m.statusOf(name).Cause == "claim:b" })

	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "a"}
	time.Sleep(100 * time.Millisecond)
	if got := ex.startCount(); got != 1 {
		t.Fatalf("startCount = %d after ended(a), want 1: claim b still holds the cards", got)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "b"}
	waitFor(t, "resumed once every claim ended", func() bool {
		return ex.startCount() == 2 && m.statusOf(name).State == Ready
	})

	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	waitFor(t, "drained with no claim active", func() bool { return m.statusOf(name).Cause == "berth" })
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "b"}
	time.Sleep(100 * time.Millisecond)
	if got := ex.startCount(); got != 2 {
		t.Fatalf("startCount = %d after a stale ended(b), want 2: one resume only", got)
	}
}

func TestDrainCauseIsMostRecentActiveClaim(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "a"}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "b"}
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "b"}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	waitFor(t, "drained by the remaining claim a", func() bool { return m.statusOf(name).Cause == "claim:a" })
	if got := ex.startCount(); got != 1 {
		t.Fatalf("startCount = %d, want 1: claim a still holds the cards", got)
	}
}

func TestDrainedEventCarriesLogTail(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	m.timing.drainGrace = 2 * time.Second
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.logDir, name+".log"), []byte("engine lost the GPU\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.proc(name).exit(exitErr(1))
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}

	waitFor(t, "drained event with log tail", func() bool {
		return strings.Contains(drainedDetail(t, dbPath), "engine lost the GPU")
	})
}

func TestExitWithoutClaimFailsAfterGrace(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	ex.proc(name).exit(exitErr(3))

	waitFor(t, "failed after grace", func() bool {
		st := m.statusOf(name)
		return st.State == Failed && st.Cause == "exit:3"
	})
}

func TestExitWithoutClaimIsNotRoutedDuringGrace(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.timing.drainGrace = 2 * time.Second

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	ctx := context.Background()
	if _, err := m.Ensure(ctx, "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	old := m.runs[name]
	m.mu.Unlock()

	ex.proc(name).exit(exitErr(3))
	waitFor(t, "exited engine no longer routed", func() bool {
		_, ok := m.Active()
		return !ok
	})

	if _, err := m.Ensure(ctx, "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if got := ex.startCount(); got != 2 {
		t.Fatalf("startCount = %d, want 2: Ensure must start a fresh engine", got)
	}
	if st := m.snapshot(old); st.State != Failed || st.Cause != "exit:3" {
		t.Fatalf("old run = %s %s, want failed exit:3", st.State, st.Cause)
	}
}

// TestDrainClearsPID: a drained run reports no PID.
func TestDrainClearsPID(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if pid := m.statusOf(coderName).PID; pid == 0 {
		t.Fatal("ready run has no PID")
	}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: coderName}
	waitFor(t, "drained", func() bool { return m.statusOf(coderName).State == Drained })
	if pid := m.statusOf(coderName).PID; pid != 0 {
		t.Fatalf("drained run PID = %d, want 0", pid)
	}
}

// TestDrainDuringStartLeavesNoPID: a drain that lands while Start is in flight leaves the run Drained
// with no PID, even though Start then returns a process.
func TestDrainDuringStartLeavesNoPID(t *testing.T) {
	ex, m, _, done := pendingStart(t)
	m.mu.Lock()
	r := m.runs[coderName]
	m.mu.Unlock()
	m.drain(r)
	close(ex.startGate)

	if err := <-done; err == nil {
		t.Fatal("Ensure err = nil, want the drained start to fail")
	}
	if st := m.statusOf(coderName); st.State != Drained || st.PID != 0 {
		t.Fatalf("status = %+v, want drained with no PID", st)
	}
}

// logBuf is a log sink the Watch goroutine can write while the test reads it.
type logBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureLogs routes slog to a buffer for the rest of t.
func captureLogs(t *testing.T) *logBuf {
	t.Helper()
	buf := &logBuf{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

// setWatchBackoff shortens m's subscribe retry backoff. Call it before m is used.
func setWatchBackoff(m *Manager, lo, hi time.Duration) {
	m.timing.backoffMin, m.timing.backoffMax = lo, hi
}

// claimSeen reports whether Watch has recorded claim name as active.
func claimSeen(m *Manager, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.claims, name)
}

// TestWatchRetriesSubscribeUntilBerthIsUp: a failed initial subscribe is retried with backoff, each distinct error is
// logged once, and the stream works once a subscribe succeeds.
func TestWatchRetriesSubscribeUntilBerthIsUp(t *testing.T) {
	logs := captureLogs(t)
	ex := newFakeExec()
	ex.eventsErr = func(call int) error {
		switch {
		case call <= 2:
			return errors.New("dial berth.sock: no such file")
		case call == 3:
			return errors.New("dial berth.sock: connection refused")
		}
		return nil
	}
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	setWatchBackoff(m, time.Millisecond, 4*time.Millisecond)
	startWatch(t, m)

	waitFor(t, "subscribed", func() bool { return strings.Contains(logs.String(), "subscribed to executor events") })
	if n := ex.eventCount(); n != 4 {
		t.Fatalf("Events calls = %d, want 4 (two failures, one more, then success)", n)
	}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	waitFor(t, "claim handled after subscribe", func() bool { return claimSeen(m, "steam-game") })
	if n := strings.Count(logs.String(), "no such file"); n != 1 {
		t.Fatalf("logged %d times for a repeated error, want once; log:\n%s", n, logs.String())
	}
	if n := strings.Count(logs.String(), "connection refused"); n != 1 {
		t.Fatalf("logged %d times for the new error, want once; log:\n%s", n, logs.String())
	}
}

// TestWatchReconcilesOnceAfterSubscribe: orphans are stopped only once Berth is reachable, and exactly once per process.
func TestWatchReconcilesOnceAfterSubscribe(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{inklingName: 1 << 30}
	ex.eventsErr = func(call int) error {
		if call <= 2 {
			return errors.New("berth absent")
		}
		return nil
	}
	m, dbPath := newTestManager(t, ex, "http://127.0.0.1:1")
	setWatchBackoff(m, time.Millisecond, time.Millisecond)
	startWatch(t, m)

	waitFor(t, "orphan stopped after subscribe", func() bool { return ex.stopCount() == 1 })
	if n := ex.eventCount(); n != 3 {
		t.Fatalf("Events calls = %d, want 3", n)
	}
	// The Watch loop keeps running after reconcile; once it has handled a later event, a second reconcile would
	// have stopped the orphan again.
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	waitFor(t, "claim handled after reconcile", func() bool { return claimSeen(m, "steam-game") })
	if n := ex.stopCount(); n != 1 {
		t.Fatalf("stops = %v, want the orphan stopped once", ex.stops)
	}
	want := []string{"rtx-5090-32gb/" + inklingName + " orphan"}
	if got := stoppedEvents(t, dbPath, inklingName); !slices.Equal(got, want) {
		t.Fatalf("stopped events = %v, want %v", got, want)
	}
}

// TestWatchDoesNotReconcileWhileBerthIsDown: while subscribing keeps failing, Reconcile does not run.
func TestWatchDoesNotReconcileWhileBerthIsDown(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{inklingName: 1 << 30}
	ex.eventsErr = func(int) error { return errors.New("berth absent") }
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	setWatchBackoff(m, time.Millisecond, time.Millisecond)
	startWatch(t, m)

	waitFor(t, "several subscribe attempts", func() bool { return ex.eventCount() >= 5 })
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %v while Berth is down, want none", ex.stops)
	}
}

// Cancel during a long subscribe backoff ends Watch at once rather than after the wait.
func TestWatchCancelDuringSubscribeBackoffReturnsAtOnce(t *testing.T) {
	ex := newFakeExec()
	ex.eventsErr = func(int) error { return errors.New("berth socket missing") }
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	setWatchBackoff(m, 30*time.Second, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- m.Watch(ctx) }()
	waitFor(t, "first subscribe attempt", func() bool { return ex.eventCount() >= 1 })

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Watch = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Watch did not return within 1s of cancel during a 30s subscribe backoff")
	}
}

// claimEventRows returns "kind cause" for each claim event in the store at dbPath, oldest first.
func claimEventRows(t *testing.T, dbPath string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT kind, cause FROM events WHERE kind IN (?, ?) ORDER BY id`, telemetry.KindClaimStarted, telemetry.KindClaimEnded)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var kind, cause string
		if err := rows.Scan(&kind, &cause); err != nil {
			t.Fatal(err)
		}
		out = append(out, kind+" "+cause)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestClaimEventsRecordedWithoutLiveDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	waitFor(t, "claim started recorded", func() bool { return len(claimEventRows(t, dbPath)) == 1 })
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "ghost"}
	waitFor(t, "claim ended recorded, matched or not", func() bool { return len(claimEventRows(t, dbPath)) == 3 })

	want := []string{"claim_started claim:steam-game", "claim_ended claim:steam-game", "claim_ended claim:ghost"}
	if got := claimEventRows(t, dbPath); !slices.Equal(got, want) {
		t.Fatalf("claim events = %v, want %v", got, want)
	}
}

func TestClaimsListsActiveRulesOldestFirst(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	if got := m.Claims(); len(got) != 0 {
		t.Fatalf("Claims = %v, want none", got)
	}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "a"}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "b"}
	waitFor(t, "claims a and b", func() bool { return slices.Equal(m.Claims(), []string{"a", "b"}) })
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "a"}
	waitFor(t, "claim a ended", func() bool { return slices.Equal(m.Claims(), []string{"b"}) })
}

// Berth may report an earlier start's lease freed after a newer start under the same name is running: that event
// leaves the newer run alone, while an event about the newer run's own lease still drains it.
func TestLateEventOfAnEarlierStartLeavesTheCurrentRunAlone(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)
	ctx := context.Background()

	if _, err := m.Ensure(ctx, "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	first := ex.proc(coderName)
	first.exit(exitErr(1)) // the first engine dies on its own
	waitFor(t, "first run failed", func() bool { return m.statusOf(coderName).State == Failed })
	if _, err := m.Ensure(ctx, "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	second := ex.proc(coderName)

	ex.events <- executor.Event{Kind: executor.EvFreed, Name: coderName, ID: first.ID()}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "marker"}
	waitFor(t, "events handled", func() bool { return slices.Contains(m.Claims(), "marker") })
	if st := m.statusOf(coderName); st.State != Ready || st.PID != second.PID() {
		t.Fatalf("current run = %s pid %d (cause %q), want ready pid %d", st.State, st.PID, st.Cause, second.PID())
	}

	ex.events <- executor.Event{Kind: executor.EvDraining, Name: coderName, ID: second.ID()}
	waitFor(t, "current run drained", func() bool { return m.statusOf(coderName).State == Drained })
}

// An engine the executor killed for a claim exits before the draining event arrives: the claim explains it, so the
// Deployment is Drained for that claim, not Failed with the kill's exit code, and it resumes when the claim ends.
func TestEngineExitDuringClaimDrainsAndResumes(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.timing.drainGrace = 2 * time.Second // a Failed verdict from the grace path would come long after the drain
	startWatch(t, m)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	ctx := context.Background()
	if _, err := m.Ensure(ctx, "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	waitFor(t, "claim seen", func() bool { return claimSeen(m, "steam-game") })
	ex.proc(name).exit(exitErr(137))
	waitFor(t, "drained by the claim, not failed", func() bool {
		st := m.statusOf(name)
		if st.State == Failed {
			t.Fatalf("state failed (%s): an exit during a claim is a drain", st.Cause)
		}
		return st.State == Drained && st.Cause == "claim:steam-game"
	})
	if _, ok := m.Active(); ok {
		t.Fatal("a drained engine is still routed")
	}
	// The late draining event about the same start changes nothing.
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: name}
	if got := ex.startCount(); got != 1 {
		t.Fatalf("startCount = %d before the claim ended, want 1", got)
	}

	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	waitFor(t, "resumed after the claim", func() bool {
		return ex.startCount() == 2 && m.statusOf(name).State == Ready
	})
}

// After berthd restarts, the wrapper re-leases the running engine under a new ID. Once the executor says so, a drain
// carrying the new ID takes the run back, and a late event under the old ID still leaves it alone.
func TestReattachedLeaseKeepsDrainsRoutedToTheRun(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	startWatch(t, m)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	p := ex.proc(coderName)
	ex.events <- executor.Event{Kind: executor.EvReattached, Name: coderName, ID: "lease-new"}
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: coderName, ID: p.ID()}
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "marker"}
	waitFor(t, "events handled", func() bool { return slices.Contains(m.Claims(), "marker") })
	if st := m.statusOf(coderName); st.State != Ready {
		t.Fatalf("state = %s (cause %q) after an event under the old lease ID, want ready", st.State, st.Cause)
	}

	ex.events <- executor.Event{Kind: executor.EvDraining, Name: coderName, ID: "lease-new"}
	waitFor(t, "run drained under its new lease", func() bool { return m.statusOf(coderName).State == Drained })
}
