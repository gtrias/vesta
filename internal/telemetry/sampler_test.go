package telemetry

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixedGPU(out string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return out, nil }
}

func fixedMeminfo() (string, error) { return meminfoFixture, nil }

func fixedUsage(m map[string]uint64) func(context.Context) (map[string]uint64, error) {
	return func(context.Context) (map[string]uint64, error) { return m, nil }
}

// runAsync runs the Sampler in its own goroutine; the channel closes when Run returns.
func runAsync(ctx context.Context, s *Sampler, every time.Duration) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		s.Run(ctx, every)
		close(done)
	}()
	return done
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after its context was cancelled")
	}
}

func TestTickWritesOneSamplePerGPU(t *testing.T) {
	st := openTestStore(t)
	at := time.UnixMilli(1_800_000_000_000)
	s := NewSampler(st, "alpaca", fixedUsage(map[string]uint64{"coder-3d": 20 << 30}), func() string { return "coder-3d" })
	s.queryGPU = fixedGPU(gpuFixture)
	s.readMeminfo = fixedMeminfo
	s.now = func() time.Time { return at }

	if _, err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s' AND host = 'alpaca' AND deployment = 'coder-3d' AND at = ? AND deployment_vram = ?`, at.UnixMilli(), uint64(20<<30)); n != 2 {
		t.Fatalf("samples = %d, want 2 (one per GPU)", n)
	}
	var vramUsed, vramTotal, ramUsed, ramTotal uint64
	var power float64
	if err := st.db.QueryRow(`SELECT vram_used, vram_total, power_w, ram_used, ram_total FROM samples WHERE gpu = 0`).Scan(&vramUsed, &vramTotal, &power, &ramUsed, &ramTotal); err != nil {
		t.Fatal(err)
	}
	if vramUsed != 31618<<20 || vramTotal != 32607<<20 || power != 450.86 {
		t.Fatalf("gpu 0: vram_used=%d vram_total=%d power=%v", vramUsed, vramTotal, power)
	}
	if ramTotal != 65804872*1024 || ramUsed != (65804872-40000000)*1024 {
		t.Fatalf("ram: used=%d total=%d", ramUsed, ramTotal)
	}
	var power1 float64
	if err := st.db.QueryRow(`SELECT power_w FROM samples WHERE gpu = 1`).Scan(&power1); err != nil {
		t.Fatal(err)
	}
	if power1 != 0 {
		t.Fatalf("gpu 1 power = %v, want 0 for [N/A]", power1)
	}
}

func TestTickIdleSamplesEvery10sWithoutUsage(t *testing.T) {
	st := openTestStore(t)
	base := time.UnixMilli(1_800_000_000_000)
	now := base
	s := NewSampler(st, "alpaca", func(context.Context) (map[string]uint64, error) {
		t.Error("usage read while no Deployment is active")
		return nil, nil
	}, func() string { return "" })
	s.queryGPU = fixedGPU(gpuFixture)
	s.readMeminfo = fixedMeminfo
	s.now = func() time.Time { return now }

	if _, err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s' AND host = 'alpaca' AND deployment = '' AND deployment_vram = 0`); n != 2 {
		t.Fatalf("idle samples = %d, want 2 (one per GPU)", n)
	}

	now = base.Add(9 * time.Second)
	if _, err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples`); n != 2 {
		t.Fatalf("samples after 9 s = %d, want 2: idle samples are 10 s apart", n)
	}

	now = base.Add(10 * time.Second)
	if _, err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples`); n != 4 {
		t.Fatalf("samples after 10 s = %d, want 4", n)
	}
}

func TestTickActiveSamplesEveryTick(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "alpaca", fixedUsage(map[string]uint64{"coder-3d": 1 << 30}), func() string { return "coder-3d" })
	s.queryGPU = fixedGPU(gpuFixture)
	s.readMeminfo = fixedMeminfo
	at := time.UnixMilli(1_800_000_000_000)
	s.now = func() time.Time { return at }

	for range 2 {
		if _, err := s.tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE deployment = 'coder-3d' AND deployment_vram = ?`, uint64(1<<30)); n != 4 {
		t.Fatalf("active samples = %d, want 4: two ticks, one per GPU each, unthrottled", n)
	}
}

func TestTickReportsGPUQueryFailure(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "coder-3d" })
	s.queryGPU = func(context.Context) (string, error) { return "", context.DeadlineExceeded }
	s.readMeminfo = fixedMeminfo
	if _, err := s.tick(context.Background()); err == nil {
		t.Fatal("tick succeeded although nvidia-smi failed")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples`); n != 0 {
		t.Fatalf("samples = %d, want 0", n)
	}
}

func TestRunTakesSamplesWhileActive(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "coder-3d" })
	s.queryGPU = fixedGPU(gpuFixture)
	s.readMeminfo = fixedMeminfo
	s.rollupEvery = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Millisecond)
	waitFor(t, "two samples", func() bool {
		return count(t, st, `SELECT COUNT(*) FROM samples`) >= 2
	})
	cancel()
	waitDone(t, done)
}

func TestRunRollsUpAtStart(t *testing.T) {
	st := openTestStore(t)
	if err := st.AddSample(Sample{At: time.Now().Add(-30 * time.Hour), Host: "alpaca", Deployment: "coder-3d", VRAMUsed: 1}); err != nil {
		t.Fatal(err)
	}
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "" })
	s.rollupEvery = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Hour)
	waitFor(t, "the rollup", func() bool {
		return count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m'`) == 1
	})
	cancel()
	waitDone(t, done)
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s'`); n != 0 {
		t.Fatalf("1s rows = %d, want 0 after rollup", n)
	}
}

func TestRunRollsUpHourly(t *testing.T) {
	st := openTestStore(t)
	started := make(chan struct{})
	var once sync.Once
	// active runs on the first tick, which comes after the rollup at the start of Run.
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string {
		once.Do(func() { close(started) })
		return ""
	})
	s.queryGPU = fixedGPU(gpuFixture)
	s.readMeminfo = fixedMeminfo
	s.rollupEvery = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Millisecond)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("Run never ticked")
	}
	old := time.Now().Add(-30 * time.Hour)
	if err := st.AddSample(Sample{At: old, Host: "alpaca", Deployment: "coder-3d", VRAMUsed: 1}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the rollup", func() bool {
		return count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m'`) == 1
	})
	cancel()
	waitDone(t, done)
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s' AND at < ?`, old.Add(time.Hour).UnixMilli()); n != 0 {
		t.Fatalf("old 1s rows = %d, want 0 after rollup", n)
	}
}

func TestTickIsBoundedByTimeout(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "coder-3d" })
	s.tickTimeout = 50 * time.Millisecond
	s.readMeminfo = fixedMeminfo
	s.queryGPU = func(ctx context.Context) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}
	errc := make(chan error, 1)
	go func() {
		_, err := s.tick(context.Background())
		errc <- err
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("tick error = %v, want deadline exceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("tick ignored its timeout")
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples`); n != 0 {
		t.Fatalf("samples = %d, want 0", n)
	}
}

func TestRunKeepsSamplingAfterTimedOutTick(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "coder-3d" })
	s.tickTimeout = 50 * time.Millisecond
	s.readMeminfo = fixedMeminfo
	s.rollupEvery = time.Hour
	var calls atomic.Int32
	s.queryGPU = func(ctx context.Context) (string, error) {
		if calls.Add(1) == 1 {
			<-ctx.Done()
			return "", ctx.Err()
		}
		return gpuFixture, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Millisecond)
	waitFor(t, "samples after the timed-out tick", func() bool {
		return count(t, st, `SELECT COUNT(*) FROM samples`) >= 2
	})
	cancel()
	waitDone(t, done)
}

func TestRunDoesNotLogTickStoppedByShutdown(t *testing.T) {
	st := openTestStore(t)
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "coder-3d" })
	s.tickTimeout = time.Minute
	s.readMeminfo = fixedMeminfo
	s.rollupEvery = time.Hour
	entered := make(chan struct{})
	var once sync.Once
	s.queryGPU = func(ctx context.Context) (string, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return "", ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Millisecond)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("tick never started")
	}
	cancel()
	waitDone(t, done)
	if logs.Len() != 0 {
		t.Fatalf("shutdown logged: %s", logs.String())
	}
}

// A query that keeps failing the same way is logged once, and its recovery once.
func TestRunLogsARepeatedFailureOnce(t *testing.T) {
	st := openTestStore(t)
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "coder-3d" })
	s.readMeminfo = fixedMeminfo
	var calls atomic.Int32
	s.queryGPU = func(context.Context) (string, error) {
		if n := calls.Add(1); n <= 5 {
			return "", errors.New("nvidia-smi: exit status 9")
		}
		return gpuFixture, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Millisecond)
	waitFor(t, "a sample after the failures", func() bool { return count(t, st, `SELECT COUNT(*) FROM samples`) >= 2 })
	cancel()
	waitDone(t, done)
	if n := strings.Count(logs.String(), "nvidia-smi: exit status 9"); n != 1 {
		t.Fatalf("failure logged %d times, want 1:\n%s", n, logs.String())
	}
	if n := strings.Count(logs.String(), "works again"); n != 1 {
		t.Fatalf("recovery logged %d times, want 1:\n%s", n, logs.String())
	}
}

// While idle, a failed query counts as the attempt: it is not forked again before idleEvery has passed.
func TestTickIdleFailureKeepsTheIdleCadence(t *testing.T) {
	st := openTestStore(t)
	base := time.UnixMilli(1_800_000_000_000)
	now := base
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	s.now = func() time.Time { return now }
	var calls int
	s.queryGPU = func(context.Context) (string, error) {
		calls++
		return "", errors.New("nvidia-smi: not found")
	}
	for i := 0; i < 5; i++ {
		_, _ = s.tick(context.Background())
		now = now.Add(time.Second)
	}
	if calls != 1 {
		t.Fatalf("queries in 5 s of idle failures = %d, want 1", calls)
	}
	now = base.Add(s.idleEvery)
	_, _ = s.tick(context.Background())
	if calls != 2 {
		t.Fatalf("queries after idleEvery = %d, want 2", calls)
	}
}

func TestGPULostAfterTwoMissesAndRecovers(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "vicuna", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	two := "0, 0000:01:00.0, 100, 24576, 5, 50.0, 40\n1, 0000:02:00.0, 100, 24576, 5, 50.0, 40\n"
	one := "0, 0000:01:00.0, 100, 24576, 5, 50.0, 40\n"
	step := func(out string, err error) {
		s.lastIdle = time.Time{}
		s.queryGPU = func(context.Context) (string, error) { return out, err }
		_, _ = s.tick(context.Background())
	}
	step(two, nil)
	step(one, nil)
	if got := s.Lost(); len(got) != 0 {
		t.Fatalf("Lost after one miss = %v, want none", got)
	}
	step(one, nil)
	if got := s.Lost(); len(got) != 1 || got[0] != "0000:02:00.0" {
		t.Fatalf("Lost = %v, want [0000:02:00.0]", got)
	}
	step(one, nil)
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_lost' AND detail = 'GPU 0000:02:00.0 fell off the bus; needs a Host reboot'`); n != 1 {
		t.Fatalf("gpu_lost events for the card = %d, want 1", n)
	}
	step(two, nil)
	if got := s.Lost(); len(got) != 0 {
		t.Fatalf("Lost after recovery = %v, want none", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_back' AND detail = 'GPU 0000:02:00.0 is back'`); n != 1 {
		t.Fatalf("gpu_back events = %d, want 1", n)
	}
}

func TestGPULostFromSMIErrorNamesTheCardAtStart(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "vicuna", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	step := func(out string, err error) {
		s.lastIdle = time.Time{}
		s.queryGPU = func(context.Context) (string, error) { return out, err }
		_, _ = s.tick(context.Background())
	}
	// vesta started with the card already gone: no card was ever seen, but the error names it.
	lostErr := errors.New("nvidia-smi: exit status 255: Unable to determine the device handle for GPU 0000:01:00.0: Unknown Error")
	step("", lostErr)
	if got := s.Lost(); len(got) != 1 || got[0] != "0000:01:00.0" {
		t.Fatalf("Lost = %v, want [0000:01:00.0]", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_lost'`); n != 1 {
		t.Fatalf("gpu_lost events = %d, want 1: the repeat does not flap", n)
	}
	step("", lostErr)
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_lost'`); n != 1 {
		t.Fatalf("gpu_lost events after the repeat = %d, want 1", n)
	}
	// the card coming back in a healthy query clears the state
	step("0, 0000:01:00.0, 100, 24576, 5, 50.0, 40\n", nil)
	if got := s.Lost(); len(got) != 0 {
		t.Fatalf("Lost after the card is back = %v, want none", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_back'`); n != 1 {
		t.Fatalf("gpu_back events = %d, want 1", n)
	}
}

func TestUnrelatedSMIFailureSaysNothing(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "vicuna", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	step := func(out string, err error) {
		s.lastIdle = time.Time{}
		s.queryGPU = func(context.Context) (string, error) { return out, err }
		_, _ = s.tick(context.Background())
	}
	step("0, 0000:01:00.0, 100, 24576, 5, 50.0, 40\n", nil)
	step("", errors.New("nvidia-smi: signal: killed")) // a timeout says nothing about the cards
	step("", errors.New("nvidia-smi: signal: killed"))
	step("", errors.New("nvidia-smi: exit status 6: No devices were found"))
	if got := s.Lost(); len(got) != 0 {
		t.Fatalf("Lost after unrelated failures = %v, want none", got)
	}
}

func TestNoDevicesFoundNamesNothingBeforeAnyCardWasSeen(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "vicuna", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	step := func(out string, err error) {
		s.lastIdle = time.Time{}
		s.queryGPU = func(context.Context) (string, error) { return out, err }
		_, _ = s.tick(context.Background())
	}
	step("", errors.New("nvidia-smi: exit status 6: No devices were found"))
	step("", errors.New("nvidia-smi: exit status 6: No devices were found"))
	if got := s.Lost(); len(got) != 0 {
		t.Fatalf("Lost with no card ever seen = %v, want none: the message names no card", got)
	}
}

// Idle ticks that skip their query say nothing: a failing query is logged once and is not "recovered" 10 s later.
func TestRunIdleFailureLogsOnceAndNeverRecovers(t *testing.T) {
	st := openTestStore(t)
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	base := time.UnixMilli(1_800_000_000_000)
	var mu sync.Mutex
	now := base
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	s.rollupEvery = time.Hour
	s.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	var calls atomic.Int32
	s.queryGPU = func(context.Context) (string, error) {
		calls.Add(1)
		return "", errors.New("nvidia-smi: not found")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Millisecond)
	// 40 simulated seconds: four idleEvery periods, each followed by many skipped ticks.
	for i := 0; i < 40; i++ {
		want := int32(i/int(s.idleEvery/time.Second) + 1)
		waitFor(t, "the query of this period", func() bool { return calls.Load() >= want })
		time.Sleep(5 * time.Millisecond) // skipped ticks run
		mu.Lock()
		now = now.Add(time.Second)
		mu.Unlock()
	}
	cancel()
	waitDone(t, done)
	if calls.Load() < 4 {
		t.Fatalf("queries = %d, want at least 4", calls.Load())
	}
	if n := strings.Count(logs.String(), "nvidia-smi: not found"); n != 1 {
		t.Fatalf("failure logged %d times, want 1:\n%s", n, logs.String())
	}
	if n := strings.Count(logs.String(), "works again"); n != 0 {
		t.Fatalf("recovery logged %d times, want 0:\n%s", n, logs.String())
	}
}

// With no Deployment active the Sampler samples every idleEvery; Poke makes one due at once.
func TestPokeTakesAnIdleSampleAtOnce(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "alpaca", fixedUsage(nil), func() string { return "" })
	s.queryGPU = fixedGPU(gpuFixture)
	s.readMeminfo = fixedMeminfo
	s.idleEvery = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := runAsync(ctx, s, time.Hour) // no tick of its own will come
	s.Poke()
	waitFor(t, "a sample after the poke", func() bool { return count(t, st, `SELECT COUNT(*) FROM samples`) == 2 })
	s.Poke() // the idle cadence does not hold a poke back
	waitFor(t, "a sample after the second poke", func() bool { return count(t, st, `SELECT COUNT(*) FROM samples`) == 4 })
	cancel()
	waitDone(t, done)
}

const smiMismatch = "nvidia-smi: exit status 18: Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 620.85"

// An nvidia-smi that cannot start NVML (a driver package update left the module and the libraries two versions) makes
// the cards unusable, with both versions in the reason, until a query works again. It is no lost card.
func TestUnusableWhileNVMLDoesNotStart(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "kelymaster", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	s.procVersion = func() string {
		return "NVRM version: NVIDIA UNIX x86_64 Kernel Module  620.70  Tue Dec  2 18:44:03 UTC 2026\n"
	}
	step := func(out string, err error) {
		s.lastIdle = time.Time{}
		s.queryGPU = func(context.Context) (string, error) { return out, err }
		_, _ = s.tick(context.Background())
	}
	step("0, 0000:01:00.0, 100, 24576, 5, 50.0, 40\n", nil)
	if got := s.Unusable(); got != "" {
		t.Fatalf("Unusable with a working nvidia-smi = %q", got)
	}
	step("", errors.New(smiMismatch))
	want := "the driver and its libraries are two versions (kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"
	if got := s.Unusable(); got != want {
		t.Fatalf("Unusable = %q, want %q", got, want)
	}
	if got := s.Lost(); len(got) != 0 {
		t.Fatalf("Lost = %v: NVML not starting says nothing of a card", got)
	}
	step("", errors.New(smiMismatch))
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_unusable' AND cause = 'gpu-unusable' AND detail = ?`, want); n != 1 {
		t.Fatalf("gpu_unusable events = %d, want 1: the repeat does not flap", n)
	}
	step("0, 0000:01:00.0, 100, 24576, 5, 50.0, 40\n", nil)
	if got := s.Unusable(); got != "" {
		t.Fatalf("Unusable after a working query = %q", got)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'gpu_usable'`); n != 1 {
		t.Fatalf("gpu_usable events = %d, want 1", n)
	}
}

// The mismatch is read from a real nvidia-smi process, whose stderr reaches the error queryNvidiaSMI builds.
func TestUnusableFromAFakeNvidiaSMIOnPATH(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'Failed to initialize NVML: Driver/library version mismatch' >&2\necho 'NVML library version: 620.85' >&2\nexit 18\n"
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	st := openTestStore(t)
	s := NewSampler(st, "kelymaster", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	s.procVersion = func() string { return "NVRM version: NVIDIA UNIX x86_64 Kernel Module  620.70  Tue\n" }
	s.queryGPU = queryNvidiaSMI
	_, _ = s.tick(context.Background())
	if got := s.Unusable(); !strings.Contains(got, "kernel module 620.70, libraries 620.85") {
		t.Fatalf("Unusable = %q, want both versions", got)
	}
}

// A Host whose nvidia-smi finds no device and never showed a card has none to lose: its cards are unusable. One that
// showed a card before is a lost card, as before.
func TestNoDevicesBeforeAnyCardIsUnusableNotLost(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "vicuna", fixedUsage(nil), func() string { return "" })
	s.readMeminfo = fixedMeminfo
	s.queryGPU = func(context.Context) (string, error) {
		return "", errors.New("nvidia-smi: exit status 6: No devices were found")
	}
	_, _ = s.tick(context.Background())
	if got := s.Unusable(); !strings.Contains(got, "no devices") {
		t.Fatalf("Unusable = %q, want nvidia-smi finding no devices", got)
	}
}
