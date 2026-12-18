package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/executor/berth"
	"github.com/vestahq/vesta/internal/executor/local"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/install"
	"github.com/vestahq/vesta/internal/pairing"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/prove"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/wire"
)

func init() {
	commands["serve"] = command{usage: "serve", run: runServe}
}

const (
	sampleEvery  = time.Second     // telemetry sample period
	drainTimeout = 2 * time.Minute // time allowed for requests and Deployments to stop on exit
	readHeaderTO = 10 * time.Second
	idleTO       = 120 * time.Second
)

// serveOpts is everything serve wires together. Tests fill it with fakes.
type serveOpts struct {
	Host    config.Host
	Catalog *cookbook.Live
	Exec    executor.Executor
	Store   *telemetry.Store
	Keys    *clients.Keys
	Fleet   *fleet.Fleet
	Sock    string
	// HoldFile records `vesta free` so the hold outlasts a restart; "" keeps it in memory only.
	HoldFile string
	// KeepFile records `vesta keep` so a Keep outlasts a restart; "" keeps it in memory only.
	KeepFile string
	Out      io.Writer
	Listen   listenFunc // binds the deferred addresses; net.Listen in production

	Harnesses  *clients.Syncer // writes the Harness configs; nil means serve never syncs them by itself
	WatchEvery time.Duration   // how often to look for a new Cookbook commit; 0 means never
	// CatalogHeads are the Cookbook and Registry HEADs read before Catalog was loaded, so the watcher reloads a commit
	// that landed since; nil makes the watcher read them when it starts.
	CatalogHeads []string
	// Good records the commits of every good Catalog, for the next start; nil records none.
	Good *lastGood
}

func runServe(args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: vesta serve: %w", errUsage)
	}
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		return err
	}
	state := config.StateDir()
	if err := os.MkdirAll(state, 0o700); err != nil {
		return err
	}
	release, err := lockServer(filepath.Join(state, "serve.lock"))
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	st, err := telemetry.Open(filepath.Join(state, "telemetry.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	keys, err := clients.OpenKeys(config.ConfigDir())
	if err != nil {
		return err
	}
	fl, err := fleet.Open(config.ConfigDir(), h.Name)
	if err != nil {
		return err
	}
	homes, err := clients.ResolveHomes()
	if err != nil {
		return err
	}
	// A Catalog that is refused does not stop serve: the endpoint, the socket and the UI come up on the last good
	// Catalog or an empty one and say why, and the watcher loads the next commit.
	good := &lastGood{file: filepath.Join(state, "catalog-good.json")}
	cat, heads, refusal := startCatalog(h, good)
	live := cookbook.NewLive(cat)
	if refusal != nil {
		live.Refuse(*refusal)
	}
	lns, deferred, err := listenAll(h.Listen, net.Listen)
	if err != nil {
		return err
	}
	exe, err := newExecutor(h, state)
	if err != nil {
		return err
	}
	ctx, stop := notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The lock is taken and the listeners are open, so clients meet a running vesta (not a refused connection) while
	// preflight, which takes up to 30 s with a slow nix daemon, only reports. It ends with serve, and serve returns
	// after it.
	pctx, pcancel := context.WithCancel(ctx)
	preflighted := make(chan struct{})
	go func() {
		defer close(preflighted)
		logPreflight(preflight.Run(pctx, h, cat, preflight.Real()))
	}()
	defer func() {
		pcancel()
		<-preflighted
	}()
	return serve(ctx, serveOpts{
		Host:     h,
		Catalog:  live,
		Exec:     exe,
		Store:    st,
		Keys:     keys,
		Fleet:    fl,
		Sock:     filepath.Join(state, "control.sock"),
		HoldFile: filepath.Join(state, "held"),
		KeepFile: filepath.Join(state, "keeps.json"),
		Out:      out,
		Listen:   net.Listen,
		Harnesses: &clients.Syncer{
			Host:      h,
			Catalog:   live,
			Peers:     fl.Peers,
			Keys:      keys,
			Homes:     homes,
			ConfigDir: config.ConfigDir(),
		},
		WatchEvery:   catalogEvery,
		CatalogHeads: heads,
		Good:         good,
	}, lns, deferred)
}

// notifyContext is signal.NotifyContext for serve: once the first signal has ended the context it stops catching the
// signals, so a second SIGTERM or Ctrl-C has its default action and kills a drain that takes minutes. The returned
// stop func releases the signals when serve ends by itself.
func notifyContext(parent context.Context, sigs ...os.Signal) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, sigs...)
	stopAfterDone(ctx, stop)
	return ctx, stop
}

// stopAfterDone calls stop once ctx is done.
func stopAfterDone(ctx context.Context, stop context.CancelFunc) {
	go func() {
		<-ctx.Done()
		stop()
	}()
}

// lockServer takes an exclusive, non-blocking flock on path. The returned function releases it.
// A second holder gets "another vesta serve is running" at once.
func lockServer(path string) (func() error, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errors.New("another vesta serve is running")
		}
		return nil, err
	}
	return func() error {
		uerr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return errors.Join(uerr, f.Close())
	}, nil
}

// listenFunc opens a listener on address, as net.Listen does. Tests inject their own.
type listenFunc func(network, address string) (net.Listener, error)

// listenRetry is how often serve retries an address that is not assigned to any interface yet. A var so tests can
// shorten it.
var listenRetry = 2 * time.Second

// listenAll binds every address in host.listen. An address that is not assigned to an interface yet (EADDRNOTAVAIL,
// as with a tailscale address before tailscaled is up at boot) is returned in deferred, so serve can bind it later.
// Any other failure closes the listeners already open and is returned.
func listenAll(addrs []string, listen listenFunc) ([]net.Listener, []string, error) {
	var lns []net.Listener
	var deferred []string
	for _, a := range addrs {
		ln, err := listen("tcp", a)
		switch {
		case err == nil:
			lns = append(lns, ln)
		case errors.Is(err, syscall.EADDRNOTAVAIL):
			deferred = append(deferred, a)
		default:
			for _, l := range lns {
				l.Close()
			}
			return nil, nil, fmt.Errorf("listen %s: %w", a, err)
		}
	}
	return lns, deferred, nil
}

// awaitListen retries listen on addr every listenRetry until it binds, then hands the listener to serveOn. It returns
// when ctx ends. A failure other than EADDRNOTAVAIL is sent on errc, as a startup bind error is fatal.
func awaitListen(ctx context.Context, addr string, listen listenFunc, errc chan<- error, serveOn func(net.Listener)) {
	t := time.NewTicker(listenRetry)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		ln, err := listen("tcp", addr)
		if err == nil {
			serveOn(ln)
			return
		}
		if !errors.Is(err, syscall.EADDRNOTAVAIL) {
			errc <- fmt.Errorf("listen %s: %w", addr, err)
			return
		}
	}
}

// harnessSyncer returns a func that rewrites this Host's Harness configs and logs every finding that is not ok. serve
// runs it at start, after a Catalog swap and after a Fleet change. With no Syncer it does nothing.
func harnessSyncer(s *clients.Syncer) func() {
	if s == nil {
		return func() {}
	}
	return func() {
		for _, f := range s.Sync() {
			if f.Level != clients.LevelOK {
				slog.Warn("harness sync", "harness", f.Harness, "level", f.Level, "message", f.Message)
			}
		}
	}
}

// serveGroup runs serve's long-lived goroutines. wg counts the ones shutdown waits for; errc takes the first fatal
// failure of any of them, and serve reads it to know when to stop.
type serveGroup struct {
	ctx  context.Context
	out  io.Writer
	wg   sync.WaitGroup
	errc chan error
}

// newServeGroup makes a group whose errc holds capacity failures, so a goroutine that fails never blocks.
func newServeGroup(ctx context.Context, out io.Writer, capacity int) *serveGroup {
	return &serveGroup{ctx: ctx, out: out, errc: make(chan error, capacity)}
}

// run starts f as a goroutine that wait covers.
func (g *serveGroup) run(f func()) {
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		f()
	}()
}

// wait blocks until every goroutine started by run has returned.
func (g *serveGroup) wait() { g.wg.Wait() }

// controlSocket serves the control API on sock. A failure while ctx is live is fatal.
func (g *serveGroup) controlSocket(sock string, d control.Deps) {
	g.run(func() {
		err := control.Serve(g.ctx, sock, d)
		if err != nil && g.ctx.Err() == nil {
			g.errc <- fmt.Errorf("control socket: %w", err)
		}
	})
	fmt.Fprintf(g.out, "vesta serve: control socket at %s\n", sock)
}

// serveOn serves srv on ln until shutdown. wait covers it, so shutdown waits for it to return. An endpoint that binds
// after shutdown has begun is closed unannounced.
func (g *serveGroup) serveOn(srv *http.Server, ln net.Listener) {
	if g.ctx.Err() != nil {
		ln.Close()
		return
	}
	fmt.Fprintf(g.out, "vesta serve: endpoint listening at %s\n", ln.Addr())
	g.run(func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			g.errc <- fmt.Errorf("endpoint %s: %w", ln.Addr(), err)
		}
	})
}

// awaitAddr binds addr once it can be (awaitListen) and serves srv on it.
func (g *serveGroup) awaitAddr(srv *http.Server, addr string, listen listenFunc) {
	fmt.Fprintf(g.out, "vesta serve: waiting for address %s\n", addr)
	g.run(func() {
		awaitListen(g.ctx, addr, listen, g.errc, func(ln net.Listener) { g.serveOn(srv, ln) })
	})
}

// serve runs the control plane until ctx ends or a component fails, then shuts down and stops
// every Deployment. lns are already bound; deferred addresses are bound and served once they can be.
func serve(ctx context.Context, o serveOpts, lns []net.Listener, deferred []string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopping := make(chan struct{}) // closed when shutdown begins

	syncHarnesses := harnessSyncer(o.Harnesses)

	mgr := deploy.New(o.Host, o.Catalog, o.Exec, o.Store)
	if o.HoldFile != "" {
		if err := mgr.PersistHold(ctx, o.HoldFile); err != nil {
			return err
		}
	}
	if o.KeepFile != "" {
		if err := mgr.PersistKeeps(o.KeepFile); err != nil {
			return err
		}
	}
	// wire derives this Host's room and the Models source, and wires the control API, the web UI and the endpoint on
	// one mux. The watcher's onSwap reaches the Models source through w, which Build has assigned by the time any swap
	// can happen: the watcher has not started and nothing is served yet.
	var w wire.Handlers
	// watcher reloads the Catalog on a new commit (every WatchEvery) and at once after a Draft is saved from the UI.
	watcher := newCatalogWatcher(catalogDirs(o.Host), o.CatalogHeads,
		func() (*cookbook.Catalog, error) { return loadCatalog(o.Host) }, o.Catalog, func() {
			w.Models.ReloadDownloads()
			syncHarnesses()
		})
	watcher.good = o.Good
	watcher.names = catalogNames(o.Host)
	sampler := telemetry.NewSampler(o.Store, o.Host.Name, o.Exec.Usage, func() string {
		if s, ok := mgr.Active(); ok {
			return s.Name
		}
		return ""
	})
	if runtime.GOOS == "darwin" {
		sampler.UseMetal(func() uint64 { return fit.Real.Memory(o.Host, true).Limit })
	}
	mgr.SetGPULost(sampler.Lost)
	mgr.SetGPUUnusable(sampler.Unusable)
	mgr.SetSamplePoke(sampler.Poke)
	// drafts commits to the Cookbook for the Drafts routes and for prove: one Store, so their commits take turns.
	drafts := &draft.Store{Dir: o.Host.Cookbook}
	daemon, _ := o.Exec.(executor.Daemon)
	w, err := wire.Build(wire.Adapters{
		Daemon:    daemon,
		Host:      o.Host,
		Catalog:   o.Catalog,
		Manager:   mgr,
		Store:     o.Store,
		Keys:      o.Keys,
		Fleet:     o.Fleet,
		Pairing:   pairing.New(time.Now),
		Stopping:  stopping,
		Version:   Version,
		Drafts:    drafts,
		Reload:    watcher.reload,
		Installer: install.New(ctx, o.Host, o.Catalog, install.NixRunner{}),
		Start:     (&startReader{}).Read,

		Harnesses:    o.Harnesses,
		FleetChanged: syncHarnesses,
		Sampler:      sampler,
		Foreign:      &control.Foreign{Holders: telemetry.NvidiaHolders},
		Usage: func(ctx context.Context) ([]quota.Reading, error) {
			path, err := quota.OmpDB()
			if err != nil {
				return nil, err
			}
			return quota.ReadOmp(ctx, path, o.Host.Name)
		},
		Warnings: func(ctx context.Context, cat *cookbook.Catalog, current map[string]map[string]string) []string {
			warns := roles.Warn(ctx, cat, o.Host.Cookbook, current)
			if r := o.Catalog.Refusal(); r != nil {
				warns = append([]string{"catalog: " + refusalSummary(r)}, warns...)
			}
			return warns
		},
		Auditions: &audition.Store{Dir: filepath.Join(config.DataDir(), "auditions")},
		ExamRuns:  exam.NewRunner(ctx, o.Host.Cookbook, newExamEnv(o.Host, o.Catalog)),
		Prover: &prove.Prover{Host: o.Host, Catalog: o.Catalog.Current, Manager: mgr, Store: o.Store,
			Lab:      prove.Registry{Dir: o.Host.LabDir(), Cookbook: o.Host.Cookbook},
			Cookbook: drafts, Evidence: filepath.Join(config.DataDir(), "proofs"), Now: time.Now},
		HarnessRoles: func() (map[string]map[string]string, []error) {
			homes, err := roles.ResolveHomes()
			if err != nil {
				return nil, []error{err}
			}
			return roles.Current(homes)
		},
	})
	if err != nil {
		return err
	}
	mux := w.Mux
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTO,
		IdleTimeout:       idleTO,
	}

	g := newServeGroup(ctx, o.Out, len(lns)+len(deferred)+2)
	watchDone := make(chan struct{})

	g.run(func() { sampler.Run(ctx, sampleEvery) })

	if o.WatchEvery > 0 {
		g.run(func() { watcher.run(ctx, o.WatchEvery) })
	}
	if o.Host.PullCookbook {
		g.run(func() { pullCookbook(ctx, o.Host.Cookbook, pullEvery, o.Catalog, watcher.check) })
	}

	go func() {
		defer close(watchDone)
		if err := mgr.Watch(ctx); err != nil && ctx.Err() == nil {
			g.errc <- fmt.Errorf("watch executor events: %w", err)
		}
	}()

	g.controlSocket(o.Sock, w.Control)

	for _, ln := range lns {
		g.serveOn(srv, ln)
	}
	if o.Harnesses != nil {
		g.run(syncHarnesses)
	}
	for _, addr := range deferred {
		g.awaitAddr(srv, addr, o.Listen)
	}

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-g.errc:
	}

	close(stopping)
	cancel()
	hctx, hcancel := context.WithTimeout(context.Background(), drainTimeout)
	defer hcancel()
	if err := srv.Shutdown(hctx); err != nil {
		_ = srv.Close()
	}
	g.wait()
	<-watchDone

	dctx, dcancel := context.WithTimeout(context.Background(), drainTimeout)
	defer dcancel()
	if _, err := mgr.Down(dctx, ""); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("stop deployments: %w", err))
	}
	return runErr
}

// newExecutor is the executor h names: Berth, or the local one that runs each engine behind `vesta guard` and takes
// over the engines a previous serve left running.
func newExecutor(h config.Host, state string) (executor.Executor, error) {
	if h.ExecutorKind(runtime.GOOS) != config.ExecutorLocal {
		return berth.New(h.Berth), nil
	}
	bin, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the vesta binary the guards run from: %w", err)
	}
	cfg := local.Config{Bin: bin, Dir: filepath.Join(state, "engines")}
	if runtime.GOOS == "darwin" {
		cfg.CardMiB = fit.Real.Memory(h, true).Limit >> 20
	}
	e := local.New(cfg)
	if err := e.Adopt(); err != nil {
		return nil, fmt.Errorf("adopt running engines: %w", err)
	}
	return e, nil
}
