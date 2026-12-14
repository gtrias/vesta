package deploy

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

// The vicuna orphan of 2026-12-07: an engine of vesta's own runs with no run for it (its container outlived a
// switch), so the card looks held by someone else and every start was refused as contested. A start stops it first,
// then judges the card on a sample taken after it went.
func TestStartStopsOrphanAndJudgesCardOnFreshSample(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{inklingName: 0}
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)
	m.timing.sampleWait = 5 * time.Second

	// The sampler: a sample shows up only once the orphan was stopped.
	go func() {
		for ex.stopCount() == 0 {
			time.Sleep(time.Millisecond)
		}
		time.Sleep(20 * time.Millisecond)
		_ = m.st.AddSample(telemetry.Sample{At: time.Now(), Host: testHost().Name})
	}()
	m.fit = func(h config.Host, _ *cookbook.Catalog, st *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		if _, ok, _ := st.LatestSample(h.Name, time.Time{}); !ok {
			return fit.Verdict{Recipe: r, Card: "card contested: other processes hold 22.8 GiB"}, nil
		}
		return fit.Verdict{Recipe: r}, nil
	}

	if _, err := m.Ensure(context.Background(), "coder-3d", "client:omp"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !slices.Equal(ex.stops, []string{inklingName}) {
		t.Fatalf("stops = %v, want the orphan %s", ex.stops, inklingName)
	}
	want := []string{"rtx-5090-32gb/" + inklingName + " orphan"}
	if got := stoppedEvents(t, dbPath, inklingName); !slices.Equal(got, want) {
		t.Fatalf("stopped events = %v, want %v", got, want)
	}
}

// An orphan under the very name being started (a container still holding "vesta-<name>") is stopped before the
// engine starts, so the new container's name is free.
func TestStartStopsOrphanOfItsOwnName(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{coderName: 0}
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.timing.sampleWait = 10 * time.Millisecond

	if _, err := m.Ensure(context.Background(), "coder-3d", "client:omp"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if !slices.Equal(ex.stops, []string{coderName}) || ex.startCount() != 1 {
		t.Fatalf("stops = %v, starts = %d; want the orphan stopped, then one start", ex.stops, ex.startCount())
	}
}

// A stray the executor reports while the daemon runs is reconciled: an orphan engine of vesta's own is stopped without
// waiting for a start or a restart.
func TestStrayEventStopsOrphan(t *testing.T) {
	ex := newFakeExec()
	m, dbPath := newTestManager(t, ex, "http://127.0.0.1:1")
	startWatch(t, m)
	waitFor(t, "first reconcile", func() bool { return ex.eventCount() > 0 })

	ex.mu.Lock()
	ex.unleased = []string{inklingName, "someone-else"}
	ex.mu.Unlock()
	ex.events <- executor.Event{Kind: executor.EvStray, Detail: "VLLM::EngineCore"}

	waitFor(t, "orphan stopped", func() bool {
		return slices.Contains(stoppedEvents(t, dbPath, inklingName), "rtx-5090-32gb/"+inklingName+" orphan")
	})
	ex.mu.Lock()
	defer ex.mu.Unlock()
	if slices.Contains(ex.stops, "someone-else") {
		t.Fatalf("stops = %v: a name no recipe of this Host has is someone else's", ex.stops)
	}
}

// An idle sampler takes a sample only every few seconds; awaitSample pokes it, so the card is judged on a sample taken
// after the orphan went without waiting for the next idle one.
func TestAwaitSamplePokesTheSampler(t *testing.T) {
	m, _ := newTestManager(t, newFakeExec(), "http://127.0.0.1:1")
	m.timing.sampleWait = 5 * time.Second
	m.timing.pollEvery = time.Millisecond
	pokes := 0
	m.SetSamplePoke(func() {
		pokes++
		_ = m.st.AddSample(telemetry.Sample{At: time.Now(), Host: m.host.Name})
	})
	start := time.Now()
	m.awaitSample(context.Background(), start.Add(-time.Millisecond))
	if pokes != 1 || time.Since(start) > time.Second {
		t.Fatalf("pokes = %d after %v, want 1 poke and an answer from the sample it took", pokes, time.Since(start))
	}
}
