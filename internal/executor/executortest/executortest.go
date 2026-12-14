// Package executortest checks an executor.Executor against the contract written on that interface. Every adapter's
// tests run Run, so the adapters, real and fake, cannot drift apart where vesta depends on them.
package executortest

import (
	"context"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// Harness is one adapter under test.
type Harness struct {
	Exec executor.Executor
	// Spec is a Deployment Exec can run whose engine keeps running until it is stopped.
	Spec executor.Spec
}

// exitWait bounds how long a stopped engine may take to be seen exited.
const exitWait = 10 * time.Second

// Run checks the contract. newHarness builds a fresh adapter for each case; it registers its own cleanup.
func Run(t *testing.T, newHarness func(t *testing.T) Harness) {
	t.Run("start runs until stop", func(t *testing.T) {
		h := newHarness(t)
		ctx := testContext(t)
		p, err := h.Exec.Start(ctx, h.Spec)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = h.Exec.Stop(context.Background(), h.Spec.Name) })
		if p.PID() <= 0 {
			t.Errorf("PID = %d; want the process holding the card", p.PID())
		}
		usage, err := h.Exec.Usage(ctx)
		if err != nil {
			t.Fatalf("Usage: %v", err)
		}
		if _, ok := usage[h.Spec.Name]; !ok {
			t.Errorf("Usage = %v; want %s listed while it runs", usage, h.Spec.Name)
		}
		if err := h.Exec.Stop(ctx, h.Spec.Name); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		waitExited(t, p)
		usage, err = h.Exec.Usage(ctx)
		if err != nil {
			t.Fatalf("Usage after Stop: %v", err)
		}
		if _, ok := usage[h.Spec.Name]; ok {
			t.Errorf("Usage = %v; want %s gone after Stop", usage, h.Spec.Name)
		}
	})

	t.Run("start survives its context", func(t *testing.T) {
		h := newHarness(t)
		ctx, cancel := context.WithCancel(testContext(t))
		p, err := h.Exec.Start(ctx, h.Spec)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		t.Cleanup(func() { _ = h.Exec.Stop(context.Background(), h.Spec.Name) })
		cancel()
		exited := make(chan struct{})
		go func() { _ = p.Wait(); close(exited) }()
		select {
		case <-exited:
			t.Fatal("engine exited when Start's context ended; ctx bounds only the wait for the card")
		case <-time.After(300 * time.Millisecond):
		}
		if err := h.Exec.Stop(testContext(t), h.Spec.Name); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		waitExited(t, p)
	})

	t.Run("stop when nothing runs is nil", func(t *testing.T) {
		h := newHarness(t)
		if err := h.Exec.Stop(testContext(t), "never-started"); err != nil {
			t.Fatalf("Stop of a name never started = %v; want nil", err)
		}
	})

	t.Run("stop twice is nil", func(t *testing.T) {
		h := newHarness(t)
		ctx := testContext(t)
		p, err := h.Exec.Start(ctx, h.Spec)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if err := h.Exec.Stop(ctx, h.Spec.Name); err != nil {
			t.Fatalf("first Stop: %v", err)
		}
		waitExited(t, p)
		if err := h.Exec.Stop(ctx, h.Spec.Name); err != nil {
			t.Fatalf("second Stop = %v; want nil for an engine already stopped", err)
		}
	})

	t.Run("hold release is idempotent", func(t *testing.T) {
		h := newHarness(t)
		release, err := h.Exec.Hold(testContext(t), "contract")
		if err != nil {
			t.Fatalf("Hold: %v", err)
		}
		if err := release(); err != nil {
			t.Fatalf("release: %v", err)
		}
		if err := release(); err != nil {
			t.Fatalf("second release = %v; want nil", err)
		}
	})

	t.Run("events close only when the context ends", func(t *testing.T) {
		h := newHarness(t)
		ctx, cancel := context.WithCancel(testContext(t))
		events, err := h.Exec.Events(ctx)
		if err != nil {
			t.Fatalf("Events: %v", err)
		}
		open := time.After(300 * time.Millisecond)
	alive:
		for {
			select {
			case _, ok := <-events:
				if !ok {
					t.Fatal("events closed while ctx lives")
				}
			case <-open:
				break alive
			}
		}
		cancel()
		closed := time.After(exitWait)
		for {
			select {
			case _, ok := <-events:
				if !ok {
					return
				}
			case <-closed:
				t.Fatalf("events still open %s after ctx ended", exitWait)
			}
		}
	})
}

// testContext is a context that ends with the test, bounded so a broken adapter fails instead of hanging.
func testContext(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// waitExited fails t unless p's engine exits within exitWait.
func waitExited(t *testing.T, p executor.Proc) {
	t.Helper()
	done := make(chan struct{})
	go func() { _ = p.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(exitWait):
		t.Fatalf("engine still running %s after Stop returned", exitWait)
	}
}
