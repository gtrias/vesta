package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/sockettest"
	"github.com/vestahq/vesta/internal/telemetry"
)

// fakeExec satisfies executor.Executor without Berth. Start is never reached: no request is made
// that would start an engine.
type fakeExec struct{}

func (fakeExec) Start(context.Context, executor.Spec) (executor.Proc, error) {
	return nil, errors.New("fakeExec: Start not expected")
}

func (fakeExec) Stop(context.Context, string) error { return nil }

func (fakeExec) Hold(context.Context, string) (func() error, error) {
	return func() error { return nil }, nil
}

func (fakeExec) Usage(context.Context) (map[string]uint64, error) { return nil, nil }
func (fakeExec) Unleased(context.Context) ([]string, error)       { return nil, nil }

// Events closes its channel when ctx ends, the way the Berth executor does.
func (fakeExec) Events(ctx context.Context) (<-chan executor.Event, error) {
	ch := make(chan executor.Event)
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch, nil
}

// syncBuf is a bytes.Buffer safe to write from the serve goroutines and read from the test.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// emptyCookbook writes the smallest cookbook layout: models.json with no models and empty
// cards, launches, drafts and recipes directories.
func emptyCookbook(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"cards", "launches", "drafts", "recipes"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"models": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLockServerRefusesSecondHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serve.lock")
	release, err := lockServer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := lockServer(path); err == nil || !strings.Contains(err.Error(), "another vesta serve is running") {
		t.Fatalf("second lock err = %v; want \"another vesta serve is running\"", err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	again, err := lockServer(path)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}

// newServeOpts returns serve options for a host with an empty cookbook and a stub executor.
func newServeOpts(t *testing.T, out io.Writer, listen listenFunc) serveOpts {
	t.Helper()
	dir := emptyCookbook(t)
	cat, err := cookbook.Load(dir, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return serveOpts{
		Host:    config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Cookbook: dir, Registry: config.Registries{{Name: "registry", Path: dir}}},
		Catalog: cookbook.NewLive(cat),
		Exec:    fakeExec{},
		Store:   st,
		Keys:    keys,
		Sock:    filepath.Join(sockettest.Dir(t), "control.sock"),
		Out:     out,
		Listen:  listen,
	}
}

func startServe(ctx context.Context, o serveOpts, lns []net.Listener, deferred []string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- serve(ctx, o, lns, deferred) }()
	return done
}

// awaitStop cancels serve and returns what it reports once it has stopped.
func awaitStop(t *testing.T, cancel context.CancelFunc, done <-chan error) error {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop within 10s of cancel")
		return nil
	}
}

// awaitUnauthorized polls addr until the endpoint answers 401, which it does without a key.
func awaitUnauthorized(t *testing.T, addr string) {
	t.Helper()
	url := "http://" + addr + "/v1/models"
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not answer 401 within 5s; last err %v", url, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func setListenRetry(t *testing.T, d time.Duration) {
	t.Helper()
	old := listenRetry
	listenRetry = d
	t.Cleanup(func() { listenRetry = old })
}

// unassigned is the error net.Listen returns for an address no interface has.
func unassigned() error {
	return &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRNOTAVAIL)}
}

// freeAddr returns a loopback address nothing is listening on.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func TestServeAnswersWithoutKeyAndStopsOnCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, newServeOpts(t, out, net.Listen), []net.Listener{ln}, nil)

	awaitUnauthorized(t, ln.Addr().String())
	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve returned %v; want nil after cancel", err)
	}
	for _, want := range []string{"control socket at", "endpoint listening at " + ln.Addr().String()} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q missing %q", out.String(), want)
		}
	}
}

func TestListenAllDefersUnassignedAddress(t *testing.T) {
	lns, deferred, err := listenAll([]string{"127.0.0.1:0", "192.0.2.1:17702"}, net.Listen)
	if err != nil {
		t.Fatalf("listenAll: %v", err)
	}
	defer func() {
		for _, ln := range lns {
			ln.Close()
		}
	}()
	if len(lns) != 1 || len(deferred) != 1 || deferred[0] != "192.0.2.1:17702" {
		t.Fatalf("listeners = %d, deferred = %v; want 1 listener and [192.0.2.1:17702]", len(lns), deferred)
	}
}

// TestListenAllFailsOnBusyAddress: a bind error other than EADDRNOTAVAIL is fatal, and the listeners opened before it
// are closed, so their ports bind again.
func TestListenAllFailsOnBusyAddress(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	var opened net.Listener
	listen := func(network, address string) (net.Listener, error) {
		ln, err := net.Listen(network, address)
		if err == nil && opened == nil {
			opened = ln
		}
		return ln, err
	}
	lns, deferred, err := listenAll([]string{"127.0.0.1:0", busy.Addr().String()}, listen)
	if err == nil || !errors.Is(err, syscall.EADDRINUSE) || !strings.Contains(err.Error(), "listen "+busy.Addr().String()) {
		t.Fatalf("listenAll err = %v; want EADDRINUSE naming %s", err, busy.Addr())
	}
	if lns != nil || deferred != nil {
		t.Fatalf("listenAll returned %v, %v with an error; want nil", lns, deferred)
	}
	re, err := net.Listen("tcp", opened.Addr().String())
	if err != nil {
		t.Fatalf("listener opened before the failure was not closed: %v", err)
	}
	re.Close()
}

func TestServeBindsDeferredAddressOnceItAppears(t *testing.T) {
	setListenRetry(t, 5*time.Millisecond)
	addr := freeAddr(t)
	var attempts atomic.Int32
	listen := func(network, address string) (net.Listener, error) {
		if attempts.Add(1) <= 2 {
			return nil, unassigned()
		}
		return net.Listen(network, address)
	}
	out := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, newServeOpts(t, out, listen), nil, []string{addr})

	awaitUnauthorized(t, addr)
	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve returned %v; want nil after cancel", err)
	}
	if n := attempts.Load(); n < 3 {
		t.Fatalf("listen attempts = %d, want at least 3 (two unassigned, then bound)", n)
	}
	for _, want := range []string{"waiting for address " + addr, "endpoint listening at " + addr} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q missing %q", out.String(), want)
		}
	}
	// serve has returned, so no retry is left to call listen again.
	before := attempts.Load()
	time.Sleep(50 * time.Millisecond)
	if after := attempts.Load(); after != before {
		t.Fatalf("listen called %d more times after serve returned", after-before)
	}
}

func TestServeRetryStopsOnCancel(t *testing.T) {
	setListenRetry(t, 5*time.Millisecond)
	addr := freeAddr(t)
	var attempts atomic.Int32
	listen := func(string, string) (net.Listener, error) {
		attempts.Add(1)
		return nil, unassigned()
	}
	out := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, newServeOpts(t, out, listen), nil, []string{addr})

	deadline := time.Now().Add(5 * time.Second)
	for attempts.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatal("deferred address was not retried")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve returned %v; want nil after cancel", err)
	}
	before := attempts.Load()
	time.Sleep(50 * time.Millisecond)
	if after := attempts.Load(); after != before {
		t.Fatalf("retry kept running after serve returned: %d more attempts", after-before)
	}
	if strings.Contains(out.String(), "endpoint listening at") {
		t.Fatalf("output %q reports an endpoint that never bound", out.String())
	}
}

// TestServeFatalOnDeferredBindError: once an address is unassigned, a later bind failure other than EADDRNOTAVAIL
// stops serve with that error.
func TestServeFatalOnDeferredBindError(t *testing.T) {
	setListenRetry(t, 5*time.Millisecond)
	addr := freeAddr(t)
	var attempts atomic.Int32
	listen := func(string, string) (net.Listener, error) {
		if attempts.Add(1) == 1 {
			return nil, unassigned()
		}
		return nil, &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, newServeOpts(t, &syncBuf{}, listen), nil, []string{addr})

	select {
	case err := <-done:
		if !errors.Is(err, syscall.EADDRINUSE) || !strings.Contains(err.Error(), addr) {
			t.Fatalf("serve err = %v; want EADDRINUSE naming %s", err, addr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop on a fatal bind error")
	}
}

// TestServeLoopbackWhileTailscaleAddressIsUnassigned runs the real bind path: 192.0.2.1 is TEST-NET-1 and never
// assigned, so the address is deferred and loopback keeps answering.
func TestServeLoopbackWhileTailscaleAddressIsUnassigned(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, newServeOpts(t, out, net.Listen), []net.Listener{ln}, []string{"192.0.2.1:17702"})

	awaitUnauthorized(t, ln.Addr().String())
	if !strings.Contains(out.String(), "waiting for address 192.0.2.1:17702") {
		t.Errorf("output %q missing the waiting line", out.String())
	}
	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve returned %v; want nil after cancel", err)
	}
}

// probeDelay is how long a probeListener holds its Accept failure after Close, so a serve that returns before
// its Serve goroutine ends is seen to do so before drained closes.
const probeDelay = 200 * time.Millisecond

// probeListener reports Close and, once Accept fails after Close, drains after probeDelay.
type probeListener struct {
	net.Listener
	closed    chan struct{}
	drained   chan struct{}
	closeOnce sync.Once
	drainOnce sync.Once
}

func (p *probeListener) Close() error {
	p.closeOnce.Do(func() { close(p.closed) })
	return p.Listener.Close()
}

func (p *probeListener) Accept() (net.Conn, error) {
	c, err := p.Listener.Accept()
	if err != nil {
		select {
		case <-p.closed:
			time.Sleep(probeDelay)
			p.drainOnce.Do(func() { close(p.drained) })
		default:
		}
	}
	return c, err
}

func newProbe(addr string) (*probeListener, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &probeListener{Listener: ln, closed: make(chan struct{}), drained: make(chan struct{})}, nil
}

// serve does not return until the Serve goroutine of an endpoint that bound late has ended.
func TestServeWaitsForLateEndpointToDrain(t *testing.T) {
	setListenRetry(t, 5*time.Millisecond)
	addr := freeAddr(t)
	probes := make(chan *probeListener, 1)
	var calls atomic.Int32
	listen := func(network, address string) (net.Listener, error) {
		if calls.Add(1) == 1 {
			return nil, unassigned()
		}
		p, err := newProbe(address)
		if err != nil {
			return nil, err
		}
		probes <- p
		return p, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out syncBuf
	done := startServe(ctx, newServeOpts(t, &out, listen), nil, []string{addr})
	awaitUnauthorized(t, addr)
	p := <-probes

	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve returned %v; want nil after cancel", err)
	}
	select {
	case <-p.drained:
	default:
		t.Fatal("serve returned before the late endpoint's Serve goroutine ended")
	}
}

// An endpoint that binds after shutdown has begun is closed without being announced.
func TestServeLateEndpointNotAnnouncedWhenStopping(t *testing.T) {
	setListenRetry(t, 5*time.Millisecond)
	addr := freeAddr(t)
	probes := make(chan *probeListener, 1)
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	listen := func(network, address string) (net.Listener, error) {
		if calls.Add(1) == 1 {
			return nil, unassigned()
		}
		cancel()
		p, err := newProbe(address)
		if err != nil {
			return nil, err
		}
		probes <- p
		return p, nil
	}
	var out syncBuf
	done := startServe(ctx, newServeOpts(t, &out, listen), nil, []string{addr})
	if err := <-done; err != nil {
		t.Fatalf("serve returned %v; want nil after cancel", err)
	}
	p := <-probes
	select {
	case <-p.closed:
	default:
		t.Fatal("late endpoint was not closed")
	}
	if strings.Contains(out.String(), "endpoint listening at") {
		t.Fatalf("output = %q, want no endpoint announced while stopping", out.String())
	}
}

// Once the first signal has ended serve's context the signals are released, so a second one has its default action
// during the drain.
func TestStopAfterDoneReleasesTheSignalsOnceContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	stopAfterDone(ctx, func() { close(stopped) })
	select {
	case <-stopped:
		t.Fatal("stop ran before the context ended")
	case <-time.After(20 * time.Millisecond):
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop never ran after the context ended")
	}
}

// notifyContext ends its context on the first signal.
func TestNotifyContextEndsOnTheFirstSignal(t *testing.T) {
	// A catcher of its own keeps a stray second SIGUSR1 from killing the test binary once notifyContext lets go.
	catch := make(chan os.Signal, 4)
	signal.Notify(catch, syscall.SIGUSR1)
	defer signal.Stop(catch)
	ctx, stop := notifyContext(context.Background(), syscall.SIGUSR1)
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the context did not end on SIGUSR1")
	}
}
