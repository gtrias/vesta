package deploy

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestEnsureTimesOutAndKillsEngine(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 1<<30) // never ready
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want timeout")
	}
	got := m.List()
	if len(got) != 1 || got[0].State != Failed || got[0].Cause != "timeout" {
		t.Fatalf("List = %+v, want failed with cause timeout", got)
	}
	waitFor(t, "engine stop after timeout", func() bool { return ex.stopCount() == 1 })
}

func TestEngineExitBeforeReadyIsOOM(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 1<<30)
	m, _ := newTestManager(t, ex, eng.URL)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	done := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "coder-3d", "cli")
		done <- err
	}()
	waitFor(t, "process start", func() bool { return ex.proc(name) != nil })
	// The engine writes its log after it starts. Output already in the file at start belongs to an
	// earlier run and must not classify this exit.
	if err := os.WriteFile(filepath.Join(m.logDir, name+".log"),
		[]byte("loading weights\nCUDA error: Out Of Memory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.proc(name).exit(exitErr(1))

	err := <-done
	if err == nil {
		t.Fatal("Ensure err = nil, want failure")
	}
	// The error names the line of the log that says why, where the log is and what to do next.
	for _, want := range []string{name + " is failed: oom: CUDA error: Out Of Memory",
		"(engine log: " + filepath.Join(m.logDir, name+".log") + ")", "; something else holds the card's memory: stop it, then vesta up --force " + name} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Ensure err = %q, want it to contain %q", err, want)
		}
	}
	got := m.List()
	if len(got) != 1 || got[0].State != Failed || got[0].Cause != "oom" {
		t.Fatalf("List = %+v, want failed with cause oom", got)
	}
}

func TestEngineExitCodeWithoutOOM(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 1<<30)
	m, _ := newTestManager(t, ex, eng.URL)

	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	done := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "coder-3d", "cli")
		done <- err
	}()
	waitFor(t, "process start", func() bool { return ex.proc(name) != nil })
	ex.proc(name).exit(exitErr(3))

	if err := <-done; err == nil {
		t.Fatal("Ensure err = nil, want failure")
	}
	got := m.List()
	if len(got) != 1 || got[0].Cause != "exit:3" {
		t.Fatalf("List = %+v, want cause exit:3", got)
	}
}

func TestExitCauseTable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		tail string
		want Cause
	}{
		{"clean exit", nil, "", "exit:0"},
		{"coded exit", exitErr(7), "", "exit:7"},
		{"uncoded error", errors.New("wait failed"), "", "exit:-1"},
		{"oom in tail", exitErr(1), "CUDA: out of memory", "oom"},
		{"gpu lost", exitErr(0), "CUDA error: unspecified launch failure", "gpu-lost"},
		{"gpu lost beats oom", exitErr(1), "GPU is lost\nout of memory", "gpu-lost"},
		{"oom case-insensitive", exitErr(1), "OUT OF MEMORY", "oom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := exitCause(tc.err, tc.tail); got != tc.want {
				t.Fatalf("exitCause = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLogTailKeepsLastLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	var b strings.Builder
	for range 60 {
		b.WriteString("line\n")
	}
	b.WriteString("last\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	tail := logTail(path, 0, 50)
	if !strings.HasSuffix(tail, "last") || strings.Count(tail, "\n") != 49 {
		t.Fatalf("logTail kept %d lines, want 50 ending in last", strings.Count(tail, "\n")+1)
	}
	if logTail(filepath.Join(t.TempDir(), "missing"), 0, 50) != "" {
		t.Fatal("logTail of a missing file should be empty")
	}
	if got := logTail(path, int64(b.Len()), 50); got != "" {
		t.Fatalf("logTail past the old bytes is %q, want empty", got)
	}
}

// TestFailedStopSettlesStartingRun: when Down cannot stop an engine that is still starting, the start
// fails with cause stop, so its waiter returns. The engine stays stuck so the next Down retries its stop.
func TestFailedStopSettlesStartingRun(t *testing.T) {
	ex := newFakeExec()
	eng, _ := newToggleEngine(t, "x") // never reports ready
	m, _ := newTestManager(t, ex, eng.URL)
	setReadiness(m, 5*time.Millisecond, 500*time.Millisecond)

	ensureDone := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "coder-3d", "cli")
		ensureDone <- err
	}()
	waitFor(t, "run starting", func() bool { return m.statusOf(coderName).State == Starting })

	ex.stopErr = errors.New("berth: stop refused")
	if _, err := m.Down(context.Background(), ""); err == nil {
		t.Fatal("Down err = nil, want stop error")
	}
	select {
	case err := <-ensureDone:
		if err == nil {
			t.Fatal("Ensure err = nil, want the failed start")
		}
	case <-time.After(time.Second):
		t.Fatal("Ensure still waiting after the stop failed")
	}
	if st := m.statusOf(coderName); st.State != Failed || st.Cause != "stop" {
		t.Fatalf("status = %+v, want failed with cause stop", st)
	}
	m.mu.Lock()
	stuck := m.runs[coderName].stuck
	m.mu.Unlock()
	if !stuck {
		t.Fatal("engine not marked stuck, so no later Down retries its stop")
	}

	ex.stopErr = nil
	if _, err := m.Down(context.Background(), ""); err != nil {
		t.Fatalf("retried Down: %v", err)
	}
	if n := ex.stopCount(); n != 2 {
		t.Fatalf("stops = %d, want 2 (the retry stops the stuck engine)", n)
	}
}

// A Ready event's load time starts at the grant: the wait for Berth's grant is not part of the load.
func TestReadyLoadTimeExcludesGrantWait(t *testing.T) {
	ex := newFakeExec()
	ex.startGate = make(chan struct{})
	ex.startEntered = make(chan struct{}, 1)
	eng := newEngine(t, inklingName, 0)
	m, dbPath := newTestManager(t, ex, eng.URL)

	done := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "inkling", "cli")
		done <- err
	}()
	<-ex.startEntered
	time.Sleep(600 * time.Millisecond) // queued behind the card grant
	close(ex.startGate)
	if err := <-done; err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	got := readyLoadMS(t, dbPath, inklingName)
	if got >= 400 {
		t.Fatalf("ready load_ms = %d, want the load after the grant only (the 600 ms grant wait excluded)", got)
	}
}

// listed is the Status of the named Deployment as List (and so vesta ps) reports it.
func listed(m *Manager, name string) Status {
	for _, st := range m.List() {
		if st.Name == name {
			return st
		}
	}
	return Status{}
}

// countEvents counts the events of kind with cause in the telemetry database at dbPath.
func countEvents(t *testing.T, dbPath, kind, cause string) int {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM events WHERE kind = ? AND cause = ?`, kind, cause).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// readyLoadMS returns load_ms of the single ready event recorded for deployment name.
func readyLoadMS(t *testing.T, dbPath, name string) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Ensure returns when the run is Ready; the event is recorded right after, so give it a moment.
	var loads []int64
	deadline := time.Now().Add(2 * time.Second)
	for {
		loads = loads[:0]
		rows, err := db.Query(`SELECT load_ms FROM events WHERE kind = 'ready' AND deployment = ?`, name)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var ms int64
			if err := rows.Scan(&ms); err != nil {
				t.Fatal(err)
			}
			loads = append(loads, ms)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if len(loads) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(loads) != 1 {
		t.Fatalf("ready events for %s = %v, want one", name, loads)
	}
	return loads[0]
}

// A start whose card is contested is refused with the cause named, like a Host short of RAM or disk: it wraps
// ErrNoRoom, so a Pool moves on to another member.
func TestEnsureRefusesAContestedCard(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 1<<30)
	m, _ := newTestManager(t, ex, eng.URL)
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		return fit.Verdict{Recipe: r, Card: "card contested: other processes hold 28.0 GiB; coder-3d needs 11.0 GiB free"}, nil
	}

	_, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if err == nil {
		t.Fatal("Ensure err = nil, want a card refusal")
	}
	if !errors.Is(err, ErrNoRoom) {
		t.Fatalf("Ensure err = %v, want it to wrap ErrNoRoom", err)
	}
	if !strings.Contains(err.Error(), "card contested: other processes hold 28.0 GiB; coder-3d needs 11.0 GiB free") {
		t.Fatalf("err = %q", err)
	}
	if got := m.List(); len(got) != 0 {
		t.Fatalf("List = %+v, want empty: a refusal leaves no run", got)
	}
}

// A start whose card cannot be read says so and points at vesta doctor instead of blaming a contested card; the hint is
// one a forced start gets past, and the force does start it.
func TestEnsureRefusesAnUnreadableCardWithTheDoctor(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		return fit.Verdict{Recipe: r, Card: fit.NoGPUSample, CardUnread: true}, nil
	}

	_, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if !errors.Is(err, ErrNoRoom) || !strings.Contains(err.Error(), ": no readable GPU sample: run vesta doctor; or vesta up --force ") ||
		strings.Contains(err.Error(), "contested") {
		t.Fatalf("Ensure err = %v; want the doctor sentence, wrapping ErrNoRoom, without 'contested'", err)
	}
	if h, ok := HintOf(err); !ok || h.Kind != HintNoGPUSample || !h.Force {
		t.Errorf("hint = %+v, %v; want no-gpu-sample that a forced start gets past", h, ok)
	}
	if st, err := m.Force(context.Background(), "coder-3d", "cli"); err != nil || st.State != Ready {
		t.Errorf("Force = %+v, %v; want ready", st, err)
	}
}

// A start on a Host with a lost card fails at once with gpu-lost, before the running Deployment is stopped or an
// engine is launched; a card that is back lets starts through again.
func TestStartFailsFastWhileAGPUIsLost(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatal(err)
	}
	startsBefore := ex.startCount()

	lost := []string{"0000:01:00.0"}
	m.SetGPULost(func() []string { return lost })
	_, err := m.Ensure(context.Background(), "inkling", "client:b")
	if !errors.Is(err, ErrGPULost) || !strings.Contains(err.Error(), "gpu-lost: 0000:01:00.0") {
		t.Fatalf("Ensure = %v, want gpu-lost naming the card", err)
	}
	if st := m.statusOf(coderName); st.State != Ready || ex.stopCount() != 0 || ex.startCount() != startsBefore {
		t.Fatalf("coder-3d = %s, %d stops, %d starts: the refusal must leave the Host alone", st.State, ex.stopCount(),
			ex.startCount()-startsBefore)
	}
	// The Deployment that is already Ready still answers: its engine runs.
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatalf("Ensure of the Ready Deployment: %v", err)
	}

	lost = nil
	if _, err := m.Ensure(context.Background(), "inkling", "client:b"); err != nil {
		t.Fatalf("Ensure after the card came back: %v", err)
	}
}

// A start on a Host whose nvidia-smi cannot start NVML fails at once with gpu-unusable, the sentence naming both
// versions and the fix, before the running Deployment is stopped or an engine is launched, and records a failed event.
func TestStartFailsFastWhileNoGPUIsUsable(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatal(err)
	}
	startsBefore := ex.startCount()

	why := "the driver and its libraries are two versions (kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"
	m.SetGPUUnusable(func() string { return why })
	_, err := m.Ensure(context.Background(), "inkling", "client:b")
	if !errors.Is(err, ErrGPUUnusable) || !strings.Contains(err.Error(), "gpu-unusable: "+why) {
		t.Fatalf("Ensure = %v, want gpu-unusable with %q", err, why)
	}
	if h, ok := HintOf(err); !ok || h.Kind != HintGPUUnusable || h.Reason != why || h.Force {
		t.Fatalf("HintOf = %+v, %v; want gpu-unusable with the reason, not forced", h, ok)
	}
	if _, err := m.Force(context.Background(), "inkling", "client:b"); !errors.Is(err, ErrGPUUnusable) {
		t.Fatalf("Force = %v: a forced start does not get past an unusable card", err)
	}
	if st := m.statusOf(coderName); st.State != Ready || ex.stopCount() != 0 || ex.startCount() != startsBefore {
		t.Fatalf("coder-3d = %s, %d stops, %d starts: the refusal must leave the Host alone", st.State, ex.stopCount(),
			ex.startCount()-startsBefore)
	}
	if n := countEvents(t, dbPath, "failed", "gpu-unusable"); n != 2 {
		t.Fatalf("failed events with cause gpu-unusable = %d, want 2", n)
	}

	why = ""
	if _, err := m.Ensure(context.Background(), "inkling", "client:b"); err != nil {
		t.Fatalf("Ensure after nvidia-smi works again: %v", err)
	}
}

// A start that waited for the card past card_wait, with no other Deployment, claim or hold ahead of it, says so in its
// Status; one with a Deployment ahead of it, or one that has not waited long enough, does not.
func TestStartWaitingForTheCardSaysSoPastCardWait(t *testing.T) {
	ex := newFakeExec()
	ex.startGate = make(chan struct{})
	ex.startEntered = make(chan struct{}, 1)
	eng := newEngine(t, inklingName, 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.timing.cardWait = time.Hour

	done := make(chan error, 1)
	go func() {
		_, err := m.Ensure(context.Background(), "inkling", "cli")
		done <- err
	}()
	<-ex.startEntered
	if st := listed(m, inklingName); st.State != Starting || st.Detail != "" {
		t.Fatalf("status before card_wait = %s %q, want starting with no detail", st.State, st.Detail)
	}
	m.timing.cardWait = time.Millisecond
	time.Sleep(5 * time.Millisecond)
	st := listed(m, inklingName)
	if st.State != Starting || !strings.Contains(st.Detail, "waiting for the card for ") ||
		!strings.Contains(st.Detail, "no other Deployment, claim or hold ahead of it") {
		t.Fatalf("status past card_wait = %s %q, want the wait said", st.State, st.Detail)
	}
	// With a claim ahead of it the start is not stalled: the claim is why it waits.
	m.mu.Lock()
	m.claims = []string{"game"}
	m.mu.Unlock()
	if st := listed(m, inklingName); st.Detail != "" {
		t.Fatalf("detail with a claim ahead = %q, want none", st.Detail)
	}
	m.mu.Lock()
	m.claims = nil
	m.mu.Unlock()
	close(ex.startGate)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if st := listed(m, inklingName); st.Detail != "" {
		t.Fatalf("detail once granted = %q, want none", st.Detail)
	}
}

// oomAtFirstDecode brings coder-3d Ready, then has its engine die with CUDA out-of-memory, as at a first decode.
func oomAtFirstDecode(t *testing.T, m *Manager, ex *fakeExec) {
	t.Helper()
	name := "inkling-2-mini-3d-coder.llama.cpp.64k"
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.logDir, name+".log"), []byte("serving\nCUDA error: out of memory\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ex.proc(name).exit(exitErr(1))
	waitFor(t, "failed with oom", func() bool { st := m.statusOf(coderName); return st.State == Failed && st.Cause == "oom" })
}

// An engine that ran out of memory after it was Ready is not started again by the next request: the request fails at
// once with the cause, the Deployment keeps showing it, and the card having room again clears the mark.
func TestOOMAtFirstDecodeIsNotRestartedUntilTheCardHasRoom(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	held := uint64(20 << 30)
	m.otherHolds = func() (uint64, bool) { return held, true }
	oomAtFirstDecode(t, m, ex)
	starts := ex.startCount()

	for range 3 { // the report's eight restarts in a row
		_, err := m.Ensure(context.Background(), "coder-3d", "client:a")
		if !errors.Is(err, ErrNoRoom) || !strings.Contains(err.Error(), "oom: its engine ran out of GPU memory") {
			t.Fatalf("Ensure = %v, want a refusal naming the oom", err)
		}
	}
	if ex.startCount() != starts {
		t.Fatalf("%d engines started while the card had no room", ex.startCount()-starts)
	}
	if st := m.statusOf(coderName); st.State != Failed || st.Cause != "oom" {
		t.Fatalf("status = %s (%s), want the failed oom kept for ps", st.State, st.Cause)
	}

	held = 19<<30 + 800<<20 // within the margin: still no room
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); !errors.Is(err, ErrNoRoom) {
		t.Fatalf("Ensure with a wobble of the reading = %v, want still refused", err)
	}
	held = 10 << 30 // other processes let go of memory
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatalf("Ensure once the card has room: %v", err)
	}
	if ex.startCount() != starts+1 {
		t.Fatalf("starts = %d, want one more", ex.startCount())
	}
}

// Without a sample nothing says the card has room: only vesta down or a forced start gets past the mark.
func TestOOMMarkClearsOnDownAndForce(t *testing.T) {
	for _, way := range []string{"down", "force"} {
		t.Run(way, func(t *testing.T) {
			ex := newFakeExec()
			eng := newEngine(t, "x", 0)
			m, _ := newTestManager(t, ex, eng.URL)
			m.otherHolds = func() (uint64, bool) { return 0, false }
			oomAtFirstDecode(t, m, ex)
			if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); !errors.Is(err, ErrNoRoom) {
				t.Fatalf("Ensure = %v, want refused", err)
			}
			if way == "down" {
				if _, err := m.Down(context.Background(), "coder-3d"); err != nil {
					t.Fatal(err)
				}
				_, err := m.Ensure(context.Background(), "coder-3d", "cli")
				if err != nil {
					t.Fatalf("Ensure after down: %v", err)
				}
				return
			}
			if _, err := m.Force(context.Background(), "coder-3d", "cli"); err != nil {
				t.Fatalf("Force: %v", err)
			}
		})
	}
}
