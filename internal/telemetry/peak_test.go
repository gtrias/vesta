package telemetry

import (
	"testing"
	"time"
)

func TestPeakForCombinesEventsAndSamples(t *testing.T) {
	st := openTestStore(t)
	const recipe = "rtx-5090-32gb/inkling-2-mini.basalt.256k"
	const name = "inkling-2-mini.basalt.256k"
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

	events := []Event{
		{At: t0, Kind: KindRequested, Cause: "cli", VRAM: 5 << 30},
		{At: t0.Add(time.Minute), Kind: KindReady, Cause: "cli", LoadMS: 3000, VRAM: 30 << 30},
		{At: t0.Add(2 * time.Hour), Kind: KindReady, Cause: "switch", LoadMS: 1000, VRAM: 31 << 30},
		{At: t0.Add(3 * time.Hour), Kind: KindReady, Cause: "client:omp", LoadMS: 2000, VRAM: 29 << 30},
	}
	for _, e := range events {
		e.Host, e.Deployment, e.Recipe = "alpaca", name, recipe
		if err := st.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}
	// Samples of the recipe's Deployment count. A sample of another Deployment, with no Event naming this recipe,
	// does not.
	samples := []Sample{
		{At: t0.Add(time.Minute), Deployment: name, DeploymentVRAM: 28 << 30, RAMUsed: 40 << 30},
		{At: t0.Add(2 * time.Hour), Deployment: name, DeploymentVRAM: 31<<30 + 512<<20, RAMUsed: 45 << 30},
		{At: t0.Add(2 * time.Hour), Deployment: "other-recipe", DeploymentVRAM: 60 << 30, RAMUsed: 60 << 30},
	}
	for _, x := range samples {
		x.Host = "alpaca"
		if err := st.AddSample(x); err != nil {
			t.Fatal(err)
		}
	}

	p, ok, err := st.PeakFor(recipe)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Fatal("PeakFor found no data for the recipe")
	}
	want := Peak{VRAM: 31<<30 + 512<<20, RAM: 45 << 30, LoadMS: 2000, Runs: 3, Last: t0.Add(3 * time.Hour)}
	if p.VRAM != want.VRAM || p.RAM != want.RAM || p.LoadMS != want.LoadMS || p.Runs != want.Runs || !p.Last.Equal(want.Last) {
		t.Fatalf("PeakFor = %+v, want %+v", p, want)
	}
}

func TestPeakForWithoutReadyEvent(t *testing.T) {
	st := openTestStore(t)
	const recipe = "rtx-5090-32gb/inkling-2-mini.basalt.256k"
	if err := st.AddEvent(Event{At: time.Unix(1_800_000_000, 0), Host: "alpaca", Deployment: "inkling-2-mini.basalt.256k", Recipe: recipe, Kind: KindRequested, Cause: "cli"}); err != nil {
		t.Fatal(err)
	}
	p, ok, err := st.PeakFor(recipe)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || p.Runs != 0 || p.LoadMS != 0 || !p.Last.IsZero() {
		t.Fatalf("PeakFor = %+v, ok=%v; want ok with no runs", p, ok)
	}
}

func TestPeakForUnknownRecipe(t *testing.T) {
	st := openTestStore(t)
	p, ok, err := st.PeakFor("rtx-5090-32gb/nothing")
	if err != nil {
		t.Fatal(err)
	}
	if ok || p != (Peak{}) {
		t.Fatalf("PeakFor = %+v, ok=%v; want zero Peak and ok=false", p, ok)
	}
}

func TestMedian(t *testing.T) {
	cases := []struct {
		in   []int64
		want int64
	}{
		{nil, 0},
		{[]int64{5}, 5},
		{[]int64{3000, 1000}, 2000},
		{[]int64{3000, 1000, 2000}, 2000},
		{[]int64{4000, 1000, 3000, 2000}, 2500},
	}
	for _, c := range cases {
		if got := median(c.in); got != c.want {
			t.Errorf("median(%v) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestPeakForSurvivesRollup(t *testing.T) {
	st := openTestStore(t)
	const recipe = "rtx-5090-32gb/inkling-2-mini.basalt.256k"
	const name = "inkling-2-mini.basalt.256k"
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	if err := st.AddEvent(Event{At: t0.Add(time.Minute), Host: "alpaca", Deployment: name, Recipe: recipe, Kind: KindReady, Cause: "cli", LoadMS: 3000, VRAM: 30 << 30}); err != nil {
		t.Fatal(err)
	}
	samples := []Sample{
		{At: t0.Add(time.Minute), GPU: 0, VRAMUsed: 28 << 30, VRAMTotal: 32 << 30, DeploymentVRAM: 28 << 30, RAMUsed: 40 << 30, RAMTotal: 64 << 30},
		{At: t0.Add(time.Minute + 20*time.Second), GPU: 0, VRAMUsed: 31 << 30, VRAMTotal: 32 << 30, DeploymentVRAM: 31<<30 + 512<<20, RAMUsed: 45 << 30, RAMTotal: 64 << 30},
		{At: t0.Add(time.Minute + 40*time.Second), GPU: 0, VRAMUsed: 30 << 30, VRAMTotal: 32 << 30, DeploymentVRAM: 30 << 30, RAMUsed: 42 << 30, RAMTotal: 64 << 30},
	}
	for _, x := range samples {
		x.Host, x.Deployment = "alpaca", name
		if err := st.AddSample(x); err != nil {
			t.Fatal(err)
		}
	}
	want := Peak{VRAM: 31<<30 + 512<<20, RAM: 45 << 30, LoadMS: 3000, Runs: 1, Last: t0.Add(time.Minute)}

	if err := st.rollupBefore(t0.Add(time.Hour), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m'`); n != 1 {
		t.Fatalf("1m rows = %d, want 1", n)
	}

	p, ok, err := st.PeakFor(recipe)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || p.VRAM != want.VRAM || p.RAM != want.RAM || p.LoadMS != want.LoadMS || p.Runs != want.Runs || !p.Last.Equal(want.Last) {
		t.Fatalf("PeakFor after rollup = %+v, ok=%v; want %+v", p, ok, want)
	}
}

func TestPeakForIgnoresClaimEvents(t *testing.T) {
	st := openTestStore(t)
	const recipe = "rtx-5090-32gb/inkling-2-mini.basalt.256k"
	const name = "inkling-2-mini.basalt.256k"
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	for _, e := range []Event{
		{At: t0, Host: "alpaca", Deployment: name, Recipe: recipe, Kind: KindReady, Cause: "cli", VRAM: 20 << 30, LoadMS: 2000},
		{At: t0.Add(time.Minute), Host: "alpaca", Kind: KindClaimStarted, Cause: "claim:steam-game"},
		{At: t0.Add(2 * time.Minute), Host: "alpaca", Kind: KindClaimEnded, Cause: "claim:steam-game"},
	} {
		if err := st.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}

	p, ok, err := st.PeakFor(recipe)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || p.Runs != 1 || p.LoadMS != 2000 || p.VRAM != 20<<30 || !p.Last.Equal(t0) {
		t.Fatalf("PeakFor = %+v, ok=%v; want the one run only", p, ok)
	}
}

// A prove run records the peak it measured past load (the first long batch) as a measured event: PeakFor takes it as
// the recipe's VRAM peak, so Fit judges the card on it, but it is not a run of its own.
func TestPeakForTakesMeasuredPeakWithoutCountingARun(t *testing.T) {
	st := openTestStore(t)
	const recipe = "rtx-5090-32gb/qwen4-35b-a3b.basalt.1024k"
	const name = "qwen4-35b-a3b.basalt.1024k"
	t0 := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	for _, e := range []Event{
		{At: t0, Host: "alpaca", Deployment: name, Recipe: recipe, Kind: KindReady, Cause: "cli", VRAM: 27 << 30, LoadMS: 9000},
		{At: t0.Add(10 * time.Minute), Host: "alpaca", Deployment: name, Recipe: recipe, Kind: KindMeasured, Cause: CauseProve, VRAM: 30 << 30},
	} {
		if err := st.AddEvent(e); err != nil {
			t.Fatal(err)
		}
	}

	p, ok, err := st.PeakFor(recipe)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || p.VRAM != 30<<30 || p.Runs != 1 || !p.Last.Equal(t0) {
		t.Fatalf("PeakFor = %+v, ok=%v; want the measured 30 GiB peak and the one run", p, ok)
	}
}

// The peak a prove run measured is the most its Deployment held in the run's window on this Host: samples before or
// after the run, of another Deployment, or of another Host do not count.
func TestDeploymentPeakVRAMReadsTheRunWindow(t *testing.T) {
	st := openTestStore(t)
	const name = "qwen4-35b-a3b.basalt.1024k"
	t0 := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	for _, x := range []Sample{
		{At: t0.Add(-time.Minute), Host: "alpaca", Deployment: name, DeploymentVRAM: 31 << 30}, // an earlier run
		{At: t0.Add(time.Minute), Host: "alpaca", Deployment: name, DeploymentVRAM: 27 << 30},
		{At: t0.Add(5 * time.Minute), Host: "alpaca", Deployment: name, DeploymentVRAM: 30 << 30}, // the long batch
		{At: t0.Add(5 * time.Minute), Host: "alpaca", Deployment: "other", DeploymentVRAM: 32 << 30},
		{At: t0.Add(5 * time.Minute), Host: "vicuna", Deployment: name, DeploymentVRAM: 23 << 30},
		{At: t0.Add(11 * time.Minute), Host: "alpaca", Deployment: name, DeploymentVRAM: 31 << 30}, // after the run
	} {
		if err := st.AddSample(x); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.DeploymentPeakVRAM("alpaca", name, t0, t0.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got != 30<<30 {
		t.Fatalf("DeploymentPeakVRAM = %d, want the 30 GiB of the run's window", got)
	}
	if got, err := st.DeploymentPeakVRAM("alpaca", "never-ran", t0, t0.Add(10*time.Minute)); err != nil || got != 0 {
		t.Fatalf("DeploymentPeakVRAM of a Deployment with no samples = %d, %v; want 0", got, err)
	}
}
