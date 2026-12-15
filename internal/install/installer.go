// Package install installs a recipe's launch on this Host (spec 2026-12-03-llos-install-nix): its weights fetched
// into the store, its native engine built from the Cookbook's Nix flake and prepared or its container image pulled,
// and its mark written last. What it installs, and whether there is room for it, is the Host's Fit.
package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/install/mark"
	"github.com/vestahq/vesta/internal/weights"
)

// Phase is where an install is.
type Phase string

const (
	PhaseNone      Phase = "none"      // never installed, and no install in this daemon
	PhaseFetching  Phase = "fetching"  // weights into the store
	PhasePulling   Phase = "pulling"   // docker pull of the container image
	PhaseBuilding  Phase = "building"  // nix build, an archive downloaded and unpacked, or a Python environment built
	PhasePreparing Phase = "preparing" // the launch's nix.prepare
	PhaseDone      Phase = "done"
	PhaseFailed    Phase = "failed"
)

// Status is one launch's install as the daemon sees it.
type Status struct {
	Recipe  string    `json:"recipe"` // the recipe it was asked for
	Launch  string    `json:"launch"`
	Out     string    `json:"out,omitempty"` // the store path a Nix launch pins
	Phase   Phase     `json:"phase"`
	Error   string    `json:"error,omitempty"`
	Already bool      `json:"already,omitempty"` // installed before this request
	Started time.Time `json:"started,omitzero"`
}

// Running reports whether the install is still fetching, pulling, building or preparing.
func (s Status) Running() bool {
	return s.Phase == PhaseFetching || s.Phase == PhasePulling || s.Phase == PhaseBuilding || s.Phase == PhasePreparing
}

var (
	// ErrNothing: the recipe's launch has no Nix package, archive, Python environment or container image, and no
	// weights of the store, so there is nothing to install.
	ErrNothing = errors.New("nothing to install")
	// ErrNotInstallable: the launch's install is a pip or shell hint, which Vesta does not run.
	ErrNotInstallable = errors.New("not installable by Vesta")
	// ErrBusy: another launch is installing; a Host installs one at a time.
	ErrBusy = errors.New("another install is running")
	// ErrNoDocker: a container image is to be pulled and docker does not answer.
	ErrNoDocker = errors.New("docker does not answer on this Host")
	// ErrNotPinned: the launch pins no Nix store path, no archive, or no Python lock.
	ErrNotPinned = errors.New("the launch pins no Nix store path")
	// ErrUnknownSource: a weights source that is none of config.Source*.
	ErrUnknownSource = errors.New("unknown weights source")
	// ErrShortfall: the Host lacks the RAM or disk the launch needs.
	ErrShortfall = errors.New("this Host lacks the RAM or disk it needs")
)

// logFile is where an install writes Nix's log and the preparation's output, in the launch's run directory.
const logFile = "install.log"

// fetchSizeWait bounds the one look at the hub's tree that sizes weights before they are fetched.
const fetchSizeWait = 20 * time.Second

// stopGrace is how long a cancelled preparation has to end after SIGTERM before it is killed.
const stopGrace = 10 * time.Second

// Installer runs vesta install in the daemon: one install at a time, each on the daemon's context, so it outlives the
// request that started it.
type Installer struct {
	ctx  context.Context
	host config.Host
	cat  *cookbook.Live
	nix  Runner
	// machine is what the Host's Fit reads from this machine (fit.Real); tests give a fixed one.
	machine fit.Machine
	// fetch puts weights into the store (weights.Fetch); tests stub it.
	fetch func(context.Context, config.Host, cookbook.Weights, io.Writer) error
	// remaining is the bytes fetch would still download (weights.Remaining); tests stub it.
	remaining func(context.Context, config.Host, cookbook.Weights) (uint64, error)
	// unpack downloads and unpacks an archive launch's engine (fetchArchive); tests stub it.
	unpack Unpacker
	// docker is the docker command that pulls images; tests point it at a fake.
	docker string

	mu      sync.Mutex
	jobs    map[string]*job // by launch id: the running install and the last one of each launch
	running string          // launch id of the running install; "" when none
}

type job struct {
	status Status
	cancel context.CancelFunc
	done   chan struct{}
}

// New returns an Installer for h. ctx is the daemon's: it ends every running install.
func New(ctx context.Context, h config.Host, cat *cookbook.Live, nix Runner) *Installer {
	return &Installer{ctx: ctx, host: h, cat: cat, nix: nix, machine: fit.Real, fetch: weights.Fetch,
		remaining: weights.Remaining, docker: "docker", unpack: fetchArchive, jobs: map[string]*job{}}
}

// launchOf maps name to its recipe and its launch on this Host. It reads neither the Host's room nor its telemetry:
// Status, Cancel and Log need only the launch. A launch with nothing for vesta to install, neither a Nix package nor
// weights of the store (all adopted) and no container image, is ErrNothing.
func (i *Installer) launchOf(name string) (cookbook.Recipe, cookbook.Launch, error) {
	cat := i.cat.Current()
	r, err := cat.Resolve(name, i.host.Cards)
	if err != nil {
		return cookbook.Recipe{}, cookbook.Launch{}, err
	}
	l, err := cat.Launch(r)
	if err != nil {
		return cookbook.Recipe{}, cookbook.Launch{}, fmt.Errorf("%s: %w", r.ID, err)
	}
	if l.Nix == nil && l.Archive == nil && l.Python == nil && !pulls(l) && !slices.ContainsFunc(l.Weights, func(w cookbook.Weights) bool { return !weights.IsAdopted(i.host, w) }) {
		return cookbook.Recipe{}, cookbook.Launch{}, fmt.Errorf("%s: %w: its launch %s has no Nix package, no archive, no Python environment, no container image and no weights of the store",
			r.ID, ErrNothing, l.ID)
	}
	return r, l, nil
}

// pulls reports whether l is a container launch, whose image vesta install pulls.
func pulls(l cookbook.Launch) bool { return l.Kind != "host" && l.Image != "" }

// resolve is launchOf plus the recipe's Fit on this Host. Start is its only caller: it alone needs the room, the
// missing weights and the engine's mark.
func (i *Installer) resolve(name string) (cookbook.Recipe, fit.Verdict, error) {
	r, _, err := i.launchOf(name)
	if err != nil {
		return cookbook.Recipe{}, fit.Verdict{}, err
	}
	v, err := fit.Of(i.host, i.machine, i.cat.Current(), nil, r)
	if err != nil {
		return cookbook.Recipe{}, fit.Verdict{}, err
	}
	return r, v, nil
}

// Start installs name's launch: its weights fetched into the store, then for a container launch its pinned image
// pulled, or for a Nix launch its package built and checked against the pinned store path, its weights linked into the
// run directory, its preparation run, and its mark written last. It returns at once with the install's status. An install of this launch already running answers its
// status; one already done answers done (Already) unless force, which builds and prepares again (installed weights
// stay; a container image is pulled again). Another launch installing is ErrBusy.
func (i *Installer) Start(name string, force bool) (Status, error) {
	return i.StartFrom(name, force, "")
}

// StartFrom is Start with the weights fetched from source alone (a config.Source* name) instead of the sources
// host.json lists; "" keeps the Host's. An unknown source is ErrUnknownSource.
func (i *Installer) StartFrom(name string, force bool, source string) (Status, error) {
	if source != "" && !config.KnownSource(source) {
		return Status{}, fmt.Errorf("%w %q", ErrUnknownSource, source)
	}
	r, v, err := i.resolve(name)
	if err != nil {
		return Status{}, err
	}
	l := v.Launch
	if hint, ok := l.ManualInstall(); ok {
		return Status{}, fmt.Errorf("%s: %w: run %s", l.ID, ErrNotInstallable, hint)
	}
	var out string
	if l.Nix != nil {
		var ok bool
		if out, ok = l.NixOut(); !ok {
			return Status{}, fmt.Errorf("%s: %w (install %q): run vesta cookbook pin %s", l.ID, ErrNotPinned, l.Install, l.ID)
		}
	}
	if l.Archive != nil {
		if _, _, ok := l.ArchivePin(); !ok {
			return Status{}, fmt.Errorf("%s: %w (install %q): want archive:<url>#sha256=<hex>", l.ID, ErrNotPinned, l.Install)
		}
	}
	var env string
	if l.Python != nil {
		sha, ok := l.PythonLock()
		if !ok {
			return Status{}, fmt.Errorf("%s: %w: python needs a version 3.<minor> and a lock of `name==version --hash=sha256:<hex>` lines", l.ID, ErrNotPinned)
		}
		env = mark.EngineDir(l.ID, sha)
	}
	i.mu.Lock()
	if j := i.jobs[l.ID]; j != nil && j.status.Running() {
		st := j.status
		i.mu.Unlock()
		return st, nil
	}
	i.mu.Unlock()
	if !force && v.Installed() == nil {
		return Status{Recipe: r.ID, Launch: l.ID, Out: out, Phase: PhaseDone, Already: true}, nil
	}
	if l.Nix != nil {
		if err := i.nix.Available(i.ctx); err != nil {
			return Status{}, err
		}
	}
	if l.Python != nil {
		if fi, err := os.Stat(env); err != nil || !fi.IsDir() {
			if _, _, err := pythonTool(*l.Python); err != nil {
				return Status{}, err
			}
		}
	}
	pull := ""
	if pulls(l) && (force || v.Engine != nil) {
		pull = l.ImageRef()
		if err := DockerInfo(i.ctx, i.docker); err != nil {
			return Status{}, err
		}
	}
	missing := v.Missing
	var fetch uint64
	if v.WantsFetchSize() {
		fetch = i.fetchSize(missing)
	}
	if why := v.InstallRoom(fetch); why != "" {
		return Status{}, fmt.Errorf("install %s: %s: %w", r.Short(), why, ErrShortfall)
	}
	phase := PhaseBuilding
	switch {
	case len(missing) > 0:
		phase = PhaseFetching
	case pull != "":
		phase = PhasePulling
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	if j := i.jobs[l.ID]; j != nil && j.status.Running() {
		return j.status, nil
	}
	if i.running != "" {
		return Status{}, fmt.Errorf("%w (%s)", ErrBusy, i.running)
	}
	ctx, cancel := context.WithCancel(i.ctx)
	j := &job{status: Status{Recipe: r.ID, Launch: l.ID, Out: out, Phase: phase, Started: time.Now()},
		cancel: cancel, done: make(chan struct{})}
	i.jobs[l.ID] = j
	i.running = l.ID
	go i.run(ctx, j, l, out, missing, pull, source)
	return j.status, nil
}

// run is one install, start to mark. Its outcome lands in j.status.
func (i *Installer) run(ctx context.Context, j *job, l cookbook.Launch, out string, missing []cookbook.Weights, pull, source string) {
	defer close(j.done)
	err := i.install(ctx, j, l, out, missing, pull, source)
	i.mu.Lock()
	defer i.mu.Unlock()
	switch {
	case err == nil:
		j.status.Phase = PhaseDone
	case ctx.Err() != nil:
		j.status.Phase, j.status.Error = PhaseFailed, "cancelled"
	default:
		j.status.Phase, j.status.Error = PhaseFailed, err.Error()
	}
	i.running = ""
	j.cancel()
}

// fetchSize is the bytes the hub says weights still need, 0 when it cannot say (the fetch asks it again, and fails with
// its own error if the hub is down).
func (i *Installer) fetchSize(ws []cookbook.Weights) uint64 {
	ctx, cancel := context.WithTimeout(i.ctx, fetchSizeWait)
	defer cancel()
	var total uint64
	for _, w := range ws {
		n, err := i.remaining(ctx, i.host, w)
		if err != nil {
			return 0
		}
		total += n
	}
	return total
}

func (i *Installer) install(ctx context.Context, j *job, l cookbook.Launch, out string, missing []cookbook.Weights, pull, source string) (err error) {
	host := i.host
	if source != "" {
		host.Sources = []string{source}
	}
	dir := mark.RunDir(l.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := mark.Remove(l.ID); err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(dir, logFile))
	if err != nil {
		return err
	}
	defer log.Close()
	defer func() {
		switch {
		case err == nil:
			fmt.Fprintf(log, "vesta install: %s installed\n", l.ID)
		case ctx.Err() != nil:
			fmt.Fprintln(log, "vesta install: cancelled")
		default:
			fmt.Fprintf(log, "vesta install: failed: %v\n", err)
		}
	}()

	for _, w := range missing {
		fmt.Fprintf(log, "vesta install: fetching %s@%s %q\n", w.Repo, w.Revision, []string(w.Files))
		if err := i.fetch(ctx, host, w, log); err != nil {
			return err
		}
	}
	if l.Archive != nil {
		return i.installArchive(ctx, j, l, host, dir, log)
	}
	if l.Python != nil {
		return i.installPython(ctx, j, l, host, dir, log)
	}
	if l.Nix == nil {
		if pull == "" {
			return nil
		}
		i.setPhase(j, PhasePulling)
		fmt.Fprintf(log, "vesta install: pulling %s\n", pull)
		if err := runCmd(ctx, dir, "docker pull", []string{i.docker, "pull", pull}, log); err != nil {
			return err
		}
		return mark.Write(l.ID, mark.Mark{Image: pull, At: time.Now()})
	}
	i.setPhase(j, PhaseBuilding)
	fmt.Fprintf(log, "vesta install: building %s#%s\n", Flake(i.host.Cookbook), l.Nix.Package)
	built, err := i.nix.Build(ctx, Flake(i.host.Cookbook), l.Nix.Package, mark.OutLink(l.ID), log)
	if err != nil {
		return err
	}
	if built != out {
		_ = os.Remove(mark.OutLink(l.ID))
		return fmt.Errorf("the package changed: built %s, the launch pins %s: run vesta cookbook pin %s", built, out, l.ID)
	}
	if err := weights.Link(i.host, l, dir); err != nil {
		return err
	}
	prepare := l.Nix.Prepare
	if len(prepare) > 0 {
		i.setPhase(j, PhasePreparing)
		argv := make([]string, len(prepare))
		for k, a := range prepare {
			argv[k] = strings.ReplaceAll(a, "${nix}", out)
		}
		fmt.Fprintf(log, "vesta install: preparing in %s: %s\n", dir, strings.Join(argv, " "))
		if err := runCmd(ctx, dir, "prepare "+argv[0], argv, log); err != nil {
			return err
		}
	}
	return mark.Write(l.ID, mark.Mark{Out: out, Prepare: prepare, At: time.Now()})
}

// installArchive unpacks an archive launch's engine, links its weights and runs its preparation, then writes the
// mark. An engine directory already there for this sha256 is kept: it was verified when it was unpacked, and a
// running Deployment may be using it.
func (i *Installer) installArchive(ctx context.Context, j *job, l cookbook.Launch, host config.Host, dir string, log io.Writer) error {
	url, sha, _ := l.ArchivePin()
	engine := mark.EngineDir(l.ID, sha)
	if fi, err := os.Stat(engine); err == nil && fi.IsDir() {
		fmt.Fprintf(log, "vesta install: %s is already unpacked\n", engine)
	} else {
		i.setPhase(j, PhaseBuilding)
		if err := i.unpack(ctx, url, sha, engine, log); err != nil {
			return err
		}
	}
	if err := weights.Link(host, l, dir); err != nil {
		return err
	}
	if err := i.prepare(ctx, j, dir, l.Archive.Prepare, engine, log); err != nil {
		return err
	}
	return mark.Write(l.ID, mark.Mark{Archive: sha, Prepare: l.Archive.Prepare, At: time.Now()})
}

// installPython builds a Python launch's environment from its lock, links its weights and runs its preparation, then
// writes the mark. An environment already there for this lock is kept, as an unpacked archive is.
func (i *Installer) installPython(ctx context.Context, j *job, l cookbook.Launch, host config.Host, dir string, log io.Writer) error {
	sha, _ := l.PythonLock()
	env := mark.EngineDir(l.ID, sha)
	if fi, err := os.Stat(env); err == nil && fi.IsDir() {
		fmt.Fprintf(log, "vesta install: %s is already built\n", env)
	} else {
		i.setPhase(j, PhaseBuilding)
		if err := buildEnv(ctx, *l.Python, env, log); err != nil {
			return err
		}
	}
	if err := weights.Link(host, l, dir); err != nil {
		return err
	}
	if err := i.prepare(ctx, j, dir, l.Python.Prepare, env, log); err != nil {
		return err
	}
	return mark.Write(l.ID, mark.Mark{Python: sha, Prepare: l.Python.Prepare, At: time.Now()})
}

// prepare runs a launch's preparation in dir, with "${engine}" in it replaced by engine.
func (i *Installer) prepare(ctx context.Context, j *job, dir string, prepare []string, engine string, log io.Writer) error {
	if len(prepare) == 0 {
		return nil
	}
	i.setPhase(j, PhasePreparing)
	argv := make([]string, len(prepare))
	for k, a := range prepare {
		argv[k] = strings.ReplaceAll(a, "${engine}", engine)
	}
	fmt.Fprintf(log, "vesta install: preparing in %s: %s\n", dir, strings.Join(argv, " "))
	return runCmd(ctx, dir, "prepare "+argv[0], argv, log)
}

func (i *Installer) setPhase(j *job, p Phase) {
	i.mu.Lock()
	j.status.Phase = p
	i.mu.Unlock()
}

// runCmd runs argv in dir in its own process group, so cancelling it stops whatever it started too. what names the
// step in its error.
func runCmd(ctx context.Context, dir, what string, argv []string, log io.Writer) error {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log
	cmd.SysProcAttr = cmdSysProcAttr()
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = stopGrace
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return nil
}

// Status is the install of name's launch: the one running or last run in this daemon, else done when the Host's Fit
// says it is installed, else none.
func (i *Installer) Status(name string) (Status, error) {
	r, l, err := i.launchOf(name)
	if err != nil {
		return Status{}, err
	}
	i.mu.Lock()
	j := i.jobs[l.ID]
	i.mu.Unlock()
	if j != nil {
		i.mu.Lock()
		defer i.mu.Unlock()
		return j.status, nil
	}
	// No job of this daemon's: ask the Host's Fit whether the launch is installed.
	v, err := fit.Of(i.host, i.machine, i.cat.Current(), nil, r)
	if err != nil {
		return Status{}, err
	}
	out, _ := l.NixOut()
	st := Status{Recipe: r.ID, Launch: l.ID, Out: out, Phase: PhaseNone}
	if v.Installed() == nil {
		st.Phase, st.Already = PhaseDone, true
	}
	return st, nil
}

// Cancel stops the running install of name's launch and waits for it to end; it leaves no mark.
func (i *Installer) Cancel(name string) (Status, error) {
	_, l, err := i.launchOf(name)
	if err != nil {
		return Status{}, err
	}
	i.mu.Lock()
	j := i.jobs[l.ID]
	i.mu.Unlock()
	if j == nil || !i.statusOf(j).Running() {
		return i.Status(name)
	}
	j.cancel()
	<-j.done
	return i.statusOf(j), nil
}

func (i *Installer) statusOf(j *job) Status {
	i.mu.Lock()
	defer i.mu.Unlock()
	return j.status
}

// Log returns the install log of name's launch from byte offset, and the offset after it.
func (i *Installer) Log(name string, offset int64) (string, int64, error) {
	_, l, err := i.launchOf(name)
	if err != nil {
		return "", 0, err
	}
	f, err := os.Open(filepath.Join(mark.RunDir(l.ID), logFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if offset < 0 || offset > fi.Size() {
		offset = 0 // the log was started again
	}
	b, err := io.ReadAll(io.NewSectionReader(f, offset, fi.Size()-offset))
	if err != nil {
		return "", 0, err
	}
	return string(b), offset + int64(len(b)), nil
}
