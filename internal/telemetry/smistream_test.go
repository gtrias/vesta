package telemetry

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// testStream is a smiStream whose child is the shell script, with timings short enough for a test.
func testStream(t *testing.T, script string) *smiStream {
	t.Helper()
	g := newSMIStream()
	g.command = func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, "sh", "-c", script) }
	g.staleAfter = 2 * time.Second
	g.gapFlush = 50 * time.Millisecond
	g.minBackoff = 10 * time.Millisecond
	g.maxBackoff = 40 * time.Millisecond
	t.Cleanup(func() { g.setActive(false) })
	return g
}

func readWithin(t *testing.T, g *smiStream, want func(string, error) bool) (string, error) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, err := g.read(ctx)
		cancel()
		if want(out, err) {
			return out, err
		}
		if time.Now().After(deadline) {
			t.Fatalf("no wanted reading; last = %q, %v", out, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStreamGroupsOneIterationIntoOneReading(t *testing.T) {
	g := testStream(t, `printf '0, 0000:01:00.0, 1, 2, 3, 4, 5\n1, 0000:02:00.0, 1, 2, 3, 4, 5\n'; sleep 30`)
	g.setActive(true)
	out, err := g.read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	gpus, err := parseGPUCSV(out)
	if err != nil || len(gpus) != 2 {
		t.Fatalf("reading %q = %v, %v; want both cards", out, gpus, err)
	}
}

func TestStreamSplitsIterationsWhenTheIndexRestarts(t *testing.T) {
	// Two iterations printed back to back, with no quiet gap between them: the index restarting ends the first.
	g := testStream(t, `printf '0, 0000:01:00.0, 1, 2, 3, 4, 5\n1, 0000:02:00.0, 1, 2, 3, 4, 5\n0, 0000:01:00.0, 9, 2, 3, 4, 5\n1, 0000:02:00.0, 9, 2, 3, 4, 5\n'; sleep 30`)
	g.gapFlush = time.Hour
	g.setActive(true)
	out, err := g.read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	gpus, err := parseGPUCSV(out)
	if err != nil || len(gpus) != 2 || gpus[0].VRAMUsed != 1<<20 {
		t.Fatalf("reading %q = %v, %v; want the first iteration's two cards", out, gpus, err)
	}
}

func TestStreamReadsTheLatestReading(t *testing.T) {
	g := testStream(t, `echo '0, 0000:01:00.0, 100, 2, 3, 4, 5'; sleep 0.2; echo '0, 0000:01:00.0, 200, 2, 3, 4, 5'; sleep 30`)
	g.setActive(true)
	readWithin(t, g, func(out string, err error) bool { return err == nil && strings.Contains(out, ", 200,") })
}

func TestStreamExitReportsStderrLikeTheOneShotQuery(t *testing.T) {
	g := testStream(t, `echo 'Unable to determine the device handle for GPU 0000:01:00.0: Unknown Error' >&2; exit 255`)
	g.setActive(true)
	_, err := readWithin(t, g, func(_ string, err error) bool { return err != nil })
	for _, want := range []string{"nvidia-smi: exit status 255: ", "Unable to determine the device handle for GPU 0000:01:00.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want it to contain %q", err, want)
		}
	}
}

func TestStreamRestartsAChildThatExited(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "ran")
	g := testStream(t, `if [ -f `+flag+` ]; then echo '0, 0000:01:00.0, 1, 2, 3, 4, 5'; exec sleep 30; fi; touch `+flag+`; echo oops >&2; exit 1`)
	g.setActive(true)
	if _, err := readWithin(t, g, func(_ string, err error) bool { return err != nil }); err == nil {
		t.Fatal("first read succeeded")
	}
	readWithin(t, g, func(out string, err error) bool { return err == nil && out != "" })
}

func TestStreamNoReadingWhenStaleAndKillsTheChild(t *testing.T) {
	dir := t.TempDir()
	// Prints one reading per start, then hangs: the second start proves the first was killed.
	g := testStream(t, `echo $$ >> `+filepath.Join(dir, "pids")+`; echo '0, 0000:01:00.0, 1, 2, 3, 4, 5'; exec sleep 30`)
	g.staleAfter = 300 * time.Millisecond
	g.setActive(true)
	if _, err := g.read(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, err := readWithin(t, g, func(_ string, err error) bool { return err != nil })
	if !strings.Contains(err.Error(), "nvidia-smi: ") {
		t.Fatalf("err = %v", err)
	}
	readWithin(t, g, func(out string, err error) bool { return err == nil && out != "" }) // restarted
	b, _ := os.ReadFile(filepath.Join(dir, "pids"))
	pids := strings.Fields(string(b))
	if len(pids) < 2 {
		t.Fatalf("starts = %v, want a restart after the hang", pids)
	}
	pid, _ := strconv.Atoi(pids[0])
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("the hung child %d is still alive", pid)
	}
}

func TestStreamOffKillsTheChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	g := testStream(t, `echo $$ > `+pidFile+`; echo '0, 0000:01:00.0, 1, 2, 3, 4, 5'; exec sleep 30`)
	g.setActive(true)
	if _, err := g.read(context.Background()); err != nil {
		t.Fatal(err)
	}
	g.setActive(false)
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if syscall.Kill(pid, 0) == nil {
		t.Fatalf("child %d outlived setActive(false)", pid)
	}
	// and it can be switched on again
	g.setActive(true)
	if _, err := g.read(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestStreamStartFailureIsAnError(t *testing.T) {
	g := newSMIStream()
	g.command = func(ctx context.Context) *exec.Cmd { return exec.CommandContext(ctx, "/nonexistent/nvidia-smi") }
	g.minBackoff, g.maxBackoff = 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { g.setActive(false) })
	g.setActive(true)
	_, err := readWithin(t, g, func(_ string, err error) bool { return err != nil })
	if !strings.HasPrefix(err.Error(), "nvidia-smi: ") {
		t.Fatalf("err = %v", err)
	}
}

// fakeNvidiaSMI puts a stand-in nvidia-smi first on PATH. It logs its arguments, prints gpuFixture once, or, given
// -lms, once per iteration until killed. It returns the log path.
func fakeNvidiaSMI(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n" +
		"case \"$*\" in *-lms*) while :; do printf '%s' '" + gpuFixture + "'; sleep 0.1; done;; *) printf '%s' '" + gpuFixture + "';; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestSamplerStreamsWhileActiveAndForksWhileIdle(t *testing.T) {
	log := fakeNvidiaSMI(t)
	calls := func() []string {
		b, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
	st := openTestStore(t)
	name := ""
	s := NewSampler(st, "vicuna", fixedUsage(map[string]uint64{"coder": 1 << 30}), func() string { return name })
	s.readMeminfo = fixedMeminfo
	t.Cleanup(func() { s.smi.setActive(false) })

	tick := func() {
		t.Helper()
		s.lastIdle = time.Time{}
		if _, err := s.tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick() // idle: one fork
	if got := calls(); len(got) != 1 || strings.Contains(got[0], "-lms") {
		t.Fatalf("idle calls = %q, want one plain query", got)
	}
	name = "coder"
	tick()
	tick()
	tick() // active: one stream for all three ticks
	got := calls()
	if len(got) != 2 || !strings.Contains(got[1], "-lms 1000") {
		t.Fatalf("calls after three active ticks = %q, want the plain query then one stream", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE deployment = 'coder'`); n != 6 {
		t.Fatalf("active samples = %d, want 6 (3 ticks x 2 cards)", n)
	}
	name = ""
	tick() // idle again: the stream stops, one more fork
	if got := calls(); len(got) != 3 || strings.Contains(got[2], "-lms") {
		t.Fatalf("calls after going idle = %q, want a third, plain query", got)
	}
}

func TestSamplerLostCardFromTheStreamsExit(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "vicuna", fixedUsage(nil), func() string { return "coder" })
	s.readMeminfo = fixedMeminfo
	s.smi.command = func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", `echo 'Unable to determine the device handle for GPU 0000:01:00.0: Unknown Error' >&2; exit 255`)
	}
	s.smi.minBackoff, s.smi.maxBackoff = 10*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { s.smi.setActive(false) })
	deadline := time.Now().Add(5 * time.Second)
	for len(s.Lost()) == 0 && time.Now().Before(deadline) {
		_, _ = s.tick(context.Background())
		time.Sleep(10 * time.Millisecond)
	}
	if got := s.Lost(); len(got) != 1 || got[0] != "0000:01:00.0" {
		t.Fatalf("Lost = %v, want [0000:01:00.0]", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_lost'`); n != 1 {
		t.Fatalf("gpu_lost events = %d, want 1", n)
	}
}
