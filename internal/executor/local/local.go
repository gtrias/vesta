// Package local is the executor.Executor of a Host that needs no card arbiter, a Mac with one integrated GPU (ADR 0018).
// Every engine runs behind `vesta guard`, a child of this process that outlives it, stops the engine when its parent
// dies, and gives it a process group of its own.
package local

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/guard"
)

// Config is what New needs.
type Config struct {
	// Bin is the vesta binary the guard runs from.
	Bin string
	// Dir holds a pidfile per Deployment and the file the guards re-read their parent from. It is created.
	Dir string
	// Grace is how long an engine gets after SIGTERM before its group is killed; 30 s when 0.
	Grace time.Duration
	// GPUUsed returns the GPU memory in use now. A Deployment's Usage is then the growth since its start; without it
	// Usage is the resident memory of the engine's process group.
	GPUUsed func(ctx context.Context) (uint64, error)
	// Room says whether s fits beside the Deployments running; without it only one Deployment runs at a time and a
	// start stops the one running.
	Room func(ctx context.Context, running []string, s executor.Spec) bool
	// ps lists "pid pgid rss(KiB)" rows; tests replace it.
	ps func(ctx context.Context) ([]psRow, error)
}

// Executor runs Deployments behind guards. It is safe for concurrent use.
type Executor struct {
	cfg Config

	mu      sync.Mutex
	procs   map[string]*proc
	held    int // Holds in force
	subs    map[int]chan executor.Event
	nextSub int
	pending []executor.Event // reattached events no subscriber has seen yet
	seen    bool             // a subscriber has taken pending
	// starts serializes Start and Stop so a Start that makes room cannot race another.
	starts sync.Mutex
}

// New returns an Executor; it does not touch the disk until a Deployment starts.
func New(cfg Config) *Executor {
	if cfg.Grace == 0 {
		cfg.Grace = 30 * time.Second
	}
	if cfg.ps == nil {
		cfg.ps = psRows
	}
	return &Executor{cfg: cfg, procs: map[string]*proc{}, subs: map[int]chan executor.Event{}}
}

type proc struct {
	name     string
	id       string
	guardPID int
	engine   int // the engine's pid, which leads its process group
	base     uint64
	done     chan struct{}
	err      error
	stopping bool
}

func (p *proc) PID() int   { return p.guardPID }
func (p *proc) ID() string { return p.id }
func (p *proc) Wait() error {
	<-p.done
	return p.err
}

// record is a Deployment's pidfile.
type record struct {
	Name       string `json:"name"`
	ID         string `json:"id"`
	GuardPID   int    `json:"guard_pid"`
	GuardStart string `json:"guard_start"` // what ps says the guard's start time is: tells it from a reused pid
	Engine     int    `json:"engine"`
	Base       uint64 `json:"base"`
}

func (e *Executor) recordPath(name string) string { return filepath.Join(e.cfg.Dir, name+".json") }
func (e *Executor) parentFile() string            { return filepath.Join(e.cfg.Dir, "parent") }

func (e *Executor) emit(ev executor.Event) {
	ev.At = time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.subs {
		select {
		case c <- ev:
		default:
		}
	}
}

// containerRefusal is why the local executor does not start the container launch name on the operating system goos: it
// names that system and the real reason, not the Mac's on every machine.
func containerRefusal(goos, name string) error {
	switch goos {
	case "darwin":
		return fmt.Errorf("%s is a container launch and this Host has no Berth: Docker on a Mac has no Metal, so a container cannot use the GPU", name)
	case "linux":
		return fmt.Errorf("%s is a container launch and the local executor on Linux starts host launches only: containers run through Berth, "+
			"which needs an NVIDIA card or an AMD RDNA3/RDNA4 card (vesta doctor says what this machine has)", name)
	}
	return fmt.Errorf("%s is a container launch and the local executor on %s starts host launches only", name, goos)
}

// Start runs s behind a guard and returns once the guard says the engine runs.
func (e *Executor) Start(ctx context.Context, s executor.Spec) (executor.Proc, error) {
	if s.Container != "" {
		return nil, containerRefusal(runtime.GOOS, s.Name)
	}
	e.starts.Lock()
	defer e.starts.Unlock()
	e.mu.Lock()
	held := e.held > 0
	running := slices.Sorted(maps.Keys(e.procs))
	e.mu.Unlock()
	if held {
		return nil, errors.New("this Host is held: release it (vesta free) before starting a Deployment")
	}
	for _, name := range running {
		if name == s.Name || e.cfg.Room == nil || !e.cfg.Room(ctx, running, s) {
			if err := e.stop(ctx, name); err != nil {
				return nil, err
			}
		}
	}
	if err := os.MkdirAll(e.cfg.Dir, 0o755); err != nil {
		return nil, err
	}
	if err := atomicfile.Write(e.parentFile(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return nil, err
	}
	out, err := openLog(s.Log)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	args := []string{"guard", "--parent", strconv.Itoa(os.Getpid()), "--grace", e.cfg.Grace.String(),
		"--parent-file", e.parentFile(), "--started-fd", "3", "--"}
	cmd := exec.Command(e.cfg.Bin, append(args, s.Argv...)...)
	cmd.Dir = s.Dir
	cmd.Env = append(os.Environ(), s.Env...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.ExtraFiles = []*os.File{w}
	cmd.SysProcAttr = guardAttr()
	var base uint64
	if e.cfg.GPUUsed != nil {
		base, _ = e.cfg.GPUUsed(ctx)
	}
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		return nil, fmt.Errorf("start the guard %q: %w", e.cfg.Bin, err)
	}
	_ = w.Close()
	p := &proc{name: s.Name, id: newID(), guardPID: cmd.Process.Pid, base: base, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()

	line := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(r).ReadString('\n')
		line <- l
	}()
	select {
	case l := <-line:
		pid, ok := parseStarted(l)
		if !ok {
			<-p.done
			return nil, fmt.Errorf("start %s: %s", s.Name, exitReason(p.err, s.Log))
		}
		p.engine = pid
	case <-ctx.Done():
		_ = syscall.Kill(p.guardPID, syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(e.cfg.Grace + 5*time.Second):
			_ = syscall.Kill(p.guardPID, syscall.SIGKILL)
			<-p.done
		}
		return nil, fmt.Errorf("start %s: %w", s.Name, ctx.Err())
	}
	rec := record{Name: s.Name, ID: p.id, GuardPID: p.guardPID, GuardStart: procStart(p.guardPID), Engine: p.engine, Base: base}
	if b, err := json.Marshal(rec); err == nil {
		_ = atomicfile.Write(e.recordPath(s.Name), b, 0o644)
	}
	e.mu.Lock()
	e.procs[s.Name] = p
	e.mu.Unlock()
	go e.reap(p)
	e.emit(executor.Event{Kind: executor.EvGranted, Name: s.Name, ID: p.id})
	return p, nil
}

func parseStarted(l string) (int, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(l), guard.Started+" ")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && n > 0
}

// exitReason says why a guard ended before its engine started, from its exit and the tail of the log.
func exitReason(err error, log string) string {
	msg := "the guard exited"
	if err != nil {
		msg = err.Error()
	}
	if b, rerr := os.ReadFile(log); log != "" && rerr == nil {
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		if n := len(lines); n > 0 && lines[n-1] != "" {
			msg += ": " + lines[n-1]
		}
	}
	return msg
}

// reap drops p once it has ended and says so, unless Stop already announced it.
func (e *Executor) reap(p *proc) {
	<-p.done
	// Whatever is left of the group goes with the guard.
	if p.engine > 0 {
		_ = syscall.Kill(-p.engine, syscall.SIGKILL)
	}
	e.mu.Lock()
	if e.procs[p.name] == p {
		delete(e.procs, p.name)
		_ = os.Remove(e.recordPath(p.name))
	}
	e.mu.Unlock()
	e.emit(executor.Event{Kind: executor.EvFreed, Name: p.name, ID: p.id})
}

// Stop ends the Deployment's engine: SIGTERM to its guard, which forwards it, then SIGKILL after the grace. It returns
// once the guard has gone, and nil when nothing runs under name.
func (e *Executor) Stop(ctx context.Context, name string) error {
	e.starts.Lock()
	defer e.starts.Unlock()
	return e.stop(ctx, name)
}

func (e *Executor) stop(ctx context.Context, name string) error {
	e.mu.Lock()
	p := e.procs[name]
	first := p != nil && !p.stopping
	if first {
		p.stopping = true
	}
	e.mu.Unlock()
	if p == nil {
		return nil
	}
	if !first {
		return waitGone(ctx, p, 0)
	}
	e.emit(executor.Event{Kind: executor.EvDraining, Name: name, ID: p.id})
	_ = syscall.Kill(p.guardPID, syscall.SIGTERM)
	return waitGone(ctx, p, e.cfg.Grace+5*time.Second, func() {
		_ = syscall.Kill(-p.engine, syscall.SIGKILL)
		_ = syscall.Kill(p.guardPID, syscall.SIGKILL)
	})
}

func waitGone(ctx context.Context, p *proc, limit time.Duration, kill ...func()) error {
	if p == nil {
		return nil
	}
	var expire <-chan time.Time
	if limit > 0 {
		t := time.NewTimer(limit)
		defer t.Stop()
		expire = t.C
	}
	for {
		select {
		case <-p.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-expire:
			expire = nil
			for _, k := range kill {
				k()
			}
		}
	}
}

// Hold stops every Deployment and refuses starts until the release is called.
func (e *Executor) Hold(ctx context.Context, reason string) (func() error, error) {
	e.mu.Lock()
	e.held++
	names := slices.Sorted(maps.Keys(e.procs))
	e.mu.Unlock()
	var once sync.Once
	release := func() error {
		once.Do(func() {
			e.mu.Lock()
			e.held--
			e.mu.Unlock()
		})
		return nil
	}
	for _, n := range names {
		if err := e.Stop(ctx, n); err != nil {
			_ = release()
			return nil, err
		}
	}
	return release, nil
}

// Usage is the GPU memory each Deployment holds: the growth of the GPU memory in use since it started, or without a
// GPU reading the resident memory of its engine's process group.
func (e *Executor) Usage(ctx context.Context) (map[string]uint64, error) {
	e.mu.Lock()
	ps := maps.Clone(e.procs)
	e.mu.Unlock()
	out := map[string]uint64{}
	if len(ps) == 0 {
		return out, nil
	}
	if e.cfg.GPUUsed != nil {
		now, err := e.cfg.GPUUsed(ctx)
		if err != nil {
			return nil, err
		}
		for n, p := range ps {
			out[n] = now - min(now, p.base)
		}
		return out, nil
	}
	rows, err := e.cfg.ps(ctx)
	if err != nil {
		return nil, err
	}
	for n, p := range ps {
		out[n] = 0
		for _, r := range rows {
			if r.pgid == p.engine {
				out[n] += r.rssKiB << 10
			}
		}
	}
	return out, nil
}

// Unleased is always empty: nothing here starts containers.
func (e *Executor) Unleased(context.Context) ([]string, error) { return nil, nil }

// Events streams granted, draining, freed and reattached events. The first subscriber also gets the reattached events
// of the engines Adopt took over.
func (e *Executor) Events(ctx context.Context) (<-chan executor.Event, error) {
	c := make(chan executor.Event, 256)
	e.mu.Lock()
	id := e.nextSub
	e.nextSub++
	e.subs[id] = c
	if !e.seen {
		e.seen = true
		for _, ev := range e.pending {
			c <- ev
		}
		e.pending = nil
	}
	e.mu.Unlock()
	out := make(chan executor.Event)
	go func() {
		defer close(out)
		defer func() {
			e.mu.Lock()
			delete(e.subs, id)
			e.mu.Unlock()
		}()
		for {
			select {
			case ev := <-c:
				select {
				case out <- ev:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// Adopt takes over the engines a previous `vesta serve` started: each Deployment whose pidfile names a guard that still
// runs with the recorded start time. The guard is told by SIGUSR1 to watch this process instead of the old one, which
// it must receive within its grace after the old one died. Stale pidfiles are removed.
func (e *Executor) Adopt() error {
	files, _ := filepath.Glob(filepath.Join(e.cfg.Dir, "*.json"))
	if len(files) == 0 {
		return nil
	}
	if err := atomicfile.Write(e.parentFile(), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return err
	}
	for _, f := range files {
		var r record
		b, err := os.ReadFile(f)
		if err != nil || json.Unmarshal(b, &r) != nil || r.GuardPID <= 0 ||
			syscall.Kill(r.GuardPID, 0) != nil || r.GuardStart == "" || procStart(r.GuardPID) != r.GuardStart {
			_ = os.Remove(f)
			continue
		}
		p := &proc{name: r.Name, id: r.ID, guardPID: r.GuardPID, engine: r.Engine, base: r.Base, done: make(chan struct{})}
		go func() {
			for syscall.Kill(p.guardPID, 0) == nil {
				time.Sleep(200 * time.Millisecond)
			}
			close(p.done)
		}()
		_ = syscall.Kill(r.GuardPID, syscall.SIGUSR1)
		e.mu.Lock()
		e.procs[r.Name] = p
		e.pending = append(e.pending, executor.Event{At: time.Now(), Kind: executor.EvReattached, Name: r.Name, ID: r.ID})
		e.mu.Unlock()
		go e.reap(p)
	}
	return nil
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func openLog(path string) (*os.File, error) {
	if path == "" {
		return os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

var _ io.Closer = (*os.File)(nil)
var _ executor.Executor = (*Executor)(nil)
