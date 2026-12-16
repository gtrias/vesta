//go:build uidev

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// fakeExec is the executor for the dev server. Models run as real child processes. Usage, Hold and Events stand in
// for the card, the lease and Berth, which this machine does not have.
type fakeExec struct {
	claimAt  time.Duration
	claimFor time.Duration

	berthDown atomic.Bool // berthd is stopped until StartDaemon (-berth down)

	mu      sync.Mutex
	running map[string]*fakeProc
}

// fakeProc is one running engine process.
type fakeProc struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func (p *fakeProc) PID() int    { return p.cmd.Process.Pid }
func (p *fakeProc) ID() string  { return strconv.Itoa(p.cmd.Process.Pid) }
func (p *fakeProc) Wait() error { <-p.done; return p.err }

func newFakeExec(claimAt, claimFor time.Duration) *fakeExec {
	return &fakeExec{claimAt: claimAt, claimFor: claimFor, running: map[string]*fakeProc{}}
}

var (
	_ executor.Executor = (*fakeExec)(nil)
	_ executor.Daemon   = (*fakeExec)(nil)
)

func (x *fakeExec) Down(context.Context) string {
	if x.berthDown.Load() {
		return "berthd is unreachable: dial unix /run/user/1000/berth.sock: connect: no such file or directory"
	}
	return ""
}

func (x *fakeExec) StartDaemon(context.Context) error {
	x.berthDown.Store(false)
	return nil
}

func (x *fakeExec) Start(ctx context.Context, s executor.Spec) (executor.Proc, error) {
	m, _ := modelByStem(s.Name) // a fleetRecipe is no fakeModel: it starts, and holds no fake VRAM
	if m.fail {
		return nil, fmt.Errorf("%s: out of memory while loading weights", s.Name)
	}
	if s.Dir != "" {
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
	cmd.Dir = s.Dir
	cmd.Env = append(os.Environ(), s.Env...)
	if s.Log != "" {
		f, err := os.OpenFile(s.Log, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return nil, err
		}
		cmd.Stdout, cmd.Stderr = f, f
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &fakeProc{cmd: cmd, done: make(chan struct{})}
	x.running[s.Name] = p
	go func() {
		p.err = cmd.Wait()
		close(p.done)
		x.mu.Lock()
		if x.running[s.Name] == p {
			delete(x.running, s.Name)
		}
		x.mu.Unlock()
	}()
	return p, nil
}

func (x *fakeExec) Stop(ctx context.Context, name string) error {
	x.mu.Lock()
	p, ok := x.running[name]
	delete(x.running, name)
	x.mu.Unlock()
	if !ok {
		return nil // nothing runs under name: already stopped
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-p.done:
	case <-ctx.Done():
		_ = p.cmd.Process.Kill()
		<-p.done
	}
	return nil
}

// Hold stops every running engine, as a claim by another process would, and returns a no-op release.
func (x *fakeExec) Hold(ctx context.Context, reason string) (func() error, error) {
	x.mu.Lock()
	names := make([]string, 0, len(x.running))
	for name := range x.running {
		names = append(names, name)
	}
	x.mu.Unlock()
	for _, name := range names {
		if err := x.Stop(ctx, name); err != nil {
			return nil, err
		}
	}
	return func() error { return nil }, nil
}

// Usage reports the fixed card bytes each running model holds.
func (x *fakeExec) Usage(ctx context.Context) (map[string]uint64, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make(map[string]uint64, len(x.running))
	for name := range x.running {
		if m, ok := modelByStem(name); ok {
			out[name] = m.vram
		}
	}
	return out, nil
}

// Unleased is empty: every fake engine runs under the fake's own bookkeeping.
func (x *fakeExec) Unleased(context.Context) ([]string, error) { return nil, nil }

// Events emits one fake claim when -claim-at is set, then closes the channel when ctx ends.
func (x *fakeExec) Events(ctx context.Context) (<-chan executor.Event, error) {
	ch := make(chan executor.Event)
	go func() {
		defer close(ch)
		if x.claimAt <= 0 {
			<-ctx.Done()
			return
		}
		t := time.NewTimer(x.claimAt)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			return
		}
		select {
		case ch <- executor.Event{At: time.Now(), Kind: executor.EvClaimStarted, Name: "steam-game"}:
		case <-ctx.Done():
			return
		}
		t2 := time.NewTimer(x.claimFor)
		defer t2.Stop()
		select {
		case <-t2.C:
			select {
			case ch <- executor.Event{At: time.Now(), Kind: executor.EvClaimEnded, Name: "steam-game"}:
			case <-ctx.Done():
			}
		case <-ctx.Done():
		}
	}()
	return ch, nil
}

// modelByStem maps a deployment name (the recipe file stem, which launch.Render uses as Spec.Name) to its model. A
// Draft saved from the UI has its own stem that starts with the model id ("inkling-2-mini.fake.128k.short").
func modelByStem(name string) (fakeModel, bool) {
	if name == starterModel.stem {
		return starterModel, true
	}
	for _, m := range fakeModels {
		if m.stem == name || strings.HasPrefix(name, m.model+".") {
			return m, true
		}
	}
	return fakeModel{}, false
}
