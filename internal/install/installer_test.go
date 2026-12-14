package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/install/mark"
)

const (
	card    = "rtx-3090-24gb"
	testOut = "/nix/store/5n89s7534bd7c8zarvrjyxxdah72cmiw-strata-0.1.40.3"
	rev40   = "ed59f92082b1e93c0e96d60a8b11aab089b52f09"
)

// fakeNix builds by linking outLink at out (or at built, when set).
type fakeNix struct {
	out, built  string
	unavailable bool
	builds      int
}

func (f *fakeNix) Available(context.Context) error {
	if f.unavailable {
		return ErrNoNix
	}
	return nil
}

func (f *fakeNix) Build(_ context.Context, flake, pkg, outLink string, log io.Writer) (string, error) {
	f.builds++
	fmt.Fprintf(log, "fake build %s#%s\n", flake, pkg)
	path := f.out
	if f.built != "" {
		path = f.built
	}
	if err := os.MkdirAll(filepath.Dir(outLink), 0o755); err != nil {
		return "", err
	}
	_ = os.Remove(outLink)
	return path, os.Symlink(path, outLink)
}

func (f *fakeNix) Eval(context.Context, string, string) (string, error) { return f.out, nil }

// installer returns an Installer over one Nix launch ("strata", recipe m.strata.128k) with prepare, a host launch
// without nix or weights ("vllm", recipe m.vllm.64k), a container launch with weights of the store ("coder", recipe
// m.coder.64k) and one with an image to pull ("box", recipe m.box.64k). Its machine has room to spare and testOut in its Nix store; its fetch installs the weights it is given
// (fittest.PutWeights) and counts in fetched.
func installer(t *testing.T, nix Runner, prepare ...string) *Installer {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cat := &cookbook.Catalog{
		Cards: map[string]cookbook.Card{card: {ID: card}},
		Launches: map[string]cookbook.Launch{
			"strata": {ID: "strata", Kind: "host", Install: "nix:" + testOut,
				Nix: &cookbook.NixInstall{Package: "strata-0_1_40_3-sm86", Prepare: prepare}},
			"vllm":  {ID: "vllm", Kind: "host", Command: []string{"vllm"}},
			"coder": {ID: "coder", Image: "llama@sha256:abc", Weights: []cookbook.Weights{coderWeights}},
			"box":   {ID: "box", Image: "ghcr.io/x/box:v1@sha256:abc"},
		},
		Recipes: []cookbook.Recipe{
			{ID: card + "/m.strata.128k", Engine: "strata@abc", Card: card},
			{ID: card + "/m.vllm.64k", Engine: "vllm@abc", Card: card},
			{ID: card + "/m.coder.64k", Engine: "coder@abc", Card: card},
			{ID: card + "/m.box.64k", Engine: "box@abc", Card: card},
		},
	}
	h := config.Host{Name: "vicuna", Cards: []string{card}, Cookbook: t.TempDir(), Store: t.TempDir()}
	i := New(context.Background(), h, cookbook.NewLive(cat), nix)
	i.machine = fittest.Machine{StorePaths: []string{testOut}}
	i.remaining = func(context.Context, config.Host, cookbook.Weights) (uint64, error) { return 0, errors.New("no hub") }
	i.fetch = func(_ context.Context, h config.Host, w cookbook.Weights, log io.Writer) error {
		fetched.Add(1)
		fmt.Fprintf(log, "fake fetch %s\n", w.Repo)
		fittest.PutWeights(t, h, w, nil)
		return nil
	}
	fetched.Store(0)
	return i
}

var coderWeights = cookbook.Weights{Repo: "org/coder", Revision: rev40, At: "/models/coder", Files: cookbook.OneOrMany{"*.gguf"}}

// fetched counts the installer's fetches.
var fetched atomic.Int32

// wait polls until the install of name stops running.
func wait(t *testing.T, i *Installer, name string) Status {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := i.Status(name)
		if err != nil {
			t.Fatal(err)
		}
		if !st.Running() {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("install of %s still running", name)
	return Status{}
}

func TestInstallBuildsPreparesAndMarks(t *testing.T) {
	nix := &fakeNix{out: testOut}
	i := installer(t, nix, "/bin/sh", "-c", `echo "prepared with $0" >> prepared.txt; echo hello from prepare`, "${nix}")

	st, err := i.Start("m.strata.128k", false)
	if err != nil || !st.Running() || st.Launch != "strata" {
		t.Fatalf("Start = %+v, %v", st, err)
	}
	if st := wait(t, i, "m.strata.128k"); st.Phase != PhaseDone || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	m, ok, err := mark.Read("strata")
	if err != nil || !ok || m.Out != testOut || len(m.Prepare) != 4 {
		t.Fatalf("mark = %+v %v %v", m, ok, err)
	}
	if link, _ := os.Readlink(mark.OutLink("strata")); link != testOut {
		t.Fatalf("gcroot -> %q", link)
	}
	b, _ := os.ReadFile(filepath.Join(mark.RunDir("strata"), "prepared.txt"))
	if string(b) != "prepared with "+testOut+"\n" {
		t.Fatalf("prepare ran with %q: ${nix} is the store path, cwd the run dir", b)
	}
	text, next, err := i.Log("m.strata.128k", 0)
	if err != nil || !strings.Contains(text, "fake build path:") || !strings.Contains(text, "hello from prepare") ||
		!strings.Contains(text, "strata installed") {
		t.Fatalf("log = %q, %v", text, err)
	}
	if more, _, _ := i.Log("m.strata.128k", next); more != "" {
		t.Fatalf("log from the end = %q", more)
	}

	// Installed: a second request answers at once, and force runs the preparation again.
	if st, err := i.Start("m.strata.128k", false); err != nil || st.Phase != PhaseDone || !st.Already {
		t.Fatalf("again: %+v, %v", st, err)
	}
	if _, err := i.Start("m.strata.128k", true); err != nil {
		t.Fatal(err)
	}
	wait(t, i, "m.strata.128k")
	if b, _ := os.ReadFile(filepath.Join(mark.RunDir("strata"), "prepared.txt")); strings.Count(string(b), "prepared") != 2 {
		t.Fatalf("force: %q", b)
	}
}

func TestInstallRefusesAnotherStorePath(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, built: "/nix/store/0000-strata-newer"}, "/bin/sh", "-c", "true")
	if _, err := i.Start("m.strata.128k", false); err != nil {
		t.Fatal(err)
	}
	st := wait(t, i, "m.strata.128k")
	if st.Phase != PhaseFailed || !strings.Contains(st.Error, "the package changed") ||
		!strings.Contains(st.Error, "vesta cookbook pin strata") {
		t.Fatalf("status = %+v", st)
	}
	if _, ok, _ := mark.Read("strata"); ok {
		t.Fatal("a mark after a changed package")
	}
	if _, err := os.Lstat(mark.OutLink("strata")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the gcroot of the wrong package stays: %v", err)
	}
}

func TestInstallFailingPrepareLeavesNoMark(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut}, "/bin/sh", "-c", "echo boom; exit 3")
	if _, err := i.Start("m.strata.128k", false); err != nil {
		t.Fatal(err)
	}
	st := wait(t, i, "m.strata.128k")
	if st.Phase != PhaseFailed || !strings.Contains(st.Error, "exit status 3") {
		t.Fatalf("status = %+v", st)
	}
	if _, ok, _ := mark.Read("strata"); ok {
		t.Fatal("a mark after a failed preparation")
	}
}

func TestInstallCancel(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut}, "/bin/sh", "-c", "sleep 30 & wait")
	if _, err := i.Start("m.strata.128k", false); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for st, _ := i.Status("m.strata.128k"); st.Phase != PhasePreparing; st, _ = i.Status("m.strata.128k") {
		if time.Now().After(deadline) {
			t.Fatal("never preparing")
		}
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	st, err := i.Cancel("m.strata.128k")
	if err != nil || st.Phase != PhaseFailed || st.Error != "cancelled" {
		t.Fatalf("Cancel = %+v, %v", st, err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("cancel took %v: the preparation's own children must stop too", time.Since(start))
	}
	if _, ok, _ := mark.Read("strata"); ok {
		t.Fatal("a mark after a cancel")
	}
}

func TestInstallRefusals(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut}, "/bin/sh", "-c", "sleep 30")
	if _, err := i.Start("m.vllm.64k", false); !errors.Is(err, ErrNothing) {
		t.Fatalf("a launch without nix: %v", err)
	}
	if _, err := i.Start("m.strata.128k", false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = i.Cancel("m.strata.128k") })
	if st, err := i.Start("m.strata.128k", false); err != nil || !st.Running() {
		t.Fatalf("the same install again answers its status: %+v, %v", st, err)
	}
	other := i.cat.Current()
	other.Launches["strata2"] = cookbook.Launch{ID: "strata2", Kind: "host", Install: "nix:" + testOut,
		Nix: &cookbook.NixInstall{Package: "p"}}
	other.Recipes = append(other.Recipes, cookbook.Recipe{ID: card + "/m2.strata.128k", Engine: "strata2@abc", Card: card})
	if _, err := i.Start("m2.strata.128k", false); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second launch while one installs: %v", err)
	}

	noNix := installer(t, &fakeNix{out: testOut, unavailable: true})
	if _, err := noNix.Start("m.strata.128k", false); !errors.Is(err, ErrNoNix) {
		t.Fatalf("no Nix: %v", err)
	}
	// The strata launch needs 75 GiB of disk, which its preparation fills, and the Host has 10 GiB free.
	short := installer(t, &fakeNix{out: testOut})
	sl := short.cat.Current().Launches["strata"]
	sl.Raw = map[string]any{"needs": map[string]any{"disk_gb": json.Number("75")}}
	short.cat.Current().Launches["strata"] = sl
	short.machine = fittest.Machine{DiskFree: 10 << 30, StorePaths: []string{testOut}}
	if _, err := short.Start("m.strata.128k", false); !errors.Is(err, ErrShortfall) ||
		!strings.Contains(err.Error(), "needs 75 GiB disk for its weights; vicuna has 10 GiB free") {
		t.Fatalf("no room: %v", err)
	}
	if st, err := short.Status("m.strata.128k"); err != nil || st.Phase != PhaseNone {
		t.Fatalf("never installed: %+v, %v", st, err)
	}
}

// A Nix launch with weights of the store: fetched first, built, linked into the run dir, then prepared; --force builds
// and prepares again without fetching what is installed.
func TestInstallWeightsThenEngine(t *testing.T) {
	nix := &fakeNix{out: testOut}
	i := installer(t, nix, "/bin/sh", "-c", "test -e weights/.vesta-weights.json && echo linked >> seen.txt")
	cat := i.cat.Current()
	l := cat.Launches["strata"]
	l.Weights = []cookbook.Weights{{Repo: "org/strata", Revision: rev40, At: "weights", Files: cookbook.OneOrMany{"Q2_0/*"}}}
	cat.Launches["strata"] = l

	st, err := i.Start("m.strata.128k", false)
	if err != nil || st.Phase != PhaseFetching {
		t.Fatalf("Start = %+v, %v; want fetching first", st, err)
	}
	if st := wait(t, i, "m.strata.128k"); st.Phase != PhaseDone {
		t.Fatalf("status = %+v", st)
	}
	log, _, _ := i.Log("m.strata.128k", 0)
	if f, b := strings.Index(log, "fake fetch org/strata"), strings.Index(log, "fake build"); f < 0 || b < f {
		t.Fatalf("log = %q: want the fetch before the build", log)
	}
	if b, _ := os.ReadFile(filepath.Join(mark.RunDir("strata"), "seen.txt")); string(b) != "linked\n" {
		t.Fatalf("the preparation saw %q: want the weights linked at weights/", b)
	}
	if err := installed(t, i, "m.strata.128k"); err != nil {
		t.Fatalf("after install: %v", err)
	}
	if _, err := i.Start("m.strata.128k", true); err != nil {
		t.Fatal(err)
	}
	wait(t, i, "m.strata.128k")
	if fetched.Load() != 1 || nix.builds != 2 {
		t.Fatalf("force: %d fetches, %d builds; want 1 and 2", fetched.Load(), nix.builds)
	}
}

// A container launch's weights of the store are installed by vesta install too; it needs no Nix.
func TestInstallContainerWeights(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, unavailable: true})
	if err := installed(t, i, "m.coder.64k"); !errors.Is(err, fit.ErrNotInstalled) {
		t.Fatalf("before: %v", err)
	}
	if st, err := i.Start("m.coder.64k", false); err != nil || st.Phase != PhaseFetching {
		t.Fatalf("Start = %+v, %v", st, err)
	}
	if st := wait(t, i, "m.coder.64k"); st.Phase != PhaseDone || fetched.Load() != 1 {
		t.Fatalf("status = %+v, %d fetches", st, fetched.Load())
	}
	if st, err := i.Start("m.coder.64k", false); err != nil || !st.Already {
		t.Fatalf("again: %+v, %v", st, err)
	}
}

// installed is the Host's Fit of name as i sees it: nil when it is installed.
func installed(t *testing.T, i *Installer, name string) error {
	t.Helper()
	cat := i.cat.Current()
	r, err := cat.Resolve(name, i.host.Cards)
	if err != nil {
		t.Fatal(err)
	}
	v, err := fit.Of(i.host, i.machine, cat, nil, r)
	if err != nil {
		t.Fatal(err)
	}
	return v.Installed()
}

// Without nix on PATH the error says how to get it, so the first install on a new Host does not need the README.
func TestNixRunnerWithoutNixNamesTheFix(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := NixRunner{}.Available(context.Background())
	if !errors.Is(err, ErrNoNix) || !strings.Contains(err.Error(), "nixos.org/nix/install") {
		t.Errorf("err = %v; want ErrNoNix with the install command", err)
	}
}

// fakeDocker writes a docker command that logs its arguments to calls and runs body for "pull"; "info" answers (or not,
// when infoFails). It returns the command's path and the file the calls go to.
func fakeDocker(t *testing.T, infoFails bool, pull string) (bin, calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	info := "exit 0"
	if infoFails {
		info = `echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock" >&2; exit 1`
	}
	script := "#!/bin/sh\necho \"$@\" >> " + calls + "\ncase \"$1\" in\ninfo) " + info + " ;;\npull)\n" + pull + "\n;;\nesac\n"
	bin = filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, calls
}

func callsOf(t *testing.T, calls string) []string {
	t.Helper()
	b, _ := os.ReadFile(calls)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

// vesta install pulls a container launch's pinned image, the one docker run is given, writes its progress to the log and
// leaves a mark that makes the launch installed; installed, it answers at once, and --force pulls again.
func TestInstallPullsImage(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, unavailable: true})
	i.machine = fittest.Machine{Images: []string{}}
	bin, calls := fakeDocker(t, false, `echo "abc: Pulling fs layer"; echo "abc: Pull complete"; echo "Status: Downloaded newer image for $2"`)
	i.docker = bin
	if err := installed(t, i, "m.box.64k"); !errors.Is(err, fit.ErrNotInstalled) {
		t.Fatalf("before: %v", err)
	}
	st, err := i.Start("m.box.64k", false)
	if err != nil || st.Phase != PhasePulling || st.Launch != "box" {
		t.Fatalf("Start = %+v, %v; want pulling, and no Nix needed", st, err)
	}
	if st := wait(t, i, "m.box.64k"); st.Phase != PhaseDone || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	log, _, _ := i.Log("m.box.64k", 0)
	for _, want := range []string{"vesta install: pulling ghcr.io/x/box@sha256:abc\n", "abc: Pulling fs layer\n", "abc: Pull complete\n",
		"Downloaded newer image for ghcr.io/x/box@sha256:abc\n", "box installed"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log = %q; want %q", log, want)
		}
	}
	if got := strings.Join(callsOf(t, calls), ";"); got != "info --format {{.ServerVersion}};pull ghcr.io/x/box@sha256:abc" {
		t.Fatalf("docker calls = %q", got)
	}
	m, ok, err := mark.Read("box")
	if err != nil || !ok || m.Image != "ghcr.io/x/box@sha256:abc" {
		t.Fatalf("mark = %+v %v %v", m, ok, err)
	}
	if err := installed(t, i, "m.box.64k"); err != nil {
		t.Fatalf("after the pull: %v", err)
	}
	if st, err := i.Start("m.box.64k", false); err != nil || !st.Already || st.Phase != PhaseDone {
		t.Fatalf("again: %+v, %v", st, err)
	}
	if _, err := i.Start("m.box.64k", true); err != nil {
		t.Fatal(err)
	}
	wait(t, i, "m.box.64k")
	if n := strings.Count(strings.Join(callsOf(t, calls), ";")+";", "pull "); n != 2 {
		t.Fatalf("%d pulls after force, want 2", n)
	}
}

// A container launch with weights of the store fetches them first, then pulls the image.
func TestInstallFetchesThenPulls(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, unavailable: true})
	i.machine = fittest.Machine{Images: []string{}}
	i.docker, _ = fakeDocker(t, false, "echo pulled")
	if st, err := i.Start("m.coder.64k", false); err != nil || st.Phase != PhaseFetching {
		t.Fatalf("Start = %+v, %v; want fetching first", st, err)
	}
	if st := wait(t, i, "m.coder.64k"); st.Phase != PhaseDone {
		t.Fatalf("status = %+v", st)
	}
	log, _, _ := i.Log("m.coder.64k", 0)
	if f, p := strings.Index(log, "fake fetch org/coder"), strings.Index(log, "pulling llama@sha256:abc"); f < 0 || p < f {
		t.Fatalf("log = %q: want the fetch before the pull", log)
	}
}

func TestInstallPullFailureAndCancel(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, unavailable: true})
	i.machine = fittest.Machine{Images: []string{}}
	i.docker, _ = fakeDocker(t, false, `echo "Error response from daemon: manifest unknown" >&2; exit 1`)
	if _, err := i.Start("m.box.64k", false); err != nil {
		t.Fatal(err)
	}
	st := wait(t, i, "m.box.64k")
	if st.Phase != PhaseFailed || !strings.Contains(st.Error, "docker pull: exit status 1") {
		t.Fatalf("status = %+v", st)
	}
	if log, _, _ := i.Log("m.box.64k", 0); !strings.Contains(log, "manifest unknown") || !strings.Contains(log, "failed:") {
		t.Fatalf("log = %q", log)
	}
	if _, ok, _ := mark.Read("box"); ok {
		t.Fatal("a mark after a failed pull")
	}

	i.docker, _ = fakeDocker(t, false, "sleep 30 & wait")
	if _, err := i.Start("m.box.64k", false); err != nil {
		t.Fatal(err)
	}
	for st, _ := i.Status("m.box.64k"); st.Phase != PhasePulling; st, _ = i.Status("m.box.64k") {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	st, err := i.Cancel("m.box.64k")
	if err != nil || st.Phase != PhaseFailed || st.Error != "cancelled" || time.Since(start) > 5*time.Second {
		t.Fatalf("Cancel = %+v, %v after %v", st, err, time.Since(start))
	}
	if _, ok, _ := mark.Read("box"); ok {
		t.Fatal("a mark after a cancelled pull")
	}
}

// A pull needs docker to answer, and says what docker said when it does not.
func TestInstallPullNeedsDocker(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, unavailable: true})
	i.machine = fittest.Machine{Images: []string{}}
	i.docker, _ = fakeDocker(t, true, "")
	if _, err := i.Start("m.box.64k", false); !errors.Is(err, ErrNoDocker) || !strings.Contains(err.Error(), "Cannot connect to the Docker daemon") {
		t.Fatalf("docker down: %v", err)
	}
	if st, err := i.Status("m.box.64k"); err != nil || st.Phase != PhaseNone {
		t.Fatalf("never installed: %+v, %v", st, err)
	}
}

// With no needs.disk_gb, the room check counts the weights by the size the hub gives, less what is on disk; a launch
// that says its disk_gb is believed without asking the hub.
func TestInstallRoomUsesTheHubsSizes(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut, unavailable: true})
	i.machine = fittest.Machine{DiskFree: 10 << 30}
	i.docker, _ = fakeDocker(t, false, "")
	var asked int
	i.remaining = func(context.Context, config.Host, cookbook.Weights) (uint64, error) { asked++; return 30 << 30, nil }
	if _, err := i.Start("m.coder.64k", false); !errors.Is(err, ErrShortfall) ||
		!strings.Contains(err.Error(), "needs 30 GiB disk for its weights; vicuna has 10 GiB free") {
		t.Fatalf("no room: %v", err)
	}
	if st, err := i.Status("m.coder.64k"); err != nil || st.Phase != PhaseNone || fetched.Load() != 0 {
		t.Fatalf("nothing was fetched: %+v, %v", st, err)
	}

	cat := i.cat.Current()
	l := cat.Launches["coder"]
	l.Raw = map[string]any{"needs": map[string]any{"disk_gb": json.Number("5")}}
	cat.Launches["coder"] = l
	asked = 0
	if st, err := i.Start("m.coder.64k", false); err != nil || st.Phase != PhaseFetching || asked != 0 {
		t.Fatalf("disk_gb says 5 GiB: %+v, %v, asked the hub %d times", st, err, asked)
	}
	wait(t, i, "m.coder.64k")

	// A hub that does not answer leaves the check to the fetch, which reports it.
	l.Raw = nil
	cat.Launches["coder"] = l
	i.remaining = func(context.Context, config.Host, cookbook.Weights) (uint64, error) { return 0, errors.New("hub down") }
	if _, err := i.Start("m.coder.64k", true); err != nil {
		t.Fatalf("an unknown size never says no: %v", err)
	}
	wait(t, i, "m.coder.64k")
}

// --source fetches from that source alone: the fetch gets a Host whose sources are only it; an unknown one is refused
// before anything starts.
func TestInstallFromOneSource(t *testing.T) {
	i := installer(t, &fakeNix{out: testOut})
	cat := i.cat.Current()
	l := cat.Launches["strata"]
	l.Weights = []cookbook.Weights{{Repo: "org/strata", Revision: rev40, At: "weights", Files: cookbook.OneOrMany{"Q2_0/*"}}}
	cat.Launches["strata"] = l
	i.host.Sources = []string{"hf", "peers"}
	var got []string
	put := i.fetch
	i.fetch = func(ctx context.Context, h config.Host, w cookbook.Weights, log io.Writer) error {
		got = h.Sources
		return put(ctx, h, w, log)
	}
	if _, err := i.StartFrom("m.strata.128k", false, "ipfs"); !errors.Is(err, ErrUnknownSource) {
		t.Fatalf("unknown source: %v", err)
	}
	if _, err := i.StartFrom("m.strata.128k", false, "torrent"); err != nil {
		t.Fatal(err)
	}
	if st := wait(t, i, "m.strata.128k"); st.Phase != PhaseDone {
		t.Fatalf("status = %+v", st)
	}
	if len(got) != 1 || got[0] != "torrent" || len(i.host.Sources) != 2 {
		t.Fatalf("the fetch saw sources %v, the Installer's Host has %v", got, i.host.Sources)
	}
}
