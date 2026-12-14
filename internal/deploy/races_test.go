package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

func engineExitedOnItsOwn(m *Manager, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.runs[name]
	return r != nil && r.exitedOnItsOwn()
}

func writeLog(t *testing.T, m *Manager, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(m.logDir, name+".log"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func oomMarked(m *Manager, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.oom[name]
	return ok
}

// A client whose request the OOM cut off retries before the drain grace ends. The retry must meet the mark, not start
// the same engine into the same OOM, and the mark must outlive the grace.
func TestOOMRetryDuringTheGraceMeetsTheMark(t *testing.T) {
	for _, retry := range []string{"coder-3d", "inkling"} {
		t.Run(retry, func(t *testing.T) {
			ex := newFakeExec()
			eng := newEngine(t, "x", 0)
			m, _ := newTestManager(t, ex, eng.URL)
			m.otherHolds = func() (uint64, bool) { return 20 << 30, true }
			m.timing.drainGrace = 300 * time.Millisecond
			ctx := context.Background()
			if _, err := m.Ensure(ctx, "coder-3d", "client:a"); err != nil {
				t.Fatal(err)
			}
			writeLog(t, m, coderName, "serving\nCUDA error: out of memory\n")
			ex.proc(coderName).exit(exitErr(1))
			waitFor(t, "exit seen", func() bool { return engineExitedOnItsOwn(m, coderName) })
			starts := ex.startCount()

			_, err := m.Ensure(ctx, retry, "client:a")
			if retry == "coder-3d" && (!errors.Is(err, ErrNoRoom) || !strings.Contains(err.Error(), "oom")) {
				t.Fatalf("retry during the grace = %v, want a refusal naming the oom", err)
			}
			if retry == "coder-3d" && ex.startCount() != starts {
				t.Fatal("the same engine started again into the same OOM")
			}
			waitFor(t, "grace over", func() bool { return m.statusOf(coderName).State == Failed })
			if !oomMarked(m, coderName) {
				t.Fatal("the OOM mark was lost")
			}
		})
	}
}

// Free and Down("") cancel the start in flight, but a request queued behind it on opMu started afterwards, ran an
// Executor.Start nobody cancelled, and held Free until the card was granted.
func TestFreeAndDownDoNotWaitBehindAQueuedStart(t *testing.T) {
	for _, way := range []string{"free", "down", "down-named"} {
		t.Run(way, func(t *testing.T) {
			ex, m, _, first := pendingStart(t)
			queuedName := "inkling"
			if way == "down-named" {
				queuedName = "coder-3d" // Down names the Deployment both starts are for
			}
			queued := ensureAsync(m, queuedName, "client:b")
			time.Sleep(50 * time.Millisecond) // the second request queues on opMu behind the pending start

			halt := func() error {
				switch way {
				case "free":
					return freeOnly(m, context.Background())
				case "down":
					return downOnly(m, context.Background(), "")
				}
				return downOnly(m, context.Background(), "coder-3d")
			}
			if err := within(t, way, halt); err != nil {
				t.Fatalf("%s: %v", way, err)
			}
			select {
			case r := <-queued:
				if !errors.Is(r.err, context.Canceled) || !strings.Contains(r.err.Error(), "cancelled by down") {
					t.Fatalf("queued request = %v, want cancelled by down", r.err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("queued request did not end")
			}
			<-first
			if ex.startCount() != 0 {
				t.Fatalf("%d engines started behind a Free/Down", ex.startCount())
			}
		})
	}
}

// A claim's end resumes the wanted Deployment with force, which skips the room check; it must not skip the OOM mark
// too: only vesta down or a forced start by the operator gets past it.
func TestResumeAfterAClaimKeepsTheOOMMark(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.otherHolds = func() (uint64, bool) { return 20 << 30, true }
	startWatch(t, m)
	oomAtFirstDecode(t, m, ex)
	starts := ex.startCount()

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	waitFor(t, "claim seen", func() bool { return claimSeen(m, "steam-game") })
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	waitFor(t, "claim over", func() bool { return !claimSeen(m, "steam-game") })
	time.Sleep(150 * time.Millisecond) // the resume, if any, runs now

	if n := ex.startCount(); n != starts {
		t.Fatalf("%d engine starts after the claim, want none: the OOM mark holds", n-starts)
	}
	if !oomMarked(m, coderName) {
		t.Fatal("the resume cleared the OOM mark")
	}
}

// A switch waits only for requests that still use the run it waits for: once the last one has gone (idle is closed),
// a request that arrives before the wait unwinds must go through the queue, as the switch is about to stop that run.
func TestRequestAfterTheLastUserDoesNotJoinTheSwitchWait(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatal(err)
	}
	// The switch's wait for coder-3d has seen its last user go but has not yet cleared its waitKey.
	m.mu.Lock()
	m.waitKey = coderName
	m.mu.Unlock()
	if r := m.joinWaited("coder-3d"); r != nil {
		t.Fatal("a request joined a wait with no user left, and would be cut off by the switch")
	}
}

// Down by alias stops the engine ps shows under that alias even when a Cookbook reload moved the alias to a recipe
// that does not run.
func TestDownAliasAfterTheAliasMoved(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	moved := testCatalog()
	moved.Aliases["coder-3d"] = moved.Recipes[1].ID // the alias now names the Basalt recipe
	m.cat.Swap(moved)

	halted, err := m.Down(context.Background(), "coder-3d")
	if err != nil {
		t.Fatal(err)
	}
	if len(halted) != 1 || halted[0].Name != coderName {
		t.Fatalf("halted = %+v, want the coder engine ps shows as coder-3d", halted)
	}
	if st := m.statusOf(coderName); st.State != Stopped {
		t.Fatalf("coder = %s, want stopped", st.State)
	}
}

// An out-of-memory exit that a claim then explains (the claim drains the run during the grace) is not the engine's
// fault: the mark reap set at the exit goes, so the resume after the claim starts the engine again.
func TestClaimDuringTheGraceDropsTheOOMMark(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.otherHolds = func() (uint64, bool) { return 20 << 30, true }
	m.timing.drainGrace = 2 * time.Second
	startWatch(t, m)
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatal(err)
	}
	writeLog(t, m, coderName, "CUDA error: out of memory\n")
	ex.proc(coderName).exit(exitErr(1))
	waitFor(t, "exit marked", func() bool { return oomMarked(m, coderName) })

	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "steam-game"}
	waitFor(t, "claim seen", func() bool { return claimSeen(m, "steam-game") })
	ex.events <- executor.Event{Kind: executor.EvDraining, Name: coderName}
	waitFor(t, "drained by the claim", func() bool { return m.statusOf(coderName).State == Drained })
	if oomMarked(m, coderName) {
		t.Fatal("the OOM mark outlived the drain that explains the exit")
	}
	ex.events <- executor.Event{Kind: executor.EvClaimEnded, Name: "steam-game"}
	waitFor(t, "resumed after the claim", func() bool { return ex.startCount() == 2 && m.statusOf(coderName).State == Ready })
}
