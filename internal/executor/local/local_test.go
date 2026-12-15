package local

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/executor/executortest"
	"github.com/vestahq/vesta/internal/guard"
)

// The test binary doubles as `vesta guard`, so the guard is real.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "guard" {
		os.Exit(guard.Main(os.Args[2:], os.Stderr))
	}
	os.Exit(m.Run())
}

func newExec(t *testing.T) *Executor {
	return New(Config{Bin: os.Args[0], Dir: t.TempDir(), Grace: 2 * time.Second})
}

var engine = []string{"sh", "-c", "while :; do sleep 1; done"}

func TestExecutorContract(t *testing.T) {
	executortest.Run(t, func(t *testing.T) executortest.Harness {
		return executortest.Harness{Exec: newExec(t), Spec: executor.Spec{Name: "basalt", Argv: engine}}
	})
}

func TestContainerLaunchIsRefused(t *testing.T) {
	_, err := newExec(t).Start(context.Background(), executor.Spec{Name: "c", Argv: engine, Container: "c"})
	if want := containerRefusal(runtime.GOOS, "c"); err == nil || err.Error() != want.Error() {
		t.Fatalf("Start of a container = %v; want the refusal for %s: %v", err, runtime.GOOS, want)
	}
}

func TestHoldRefusesStartAndStopsRunning(t *testing.T) {
	e := newExec(t)
	ctx := context.Background()
	p, err := e.Start(ctx, executor.Spec{Name: "a", Argv: engine})
	if err != nil {
		t.Fatal(err)
	}
	release, err := e.Hold(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-time.After(5 * time.Second):
		t.Fatal("Hold left the engine running")
	case <-wait(p):
	}
	if _, err := e.Start(ctx, executor.Spec{Name: "b", Argv: engine}); err == nil {
		t.Fatal("Start while held succeeded")
	}
	_ = release()
	if _, err := e.Start(ctx, executor.Spec{Name: "b", Argv: engine}); err != nil {
		t.Fatalf("Start after release: %v", err)
	}
	_ = e.Stop(ctx, "b")
}

func TestSecondStartStopsTheFirstWithoutRoom(t *testing.T) {
	e := newExec(t)
	ctx := context.Background()
	p, err := e.Start(ctx, executor.Spec{Name: "a", Argv: engine})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Start(ctx, executor.Spec{Name: "b", Argv: engine}); err != nil {
		t.Fatal(err)
	}
	defer e.Stop(ctx, "b")
	select {
	case <-wait(p):
	case <-time.After(5 * time.Second):
		t.Fatal("a still runs after b started with no Room")
	}
}

func TestEngineDiesWithItsGuardsParent(t *testing.T) {
	// A parent that exits makes the guard stop the engine within the grace.
	dir := t.TempDir()
	pidf := filepath.Join(dir, "engine.pid")
	parent := startSleeper(t)
	cmd := execGuard(t, parent.Process.Pid, "sh", "-c", "echo $$ > "+pidf+"; while :; do sleep 1; done")
	if err := waitFile(pidf); err != nil {
		t.Fatal(err)
	}
	epid := readInt(t, pidf)
	_ = parent.Process.Kill()
	_, _ = parent.Process.Wait()
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("guard still runs after its parent exited")
	}
	if syscall.Kill(epid, 0) == nil {
		t.Fatal("engine outlived the guard")
	}
}

func TestAdoptTakesOverAfterRestart(t *testing.T) {
	dir := t.TempDir()
	e1 := New(Config{Bin: os.Args[0], Dir: dir, Grace: 5 * time.Second})
	ctx := context.Background()
	p, err := e1.Start(ctx, executor.Spec{Name: "a", Argv: engine})
	if err != nil {
		t.Fatal(err)
	}
	e2 := New(Config{Bin: os.Args[0], Dir: dir, Grace: 5 * time.Second})
	if err := e2.Adopt(); err != nil {
		t.Fatal(err)
	}
	evs, _ := e2.Events(ctx)
	select {
	case ev := <-evs:
		if ev.Kind != executor.EvReattached || ev.Name != "a" || ev.ID != p.ID() {
			t.Fatalf("event = %+v; want reattached a", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no reattached event")
	}
	u, err := e2.Usage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := u["a"]; !ok {
		t.Fatalf("Usage = %v; want a", u)
	}
	if err := e2.Stop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if syscall.Kill(p.PID(), 0) == nil {
		t.Fatal("guard still runs after the adopter's Stop")
	}
	_ = e1.Stop(ctx, "a")
}

func TestUsageIsGPUGrowthSinceStart(t *testing.T) {
	used := uint64(100)
	e := New(Config{Bin: os.Args[0], Dir: t.TempDir(), Grace: 2 * time.Second,
		GPUUsed: func(context.Context) (uint64, error) { return used, nil }})
	ctx := context.Background()
	if _, err := e.Start(ctx, executor.Spec{Name: "a", Argv: engine}); err != nil {
		t.Fatal(err)
	}
	defer e.Stop(ctx, "a")
	used = 350
	u, _ := e.Usage(ctx)
	if u["a"] != 250 {
		t.Fatalf("Usage = %v; want 250", u)
	}
}

func TestParsePS(t *testing.T) {
	rows := parsePS("  1 1 100\n 20 20 2048\nbad\n")
	if len(rows) != 2 || rows[1].pgid != 20 || rows[1].rssKiB != 2048 {
		t.Fatalf("rows = %+v", rows)
	}
}

func wait(p executor.Proc) <-chan struct{} {
	c := make(chan struct{})
	go func() { _ = p.Wait(); close(c) }()
	return c
}

func readInt(t *testing.T, path string) int {
	t.Helper()
	b, _ := os.ReadFile(path)
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return n
}

func waitFile(path string) error {
	for i := 0; i < 100; i++ {
		if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) != "" {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return os.ErrNotExist
}

// The refusal of a container launch names the system it is on and the real reason, not a Mac's on a Linux Host.
func TestContainerRefusalNamesTheOperatingSystem(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  "Docker on a Mac has no Metal",
		"linux":   "the local executor on Linux starts host launches only: containers run through Berth",
		"freebsd": "the local executor on freebsd starts host launches only",
	} {
		err := containerRefusal(goos, "big")
		if err == nil || !strings.HasPrefix(err.Error(), "big is a container launch") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want it to say %q", goos, err, want)
		}
		if goos != "darwin" && strings.Contains(err.Error(), "Mac") {
			t.Errorf("%s: %v; must not talk about a Mac", goos, err)
		}
	}
}
