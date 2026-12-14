package deploy

import (
	"path/filepath"
	"strings"
	"testing"
)

func testRun(t *testing.T) *run {
	t.Helper()
	return newRun("m", "card/m", "alias", "http://127.0.0.1:1", filepath.Join(t.TempDir(), "m.log"), "cli")
}

// settledNow reports whether await's waiters have been released.
func settledNow(r *run) bool {
	select {
	case <-r.settled:
		return true
	default:
		return false
	}
}

// Once vesta stops a run, neither a failure nor a drain can claim it: its outcome is Stopped with the stop's cause.
func TestRunStopWinsOverFailAndDrain(t *testing.T) {
	r := testRun(t)
	r.granted(42, "")
	if !r.beginStop("switch") {
		t.Fatal("beginStop on a Starting run = false")
	}
	if r.fail("timeout", "") {
		t.Error("fail took a run being stopped")
	}
	if _, ok := r.drain("claim:steam"); ok {
		t.Error("drain took a run being stopped")
	}
	if _, ok := r.ready("x"); ok {
		t.Error("a run being stopped became Ready")
	}
	if cause, ok := r.stopped(); !ok || cause != "switch" {
		t.Fatalf("stopped = %q, %v; want switch, true", cause, ok)
	}
	if st := r.status; st.State != Stopped || st.Cause != "switch" || st.PID != 0 || !settledNow(r) {
		t.Fatalf("status = %+v, settled %v; want stopped by switch, PID cleared, waiters released", st, settledNow(r))
	}
}

// A run that has ended never changes again.
func TestRunEndedRunStaysEnded(t *testing.T) {
	r := testRun(t)
	if !r.fail("start", "") {
		t.Fatal("fail on a Starting run = false")
	}
	before := r.status
	if r.fail("timeout", "") || r.beginStop("cli") {
		t.Error("an ended run was failed or stopped again")
	}
	if _, ok := r.drain("berth"); ok {
		t.Error("an ended run was drained")
	}
	if _, ok := r.stopped(); ok {
		t.Error("an ended run was stopped")
	}
	if _, ok := r.ready("x"); ok {
		t.Error("an ended run became Ready")
	}
	if r.status != before {
		t.Fatalf("status = %+v; want unchanged %+v", r.status, before)
	}
}

func TestRunReadyReleasesWaitersAndKeepsPID(t *testing.T) {
	r := testRun(t)
	r.granted(42, "")
	if settledNow(r) {
		t.Fatal("waiters released while Starting")
	}
	if _, ok := r.ready("served-x"); !ok {
		t.Fatal("ready on a loading run = false")
	}
	if st := r.status; st.State != Ready || st.Served != "served-x" || st.PID != 42 || !settledNow(r) {
		t.Fatalf("status = %+v; want ready serving served-x with PID 42, waiters released", st)
	}
	if !r.routable() {
		t.Error("a Ready run is not routable")
	}
}

// A drain that lands while Start waits leaves no PID behind.
func TestRunGrantAfterDrainKeepsPIDCleared(t *testing.T) {
	r := testRun(t)
	if _, ok := r.drain("claim:steam"); !ok {
		t.Fatal("drain on a Starting run = false")
	}
	r.granted(42, "")
	if r.status.PID != 0 {
		t.Fatalf("PID = %d; want 0 for a run drained before its grant", r.status.PID)
	}
}

func TestRunStopRefused(t *testing.T) {
	cases := []struct {
		name            string
		setup           func(r *run)
		running, failed bool
		state           State
		stuck, live     bool
		pid             int
	}{
		{"starting", func(r *run) { r.granted(42, ""); r.beginStop("switch") }, true, true, Failed, true, false, 42},
		{"ready", func(r *run) { r.granted(42, ""); r.ready("x"); r.beginStop("cli") }, true, false, Ready, false, true, 42},
		{"failed by timeout", func(r *run) { r.granted(42, ""); r.fail("timeout", "") }, true, false, Failed, true, false, 0},
		{"engine already exited", func(r *run) { r.granted(42, ""); r.beginStop("cli"); r.engineExited("exit:0", "") }, false, false, Starting, false, true, 42},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := testRun(t)
			c.setup(r)
			running, failed := r.stopRefused()
			if running != c.running || failed != c.failed {
				t.Fatalf("stopRefused = %v, %v; want %v, %v", running, failed, c.running, c.failed)
			}
			if r.status.State != c.state || r.isStuck() != c.stuck || r.live() != c.live || r.status.PID != c.pid {
				t.Fatalf("state %s stuck %v live %v PID %d; want %s, %v, %v, %d",
					r.status.State, r.isStuck(), r.live(), r.status.PID, c.state, c.stuck, c.live, c.pid)
			}
			if c.failed && (r.status.Cause != "stop" || !settledNow(r)) {
				t.Fatalf("status = %+v; want cause stop and waiters released", r.status)
			}
		})
	}
}

// An engine that exits is no longer stuck, and a live run whose engine exited unasked is no longer routable.
func TestRunEngineExited(t *testing.T) {
	r := testRun(t)
	r.granted(42, "")
	r.ready("x")
	if stopping := r.engineExited("exit:3", "boom"); stopping {
		t.Fatal("engineExited reports a stop nobody asked for")
	}
	if r.routable() || !r.exitedOnItsOwn() {
		t.Fatalf("routable %v, exitedOnItsOwn %v; want false, true", r.routable(), r.exitedOnItsOwn())
	}
	if why, tail, exited := r.exit(); why != "exit:3" || tail != "boom" || !exited {
		t.Fatalf("exit = %q, %q, %v", why, tail, exited)
	}
	if detail, ok := r.drain("claim:steam"); !ok || detail != "boom" {
		t.Fatalf("drain = %q, %v; want the exit's log tail", detail, ok)
	}

	s := testRun(t)
	s.granted(7, "")
	s.fail("timeout", "")
	s.stopRefused()
	s.engineExited("exit:0", "")
	if s.isStuck() {
		t.Fatal("an exited engine is still stuck")
	}
}

// Status.Detail is the one line of the log that says why: for an out-of-memory failure the line naming it, even when
// the engine printed more after it; for any other cause the last line; never longer than headlineMax.
func TestHeadline(t *testing.T) {
	tail := "loading weights\nCUDA error: out of memory\n\nAborted (core dumped)\n"
	cases := []struct {
		cause        Cause
		detail, want string
	}{
		{"oom", tail, "CUDA error: out of memory"},
		{"exit:134", tail, "Aborted (core dumped)"},
		{"start", "berth: refused", "berth: refused"},
		{"oom", "", ""},
		{"exit:1", strings.Repeat("x", 500), strings.Repeat("x", headlineMax-1) + "…"},
	}
	for _, c := range cases {
		if got := headline(c.cause, c.detail); got != c.want {
			t.Errorf("headline(%q, %.20q) = %q; want %q", c.cause, c.detail, got, c.want)
		}
	}
	r := testRun(t)
	if !r.fail("oom", tail) || r.status.Detail != "CUDA error: out of memory" {
		t.Errorf("fail left Detail %q", r.status.Detail)
	}
}
