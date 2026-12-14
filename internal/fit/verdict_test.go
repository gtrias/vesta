package fit_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/install/mark"
)

// The Registry proof says the launch needs 16 GiB RAM and 25.9 GiB disk: a Host short of either does not fit.
func TestFitRegistryShortOfRoom(t *testing.T) {
	cases := map[string]struct {
		room    fittest.Machine
		weights bool // the weights are already on the Host
		fits    string
		reason  string
	}{
		"short of RAM":                {room: fittest.Machine{RAM: 8 * gib, DiskFree: 100 * gib}, fits: "no", reason: "needs 16 GiB RAM; alpaca has 8 GiB"},
		"short of disk":               {room: fittest.Machine{RAM: 64 * gib, DiskFree: 10 * gib}, fits: "no", reason: "needs 25.9 GiB disk for its weights; alpaca has 10 GiB free"},
		"short of disk, weights here": {room: fittest.Machine{RAM: 64 * gib, DiskFree: 10 * gib}, weights: true, fits: "yes"},
		"enough":                      {room: fittest.Machine{RAM: 16 * gib, DiskFree: 26 * gib}, weights: true, fits: "yes"},
		"unknown room never says no":  {weights: true, fits: "yes"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			cat := catalog(t, 32, true)
			h := host(t)
			if c.weights {
				putWeights(t, h, 100)
			}

			got, err := fit.Fit(h, c.room, cat, store(t), "m.basalt.64k")
			if err != nil {
				t.Fatal(err)
			}
			if got.Fits != c.fits || got.Source != "registry" {
				t.Fatalf("Fit = %+v, want %s from registry", got, c.fits)
			}
			if c.reason != "" && !strings.HasSuffix(got.Detail, "; "+c.reason) {
				t.Fatalf("Detail = %q, want it to end with %q", got.Detail, c.reason)
			}
		})
	}
}

// The estimate also says no when the launch's needs do not fit, even without the weights to estimate from.
func TestFitEstimateShortOfRAM(t *testing.T) {
	needs := `[{"repo":"org/m","revision":"` + rev + `","at":"/models/m","layout":"dir","files":"m.basalt"}],"needs":{"host_ram_gb":48}`
	cat := catalogFor(t, 32, needs, nil)
	h := host(t)
	putWeights(t, h, 100)

	got, err := fit.Fit(h, fittest.Machine{RAM: 31 * gib}, cat, store(t), "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "no" || got.Source != "estimate" || got.Detail != "needs 48 GiB RAM; alpaca has 31 GiB" {
		t.Fatalf("Fit = %+v", got)
	}
}

// A recipe that ran on this Host fits whatever its needs say.
func TestFitMeasuredIgnoresNeeds(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	st := store(t)
	ready(t, st, time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local), 41000, 20*gib)
	putWeights(t, h, 100)

	got, err := fit.Fit(h, fittest.Machine{RAM: 8 * gib}, cat, st, "m.basalt.64k")
	if err != nil {
		t.Fatal(err)
	}
	if got.Fits != "yes" || got.Source != "measured" {
		t.Fatalf("Fit = %+v", got)
	}
}

// Rooms judges every recipe on the Host's cards: the cookbook recipe takes its needs from the Registry proof, and a
// Host short of RAM says so before it says what is not installed.
func TestRooms(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	short := fittest.Machine{RAM: 8 * gib, DiskFree: 100 * gib}

	got := fit.Rooms(h, short, cat, nil).Why
	want := map[string]string{recipeID: "needs 16 GiB RAM; alpaca has 8 GiB", regRecipe: "needs 16 GiB RAM; alpaca has 8 GiB"}
	if len(got) != len(want) || got[recipeID] != want[recipeID] || got[regRecipe] != want[regRecipe] {
		t.Fatalf("Rooms = %v, want %v", got, want)
	}
	// Too little RAM hides the install from Why, not from Installed.
	if got := fit.Rooms(h, short, cat, nil).Installed; got[recipeID] || got[regRecipe] || len(got) != 2 {
		t.Fatalf("Installed with no weights = %v, want both false", got)
	}
	roomy := fittest.Machine{RAM: 64 * gib, DiskFree: 100 * gib}
	if got := fit.Rooms(h, roomy, cat, nil).Why; got[recipeID] != "not installed on alpaca: run vesta install m.basalt.64k" || len(got) != 2 {
		t.Fatalf("with room, weights not fetched: %v", got)
	}
	putWeights(t, h, 100)
	if got := fit.Rooms(h, roomy, cat, nil).Why; got[recipeID] != "" || got[regRecipe] != "" || len(got) != 2 {
		t.Fatalf("with room: %v", got)
	}
	if got := fit.Rooms(h, short, cat, nil).Installed; !got[recipeID] || !got[regRecipe] {
		t.Fatalf("Installed with the weights in the store = %v, want both true", got)
	}
	h.Cards = []string{"rtx-3090-24gb"}
	if got := fit.Rooms(h, roomy, cat, nil).Why; len(got) != 0 {
		t.Fatalf("no recipe on the Host's cards: %v", got)
	}
}

// A recipe that reached Ready on the Host passes its RAM and disk needs there, not a missing install.
func TestRoomsRanHere(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	st := store(t)
	ready(t, st, time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local), 41000, 20*gib)
	short := fittest.Machine{RAM: 8 * gib, DiskFree: 100 * gib}
	if got := fit.Rooms(h, short, cat, st).Why[recipeID]; got != "not installed on alpaca: run vesta install m.basalt.64k" {
		t.Fatalf("ran here, weights not in the store: %q", got)
	}
	putWeights(t, h, 100)
	if got := fit.Rooms(h, short, cat, st).Why; got[recipeID] != "" || got[regRecipe] != "needs 16 GiB RAM; alpaca has 8 GiB" {
		t.Fatalf("ran here, installed: %v; want it to pass its needs, the recipe that did not run to keep them", got)
	}
}

func TestRealMachineReadsThisMachine(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: fit.Real reads RAM from /proc/meminfo (macOS Host, slice 3)")
	}
	h := config.Host{Store: t.TempDir() + "/not/yet/made"}
	r := fit.Real.Room(h)
	if r.RAM < 256<<20 || r.DiskFree == 0 {
		t.Fatalf("Real.Room = %+v: want this machine's RAM and the free disk of the store's nearest existing parent", r)
	}
	if fit.Real.HasStorePath(h.Store) || !fit.Real.HasStorePath(t.TempDir()) {
		t.Fatal("HasStorePath: want whether the path exists")
	}
}

// resolve is the recipe name resolves to on h.
func resolve(t *testing.T, cat *cookbook.Catalog, h config.Host, name string) cookbook.Recipe {
	t.Helper()
	r, err := cat.Resolve(name, h.Cards)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A start is refused for want of RAM until the recipe has once reached Ready on the Host; a launch that does not
// render is ErrNoLaunch, for the render to refuse.
func TestOfRoom(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	st := store(t)
	short := fittest.Machine{RAM: 8 * gib, DiskFree: 100 * gib}
	r := resolve(t, cat, h, "m.basalt.64k")

	if v, err := fit.Of(h, short, cat, st, r); err != nil || v.Room != "needs 16 GiB RAM; alpaca has 8 GiB" {
		t.Fatalf("Of = %+v, %v", v, err)
	}
	ready(t, st, time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local), 41000, 20*gib)
	if v, err := fit.Of(h, short, cat, st, r); err != nil || v.Room != "" {
		t.Fatalf("after a Ready here: Of = %+v, %v", v, err)
	}
	r.Engine = "no-such-launch@abc"
	if _, err := fit.Of(h, short, cat, nil, r); !errors.Is(err, fit.ErrNoLaunch) {
		t.Fatalf("a launch that does not render: %v", err)
	}
}

// Room comes before the install in Why: installing does not make RAM.
func TestWhyRoomBeforeInstall(t *testing.T) {
	cat := catalog(t, 32, true)
	h := host(t)
	r := resolve(t, cat, h, "m.basalt.64k")
	v, err := fit.Of(h, fittest.Machine{RAM: 8 * gib}, cat, nil, r)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(v.Installed(), fit.ErrNotInstalled) || v.Why() != "needs 16 GiB RAM; alpaca has 8 GiB" {
		t.Fatalf("Installed = %v, Why = %q", v.Installed(), v.Why())
	}
}

// Weights of the store must be installed, and are listed when they are not; adopted ones are taken as they are.
func TestOfStoreWeights(t *testing.T) {
	cat := catalog(t, 32, false)
	h := host(t)
	r := resolve(t, cat, h, "m.basalt.64k")
	v, err := fit.Of(h, roomy, cat, nil, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Installed(); !errors.Is(err, fit.ErrNotInstalled) || len(v.Missing) != 1 || v.Missing[0].Repo != "org/m" ||
		err.Error() != "weights org/m@"+rev+" not in the store: not installed" {
		t.Fatalf("not fetched: Missing %v, Installed %v", v.Missing, err)
	}

	adopted := t.TempDir()
	if err := os.WriteFile(filepath.Join(adopted, "m.basalt"), []byte("w"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.Adopted = map[string]string{"org/m@" + rev: adopted}
	if v, err := fit.Of(h, roomy, cat, nil, r); err != nil || v.Installed() != nil || len(v.Missing) != 0 {
		t.Fatalf("adopted: %+v, %v", v, err)
	}
	h.Adopted = map[string]string{"org/m@" + rev: filepath.Join(adopted, "gone")}
	if v, err := fit.Of(h, roomy, cat, nil, r); err != nil || v.Installed() != nil {
		t.Fatalf("an adopted directory is never vesta's to install: %+v, %v", v, err)
	}
}

// A Nix launch is installed when its mark names its pinned store path and preparation, and that path is in the Nix
// store. vesta install counts the disk its preparation will fill.
func TestOfNixEngine(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const out = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-p"
	cat := catalogFor(t, 32, `[],"nix":{"package":"p","prepare":["${nix}/bin/prep"]},"install":"nix:`+out+`","needs":{"host_ram_gb":8,"disk_gb":50}`, nil)
	h := host(t)
	r := resolve(t, cat, h, "m.basalt.64k")
	l, err := cat.Launch(r)
	if err != nil {
		t.Fatal(err)
	}
	m := fittest.Machine{RAM: 64 * gib, DiskFree: 10 * gib, StorePaths: []string{out}}
	installed := func(m fit.Machine) error {
		t.Helper()
		v, err := fit.Of(h, m, cat, nil, r)
		if err != nil {
			t.Fatal(err)
		}
		return v.Installed()
	}

	const why = "not installed on alpaca: run vesta install m.basalt.64k"
	if got := fit.Rooms(h, m, cat, nil).Why[recipeID]; got != why {
		t.Fatalf("no mark: Rooms = %q, want %q", got, why)
	}
	if a, err := fit.Fit(h, m, cat, store(t), "m.basalt.64k"); err != nil || a.Fits != "no" || !strings.HasPrefix(a.Detail, why) {
		t.Fatalf("no mark: Fit = %+v, %v", a, err)
	}
	v, err := fit.Of(h, m, cat, nil, r)
	if err != nil || v.Room != "" {
		t.Fatalf("Of = %+v, %v: a launch with no weights listed has them here", v, err)
	}
	if why := v.InstallRoom(0); !strings.HasPrefix(why, "needs 50 GiB disk for its preparation in ") ||
		!strings.HasSuffix(why, "; alpaca has 10 GiB free") {
		t.Fatalf("InstallRoom = %q: vesta install counts the disk its preparation will fill", why)
	}

	write := func(mk mark.Mark) {
		t.Helper()
		if err := mark.Write(l.ID, mk); err != nil {
			t.Fatal(err)
		}
	}
	write(mark.Mark{Out: "/nix/store/0000-p-old", Prepare: l.Nix.Prepare})
	if err := installed(m); !errors.Is(err, fit.ErrNotInstalled) || !strings.Contains(err.Error(), "/nix/store/0000-p-old") {
		t.Fatalf("a mark of another store path: %v", err)
	}
	write(mark.Mark{Out: out})
	if err := installed(m); !errors.Is(err, fit.ErrNotInstalled) || !strings.Contains(err.Error(), "preparation") {
		t.Fatalf("a mark of another preparation: %v", err)
	}
	fittest.Installed(t, l)
	if err := installed(m); err != nil {
		t.Fatalf("installed as pinned: %v", err)
	}
	if got := fit.Rooms(h, m, cat, nil).Why[recipeID]; got != "" {
		t.Fatalf("installed: Rooms = %q", got)
	}
	if a, _ := fit.Fit(h, m, cat, store(t), "m.basalt.64k"); strings.Contains(a.Detail, "not installed") {
		t.Fatalf("installed: Fit = %+v", a)
	}
	gone := m
	gone.StorePaths = nil
	if err := installed(gone); !errors.Is(err, fit.ErrNotInstalled) || !strings.Contains(err.Error(), "not in the Nix store") {
		t.Fatalf("a store path collected since: %v", err)
	}

	if err := os.WriteFile(filepath.Join(mark.RunDir(l.ID), ".vesta-install.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := fit.Of(h, m, cat, nil, r); err == nil || errors.Is(err, fit.ErrNotInstalled) {
		t.Fatalf("a corrupt mark is an error of its own: %v", err)
	}
	if got := fit.Rooms(h, m, cat, nil).Why[recipeID]; !strings.Contains(got, "install mark of basalt-x") {
		t.Fatalf("a corrupt mark: Rooms = %q, want the error as the reason", got)
	}

	unpinned := catalogFor(t, 32, `[],"nix":{"package":"p"},"install":"git clone x"`, nil)
	v, err = fit.Of(h, m, unpinned, nil, resolve(t, unpinned, h, "m.basalt.64k"))
	if err != nil || !errors.Is(v.Installed(), fit.ErrNotInstalled) || !strings.Contains(v.Installed().Error(), "pins no store path") {
		t.Fatalf("a launch that pins no store path: %+v, %v", v.Installed(), err)
	}
}

// The card check counts the memory other processes hold on the card (the sample's usage less its Deployment's),
// not the card's total; the cause names who holds it and what the recipe needs. A small peak fits the same card.
func TestVerdictCardBlocked(t *testing.T) {
	at := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	fit.PinNow(t, at.Add(40*time.Second))
	cat := catalog(t, 32, false)
	h := host(t)
	st := store(t)
	putWeights(t, h, 10*gib) // the estimate is 11 GiB
	r := resolve(t, cat, h, "m.basalt.64k")

	// No sample: the fallback for the free memory is the card total, which is room for 11 GiB.
	v, err := fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	if v.Card != "" {
		t.Fatalf("Card = %q, want empty without a recent sample", v.Card)
	}

	// Other processes hold 28 GiB of a 32 GiB card: 4 GiB free, and the 11 GiB estimate does not fit.
	sampleOfHost(t, st, h, at, 30, 32, 2)
	v, err = fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	want := "card contested: other processes hold 28.0 GiB; m.basalt.64k needs 11.0 GiB free"
	if v.Card != want {
		t.Fatalf("Card = %q, want %q", v.Card, want)
	}

	// A recipe whose peak is 2 GiB fits the same card: the needs of a measured recipe, not the estimate.
	ready(t, st, at, 41000, 2*gib)
	v, err = fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	if v.Card != "" {
		t.Fatalf("Card after a 2 GiB Ready = %q, want empty", v.Card)
	}

	// A peak that does not fit is named the same way, with the peak as the need.
	ready(t, st, at.Add(48*time.Second), 41000, 24*gib)
	v, err = fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	want = "card contested: other processes hold 28.0 GiB; m.basalt.64k needs 24.0 GiB free"
	if v.Card != want {
		t.Fatalf("Card = %q, want %q", v.Card, want)
	}
}

// A Deployment's own VRAM trails the card's usage by a sample or two while it loads (its lease reads it later), which
// reads as other processes for that long. The card check takes the least other VRAM of the samples within 10 s of the
// latest, so the lag does not refuse a start; an older sample does not count.
func TestVerdictCardOtherIsTheLeastOfRecentSamples(t *testing.T) {
	at := time.Date(2026, 12, 7, 13, 35, 44, 0, time.UTC)
	fit.PinNow(t, at.Add(time.Second))
	cat := catalog(t, 24, false)
	h := host(t)
	st := store(t)
	ready(t, st, at.Add(-time.Hour), 30000, 23*gib)
	r := resolve(t, cat, h, "m.basalt.64k")

	sampleOfHost(t, st, h, at.Add(-20*time.Second), 0, 24, 0) // outside the window
	sampleOfHost(t, st, h, at, 22.5, 24, 20)                  // 2.5 GiB of the engine not in its lease yet
	v, err := fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	if want := "card contested: other processes hold 2.5 GiB; m.basalt.64k needs 23.0 GiB free"; v.Card != want {
		t.Fatalf("Card = %q, want %q: a sample 20 s older than the latest does not count", v.Card, want)
	}

	sampleOfHost(t, st, h, at.Add(-3*time.Second), 20, 24, 20) // the lease and the card agreed 3 s before
	v, err = fit.Of(h, roomy, cat, st, r)
	if err != nil {
		t.Fatal(err)
	}
	if v.Card != "" {
		t.Fatalf("Card = %q, want empty: the least other VRAM within 10 s is 0", v.Card)
	}
}

// vesta install checks each use of disk on the filesystem it lands on: the weights in the store, a preparation in the
// run directory, a Nix build in the Nix store; uses on one filesystem add up.
func TestInstallRoomChecksEachFilesystem(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const out = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-p"
	cat := catalogFor(t, 32, `[],"nix":{"package":"p","prepare":["${nix}/bin/prep"]},"install":"nix:`+out+`","needs":{"disk_gb":50}`, nil)
	h := host(t)
	r := resolve(t, cat, h, "m.basalt.64k")
	runDir := mark.RunDir("basalt-x")
	disk := func(free uint64, dev uint64) fit.Disk { return fit.Disk{Free: free * gib, Dev: dev} }
	why := func(m fittest.Machine, fetch uint64) string {
		t.Helper()
		v, err := fit.Of(h, m, cat, nil, r)
		if err != nil {
			t.Fatal(err)
		}
		return v.InstallRoom(fetch * gib)
	}
	built := []string{out}

	// The preparation's 50 GiB go to the run directory's disk, whatever the store's has.
	m := fittest.Machine{StorePaths: built, Disks: map[string]fit.Disk{h.Store: disk(500, 1), runDir: disk(40, 2)}}
	if got, want := why(m, 0), "needs 50 GiB disk for its preparation in "+runDir+"; alpaca has 40 GiB free"; got != want {
		t.Fatalf("run dir short: %q, want %q", got, want)
	}
	m.Disks[runDir] = disk(60, 2)
	if got := why(m, 0); got != "" {
		t.Fatalf("run dir roomy: %q", got)
	}
	// The weights still to fetch go to the store's disk, by their actual size.
	if got, want := why(m, 600), "needs 600 GiB disk for its weights; alpaca has 500 GiB free"; got != want {
		t.Fatalf("weights: %q, want %q", got, want)
	}
	// On one disk the weights and the preparation add up.
	m.Disks[runDir] = disk(60, 1)
	m.Disks[h.Store] = disk(60, 1)
	want := "needs 70 GiB disk (its weights 20 + its preparation in " + runDir + " 50); alpaca has 60 GiB free"
	if got := why(m, 20); got != want {
		t.Fatalf("one disk: %q, want %q", got, want)
	}
	// A package the Nix store lacks asks it for room to build: 8 GiB unless the launch says.
	m.StorePaths = nil
	m.Disks = map[string]fit.Disk{h.Store: disk(500, 1), runDir: disk(500, 1), "/nix": disk(5, 3)}
	if got, want := why(m, 0), "needs 8 GiB disk for its Nix build in /nix/store; alpaca has 5 GiB free"; got != want {
		t.Fatalf("nix short: %q, want %q", got, want)
	}
	m.Disks["/nix"] = disk(9, 3)
	if got := why(m, 0); got != "" {
		t.Fatalf("nix roomy: %q", got)
	}
	// A disk that cannot be read never says no.
	if got := why(fittest.Machine{StorePaths: built, Disks: map[string]fit.Disk{runDir: {}}}, 0); got != "" {
		t.Fatalf("unknown disk: %q", got)
	}
}

// A launch with no needs.disk_gb is told its weights' size by the caller, which reads it from the hub.
func TestWantsFetchSize(t *testing.T) {
	h := host(t)
	for _, c := range []struct {
		weights, tail string
		want          bool
	}{
		{launchWeights, "", true},
		{launchWeights, `,"needs":{"disk_gb":20}`, false},
		{launchWeights, `,"nix":{"package":"p","prepare":["x"]},"install":"nix:/nix/store/0123456789abcdfghijklmnpqrsvwxyz-p","needs":{"disk_gb":20}`, true},
		{"[]", "", false},
	} {
		cat := catalogFor(t, 32, c.weights+c.tail, nil)
		v, err := fit.Of(h, roomy, cat, nil, resolve(t, cat, h, "m.basalt.64k"))
		if err != nil {
			t.Fatal(err)
		}
		if got := v.WantsFetchSize(); got != c.want {
			t.Errorf("%s%s: WantsFetchSize = %v, want %v", c.weights, c.tail, got, c.want)
		}
	}
	cat := catalogFor(t, 32, launchWeights, nil)
	v, _ := fit.Of(h, fittest.Machine{DiskFree: 10 * gib}, cat, nil, resolve(t, cat, h, "m.basalt.64k"))
	if got, want := v.InstallRoom(30*gib), "needs 30 GiB disk for its weights; alpaca has 10 GiB free"; got != want {
		t.Fatalf("InstallRoom = %q, want %q", got, want)
	}
}

// A container launch is installed when its pinned image is pulled: docker has it, or vesta install said it pulled it.
func TestOfContainerImage(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const ref = "img@sha256:abc"
	cat := catalogFor(t, 32, `[],"kind":"","image":"img:v1@sha256:abc"`, nil)
	h := host(t)
	r := resolve(t, cat, h, "m.basalt.64k")
	l, err := cat.Launch(r)
	if err != nil {
		t.Fatal(err)
	}
	installed := func(m fittest.Machine) error {
		t.Helper()
		v, err := fit.Of(h, m, cat, nil, r)
		if err != nil {
			t.Fatal(err)
		}
		return v.Installed()
	}
	none := fittest.Machine{Images: []string{}}
	if err := installed(none); !errors.Is(err, fit.ErrNotInstalled) || !strings.Contains(err.Error(), "image "+ref+" is not pulled") {
		t.Fatalf("no image: %v", err)
	}
	if got := fit.Rooms(h, none, cat, nil); got.Installed[recipeID] || got.Why[recipeID] != "not installed on alpaca: run vesta install m.basalt.64k" {
		t.Fatalf("Rooms = %+v", got)
	}
	if a, err := fit.Fit(h, none, cat, store(t), "m.basalt.64k"); err != nil || a.Fits != "no" || !strings.Contains(a.Detail, "not installed") {
		t.Fatalf("Fit = %+v, %v", a, err)
	}
	if err := installed(fittest.Machine{Images: []string{ref}}); err != nil {
		t.Fatalf("docker has it: %v", err)
	}
	if err := installed(fittest.Machine{Images: []string{"other@sha256:abc"}}); !errors.Is(err, fit.ErrNotInstalled) {
		t.Fatalf("another image: %v", err)
	}
	if err := mark.Write(l.ID, mark.Mark{Image: "img@sha256:old", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := installed(none); !errors.Is(err, fit.ErrNotInstalled) {
		t.Fatalf("a mark of another image: %v", err)
	}
	if err := mark.Write(l.ID, mark.Mark{Image: ref, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := installed(none); err != nil {
		t.Fatalf("a mark of the pinned image: %v", err)
	}
}

// Real.Disk reads the filesystem of the nearest existing parent of a path vesta has not made yet.
func TestRealDisk(t *testing.T) {
	dir := t.TempDir()
	got, want := fit.Real.Disk(filepath.Join(dir, "not", "made")), fit.Real.Disk(dir)
	if got.Free == 0 || got != want {
		t.Fatalf("Disk = %+v, want the parent's %+v", got, want)
	}
	if got := fit.Real.Disk(""); got != (fit.Disk{}) {
		t.Fatalf("Disk of no path = %+v", got)
	}
}

// Real.HasImage is false only when docker says there is no such image: no answer says nothing, and says there.
func TestRealHasImage(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
case "$5" in
  *absent*) echo "Error response from daemon: No such image: $5" >&2; exit 1 ;;
  *down*) echo "Cannot connect to the Docker daemon" >&2; exit 1 ;;
esac
echo sha256:abc
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for ref, want := range map[string]bool{"img@sha256:present": true, "img@sha256:absent": false, "img@sha256:down": true} {
		if got := fit.Real.HasImage(ref); got != want {
			t.Errorf("HasImage(%s) = %v, want %v", ref, got, want)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if !fit.Real.HasImage("img@sha256:nodocker") {
		t.Error("without docker nothing is known of an image: it counts as there")
	}
}
