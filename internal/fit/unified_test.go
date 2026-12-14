package fit_test

import (
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/telemetry"
)

// macCatalog is catalog() whose one card is a 32 GiB Apple Silicon one.
func macCatalog(t *testing.T) *cookbook.Catalog {
	cat := catalog(t, 32, false)
	c := cat.Cards["rtx-5090-32gb"]
	c.Vendor, c.Backend, c.Match.UnifiedMemory = "apple", "metal", true
	cat.Cards["rtx-5090-32gb"] = c
	return cat
}

// Without a sample the catalog's total is the limit rule on the card's memory (two thirds of 32 GiB), not vram_gb.
func TestFitUnifiedUsesTheLimitRule(t *testing.T) {
	cat := macCatalog(t)
	h := host(t)
	putWeights(t, h, 100)

	got, err := fit.Fit(h, fittest.Machine{RAM: 32 * gib, DiskFree: 1 << 40}, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "yes" || got.Memory != "GPU memory" ||
		!strings.Contains(got.Detail, "against 21.3 GiB (no recent sample; GPU memory limit)") {
		t.Fatalf("Fit = %+v", got)
	}
}

// 22 GiB of weights make 24.2 GiB: under the card's 32 GiB, over the 21.3 GiB the GPU may take.
func TestFitUnifiedLimitIsNotTheCardSize(t *testing.T) {
	cat := macCatalog(t)
	h := host(t)
	putWeights(t, h, 22*gib)

	got, err := fit.Fit(h, fittest.Machine{RAM: 32 * gib, DiskFree: 1 << 40}, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "no" {
		t.Fatalf("Fit = %+v, want no", got)
	}
}

// host.json's gpu.memory_limit replaces the rule in the catalog's total.
func TestFitUnifiedHostLimitOverridesTheRule(t *testing.T) {
	cat := macCatalog(t)
	h := host(t)
	h.GPU.MemoryLimit = "28GiB"
	putWeights(t, h, 22*gib)

	got, err := fit.Fit(h, fittest.Machine{RAM: 48 * gib, DiskFree: 1 << 40}, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "yes" || !strings.Contains(got.Detail, "against 28.0 GiB") {
		t.Fatalf("Fit = %+v", got)
	}
}

// GPU memory and RAM are one pool: 20.9 GiB fits the 22 GiB limit, but a 24 GiB Mac keeps 4 GiB for the system.
func TestFitUnifiedSumsGPUAndRAMAgainstRAMLessReserve(t *testing.T) {
	cat := macCatalog(t)
	h := host(t)
	putWeights(t, h, 19*gib) // x 1.10 = 20.9 GiB
	m := fittest.Machine{RAM: 24 * gib, DiskFree: 1 << 40}
	h.GPU.MemoryLimit = "22GiB"

	got, err := fit.Fit(h, m, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "no" || !strings.Contains(got.Detail, "one pool") || !strings.Contains(got.Detail, "4.0 GiB reserve") {
		t.Fatalf("Fit = %+v, want no with the pool reason", got)
	}
	h.GPU.Reserve = "1GiB"
	got, err = fit.Fit(h, m, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "yes" {
		t.Fatalf("Fit with a 1 GiB reserve = %+v, want yes", got)
	}
}

// A Host whose card does not share memory keeps VRAM, whatever its RAM.
func TestFitDedicatedKeepsVRAM(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	putWeights(t, h, 100)
	got, err := fit.Fit(h, fittest.Machine{RAM: 32 * gib, DiskFree: 1 << 40}, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Memory != "" || !strings.Contains(got.Detail, "card total") {
		t.Fatalf("Fit = %+v", got)
	}
}

func unifiedFit(t *testing.T, cat *cookbook.Catalog, m fittest.Machine, mut func(*config.Host)) fit.Answer {
	t.Helper()
	h := host(t)
	if mut != nil {
		mut(&h)
	}
	putWeights(t, h, 100)
	got, err := fit.Fit(h, m, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The sysctl is the limit when host.json says nothing; RAM above 32 GiB takes the three-quarters rule; a limit above
// the RAM is the RAM.
func TestFitUnifiedLimitSources(t *testing.T) {
	cat := macCatalog(t)
	for name, c := range map[string]struct {
		m    fittest.Machine
		mut  func(*config.Host)
		want string
	}{
		"sysctl":   {fittest.Machine{RAM: 32 * gib, WiredLimitMiB: 24 * 1024}, nil, "against 24.0 GiB"},
		"3/4 rule": {fittest.Machine{RAM: 48 * gib}, nil, "against 36.0 GiB"},
		"clamped":  {fittest.Machine{RAM: 32 * gib}, func(h *config.Host) { h.GPU.MemoryLimit = "64GiB" }, "against 32.0 GiB"},
	} {
		m := c.m
		m.DiskFree = 1 << 40
		got := unifiedFit(t, cat, m, c.mut)
		if !strings.Contains(got.Detail, c.want) {
			t.Errorf("%s: Detail = %q, want %q", name, got.Detail, c.want)
		}
	}
}

// With a recent sample the total is the sample's, named GPU memory limit; another process holding it makes the
// Verdict's Card say GPU memory is contested, and a recipe whose GPU and RAM needs outgrow the pool says so on the
// Verdict too, not only in Fit.
func TestVerdictUnified(t *testing.T) {
	cat := macCatalog(t)
	h := host(t)
	putWeights(t, h, 5*gib) // x 1.10 = 5.5 GiB
	st := store(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(time.Second))
	m := fittest.Machine{RAM: 32 * gib, DiskFree: 1 << 40}
	sampleOfHost(t, st, h, at, 20, 21.3, 0)

	got, err := fit.Fit(h, m, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Detail, "GPU memory limit 21.3") {
		t.Errorf("Detail = %q", got.Detail)
	}
	r, _ := cat.Resolve("m.basalt.64k", h.Cards)
	v, err := fit.Of(h, m, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(v.Card, "GPU memory contested: other processes hold") {
		t.Errorf("Card = %q", v.Card)
	}

	// No sample: 19 GiB of weights (20.9 GiB) fit a 22 GiB limit, but with 4 GiB reserve a 24 GiB Mac keeps 20.
	h = host(t)
	h.GPU.MemoryLimit = "22GiB"
	putWeights(t, h, 19*gib)
	v, err = fit.Of(h, fittest.Machine{RAM: 24 * gib, DiskFree: 1 << 40}, cat, store(t), r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(v.Room, "one pool") {
		t.Errorf("Room = %q, want the pool shortfall", v.Room)
	}
	rep := fit.Rooms(h, fittest.Machine{RAM: 24 * gib, DiskFree: 1 << 40}, cat, store(t))
	if !strings.Contains(rep.Why[r.ID], "one pool") {
		t.Errorf("Rooms Why = %q, want the pool shortfall", rep.Why[r.ID])
	}
}

// The RAM measured while the recipe ran counts when it is more than the launch asks for.
func TestUnifiedPoolUsesMeasuredRAMPeak(t *testing.T) {
	cat := macCatalog(t)
	h := host(t)
	putWeights(t, h, 100)
	st := store(t)
	at := time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)
	fit.PinNow(t, at.Add(time.Second))
	ready(t, st, at, 41000, 10*gib)
	if err := st.AddSample(telemetry.Sample{At: at, Host: "alpaca", Deployment: "m.basalt.64k",
		VRAMUsed: 10 * gib, VRAMTotal: 21 * gib, DeploymentVRAM: 10 * gib, RAMUsed: 14 * gib}); err != nil {
		t.Fatal(err)
	}
	// 10 + 14 = 24 GiB against 32 less the 4 GiB reserve = 28: fits; with 20 GiB reserve it does not.
	got, err := fit.Fit(h, fittest.Machine{RAM: 32 * gib, DiskFree: 1 << 40}, cat, st, "m.basalt.64k")
	if err != nil || got.Fits != "yes" {
		t.Fatalf("Fit = %+v, %v", got, err)
	}
	h.GPU.Reserve = "10GiB"
	got, err = fit.Fit(h, fittest.Machine{RAM: 32 * gib, DiskFree: 1 << 40}, cat, st, "m.basalt.64k")
	if err != nil || got.Fits != "no" || !strings.Contains(got.Detail, "one pool") || !strings.Contains(got.Detail, "14.0 GiB RAM") {
		t.Fatalf("Fit = %+v, %v", got, err)
	}
}
