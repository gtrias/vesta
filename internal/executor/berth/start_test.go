package berth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

// fakeWrapper writes an executable shell script that stands in for `berth`; body is its shell body.
func fakeWrapper(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "berth")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// berthdGranting is a fake berthd whose status shows name's lease active: the grant Start polls for. Any other op is
// answered by other, or with an empty reply when other is nil.
func berthdGranting(t *testing.T, name string, other func(req msg) msg) string {
	t.Helper()
	return fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		reply := msg{Op: req.Op}
		switch {
		case req.Op == opStatus:
			reply.Status = &status{Leases: []lease{{ID: "lease-7", Engine: name, State: leaseActive}}}
		case other != nil:
			reply = other(req)
		}
		_ = json.NewEncoder(c).Encode(reply)
	})
}

func TestStartReturnsOnGrant(t *testing.T) {
	bin := fakeWrapper(t, `exec sleep 30`)
	e := New(config.BerthConfig{Bin: bin, Socket: berthdGranting(t, "basalt", nil)})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	p, err := e.Start(ctx, executor.Spec{Name: "basalt", Argv: []string{"engine"}})
	if err != nil {
		t.Fatal(err)
	}
	// The wrapper execs sleep, so its pid is the sleep: kill it when the test ends.
	t.Cleanup(func() { _ = syscall.Kill(p.PID(), syscall.SIGKILL) })
	if p.PID() <= 0 {
		t.Errorf("PID() = %d; want the wrapper's pid", p.PID())
	}
	if p.ID() != "lease-7" {
		t.Errorf("ID() = %q; want the granted lease lease-7", p.ID())
	}
}

// The grant is Berth's active lease, polled from status: a lease that is not there yet does not return Start.
func TestStartWaitsForLeaseToBecomeActive(t *testing.T) {
	var polls atomic.Int32
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		st := &status{}
		if polls.Add(1) > 3 {
			st.Leases = []lease{{Engine: "basalt", State: leaseActive}}
		}
		_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: st})
	})
	bin := fakeWrapper(t, `exec sleep 30`)
	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	p, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(p.PID(), syscall.SIGKILL) })
	if polls.Load() <= 3 {
		t.Errorf("Start returned after %d status polls; want it to wait for the active lease", polls.Load())
	}
}

// A "berth: granted" line on stderr is not a grant: without an active lease in status, Start keeps waiting until ctx
// ends and the wrapper is stopped.
func TestStartIgnoresGrantLineWithoutLease(t *testing.T) {
	bin := fakeWrapper(t, `echo "berth: granted L1" >&2
exec sleep 30`)
	e := New(config.BerthConfig{Bin: bin, Socket: "/nonexistent.sock"})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, err := e.Start(ctx, executor.Spec{Name: "basalt", Argv: []string{"engine"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v; want the context error", err)
	}
}

// An engine that cannot start (exit 127) ends the wrapper, and so the lease, right after the grant. Start has not
// seen the lease active by then, but the wrapper's log says it was granted: the failure is the engine's, so Start
// returns the Proc and Wait carries the exit instead of Start reporting that Berth did not grant.
func TestStartEngineDyingRightAfterTheGrantIsNotARefusal(t *testing.T) {
	bin := fakeWrapper(t, `echo "berth: granted lease-7" >&2
echo "berth: start engine: no such file" >&2
exit 127`)
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{}})
	})
	log := filepath.Join(t.TempDir(), "engine.log")
	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	p, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}, Log: log})
	if err != nil {
		t.Fatalf("Start = %v; want the Proc, with the exit left to Wait", err)
	}
	if p.ID() != "lease-7" {
		t.Errorf("ID = %q; want the lease the log says was granted", p.ID())
	}
	var coded interface{ ExitCode() int }
	if err := p.Wait(); !errors.As(err, &coded) || coded.ExitCode() != 127 {
		t.Errorf("Wait = %v; want exit 127", err)
	}
}

func TestStartRefusedIsError(t *testing.T) {
	bin := fakeWrapper(t, `echo "berth: refused: no card named gpu9" >&2
exit 75`)
	e := New(config.BerthConfig{Bin: bin, Socket: "/nonexistent.sock"})
	log := filepath.Join(t.TempDir(), "engine.log")
	_, err := e.Start(context.Background(), executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Log: log,
	})
	if err == nil || !strings.Contains(err.Error(), "berth did not grant basalt: refused: no card named gpu9") {
		t.Errorf("err = %v; want Berth's refusal reason from the log", err)
	}
}

// With no log the wrapper's output is discarded, so there is no reason to quote: the error points to Berth's journal.
func TestStartRefusedWithoutLogPointsToJournal(t *testing.T) {
	bin := fakeWrapper(t, `exit 75`)
	e := New(config.BerthConfig{Bin: bin, Socket: "/nonexistent.sock"})
	_, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}})
	if err == nil || !strings.Contains(err.Error(), "see berth journal") {
		t.Errorf("err = %v; want a pointer to the berth journal", err)
	}
}

// A binary that is not there is the first thing a new Host gets wrong: the error names the binary and the fix instead
// of Go's bare exec message.
func TestStartMissingBinaryNamesTheFix(t *testing.T) {
	e := New(config.BerthConfig{Bin: filepath.Join(t.TempDir(), "no-berth"), Socket: "/nonexistent.sock"})
	_, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}})
	if err == nil || !strings.Contains(err.Error(), "no-berth") || !strings.Contains(err.Error(), "berth.bin") ||
		!strings.Contains(err.Error(), "vesta berth install") {
		t.Errorf("err = %v; want the binary and berth.bin / vesta berth install", err)
	}
}

// The wrapper must refuse to start an engine that is not leased: --fail-closed makes Berth exit 75 with this line.
func TestStartUnreachableBerthdIsError(t *testing.T) {
	args := filepath.Join(t.TempDir(), "args")
	bin := fakeWrapper(t, `echo "$*" > "$ARGS"
echo "berth: berthd unreachable (dial unix /nonexistent.sock: no such file); not starting basalt" >&2
exit 75`)
	e := New(config.BerthConfig{Bin: bin, Socket: "/nonexistent.sock"})
	_, err := e.Start(context.Background(), executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Env: []string{"ARGS=" + args},
		Log: filepath.Join(t.TempDir(), "engine.log"),
	})
	if err == nil || !strings.Contains(err.Error(), "berthd unreachable") {
		t.Errorf("err = %v; want Berth's unreachable reason", err)
	}
	argv, rerr := os.ReadFile(args)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if !strings.Contains(string(argv), "--fail-closed") {
		t.Errorf("argv = %q; want --fail-closed", argv)
	}
}

// A cancelled Start asks the wrapper to stop (SIGTERM, which Berth forwards to the engine) and reports the wait.
func TestStartCancelTerminatesWrapper(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "term")
	bin := fakeWrapper(t, `trap 'echo term > "$MARK"; exit 0' TERM
echo "berth: waiting: queued behind basalt" >&2
while :; do sleep 0.05; done`)
	e := New(config.BerthConfig{Bin: bin, Socket: "/nonexistent.sock"})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := e.Start(ctx, executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Env: []string{"MARK=" + mark},
		Log: filepath.Join(t.TempDir(), "engine.log"),
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v; want the context error", err)
	}
	if err == nil || !strings.Contains(err.Error(), "waiting for the card") || !strings.Contains(err.Error(), "queued behind basalt") {
		t.Errorf("err = %v; want the wait and Berth's last reason", err)
	}
	if _, serr := os.Stat(mark); serr != nil {
		t.Errorf("wrapper got no TERM: %v", serr)
	}
}

// A wrapper that ignores TERM is killed once stopGrace has passed.
func TestStartCancelKillsWrapperAfterGrace(t *testing.T) {
	old := stopGrace
	stopGrace = 100 * time.Millisecond
	t.Cleanup(func() { stopGrace = old })
	bin := fakeWrapper(t, `trap '' TERM
while :; do sleep 0.05; done`)
	e := New(config.BerthConfig{Bin: bin, Socket: "/nonexistent.sock"})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := e.Start(ctx, executor.Spec{Name: "basalt", Argv: []string{"engine"}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v; want the context error", err)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Errorf("Start took %v; want the wrapper killed after the grace", el)
	}
}

func TestStartLogsEngineOutput(t *testing.T) {
	log := filepath.Join(t.TempDir(), "logs", "engine.log")
	bin := fakeWrapper(t, `echo "engine says hi"
echo "engine complains" >&2`)
	e := New(config.BerthConfig{Bin: bin, Socket: berthdGranting(t, "basalt", nil)})
	p, err := e.Start(context.Background(), executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Log: log,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "engine says hi") || !strings.Contains(string(got), "engine complains") {
		t.Errorf("log = %q; want the wrapper's stdout and stderr", got)
	}
}

// Refusal reasons come only from what this Start appended to the log, not from earlier runs.
func TestBerthLinesReadsOnlyOutputAfterOffset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine.log")
	old := "berth: refused: old\n"
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(old+"berth: refused: new\nengine says hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := berthLines(path, int64(len(old)))
	if strings.Join(got, "|") != "refused: new" {
		t.Errorf("berthLines = %q; want only the line after the offset, prefix stripped", got)
	}
}

// The wrapper's output is a file, never a pipe, so vesta dying cannot break a write the wrapper makes. The wrapper's
// process attributes are wrapperSysProcAttr's (Pdeathsig SIGTERM on Linux, so Berth can release
// the lease when vesta dies).
func TestWrapperCmdWritesToFileAndSignalsOnVestaDeath(t *testing.T) {
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	e := New(config.BerthConfig{Bin: "/usr/bin/berth", Socket: "/s.sock"})
	cmd := e.wrapperCmd(executor.Spec{
		Name: "basalt", Argv: []string{"engine"}, Dir: "/tmp", Env: []string{"X=1"},
	}, out)
	if cmd.Stdout != out || cmd.Stderr != out {
		t.Errorf("Stdout, Stderr = %v, %v; want the output file for both", cmd.Stdout, cmd.Stderr)
	}
	if want := wrapperSysProcAttr(); !reflect.DeepEqual(cmd.SysProcAttr, want) {
		t.Errorf("SysProcAttr = %+v; want %+v", cmd.SysProcAttr, want)
	}
	if cmd.Dir != "/tmp" {
		t.Errorf("Dir = %q; want the spec's directory", cmd.Dir)
	}
}

// A start that declares its need is held to it by Berth (--needs-mib), which is what lets a Group's members share a
// card; one that declares none asks for the whole card, as before.
func TestWrapperCmdPassesTheNeedToBerth(t *testing.T) {
	out, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	e := New(config.BerthConfig{Bin: "/usr/bin/berth", Socket: "/s.sock"})
	with := e.wrapperCmd(executor.Spec{Name: "a", Argv: []string{"engine"}, NeedMiB: 12288}, out).Args
	i := slices.Index(with, "--needs-mib")
	if i < 0 || with[i+1] != "12288" || slices.Index(with, "--") < i {
		t.Fatalf("argv = %v, want --needs-mib 12288 before --", with)
	}
	if slices.Contains(e.wrapperCmd(executor.Spec{Name: "a", Argv: []string{"engine"}}, out).Args, "--needs-mib") {
		t.Fatal("a start with no need passed --needs-mib")
	}
}
