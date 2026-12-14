package berth

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gtrias/vesta/internal/config"
	"github.com/gtrias/vesta/internal/executor"
)

// wrapperWait is how long a Deployment waits for the card before Berth refuses it (passed to the wrapper as --wait).
const wrapperWait = "10m"

// wrapperPriority is the Berth priority every Deployment runs under.
const wrapperPriority = "foreground"

// stopGrace is how long a wrapper gets to exit before the next step: after a cancelled Start's SIGTERM, and after
// Stop's stop op before its fallback. Berth's own drain takes up to 30s per step.
var stopGrace = 35 * time.Second

var _ executor.Executor = (*Executor)(nil)

// dockerBin is the docker CLI an Executor runs to find and remove a Deployment's containers. Tests point it at a
// fake.
var dockerBin = "docker"

// Executor drives Berth v0.6.1 through its socket and its `berth run` wrapper.
type Executor struct {
	bin    string
	sock   string
	docker string

	mu    sync.Mutex
	procs map[string]*proc // wrappers this process started, by Deployment name
}

// BinFix is what to do when the Berth binary cannot be run, for Start's error and vesta host check.
const BinFix = "set berth.bin in host.json to the berth binary (`vesta berth install` installs ~/.local/bin/berth)"

// BinPath is the berth binary a Host runs: host.json's berth.bin, else "berth" on PATH.
func BinPath(cfg config.BerthConfig) string {
	if cfg.Bin == "" {
		return "berth"
	}
	return cfg.Bin
}

// New returns the Berth executor for the Host's berth settings.
func New(cfg config.BerthConfig) *Executor {
	return &Executor{bin: BinPath(cfg), sock: SocketPath(cfg), docker: dockerBin, procs: map[string]*proc{}}
}

// grantPoll is how often Start asks Berth whether the engine's lease is active.
const grantPoll = 100 * time.Millisecond

// leaseActive is the State of a lease Berth has granted: the card is held and the engine runs under it.
const leaseActive = "active"

// berthLinesMax and berthTailMax bound the Berth reasons Start reads back from the wrapper's log.
const (
	berthLinesMax = 20
	berthTailMax  = 64 << 10
)

// Start runs the engine under `berth run`, which holds the card for the engine's lifetime. It returns once Berth
// shows the engine's lease active: the grant, not a line on the wrapper's output (a wrapper that has exited counts as
// granted when its log says it was). ctx bounds only that wait: when ctx
// ends first the wrapper is stopped. Once granted, the engine runs until Stop whatever ctx does. The wrapper's output
// is appended to s.Log, or discarded when s.Log is "". A refusal, or a wrapper that exits first, is an error that
// carries Berth's reasons from the log. --fail-closed makes Berth refuse, rather than run unprotected, when berthd is
// unreachable. The grant comes before the wrapper starts the engine, so a failed engine start shows up through
// Proc.Wait (for example exit 127), not as a Start error.
func (e *Executor) Start(ctx context.Context, s executor.Spec) (executor.Proc, error) {
	out, off, err := openOutput(s.Log)
	if err != nil {
		return nil, err
	}
	cmd := e.wrapperCmd(s, out)
	p := &proc{done: make(chan struct{}), container: s.Container}
	if err := cmd.Start(); err != nil {
		_ = out.Close()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("cannot run the berth binary %q: %w; %s", e.bin, err, BinFix)
		}
		return nil, err
	}
	e.mu.Lock()
	p.pid, p.cmd = cmd.Process.Pid, cmd
	e.procs[s.Name] = p
	e.mu.Unlock()
	go func() {
		p.err = cmd.Wait()
		_ = out.Close()
		close(p.done)
		e.forget(s.Name, p)
	}()

	poll := time.NewTicker(grantPoll)
	defer poll.Stop()
	for {
		if id, ok := e.granted(ctx, s.Name); ok {
			p.id = id
			return p, nil
		}
		select {
		case <-p.done:
			// The wrapper may have been granted and exited between polls; its lease is then the last word.
			if id, ok := e.granted(ctx, s.Name); ok {
				p.id = id
				return p, nil
			}
			// An engine that dies within one poll of the grant (a missing binary, exit 127) has already freed the lease,
			// but the wrapper logged the grant: the exit is the engine's, and Wait carries it.
			if id, ok := grantedInLog(s.Log, off); ok {
				p.id = id
				return p, nil
			}
			return nil, fmt.Errorf("berth did not grant %s: %s", s.Name, notGranted(s.Log, off))
		case <-ctx.Done():
			err := e.stopWaiting(ctx, s.Name, p, s.Log, off)
			// Berth may have granted the lease, and the wrapper started the container, between two polls.
			if rerr := e.removeContainers(context.WithoutCancel(ctx), s.Name); rerr != nil {
				err = errors.Join(err, rerr)
			}
			return nil, err
		case <-poll.C:
		}
	}
}

// openOutput opens the file the wrapper's stdout and stderr go to, and returns the log offset its output starts at.
// The log is appended to, never rotated here (deploy does that before it takes the offset it reads an exit's log
// from); with no log the output goes to os.DevNull. A file, not a pipe: vesta exiting cannot break a write the wrapper
// makes.
func openOutput(path string) (*os.File, int64, error) {
	if path == "" {
		f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			return nil, 0, fmt.Errorf("open %s: %w", os.DevNull, err)
		}
		return f, 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, 0, fmt.Errorf("create log dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, 0, fmt.Errorf("open log: %w", err)
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, fmt.Errorf("stat log: %w", err)
	}
	return f, fi.Size(), nil
}

// granted reports whether Berth shows an active lease for the engine name: the card is held and the engine runs. It
// returns that lease's ID. A status that cannot be read is not a grant.
func (e *Executor) granted(ctx context.Context, name string) (string, bool) {
	leases, err := e.status(ctx)
	if err != nil {
		return "", false
	}
	for _, l := range leases {
		if l.Engine == name && l.State == leaseActive {
			return l.ID, true
		}
	}
	return "", false
}

// berthLines returns the lines Berth wrote to the log at or after off, without their "berth: " prefix: the last
// berthLinesMax of at most the last berthTailMax bytes. A log that cannot be read has none.
func berthLines(path string, off int64) []string {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() <= off {
		return nil
	}
	start := max(off, fi.Size()-berthTailMax)
	buf := make([]byte, fi.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil {
		return nil
	}
	var lines []string
	for _, l := range strings.Split(string(buf), "\n") {
		if rest, ok := strings.CutPrefix(l, "berth: "); ok {
			lines = append(lines, rest)
		}
	}
	if len(lines) > berthLinesMax {
		lines = lines[len(lines)-berthLinesMax:]
	}
	return lines
}

// grantedInLog returns the lease the wrapper says it was granted, from its "berth: granted <lease>" line in the log at
// or after off: the grant as the wrapper saw it, which outlives a lease its engine already ended.
func grantedInLog(path string, off int64) (string, bool) {
	for _, l := range berthLines(path, off) {
		if rest, ok := strings.CutPrefix(l, "granted "); ok {
			id, _, _ := strings.Cut(rest, ",")
			if id = strings.TrimSpace(id); id != "" {
				return id, true
			}
		}
	}
	return "", false
}

// notGranted says why a wrapper ended without a grant: Berth's reasons from the log, or a pointer to Berth's journal
// when the log has none.
func notGranted(path string, off int64) string {
	lines := berthLines(path, off)
	if len(lines) == 0 {
		return "see berth journal"
	}
	return strings.Join(lines, "; ")
}

// wrapperCmd is the command that runs `berth run` for s, with its stdout and stderr going to out. Pdeathsig makes the
// kernel SIGTERM the wrapper when vesta dies, so Berth forwards the signal to the engine's group and releases the lease
// instead of leaving the engine running unleased. Go caveat: Pdeathsig fires when the OS thread that started the
// process exits, not when vesta does. vesta never LockOSThreads the goroutines that start wrappers, so that thread lives
// as long as the process.
func (e *Executor) wrapperCmd(s executor.Spec, out *os.File) *exec.Cmd {
	argv := []string{"run", "--socket", e.sock, "--as", s.Name, "--priority", wrapperPriority, "--wait", wrapperWait, "--fail-closed"}
	if s.Container != "" {
		argv = append(argv, "--container", s.Container)
	}
	argv = append(argv, "--")
	argv = append(argv, s.Argv...)
	cmd := exec.Command(e.bin, argv...)
	cmd.Dir = s.Dir
	cmd.Env = append(os.Environ(), s.Env...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	return cmd
}

// stopWaiting ends a wrapper whose Start context ended before the grant. It sends SIGTERM, which Berth forwards to
// the engine's group, and once stopGrace has passed kills the engine's group and the wrapper (killAll). It returns the
// wait's error with Berth's last reason from the log.
func (e *Executor) stopWaiting(ctx context.Context, name string, p *proc, path string, off int64) error {
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(stopGrace):
		e.killAll(name, p)
	}
	reason := ""
	if lines := berthLines(path, off); len(lines) > 0 {
		reason = " (" + lines[len(lines)-1] + ")"
	}
	return fmt.Errorf("berth run %s: waiting for the card: %w%s", name, ctx.Err(), reason)
}

// forget drops p from the running set if it is still the registered wrapper for name.
func (e *Executor) forget(name string, p *proc) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.procs[name] == p {
		delete(e.procs, name)
	}
}

// Stop drains the named engine and returns once no lease carries its name and no container is labelled with it, as
// executor.Executor requires: nil also when nothing ran. Berth runs the stop ladder inside each lease's wrapper. A
// wrapper this process started is ended by stopOwned, which also covers a lease Berth has not attached yet. For any
// other lease Stop polls status until no lease carries the name. The ladder ends the docker client, which may leave
// its container running (Berth killed the client before the container showed up, say), so removeContainers follows.
func (e *Executor) Stop(ctx context.Context, name string) error {
	if err := e.stopLease(ctx, name); err != nil {
		return err
	}
	return e.removeContainers(ctx, name)
}

// stopLease is Stop for the lease: it returns once no lease carries name.
func (e *Executor) stopLease(ctx context.Context, name string) error {
	e.mu.Lock()
	p := e.procs[name]
	e.mu.Unlock()
	if p != nil {
		return e.stopOwned(ctx, name, p)
	}
	if _, err := e.call(ctx, msg{Op: opStop, Engine: name}); err != nil {
		if !isRefused(err) {
			return err
		}
		if notRunning(err) {
			// No engine runs under the name: it is stopped already, or its lease is still releasing. It is gone once no
			// lease carries the name.
			return e.waitLeaseGone(ctx, name)
		}
		// Berth refuses a stop for a name it holds no lease for: that engine is already stopped.
		leases, serr := e.status(ctx)
		if serr != nil {
			return serr
		}
		if !leasedBy(leases, name) {
			return nil
		}
		return err
	}
	return e.waitLeaseGone(ctx, name)
}

// leaseStuck is the State of a lease Berth released whose processes still hold card memory past its release grace. It
// ends only when the memory goes, or the operator runs `berth reclaim`.
const leaseStuck = "stuck"

// waitLeaseGone polls status until no lease carries the name. A lease that is stuck (released, memory still held) does
// not end by waiting, so once every lease left under the name is stuck the wait gives up with an error that says what
// to do; a caller that holds a lock across it would otherwise block everything behind it.
func (e *Executor) waitLeaseGone(ctx context.Context, name string) error {
	for {
		leases, err := e.status(ctx)
		if err != nil {
			return err
		}
		if !leasedBy(leases, name) {
			return nil
		}
		if id, ok := onlyStuck(leases, name); ok {
			return fmt.Errorf("lease %s of %s stuck: memory still held; berth reclaim", id, name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

// onlyStuck reports whether name has leases and every one of them is stuck, with the ID of the first.
func onlyStuck(leases []lease, name string) (id string, ok bool) {
	for _, l := range leases {
		if l.Engine != name {
			continue
		}
		if l.State != leaseStuck {
			return "", false
		}
		if !ok {
			id, ok = l.ID, true
		}
	}
	return id, ok
}

// stopOwned stops a wrapper this process started. Berth refuses a stop while the lease is still waiting for the card
// or not attached yet, so the stop op is retried every stopRetry. Once Berth accepts it, stopWrapper waits for the
// drain. If Berth still refuses after stopGrace, or cannot be reached at all, the wrapper is terminated: SIGTERM
// withdraws a queued request.
func (e *Executor) stopOwned(ctx context.Context, name string, p *proc) error {
	fallback := time.After(stopGrace)
	for {
		_, err := e.call(ctx, msg{Op: opStop, Engine: name})
		if err == nil {
			return e.stopWrapper(ctx, name, p)
		}
		if !isRefused(err) {
			// berthd cannot be reached, so it cannot drain the engine: the wrapper is ended directly.
			return e.terminate(ctx, name, p)
		}
		select {
		case <-p.done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-fallback:
			return e.terminate(ctx, name, p)
		case <-time.After(stopRetry):
		}
	}
}

// stopWrapper waits for a wrapper this process started to exit after Berth accepted its stop. If it outlives
// stopGrace, a container launch is stopped with docker stop, and terminate ends it.
func (e *Executor) stopWrapper(ctx context.Context, name string, p *proc) error {
	exited, err := waitExit(ctx, p, stopGrace)
	if err != nil || exited {
		return err
	}
	if p.container != "" {
		// docker stop sends the container SIGTERM, then SIGKILL after 30s. Its error is not checked: the wrapper's exit
		// is what counts, and terminate below is the backstop.
		_ = exec.CommandContext(ctx, e.docker, "stop", "-t", "30", p.container).Run()
	}
	return e.terminate(ctx, name, p)
}

// terminate ends a wrapper Berth did not stop: SIGTERM, which Berth forwards to the engine's group or which withdraws
// a queued request, then killAll once stopGrace has passed.
func (e *Executor) terminate(ctx context.Context, name string, p *proc) error {
	// Signal fails only when the wrapper has already exited, which the wait below sees.
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	exited, err := waitExit(ctx, p, stopGrace)
	if err != nil || exited {
		return err
	}
	e.killAll(name, p)
	return nil
}

// killAll ends a wrapper and the engine under it that ignored SIGTERM. The engine runs in its own process group under
// `berth run`, so killing the wrapper alone would leave it holding the card with no one to release the lease: the
// engine's group is killed first, and the wrapper, which then releases the lease itself, gets stopGrace to exit before
// it is killed too.
func (e *Executor) killAll(name string, p *proc) {
	e.killEngine(name, p)
	if exited, _ := waitExit(context.Background(), p, stopGrace); !exited {
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

// killEngine SIGKILLs the process group of every process that holds the engine's lease or is the wrapper's child: the
// lease's PID when berthd can say, else only what the wrapper's own children show in /proc.
func (e *Executor) killEngine(name string, p *proc) {
	pids := childrenOf(p.pid)
	// The caller's context may be over (a cancelled Start); the engine must still go.
	if leases, err := e.status(context.Background()); err == nil {
		for _, l := range leases {
			if l.Engine == name && l.PID > 0 && !slices.Contains(pids, l.PID) {
				pids = append(pids, l.PID)
			}
		}
	}
	for _, pid := range pids {
		killGroup(pid)
	}
}

// childrenOf returns the PIDs of pid's children from /proc, or none where the kernel does not list them.
func childrenOf(pid int) []int {
	tasks, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/children", pid))
	var out []int
	for _, f := range tasks {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, field := range strings.Fields(string(b)) {
			if n, err := strconv.Atoi(field); err == nil {
				out = append(out, n)
			}
		}
	}
	return out
}

// killGroup SIGKILLs pid's process group when pid leads it (an engine under `berth run` does), else only pid: a pid
// that is not a group leader shares its group with someone else.
func killGroup(pid int) {
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid == pid {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		return
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

// waitExit waits up to d for the wrapper to exit and reports whether it did. ctx ends the wait with its error.
func waitExit(ctx context.Context, p *proc, d time.Duration) (bool, error) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-p.done:
		return true, nil
	case <-t.C:
		return false, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// stopPoll is how often Stop checks status while it waits for a lease it does not own to end, and retries a container
// removal docker refused.
var stopPoll = time.Second

// stopRetry is how often stopOwned retries a stop Berth refused because the lease is not attached yet.
const stopRetry = 200 * time.Millisecond

// leasedBy reports whether any lease belongs to the engine name.
func leasedBy(leases []lease, name string) bool {
	for _, l := range leases {
		if l.Engine == name {
			return true
		}
	}
	return false
}

// containers returns the containers labelled with a Deployment name (executor.ContainerLabel), as container ID to
// Deployment name; name "" lists every Deployment's. Exited and created ones are listed too: removing them is part of a
// stop. A Host without docker has none.
func (e *Executor) containers(ctx context.Context, name string) (map[string]string, error) {
	filter := "label=" + executor.ContainerLabel
	if name != "" {
		filter += "=" + name
	}
	cmd := exec.CommandContext(ctx, e.docker, "ps", "-a", "--filter", filter,
		"--format", `{{.ID}} {{.Label "`+executor.ContainerLabel+`"}}`)
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("docker ps --filter %s: %w%s", filter, err, stderrOf(err))
	}
	got := map[string]string{}
	for line := range strings.Lines(string(out)) {
		if id, dep, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			got[id] = dep
		}
	}
	return got, nil
}

// stderrOf is ": <stderr>" of a failed command run with Output, or "".
func stderrOf(err error) string {
	var x *exec.ExitError
	if errors.As(err, &x) && len(x.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(x.Stderr))
	}
	return ""
}

// removeContainers removes the containers labelled name and returns once none is left. docker refuses to remove a
// container whose --rm removal is already under way, so a refused removal is retried every stopPoll for stopGrace.
func (e *Executor) removeContainers(ctx context.Context, name string) error {
	deadline := time.Now().Add(stopGrace)
	last := ""
	for {
		ids, err := e.containers(ctx, name)
		if err != nil || len(ids) == 0 {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("remove container of %s: still there after %s: %s", name, stopGrace, last)
		}
		out, err := exec.CommandContext(ctx, e.docker, append([]string{"rm", "-f"}, slices.Sorted(maps.Keys(ids))...)...).CombinedOutput()
		if err == nil {
			continue // the next listing confirms they are gone
		}
		last = strings.TrimSpace(string(out))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(stopPoll):
		}
	}
}

// Usage returns the card bytes each Deployment's lease holds. vesta's holds and Berth's claims are not Deployments and
// are left out.
func (e *Executor) Usage(ctx context.Context) (map[string]uint64, error) {
	leases, err := e.status(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]uint64{}
	for _, l := range leases {
		if isHold(l.Engine) || isClaim(l.Engine) {
			continue
		}
		out[l.Engine] += l.Used
	}
	return out, nil
}

// Unleased returns the Deployments with a labelled container and no lease, sorted.
func (e *Executor) Unleased(ctx context.Context) ([]string, error) {
	cs, err := e.containers(ctx, "")
	if err != nil || len(cs) == 0 {
		return nil, err
	}
	leases, err := e.status(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range cs {
		if !leasedBy(leases, name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// proc is a Deployment's wrapper process. PID is the wrapper's; the engine is its child.
type proc struct {
	pid       int
	id        string        // the lease Berth granted; set before Start returns it
	cmd       *exec.Cmd     // the wrapper's command: Stop signals and kills through it
	container string        // docker container of a container launch; "" for a host launch
	done      chan struct{} // closed when the wrapper has exited
	err       error         // the wrapper's exit error, valid after done is closed
}

func (p *proc) PID() int { return p.pid }

func (p *proc) ID() string { return p.id }

func (p *proc) Wait() error {
	<-p.done
	return p.err
}
