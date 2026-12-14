package fit_test

import (
	"strings"
	"testing"

	"github.com/gtrias/vesta/internal/cookbook"
	"github.com/gtrias/vesta/internal/fit"
	"github.com/gtrias/vesta/internal/fit/fittest"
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
