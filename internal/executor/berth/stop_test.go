package berth

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

func TestStopWaitsForLeaseToDisappear(t *testing.T) {
	quickPolls(t)
	var statuses atomic.Int32
	var stops atomic.Int32
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		enc := json.NewEncoder(c)
		switch req.Op {
		case opStop:
			stops.Add(1)
			_ = enc.Encode(msg{Op: opStop, Engine: req.Engine, Leases: []string{"L1"}})
		case opStatus:
			var leases []lease
			if statuses.Add(1) == 1 {
				leases = []lease{{Engine: "basalt", State: "draining"}}
			}
			_ = enc.Encode(msg{Op: opStatus, Status: &status{Leases: leases}})
		}
	})
	e := New(config.BerthConfig{Socket: sock})
	if err := e.Stop(context.Background(), "basalt"); err != nil {
		t.Fatal(err)
	}
	if stops.Load() != 1 || statuses.Load() != 2 {
		t.Errorf("stops = %d, statuses = %d; want 1 and 2", stops.Load(), statuses.Load())
	}
}

func TestUsageSumsPerDeploymentAndSkipsHoldsAndClaims(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: []lease{
			{Engine: "hold:vesta", Used: 10},
			{Engine: "basalt", Used: 5},
			{Engine: "claim:steam-game", Used: 99},
			{Engine: "basalt", Used: 2},
		}}})
	})
	usage, err := New(config.BerthConfig{Socket: sock}).Usage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(usage) != 1 || usage["basalt"] != 7 {
		t.Errorf("usage = %v; want map[basalt:7]", usage)
	}
}

// Stop waits for a wrapper it started. A wrapper that outlives stopGrace is sent SIGTERM, which ends it.
func TestStopOwnedWrapperFallsBackToTerm(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "term")
	bin := fakeWrapper(t, `trap 'echo term > "$MARK"; exit 0' TERM
	while :; do sleep 0.05; done`)
	sock := berthdGranting(t, "basalt", func(req msg) msg { return msg{Op: opStop, Engine: req.Engine} })
	prev := stopGrace
	stopGrace = 100 * time.Millisecond
	t.Cleanup(func() { stopGrace = prev })

	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	if _, err := e.Start(context.Background(), executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Env: []string{"MARK=" + mark},
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(context.Background(), "basalt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("wrapper was not sent SIGTERM: %v", err)
	}
}

// Stop during Start's grant wait: Berth refuses the stop because the lease is not attached yet. The owned wrapper is
// SIGTERMed (withdrawing the queued request) and Stop returns once it has exited.
func TestStopRefusedOwnedWrapperIsTerminated(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "term")
	bin := fakeWrapper(t, `trap 'echo term > "$MARK"; exit 0' TERM
echo "berth: waiting: queued behind basalt" >&2
while :; do sleep 0.05; done`)
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named basalt under a lease"})
	})
	prev := stopGrace
	stopGrace = 100 * time.Millisecond
	t.Cleanup(func() { stopGrace = prev })

	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	t.Cleanup(func() {
		e.mu.Lock()
		p := e.procs["basalt"]
		e.mu.Unlock()
		if p != nil {
			_ = p.cmd.Process.Kill()
		}
	})
	started := make(chan error, 1)
	go func() {
		_, err := e.Start(context.Background(), executor.Spec{
			Name: "basalt", Argv: []string{"engine"}, Env: []string{"MARK=" + mark},
		})
		started <- err
	}()
	waitRegistered(t, e, "basalt")
	if err := e.Stop(context.Background(), "basalt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("wrapper was not sent SIGTERM: %v", err)
	}
	if err := <-started; err == nil {
		t.Error("Start returned nil; want the wrapper's failure to grant")
	}
}

// Berth refuses a stop for an engine with no lease and no waiting request: it is already stopped.
func TestStopRefusedUnleasedEngineIsStopped(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStop:
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named basalt under a lease"})
		case opStatus:
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{}})
		}
	})
	if err := New(config.BerthConfig{Socket: sock}).Stop(context.Background(), "basalt"); err != nil {
		t.Errorf("Stop = %v; want nil for an engine with no lease", err)
	}
}

// Berthd unreachable: the stop op cannot reach Berth, so the owned wrapper is terminated instead of left running.
func TestStopOwnedBerthdUnreachableTerminatesWrapper(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "term")
	ready := filepath.Join(t.TempDir(), "ready")
	bin := fakeWrapper(t, `trap 'echo term > "$MARK"; exit 0' TERM
	touch "$READY"
	while :; do sleep 0.05; done`)
	prev := stopGrace
	stopGrace = 100 * time.Millisecond
	t.Cleanup(func() { stopGrace = prev })

	sock := berthdGranting(t, "basalt", nil)
	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	if _, err := e.Start(context.Background(), executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Env: []string{"MARK=" + mark, "READY=" + ready},
	}); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, ready)
	// berthd goes away after the grant, so the stop op cannot reach it.
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(context.Background(), "basalt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Errorf("wrapper was not sent SIGTERM: %v", err)
	}
}

// waitForFile waits until path exists: the fake wrapper touches it once its TERM trap is set.
func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
		time.Sleep(time.Millisecond)
	}
}

// waitRegistered waits until Start has registered the wrapper for name.
func waitRegistered(t *testing.T, e *Executor, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		e.mu.Lock()
		_, ok := e.procs[name]
		e.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("wrapper was never registered")
		}
		time.Sleep(time.Millisecond)
	}
}

// Berth refuses a stop for an engine whose lease is still listed as releasing: no engine runs under it. Stop waits
// for the lease to go and then returns nil, as the Executor contract has it for an engine that is already stopping.
func TestStopRefusedReleasingLeaseWaitsForItToGo(t *testing.T) {
	quickPolls(t)
	var statuses atomic.Int32
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStop:
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named basalt under a lease"})
		case opStatus:
			var leases []lease
			if statuses.Add(1) == 1 {
				leases = []lease{{Engine: "basalt", State: "releasing"}}
			}
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: leases}})
		}
	})
	if err := New(config.BerthConfig{Socket: sock}).Stop(context.Background(), "basalt"); err != nil {
		t.Fatalf("Stop = %v; want nil once the releasing lease is gone", err)
	}
	if n := statuses.Load(); n < 2 {
		t.Fatalf("status calls = %d; Stop returned while the lease was still listed", n)
	}
}

// Any other refusal while the lease is still there is a failure: the engine may still run.
func TestStopOtherRefusalIsError(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStop:
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "engine busy"})
		case opStatus:
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: []lease{{Engine: "basalt", State: "active"}}}})
		}
	})
	if err := New(config.BerthConfig{Socket: sock}).Stop(context.Background(), "basalt"); err == nil {
		t.Fatal("Stop = nil; want the refusal")
	}
}

// A lease Berth released but whose memory is still held (stuck) never ends by waiting: Stop says so at once, instead of
// polling until its context ends while the Manager's lock is held behind it.
func TestStopStuckLeaseIsAnErrorNotAWait(t *testing.T) {
	quickPolls(t)
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStop:
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named basalt under a lease"})
		case opStatus:
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: []lease{{ID: "L9", Engine: "basalt", State: "stuck", Used: 7}}}})
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := New(config.BerthConfig{Socket: sock}).Stop(ctx, "basalt")
	if err == nil || ctx.Err() != nil {
		t.Fatalf("Stop = %v (ctx %v); want an error before the context ended", err, ctx.Err())
	}
	for _, want := range []string{"L9", "stuck", "berth reclaim"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Stop error %q lacks %q", err, want)
		}
	}
}

// processGone reports whether pid has ended: no longer there, or a zombie waiting for its parent.
func processGone(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return true
	}
	// "pid (comm) S ...": the state is the first field after the last ")".
	s := string(b)
	return strings.HasPrefix(strings.TrimSpace(s[strings.LastIndex(s, ")")+1:]), "Z")
}

// waitGone fails the test unless pid ends within a few seconds.
func waitGone(t *testing.T, pid int, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !processGone(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Fatalf("%s (pid %d) survived Stop", what, pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// An engine that ignores SIGTERM lives in its own process group under `berth run`; killing only the wrapper would
// leave it holding the card with Stop reporting success. Berth's lease names the engine's PID: its group is killed.
func TestStopKillsATermIgnoringEngineThatHoldsTheLease(t *testing.T) {
	engine := exec.Command("sh", "-c", `trap '' TERM; while :; do sleep 0.05; done`)
	engine.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = engine.Wait() }()
	t.Cleanup(func() { _ = syscall.Kill(-engine.Process.Pid, syscall.SIGKILL) })

	bin := fakeWrapper(t, `trap '' TERM
while :; do sleep 0.05; done`)
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStatus:
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: []lease{
				{ID: "L1", Engine: "basalt", State: leaseActive, PID: engine.Process.Pid}}}})
		default: // the stop op: refused, so the wrapper is ended directly
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named basalt under a lease"})
		}
	})
	prev := stopGrace
	stopGrace = 100 * time.Millisecond
	t.Cleanup(func() { stopGrace = prev })

	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	if _, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(context.Background(), "basalt"); err != nil {
		t.Fatal(err)
	}
	waitGone(t, engine.Process.Pid, "the TERM-ignoring engine")
}

// With berthd gone there is no lease to name the engine: it is found as the wrapper's child.
func TestStopKillsATermIgnoringEngineWhenBerthdIsGone(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: the fake wrapper uses setsid, which macOS does not ship")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "engine.pid")
	bin := fakeWrapper(t, `trap '' TERM
setsid sh -c 'trap "" TERM; echo $$ > "$PIDFILE"; while :; do sleep 0.05; done' &
wait`)
	prev := stopGrace
	stopGrace = 100 * time.Millisecond
	t.Cleanup(func() { stopGrace = prev })

	sock := berthdGranting(t, "basalt", nil)
	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	if _, err := e.Start(context.Background(), executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Env: []string{"PIDFILE=" + pidFile},
	}); err != nil {
		t.Fatal(err)
	}
	waitForFile(t, pidFile)
	var pid int
	for pid == 0 {
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		time.Sleep(time.Millisecond)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	if err := os.Remove(sock); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(context.Background(), "basalt"); err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid, "the TERM-ignoring engine")
}
