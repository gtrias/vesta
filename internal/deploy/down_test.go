package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
)

const coderName = "inkling-2-mini-3d-coder.llama.cpp.64k"

func TestDownStopsNamedDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Down(context.Background(), "coder-3d"); err != nil {
		t.Fatalf("Down: %v", err)
	}
	got := m.List()
	if len(got) != 1 || got[0].State != Stopped || got[0].Cause != "cli" {
		t.Fatalf("List = %+v, want stopped with cause cli", got)
	}
	if _, ok := m.Active(); ok {
		t.Fatal("Active() still reports a Deployment after Down")
	}
}

func TestDownEmptyNameStopsAll(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Down(context.Background(), ""); err != nil {
		t.Fatalf(`Down(""): %v`, err)
	}
	if _, ok := m.Active(); ok {
		t.Fatal(`Active() still reports a Deployment after Down("")`)
	}
}

func TestDownUnknownNameIsError(t *testing.T) {
	m, _ := newTestManager(t, newFakeExec(), "http://127.0.0.1:1")
	if _, err := m.Down(context.Background(), "no-such-model"); !errors.Is(err, ErrUnknownModel) {
		t.Fatalf("err = %v, want ErrUnknownModel", err)
	}
}

func TestFreeHoldsCardsAndStopsLive(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if !m.Held() || ex.holdCount() != 1 {
		t.Fatalf("Held = %v, holds = %d, want held once", m.Held(), ex.holdCount())
	}
	if _, ok := m.Active(); ok {
		t.Fatal("Active() still reports a Deployment after Free")
	}
	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatalf("second Free: %v", err)
	}
	if ex.holdCount() != 1 {
		t.Fatalf("holds = %d after second Free, want 1", ex.holdCount())
	}
}

func TestReleaseReturnsCardsAndEnsureWorksAgain(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Release(); err != nil {
		t.Fatalf("Release with nothing held: %v", err)
	}
	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if m.Held() || ex.holdCount() != 0 {
		t.Fatalf("Held = %v, holds = %d, want released", m.Held(), ex.holdCount())
	}
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatalf("Ensure after Release: %v", err)
	}
}

func TestDownRefusedStopIsLiveButNotActive(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	ex.stopErr = errors.New("berth: stop refused")
	if _, err := m.Down(context.Background(), "coder-3d"); err == nil {
		t.Fatal("Down err = nil, want stop error")
	}
	if _, ok := m.Active(); ok {
		t.Fatal("Active() reports a run that is still stopping")
	}
	if st := m.statusOf(coderName); st.State != Ready {
		t.Fatalf("status after refused stop = %+v, want still ready for bookkeeping", st)
	}

	ex.stopErr = nil
	if _, err := m.Down(context.Background(), "coder-3d"); err != nil {
		t.Fatalf("second Down: %v", err)
	}
	if st := m.statusOf(coderName); st.State != Stopped || st.Cause != "cli" {
		t.Fatalf("status after retried Down = %+v, want stopped with cause cli", st)
	}
}

func TestDownRetriesStuckStop(t *testing.T) {
	ex := newFakeExec()
	eng, _ := newToggleEngine(t, "x") // never reports ready
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)

	ex.stopErr = errors.New("berth: stop refused")
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want readiness timeout")
	}
	waitFor(t, "timed-out engine marked stuck", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.runs[coderName].stuck
	})

	ex.stopErr = nil
	if _, err := m.Down(context.Background(), ""); err != nil {
		t.Fatalf("Down: %v", err)
	}
	if n := ex.stopCount(); n != 2 {
		t.Fatalf("stops = %d, want 2 (Down retries the stuck engine's stop)", n)
	}
	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if !m.Held() {
		t.Fatal("Free did not hold the cards after the stuck engine stopped")
	}
}

func TestFreeStopFailureDoesNotHold(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	ex.stopErr = errors.New("berth: stop refused")
	if _, _, err := m.Free(context.Background()); err == nil {
		t.Fatal("Free err = nil, want stop error")
	}
	if m.Held() || ex.holdCount() != 0 {
		t.Fatalf("Held = %v, holds = %d, want cards not held while an engine may run", m.Held(), ex.holdCount())
	}
}

func wantedOf(m *Manager) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.wanted
}

// stuckCoder leaves coder-3d's engine stuck: it never reports ready and its stop keeps failing.
func stuckCoder(t *testing.T) *Manager {
	t.Helper()
	ex := newFakeExec()
	eng, _ := newToggleEngine(t, "x")
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)

	ex.stopErr = errors.New("berth: stop refused")
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want readiness timeout")
	}
	waitFor(t, "timed-out engine marked stuck", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.runs[coderName].stuck
	})
	return m
}

func TestDownAndFreeClearWanted(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*Manager) error
	}{
		{"down all", func(m *Manager) error { return downOnly(m, context.Background(), "") }},
		{"down named", func(m *Manager) error { return downOnly(m, context.Background(), "coder-3d") }},
		{"free", func(m *Manager) error { return freeOnly(m, context.Background()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eng := newEngine(t, "x", 0)
			m, _ := newTestManager(t, newFakeExec(), eng.URL)
			if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
				t.Fatal(err)
			}
			if err := tc.run(m); err != nil {
				t.Fatal(err)
			}
			if w := wantedOf(m); w != "" {
				t.Fatalf("wanted = %q, want cleared", w)
			}
		})
	}
}

func TestDownOtherKeepsWanted(t *testing.T) {
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, newFakeExec(), eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Down(context.Background(), "inkling"); err != nil {
		t.Fatalf("Down(inkling): %v", err)
	}
	if w := wantedOf(m); w != coderName {
		t.Fatalf("wanted = %q, want %q kept", w, coderName)
	}
}

func TestWantedClearedWhenStuckStopFails(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*Manager) error
	}{
		{"down all", func(m *Manager) error { return downOnly(m, context.Background(), "") }},
		{"down named", func(m *Manager) error { return downOnly(m, context.Background(), "coder-3d") }},
		{"free", func(m *Manager) error { return freeOnly(m, context.Background()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := stuckCoder(t)
			if err := tc.run(m); err == nil {
				t.Fatal("err = nil, want the stuck stop's error")
			}
			if w := wantedOf(m); w != "" {
				t.Fatalf("wanted = %q, want cleared", w)
			}
		})
	}
}

// pendingStart starts coder-3d's Ensure against a Start that blocks until its ctx ends, and returns
// once that Start is waiting.
func pendingStart(t *testing.T) (*fakeExec, *Manager, string, <-chan error) {
	t.Helper()
	ex := newFakeExec()
	ex.startGate = make(chan struct{})
	ex.startEntered = make(chan struct{}, 1)
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)

	done := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "coder-3d", "cli")
		done <- err
	}()
	select {
	case <-ex.startEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("Start never began")
	}
	return ex, m, dbPath, done
}

// assertCancelledStart checks that the pending Ensure failed as cancelled by down, that the run is
// stopped with cause cli, and that no engine was started.
func assertCancelledStart(t *testing.T, ex *fakeExec, m *Manager, dbPath string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "cancelled by down") {
			t.Fatalf("Ensure err = %v, want cancelled by down", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Ensure did not return after the cancel")
	}
	if st := m.statusOf(coderName); st.State != Stopped || st.Cause != "cli" {
		t.Fatalf("status = %+v, want stopped with cause cli", st)
	}
	if n := ex.startCount(); n != 0 || ex.proc(coderName) != nil {
		t.Fatalf("starts = %d, proc = %v, want no engine started", n, ex.proc(coderName))
	}
	if got := eventsFor(t, dbPath, coderName); !slices.Equal(got, []string{"requested:cli", "stopped:cli"}) {
		t.Fatalf("events = %v, want requested then stopped with cause cli", got)
	}
	if w := wantedOf(m); w != "" {
		t.Fatalf("wanted = %q, want cleared", w)
	}
}

func TestDownCancelsPendingStart(t *testing.T) {
	ex, m, dbPath, done := pendingStart(t)

	begin := time.Now()
	if _, err := m.Down(context.Background(), ""); err != nil {
		t.Fatalf("Down: %v", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("Down took %v behind a pending start", d)
	}
	assertCancelledStart(t, ex, m, dbPath, done)

	ex.startGate = nil
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatalf("Ensure after cancel: %v", err)
	}
}

func TestFreeCancelsPendingStart(t *testing.T) {
	ex, m, dbPath, done := pendingStart(t)

	begin := time.Now()
	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("Free took %v behind a pending start", d)
	}
	assertCancelledStart(t, ex, m, dbPath, done)
	if !m.Held() {
		t.Fatal("Free did not hold the cards")
	}
}

func TestDownNamedCancelsPendingStart(t *testing.T) {
	ex, m, dbPath, done := pendingStart(t)
	if _, err := m.Down(context.Background(), "coder-3d"); err != nil {
		t.Fatalf("Down: %v", err)
	}
	assertCancelledStart(t, ex, m, dbPath, done)
}

func TestDownOtherKeepsPendingStart(t *testing.T) {
	ex, m, _, done := pendingStart(t)

	downDone := make(chan error, 1)
	go func() { downDone <- downOnly(m, context.Background(), "inkling") }()
	// Down("inkling") queues behind the start on opMu. A cancel from it would land within
	// microseconds, so the pause makes a wrong cancel visible before the gate opens.
	time.Sleep(50 * time.Millisecond)
	close(ex.startGate)

	if err := <-done; err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := <-downDone; err != nil {
		t.Fatalf("Down(inkling): %v", err)
	}
	if st := m.statusOf(coderName); st.State != Ready {
		t.Fatalf("status = %+v, want the start to continue to ready", st)
	}
}

// TestDownCancelsSwitchBeforeStart: Down during a switch whose old engine's stop is still in flight
// cancels the switch before its Start. Down returns once that stop finishes, and no new engine starts.
func TestDownCancelsSwitchBeforeStart(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.stopGate = make(chan struct{})
	switchDone := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "inkling", "cli")
		switchDone <- err
	}()
	waitFor(t, "switch stopping the old engine", func() bool { return ex.stopCount() == 1 })

	downDone := make(chan error, 1)
	go func() { downDone <- downOnly(m, context.Background(), "") }()
	// Down cancels the switch when it is called, then queues on opMu behind the stalled stop.
	time.Sleep(50 * time.Millisecond)
	close(ex.stopGate)
	begin := time.Now()

	if err := <-downDone; err != nil {
		t.Fatalf("Down: %v", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("Down took %v after the stop finished", d)
	}
	select {
	case err := <-switchDone:
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "cancelled by down") {
			t.Fatalf("Ensure err = %v, want cancelled by down", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Ensure did not return after Down")
	}
	if n := ex.startCount(); n != 1 || ex.proc("inkling-2-mini.basalt.256k") != nil {
		t.Fatalf("starts = %d, want only the first engine: a cancelled switch must not call Start", n)
	}
	if w := wantedOf(m); w != "" {
		t.Fatalf("wanted = %q, want cleared", w)
	}
}

// TestRefusedSwitchKeepsWanted: a switch refused at render leaves the running Deployment wanted, so
// a later resume restores it rather than the refused one.
func TestRefusedSwitchKeepsWanted(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	render := m.render
	m.render = func(h config.Host, c *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
		if r.Short() == "inkling-2-mini.basalt.256k" {
			return executor.Spec{}, "", errors.New("render refused")
		}
		return render(h, c, r)
	}
	if _, err := m.Ensure(context.Background(), "inkling", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want render refusal")
	}
	if w := wantedOf(m); w != coderName {
		t.Fatalf("wanted = %q, want %q kept", w, coderName)
	}
}

func TestDownStopsADeploymentWhoseRecipeLeftTheCatalog(t *testing.T) {
	for _, name := range []string{"coder-3d", coderName, "rtx-5090-32gb/" + coderName} {
		t.Run(name, func(t *testing.T) {
			ex := newFakeExec()
			eng := newEngine(t, "x", 0)
			m, _ := newTestManager(t, ex, eng.URL)
			if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
				t.Fatal(err)
			}
			m.cat.Swap(&cookbook.Catalog{Aliases: map[string]string{}}) // the Cookbook no longer has it
			if _, err := m.Down(context.Background(), name); err != nil {
				t.Fatalf("Down(%q): %v", name, err)
			}
			if _, ok := m.Active(); ok {
				t.Fatal("the Deployment still runs")
			}
		})
	}
}

func TestDownUnknownNameIsStillAnErrorAfterASwap(t *testing.T) {
	m, _ := newTestManager(t, newFakeExec(), "http://127.0.0.1:1")
	m.cat.Swap(&cookbook.Catalog{Aliases: map[string]string{}})
	if _, err := m.Down(context.Background(), "no-such-model"); !errors.Is(err, ErrUnknownModel) {
		t.Fatalf("err = %v, want ErrUnknownModel", err)
	}
}

// within fails t unless f returns within two seconds, and returns its error.
func within(t *testing.T, what string, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(2 * time.Second):
		t.Fatalf("%s did not return", what)
		return nil
	}
}

// Down of the Deployment a switch waits for stops it at once: the switch goes ahead and Down does not wait for the
// request using it.
func TestDownEndsASwitchWaitingForTheDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	ctx := context.Background()

	_, release, err := m.Acquire(ctx, "coder-3d", "client:a")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	inkling := ensureAsync(m, "inkling", "client:b")
	waitFor(t, "switch waiting", func() bool { return switchWaiting(m, coderName) })
	if err := within(t, "Down", func() error { return downOnly(m, ctx, "coder-3d") }); err != nil {
		t.Fatalf("Down: %v", err)
	}
	if r := <-inkling; r.err != nil {
		t.Fatalf("inkling request: %v", r.err)
	}
	if st := m.statusOf(coderName); st.State != Stopped {
		t.Fatalf("coder-3d = %s, want stopped", st.State)
	}
}

// Free cancels a switch waiting for a Deployment's requests, as it cancels any pending start, and stops that
// Deployment without waiting.
func TestFreeCancelsASwitchWaitingForTheDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	ctx := context.Background()

	_, release, err := m.Acquire(ctx, "coder-3d", "client:a")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	inkling := ensureAsync(m, "inkling", "client:b")
	waitFor(t, "switch waiting", func() bool { return switchWaiting(m, coderName) })
	if err := within(t, "Free", func() error { return freeOnly(m, ctx) }); err != nil {
		t.Fatalf("Free: %v", err)
	}
	if r := <-inkling; !errors.Is(r.err, context.Canceled) {
		t.Fatalf("inkling request err = %v, want cancelled", r.err)
	}
	if st := m.statusOf(coderName); !m.Held() || st.State != Stopped || st.Cause != "cli" || ex.startCount() != 1 {
		t.Fatalf("held %v, coder-3d %s (%s), %d starts; want held, coder-3d stopped by cli, inkling never started",
			m.Held(), st.State, st.Cause, ex.startCount())
	}
}

// vesta free outlasts a restart of vesta serve: the new process counts as held before it serves a request, holds the
// cards again, and Release ends the hold for good.
func TestFreeOutlastsARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "held")
	m1, _ := newTestManager(t, newFakeExec(), "http://127.0.0.1:1")
	if err := m1.PersistHold(ctx, path); err != nil || m1.Held() {
		t.Fatalf("PersistHold with no record: held %v, err %v", m1.Held(), err)
	}
	if _, _, err := m1.Free(ctx); err != nil {
		t.Fatal(err)
	}

	ex2 := newFakeExec()
	m2, _ := newTestManager(t, ex2, "http://127.0.0.1:1")
	if err := m2.PersistHold(ctx, path); err != nil {
		t.Fatal(err)
	}
	if _, err := m2.Ensure(ctx, "coder-3d", "client:omp"); !errors.Is(err, ErrHeld) {
		t.Fatalf("Ensure after restart = %v, want ErrHeld", err)
	}
	waitFor(t, "cards held again", func() bool { return ex2.holdCount() == 1 })
	if _, err := m2.Release(); err != nil {
		t.Fatal(err)
	}
	if m2.Held() || ex2.holdCount() != 0 {
		t.Fatalf("after Release: held %v, holds %d", m2.Held(), ex2.holdCount())
	}

	m3, _ := newTestManager(t, newFakeExec(), "http://127.0.0.1:1")
	if err := m3.PersistHold(ctx, path); err != nil || m3.Held() {
		t.Fatalf("restart after Release: held %v, err %v", m3.Held(), err)
	}
}

// Release while the restored hold is still waiting for the cards ends it: the cards are not held once it is granted.
func TestReleaseBeforeTheRestoredHoldIsGranted(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "held")
	if err := os.WriteFile(path, []byte("vesta free\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ex := newFakeExec()
	ex.holdGate = make(chan struct{})
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	if err := m.PersistHold(ctx, path); err != nil || !m.Held() {
		t.Fatalf("PersistHold: held %v, err %v", m.Held(), err)
	}
	if _, err := m.Release(); err != nil {
		t.Fatal(err)
	}
	close(ex.holdGate)
	waitFor(t, "pending hold ended", func() bool { return ex.holdReturnCount() == 1 && ex.holdCount() == 0 })
	if m.Held() {
		t.Fatal("held after Release")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hold record after Release: %v", err)
	}
}

// A restored hold whose first attempts fail (Berth not listening yet) is retried until it is granted.
func TestRestoredHoldIsRetriedUntilGranted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held")
	if err := os.WriteFile(path, []byte("vesta free\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ex := newFakeExec()
	ex.holdFails = 3
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	m.holdRetry = [2]time.Duration{time.Millisecond, 4 * time.Millisecond}
	if err := m.PersistHold(context.Background(), path); err != nil || !m.Held() {
		t.Fatalf("PersistHold: held %v, err %v", m.Held(), err)
	}
	waitFor(t, "hold granted after the failures", func() bool { return ex.holdCount() == 1 })
	if n := ex.holdCallCount(); n != 4 {
		t.Fatalf("Hold calls = %d, want 4 (3 failures, then the grant)", n)
	}
	if _, err := m.Release(); err != nil || ex.holdCount() != 0 {
		t.Fatalf("Release: err %v, holds %d", err, ex.holdCount())
	}
}

// Release while the hold is still failing ends the retries.
func TestReleaseEndsHoldRetries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "held")
	if err := os.WriteFile(path, []byte("vesta free\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ex := newFakeExec()
	ex.holdFails = 1 << 20
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	m.holdRetry = [2]time.Duration{time.Millisecond, 4 * time.Millisecond}
	if err := m.PersistHold(context.Background(), path); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "a retry", func() bool { return ex.holdCallCount() >= 2 })
	if _, err := m.Release(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // let an attempt in flight finish
	n := ex.holdCallCount()
	time.Sleep(50 * time.Millisecond)
	if after := ex.holdCallCount(); after != n {
		t.Fatalf("Hold calls went from %d to %d after Release", n, after)
	}
}

// A hold Berth drops (it restarted) is taken again while the Manager still counts as held, and Release gives the new
// one back.
func TestLostHoldIsTakenAgain(t *testing.T) {
	ctx := context.Background()
	ex := newFakeExec()
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	if _, _, err := m.Free(ctx); err != nil {
		t.Fatal(err)
	}
	ex.loseHold(0)
	waitFor(t, "second hold", func() bool { return ex.holdCallCount() == 2 })
	if !m.Held() {
		t.Fatal("not held after the hold was lost")
	}
	if _, err := m.Release(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "both holds gone", func() bool { return ex.holdCount() == 0 })
}

// downOnly is Down for a test that only looks at its error.
func downOnly(m *Manager, ctx context.Context, name string) error {
	_, err := m.Down(ctx, name)
	return err
}

// freeOnly is Free for a test that only looks at its error.
func freeOnly(m *Manager, ctx context.Context) error {
	_, _, err := m.Free(ctx)
	return err
}
