package local

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/executor/executortest"
	"github.com/vestahq/vesta/internal/guard"
)

// No test reaches the machine's docker: an Executor finds none unless a test gives it fakeDocker.
func init() { dockerBin = "vesta-test-no-docker" }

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

func TestContainerLaunchIsRefusedWhereDockerHasNoGPU(t *testing.T) {
	if RunsContainers(runtime.GOOS) {
		t.Skip("the local executor runs container launches on " + runtime.GOOS)
	}
	_, err := newExec(t).Start(context.Background(), executor.Spec{Name: "c", Argv: engine, Container: "c"})
	if want := containerRefusal(runtime.GOOS, "c"); err == nil || err.Error() != want.Error() {
		t.Fatalf("Start of a container = %v; want the refusal for %s: %v", err, runtime.GOOS, want)
	}
}

// On Linux a container launch runs behind the guard like a host launch, and its stop leaves no labelled container: the
// one a killed client left before the start is gone before the engine starts, and the engine's own after the stop.
func TestContainerLaunchRunsAndItsStopRemovesTheContainer(t *testing.T) {
	if !RunsContainers(runtime.GOOS) {
		t.Skip("no container launches on " + runtime.GOOS)
	}
	docker, left := fakeDocker(t, map[string]string{"old": "c", "other": "x"})
	e := New(Config{Bin: os.Args[0], Dir: t.TempDir(), Grace: 2 * time.Second, Docker: docker})
	ctx := context.Background()
	if _, err := e.Start(ctx, executor.Spec{Name: "c", Argv: engine, Container: "vesta-c"}); err != nil {
		t.Fatal(err)
	}
	if got := left(); got["old"] != "" || got["other"] != "x" {
		t.Fatalf("containers after the start = %v; want c's leftover removed and x's kept", got)
	}
	addContainer(t, docker, "new", "c") // what docker run made
	if err := e.Stop(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	if got := left(); len(got) != 1 || got["other"] != "x" {
		t.Fatalf("containers after the stop = %v; want only x's", got)
	}
}

// A labelled container with no guard here is unleased, and stopping its name removes it.
func TestUnleasedListsContainersWithNoGuard(t *testing.T) {
	if !RunsContainers(runtime.GOOS) {
		t.Skip("no container launches on " + runtime.GOOS)
	}
	docker, left := fakeDocker(t, map[string]string{"a1": "a", "b1": "b"})
	e := New(Config{Bin: os.Args[0], Dir: t.TempDir(), Grace: 2 * time.Second, Docker: docker})
	ctx := context.Background()
	if _, err := e.Start(ctx, executor.Spec{Name: "b", Argv: engine, Container: "vesta-b"}); err != nil {
		t.Fatal(err)
	}
	addContainer(t, docker, "b2", "b")
	defer e.Stop(ctx, "b")
	got, err := e.Unleased(ctx)
	if err != nil || !slices.Equal(got, []string{"a"}) {
		t.Fatalf("Unleased = %v, %v; want [a]", got, err)
	}
	if err := e.Stop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if c := left(); c["a1"] != "" {
		t.Fatalf("containers = %v; want a's removed", c)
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

// The refusal of a container launch names the system it is on and the real reason, not a Mac's on every system.
func TestContainerRefusalNamesTheOperatingSystem(t *testing.T) {
	for goos, want := range map[string]string{
		"darwin":  "Docker on a Mac has no Metal",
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

func TestStartsShareTheCardWhileTheirNeedsFit(t *testing.T) {
	e := New(Config{Bin: os.Args[0], Dir: t.TempDir(), Grace: 2 * time.Second, CardMiB: 10_000})
	ctx := context.Background()
	a, err := e.Start(ctx, executor.Spec{Name: "a", Argv: engine, NeedMiB: 4000})
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.Start(ctx, executor.Spec{Name: "b", Argv: engine, NeedMiB: 5000})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Stop(ctx, "b")
	defer e.Stop(ctx, "a")
	select {
	case <-wait(a):
		t.Fatal("a was stopped though 4000 + 5000 fits in 10000")
	case <-time.After(500 * time.Millisecond):
	}
	// 4000 + 5000 + 2000 does not fit: starting c stops both, and a start that declares no need takes the whole card.
	if _, err := e.Start(ctx, executor.Spec{Name: "c", Argv: engine, NeedMiB: 2000}); err != nil {
		t.Fatal(err)
	}
	defer e.Stop(ctx, "c")
	for _, p := range []executor.Proc{a, b} {
		select {
		case <-wait(p):
		case <-time.After(5 * time.Second):
			t.Fatal("a Deployment still runs after c overcommitted the card")
		}
	}
}
