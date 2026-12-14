package deploy

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestNewStartsEmpty(t *testing.T) {
	m, _ := newTestManager(t, newFakeExec(), "http://127.0.0.1:1")
	if got := m.List(); got == nil || len(got) != 0 {
		t.Fatalf("List() = %#v, want empty non-nil slice", got)
	}
	if _, ok := m.Active(); ok {
		t.Fatal("Active() reports a Deployment on a new Manager")
	}
	if m.Held() {
		t.Fatal("Held() = true on a new Manager")
	}
}

func TestEnsureStartsAndReturnsReady(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "inkling-2-mini-3d-coder.llama.cpp.64k", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	st, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if st.State != Ready {
		t.Fatalf("State = %q, want %q", st.State, Ready)
	}
	if st.Name != "inkling-2-mini-3d-coder.llama.cpp.64k" || st.Recipe != "rtx-5090-32gb/inkling-2-mini-3d-coder.llama.cpp.64k" || st.Alias != "coder-3d" {
		t.Fatalf("identity = %+v", st)
	}
	if st.URL != eng.URL || st.Served != "inkling-2-mini-3d-coder.llama.cpp.64k" || st.PID != 101 {
		t.Fatalf("URL/Served/PID = %q %q %d", st.URL, st.Served, st.PID)
	}
	if ex.startCount() != 1 {
		t.Fatalf("starts = %d, want 1", ex.startCount())
	}
	if got, want := ex.starts[0].Log, filepath.Join(m.logDir, "inkling-2-mini-3d-coder.llama.cpp.64k.log"); got != want {
		t.Fatalf("Spec.Log = %q, want %q", got, want)
	}
}

func TestEnsureSameDeploymentReusesRun(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "inkling-2-mini-3d-coder.llama.cpp.64k", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Ensure(context.Background(), "inkling-2-mini-3d-coder.llama.cpp.64k", "cli"); err != nil {
		t.Fatal(err)
	}
	if ex.startCount() != 1 {
		t.Fatalf("starts = %d, want 1 (second Ensure reuses the live run)", ex.startCount())
	}
}

func TestEnsureSwitchStopsOtherDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	st, err := m.Ensure(context.Background(), "inkling", "cli")
	if err != nil {
		t.Fatal(err)
	}
	if st.Name != "inkling-2-mini.basalt.256k" || st.State != Ready {
		t.Fatalf("second Deployment = %+v", st)
	}
	if got := ex.stops; len(got) != 1 || got[0] != "inkling-2-mini-3d-coder.llama.cpp.64k" {
		t.Fatalf("stops = %v, want [inkling-2-mini-3d-coder.llama.cpp.64k]", got)
	}
	var old Status
	for _, s := range m.List() {
		if s.Name == "inkling-2-mini-3d-coder.llama.cpp.64k" {
			old = s
		}
	}
	if old.State != Stopped || old.Cause != "switch" {
		t.Fatalf("old Deployment = %+v, want stopped with cause switch", old)
	}
}

func TestEnsureUnknownModel(t *testing.T) {
	ex := newFakeExec()
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")

	_, err := m.Ensure(context.Background(), "no-such-model", "cli")
	if !errors.Is(err, ErrUnknownModel) {
		t.Fatalf("err = %v, want ErrUnknownModel", err)
	}
	if ex.startCount() != 0 {
		t.Fatalf("starts = %d, want 0", ex.startCount())
	}
}

func TestEnsureRefusedWhileHeld(t *testing.T) {
	ex := newFakeExec()
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	m.mu.Lock()
	m.release = func() error { return nil }
	m.mu.Unlock()

	_, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if !errors.Is(err, ErrHeld) {
		t.Fatalf("err = %v, want ErrHeld", err)
	}
	if ex.startCount() != 0 {
		t.Fatalf("starts = %d, want 0", ex.startCount())
	}
}

func TestEnsureStartErrorRecordsFailed(t *testing.T) {
	ex := newFakeExec()
	ex.startErr = errors.New("berth: no grant")
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want start error")
	}
	got := m.List()
	if len(got) != 1 || got[0].State != Failed || got[0].Cause != "start" {
		t.Fatalf("List = %+v, want one failed Deployment with cause start", got)
	}
}

// eventsFor returns "kind:cause" for each telemetry event recorded for deployment name, oldest first.
func eventsFor(t *testing.T, dbPath, name string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT kind, cause FROM events WHERE deployment = ? ORDER BY id`, name)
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
		out = append(out, kind+":"+cause)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRenderFailureKeepsRunningDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	boom := errors.New("render: bad recipe")
	m.render = func(config.Host, *cookbook.Catalog, cookbook.Recipe) (executor.Spec, string, error) {
		return executor.Spec{}, "", boom
	}
	if _, err := m.Ensure(context.Background(), "inkling", "cli"); !errors.Is(err, boom) {
		t.Fatalf("Ensure err = %v, want render error", err)
	}
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %d, want 0: a render failure must not stop the running Deployment", n)
	}
	if st := m.statusOf("inkling-2-mini-3d-coder.llama.cpp.64k"); st.State != Ready {
		t.Fatalf("running Deployment = %+v, want ready", st)
	}
	if got := eventsFor(t, dbPath, "inkling-2-mini.basalt.256k"); !slices.Equal(got, []string{"failed:render"}) {
		t.Fatalf("events = %v, want [failed:render]", got)
	}
}

// A Host short of RAM or disk refuses the start before stopping what runs, and records why.
func TestNoRoomKeepsRunningDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		if r.Short() == "inkling-2-mini.basalt.256k" {
			return fit.Verdict{Recipe: r, Room: "needs 55 GiB RAM; gpu-a has 31.3 GiB"}, nil
		}
		return fit.Verdict{Recipe: r}, nil
	}
	_, err := m.Ensure(context.Background(), "inkling", "cli")
	const room = "start inkling-2-mini.basalt.256k: needs 55 GiB RAM; gpu-a has 31.3 GiB; pick a smaller recipe (vesta models --here), or vesta up --force inkling-2-mini.basalt.256k to try anyway"
	if !errors.Is(err, ErrNoRoom) || err.Error() != room {
		t.Fatalf("Ensure err = %v, want the shortfall wrapping ErrNoRoom", err)
	}
	if h, ok := HintOf(err); !ok || h.Kind != HintNoRoom || h.Model != "inkling-2-mini.basalt.256k" || !h.Force {
		t.Fatalf("HintOf = %+v, %v; want a no-room hint for the recipe that a forced start gets past", h, ok)
	}
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %d, want 0", n)
	}
	if st := m.statusOf("inkling-2-mini-3d-coder.llama.cpp.64k"); st.State != Ready {
		t.Fatalf("running Deployment = %+v, want ready", st)
	}
	if got := eventsFor(t, dbPath, "inkling-2-mini.basalt.256k"); !slices.Equal(got, []string{"failed:room"}) {
		t.Fatalf("events = %v, want [failed:room]", got)
	}

	// vesta up --force starts it anyway.
	st, err := m.Force(context.Background(), "inkling", "cli")
	if err != nil || st.State != Ready || st.Name != "inkling-2-mini.basalt.256k" {
		t.Fatalf("Force = %+v, %v; want inkling ready", st, err)
	}
}

// A recipe that was not installed is refused before anything running is stopped, forced or not.
func TestNotInstalledKeepsRunningDeployment(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		if r.Short() == "inkling-2-mini.basalt.256k" {
			return fit.Verdict{Recipe: r, Engine: fit.ErrNotInstalled}, nil
		}
		return fit.Verdict{Recipe: r}, nil
	}
	const want = "start inkling-2-mini.basalt.256k: not installed on test: run vesta install inkling-2-mini.basalt.256k"
	for _, start := range []func(context.Context, string, Cause) (Status, error){m.Ensure, m.Force} {
		if _, err := start(context.Background(), "inkling", "cli"); !errors.Is(err, fit.ErrNotInstalled) ||
			err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %d, want 0", n)
	}
	if got := eventsFor(t, dbPath, "inkling-2-mini.basalt.256k"); !slices.Equal(got, []string{"failed:install", "failed:install"}) {
		t.Fatalf("events = %v", got)
	}
}

func TestCancelledEnsureWhileQueuedTouchesNothing(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Ensure(ctx, "inkling", "cli"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Ensure err = %v, want context.Canceled", err)
	}
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %d, want 0: a client that left must not switch the Deployment", n)
	}
	if st := m.statusOf("inkling-2-mini-3d-coder.llama.cpp.64k"); st.State != Ready {
		t.Fatalf("running Deployment = %+v, want ready", st)
	}
	if n := ex.startCount(); n != 1 {
		t.Fatalf("starts = %d, want 1", n)
	}
}

func TestReadinessTimeoutStopsEngineOnce(t *testing.T) {
	ex := newFakeExec()
	eng, _ := newToggleEngine(t, "x")
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want readiness timeout")
	}
	waitFor(t, "engine stop", func() bool { return ex.stopCount() == 1 })
	const name = "inkling-2-mini-3d-coder.llama.cpp.64k"
	if ex.stops[0] != name {
		t.Fatalf("stops = %v, want [%s]", ex.stops, name)
	}
	if st := m.statusOf(name); st.State != Failed || st.Cause != "timeout" {
		t.Fatalf("status = %+v, want failed with cause timeout", st)
	}
}

func TestEnsureWaitsForTimedOutEngineStop(t *testing.T) {
	ex := newFakeExec()
	ex.stopGate = make(chan struct{})
	eng, ready := newToggleEngine(t, "inkling-2-mini-3d-coder.llama.cpp.64k")
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)
	const name = "inkling-2-mini-3d-coder.llama.cpp.64k"

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("first Ensure err = nil, want readiness timeout")
	}
	waitFor(t, "engine stop held on gate", func() bool { return ex.stopCount() == 1 })

	type result struct {
		st  Status
		err error
	}
	done := make(chan result, 1)
	go func() {
		st, err := m.Ensure(context.Background(), "coder-3d", "cli")
		done <- result{st, err}
	}()
	time.Sleep(50 * time.Millisecond)
	if n := ex.startCount(); n != 1 {
		t.Fatalf("starts = %d while the timed-out engine is still stopping, want 1", n)
	}

	ready.Store(true)
	close(ex.stopGate)
	var res result
	select {
	case res = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("second Ensure did not return after the stop was released")
	}
	if res.err != nil || res.st.State != Ready || res.st.Name != name {
		t.Fatalf("second Ensure = %+v, %v; want ready", res.st, res.err)
	}
	if n := ex.startCount(); n != 2 {
		t.Fatalf("starts = %d, want 2", n)
	}
	if n := ex.overlapCount(); n != 0 {
		t.Fatalf("overlaps = %d, want 0: two engines under one name were alive at once", n)
	}
	if n := ex.stopCount(); n != 1 {
		t.Fatalf("stops = %d, want 1", n)
	}
}

func TestStopErrorThenExitIsNotAFailure(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	const coder = "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	ex.stopErr = errors.New("berth: stop refused")
	if _, err := m.Ensure(context.Background(), "inkling", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want stop error")
	}
	if st := m.statusOf(coder); st.State != Ready {
		t.Fatalf("after refused stop status = %+v, want still ready (the engine may run)", st)
	}

	ex.proc(coder).exit(nil) // the engine exits on its own after the refused stop
	waitFor(t, "engine exit to settle", func() bool { return m.statusOf(coder).State != Ready })
	if st := m.statusOf(coder); st.State != Stopped || st.Cause != "switch" {
		t.Fatalf("status after exit = %+v, want stopped with cause switch, not a crash", st)
	}

	ex.stopErr = nil
	if st, err := m.Ensure(context.Background(), "inkling", "cli"); err != nil || st.State != Ready {
		t.Fatalf("Ensure after exit = %+v, %v; want ready", st, err)
	}
}

func TestEngineOOMCauseAfterLargeLog(t *testing.T) {
	for _, line := range []string{
		"ggml_cuda: out of memory",
		"CUDA error: cudaErrorMemoryAllocation",
		"CUDA_ERROR_OUT_OF_MEMORY",
	} {
		t.Run(line, func(t *testing.T) {
			ex := newFakeExec()
			eng := newEngine(t, "x", 0)
			m, _ := newTestManager(t, ex, eng.URL)
			if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
				t.Fatal(err)
			}
			const name = "inkling-2-mini-3d-coder.llama.cpp.64k"

			f, err := os.OpenFile(ex.starts[0].Log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString(strings.Repeat("load_tensors: offloading layer\n", 3000) + line + "\n"); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}

			ex.proc(name).exit(exitErr(1))
			waitFor(t, "failed", func() bool { return m.statusOf(name).State == Failed })
			if st := m.statusOf(name); st.Cause != "oom" {
				t.Fatalf("cause = %q, want oom", st.Cause)
			}
		})
	}
}

func TestEngineThatFailsToStopBlocksStartUntilStopped(t *testing.T) {
	ex := newFakeExec()
	eng, ready := newToggleEngine(t, "x")
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)
	const coder = "inkling-2-mini-3d-coder.llama.cpp.64k"

	ex.stopErr = errors.New("berth: stop refused")
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("first Ensure err = nil, want readiness timeout")
	}
	waitFor(t, "failed engine stop", func() bool { return ex.stopCount() == 1 })

	ready.Store(true)
	_, err := m.Ensure(context.Background(), "inkling", "cli")
	if !errors.Is(err, ex.stopErr) {
		t.Fatalf("Ensure err = %v, want the refused stop", err)
	}
	if n := ex.startCount(); n != 1 {
		t.Fatalf("starts = %d: a second engine started while the first may still run", n)
	}

	ex.stopErr = nil
	if st, err := m.Ensure(context.Background(), "inkling", "cli"); err != nil || st.State != Ready {
		t.Fatalf("Ensure after stop succeeds = %+v, %v; want ready", st, err)
	}
	if n := ex.startCount(); n != 2 {
		t.Fatalf("starts = %d, want 2", n)
	}
	if st := m.statusOf(coder); st.State != Failed || st.Cause != "timeout" {
		t.Fatalf("timed-out engine = %+v, want failed with cause timeout", st)
	}
}

func TestEnsureRefusesAliasOnOtherCard(t *testing.T) {
	ex := newFakeExec()
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	other := cookbook.Recipe{ID: "other-card/inkling-2-mini.basalt.256k", Model: "inkling-2-mini", Engine: "basalt-launch@abc123", Card: "other-card"}
	cat := m.cat.Current()
	cat.Recipes = append(cat.Recipes, other)
	cat.Aliases["elsewhere"] = other.ID
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := m.Ensure(ctx, "elsewhere", "cli"); !errors.Is(err, ErrUnknownModel) {
		t.Fatalf("Ensure on a model this host cannot run = %v; want ErrUnknownModel", err)
	}
	if n := ex.startCount(); n != 0 {
		t.Fatalf("started %d engines for a foreign model", n)
	}
}

type ensured struct {
	st  Status
	err error
}

// ensureAsync runs Ensure in a goroutine and delivers its result.
func ensureAsync(m *Manager, name string, cause Cause) <-chan ensured {
	ch := make(chan ensured, 1)
	go func() {
		st, err := m.Ensure(context.Background(), name, cause)
		ch <- ensured{st, err}
	}()
	return ch
}

// switchWaiting reports whether a switch is waiting for the requests using Deployment name.
func switchWaiting(m *Manager, name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.waitKey == name
}

// Two clients asking for two Deployments on one card take turns: a request for the other Deployment waits for the one
// still loading for its request, instead of stopping it half-started (they used to preempt each other forever).
func TestSwitchWaitsForTheLoadingDeployment(t *testing.T) {
	ex := newFakeExec()
	eng, ready := newToggleEngine(t, "x")
	m, _ := newTestManager(t, ex, eng.URL)

	coder := ensureAsync(m, "coder-3d", "client:a")
	waitFor(t, "coder loading", func() bool { return m.statusOf(coderName).State == Starting })
	inkling := ensureAsync(m, "inkling", "client:b")
	waitFor(t, "switch waiting", func() bool { return switchWaiting(m, coderName) })
	ready.Store(true)

	if r := <-coder; r.err != nil {
		t.Fatalf("coder-3d request: %v", r.err)
	}
	if r := <-inkling; r.err != nil || r.st.Name != inklingName {
		t.Fatalf("inkling request = %+v, %v", r.st, r.err)
	}
	if st := m.statusOf(coderName); st.State != Stopped || st.Cause != "switch" {
		t.Fatalf("coder-3d = %s (%s), want stopped by the switch", st.State, st.Cause)
	}
}

// A Ready Deployment serving a request is not switched away until the request releases it.
func TestSwitchWaitsUntilTheRequestEnds(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:a")
	if err != nil {
		t.Fatal(err)
	}
	inkling := ensureAsync(m, "inkling", "client:b")
	waitFor(t, "switch waiting", func() bool { return switchWaiting(m, coderName) })
	if st := m.statusOf(coderName); st.State != Ready || ex.stopCount() != 0 {
		t.Fatalf("coder-3d = %s with %d stops while its request runs", st.State, ex.stopCount())
	}
	release()
	if r := <-inkling; r.err != nil {
		t.Fatalf("inkling request: %v", r.err)
	}
	if st := m.statusOf(coderName); st.State != Stopped || st.Cause != "switch" {
		t.Fatalf("coder-3d = %s (%s), want stopped by the switch", st.State, st.Cause)
	}
	release() // a second release does nothing
}

// switchWait bounds the wait for one request that never ends.
func TestSwitchGoesAheadAfterSwitchWait(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.timing.switchWait = 20 * time.Millisecond

	_, release, err := m.Acquire(context.Background(), "coder-3d", "client:a")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := m.Ensure(context.Background(), "inkling", "client:b"); err != nil {
		t.Fatalf("inkling request: %v", err)
	}
	if st := m.statusOf(coderName); st.State != Stopped || st.Cause != "switch" {
		t.Fatalf("coder-3d = %s (%s), want stopped by the switch", st.State, st.Cause)
	}
}

// A request for the Deployment a switch waits on is served ahead of the switch, so it costs no second switch; the
// switch still goes ahead once the requests using it end.
func TestRequestForWaitedDeploymentJumpsTheSwitch(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)

	_, first, err := m.Acquire(context.Background(), "coder-3d", "client:a")
	if err != nil {
		t.Fatal(err)
	}
	inkling := ensureAsync(m, "inkling", "client:b")
	waitFor(t, "switch waiting", func() bool { return switchWaiting(m, coderName) })

	st, second, err := m.Acquire(context.Background(), "coder-3d", "client:c")
	if err != nil || st.Name != coderName || st.State != Ready {
		t.Fatalf("late coder-3d request = %+v, %v", st, err)
	}
	first()
	time.Sleep(50 * time.Millisecond)
	if s := m.statusOf(coderName); s.State != Ready || ex.stopCount() != 0 {
		t.Fatalf("coder-3d = %s with %d stops while the grouped request runs", s.State, ex.stopCount())
	}
	second()
	if r := <-inkling; r.err != nil {
		t.Fatalf("inkling request: %v", r.err)
	}
	if s := m.statusOf(coderName); s.State != Stopped || s.Cause != "switch" {
		t.Fatalf("coder-3d = %s (%s), want stopped by the switch", s.State, s.Cause)
	}
}

// Requests that keep joining cannot hold the switch past switchWait.
func TestGroupedRequestsDoNotStarveTheSwitch(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.timing.switchWait = 100 * time.Millisecond

	_, hold, err := m.Acquire(context.Background(), "coder-3d", "client:a")
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	inkling := ensureAsync(m, "inkling", "client:b")
	waitFor(t, "switch waiting", func() bool { return switchWaiting(m, coderName) })
	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case r := <-inkling:
			if r.err != nil {
				t.Fatalf("inkling request: %v", r.err)
			}
			done = true
		case <-deadline:
			t.Fatal("switch starved by grouped requests")
		default:
			if _, rel, err := m.Acquire(context.Background(), "coder-3d", "client:c"); err == nil {
				rel()
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestNewTakesTimingsFromHost(t *testing.T) {
	m := New(testHost(), cookbook.NewLive(testCatalog()), nil, nil)
	if m.timing.readyTimeout != 15*time.Minute || m.timing.switchWait != 10*time.Minute {
		t.Fatalf("unset: ready %v, switch %v, want 15m and 10m", m.timing.readyTimeout, m.timing.switchWait)
	}
	h := testHost()
	ready, wait := duration.Duration(40*time.Minute), duration.Duration(3*time.Minute)
	h.Timings = config.Timings{ReadyTimeout: &ready, SwitchWait: &wait}
	m = New(h, cookbook.NewLive(testCatalog()), nil, nil)
	if m.timing.readyTimeout != 40*time.Minute || m.timing.switchWait != 3*time.Minute {
		t.Fatalf("set: ready %v, switch %v, want 40m and 3m", m.timing.readyTimeout, m.timing.switchWait)
	}
}

// A log past the cap is moved to .1 (replacing an older backup) before the run takes its offset, so the new log starts
// empty and the exit of an engine that fills it is read from its first byte: an OOM in it is still found.
func TestStartRotatesALargeLogBeforeTheRunReadsFromIt(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	const name = "inkling-2-mini-3d-coder.llama.cpp.64k"
	log := filepath.Join(m.logDir, name+".log")
	big := make([]byte, logMax+1)
	big[0] = 'B'
	if err := os.MkdirAll(m.logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string][]byte{log: big, log + ".1": []byte("older")} {
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(log); err == nil && fi.Size() != 0 {
		t.Fatalf("log still holds %d bytes; want it moved aside", fi.Size())
	}
	if got, err := os.ReadFile(log + ".1"); err != nil || len(got) != len(big) || got[0] != 'B' {
		t.Fatalf("backup holds %d bytes (%v), want the rotated log of %d", len(got), err, len(big))
	}

	if err := os.WriteFile(log, []byte("ggml_cuda: out of memory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.proc(name).exit(exitErr(1))
	waitFor(t, "failed", func() bool { return m.statusOf(name).State == Failed })
	if st := m.statusOf(name); st.Cause != "oom" {
		t.Fatalf("cause = %q, want oom", st.Cause)
	}
}

// A log at or under the cap is appended to, and a missing one is nothing to rotate.
func TestRotateLogKeepsASmallLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.log")
	if err := rotateLog(path); err != nil {
		t.Fatalf("missing log: %v", err)
	}
	if err := os.WriteFile(path, make([]byte, logMax), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rotateLog(path); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Size() != logMax {
		t.Errorf("log: %v, %v; want untouched", fi, err)
	}
	if _, err := os.Stat(path + ".1"); !os.IsNotExist(err) {
		t.Errorf("a log within the cap was rotated: %v", err)
	}
}
