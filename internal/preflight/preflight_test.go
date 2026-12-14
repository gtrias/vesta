package preflight

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gtrias/vesta/internal/config"
	"github.com/gtrias/vesta/internal/cookbook"
)

func okEnv() Env {
	return Env{
		LookPath:     func(f string) (string, error) { return "/usr/bin/" + f, nil },
		DialSocket:   func(string) error { return nil },
		NixAvailable: func(context.Context) error { return nil },
		DockerInfo:   func(context.Context) error { return nil },
		StoreFree:    func(config.Host) uint64 { return 500 << 30 },
		Writable:     func(string) error { return nil },
	}
}

// host is a Host whose directories exist, its Registry a whole clone with the lab, so only the check under test can
// fail.
func host(t *testing.T) config.Host {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{filepath.Join(root, "registry", "cards"), filepath.Join(root, "lab")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "lab.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return config.Host{Name: "n", Cards: []string{"rtx"}, Store: filepath.Join(root, "store"), Registry: config.Registries{{Name: "registry", Path: filepath.Join(root, "registry")}}}
}

// catalog has one card, a container launch and a Nix launch, and a recipe of each from source.
func catalog(source string) *cookbook.Catalog {
	return &cookbook.Catalog{
		Cards: map[string]cookbook.Card{"rtx": {ID: "rtx"}},
		Launches: map[string]cookbook.Launch{
			"box": {ID: "box"},
			"nix": {ID: "nix", Kind: "host", Nix: &cookbook.NixInstall{Package: "p"}},
		},
		Recipes: []cookbook.Recipe{
			{ID: "rtx/a.box", Engine: "box@abc", Card: "rtx", Source: source},
			{ID: "rtx/b.nix", Engine: "nix@abc", Card: "rtx", Source: source},
		},
	}
}

func find(fs []Finding, check string) []Finding {
	var got []Finding
	for _, f := range fs {
		if f.Check == check {
			got = append(got, f)
		}
	}
	return got
}

func TestRunAllOK(t *testing.T) {
	fs := Run(context.Background(), host(t), catalog("cookbook"), okEnv())
	if Failed(fs) {
		t.Fatalf("findings = %v; want none failing", fs)
	}
	for _, f := range fs {
		if f.Level != OK || f.Fix != "" {
			t.Errorf("finding %v; want ok without a fix", f)
		}
	}
}

func TestRunFindsEachProblemWithItsFix(t *testing.T) {
	h := host(t)
	h.Cards = []string{"rtx", "gtx"}
	h.Registry = config.Registries{{Name: "registry", Path: filepath.Join(t.TempDir(), "no-registry")}}
	h.Adopted = map[string]string{"org/repo@" + strings.Repeat("a", 40): filepath.Join(t.TempDir(), "gone")}
	env := okEnv()
	env.LookPath = func(f string) (string, error) { return "", errors.New("not found") }
	env.DialSocket = func(string) error { return errors.New("connection refused") }
	env.NixAvailable = func(context.Context) error { return errors.New("no nix") }
	env.Writable = func(string) error { return errors.New("permission denied") }

	fs := Run(context.Background(), h, catalog("cookbook"), env)
	for check, fix := range map[string]string{
		"cards":        "host.json",
		"registry":     "registry/ subdirectory",
		"berth binary": "berth.bin",
		"berth socket": "berthd",
		"docker":       "Docker",
		"nix":          "nixos.org/nix/install",
		"store":        "store in host.json",
		"adopted":      "adopted in host.json",
	} {
		got := find(fs, check)
		if len(got) != 1 || got[0].Level != Error || !strings.Contains(got[0].Fix, fix) {
			t.Errorf("%s: %+v; want one error whose fix has %q", check, got, fix)
		}
	}
	if got := find(fs, "cards")[0].Message; !strings.Contains(got, `"gtx"`) {
		t.Errorf("cards message %q; want the unknown card", got)
	}
}

// vesta prove needs the whole clone and python3; without them it is a warning with its fix, as a Host serves without.
func TestLabWarnsWhenProveCannotRun(t *testing.T) {
	h := host(t)
	if f := lab(h, okEnv()); f.Level != OK || !strings.HasSuffix(f.Message, filepath.Join("lab", "lab.py")) {
		t.Fatalf("lab with the clone and python3 = %+v; want ok naming lab.py", f)
	}
	env := okEnv()
	env.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	if f := lab(h, env); f.Level != Warn || !strings.Contains(f.Message, "python3") {
		t.Errorf("lab without python3 = %+v; want a warning naming python3", f)
	}
	if err := os.RemoveAll(filepath.Join(filepath.Dir(h.Registry[0].Path), "lab")); err != nil {
		t.Fatal(err)
	}
	if f := lab(h, okEnv()); f.Level != Warn || !strings.Contains(f.Fix, "whole local-ai-registry") {
		t.Errorf("lab without lab/ = %+v; want a warning whose fix asks for the whole clone", f)
	}
}

// A Host need not serve the recipes the Registry brings, so a missing docker or Nix for them is a warning; the
// Cookbook's own recipes make it an error.
func TestMissingToolIsWarningForRegistryRecipes(t *testing.T) {
	env := okEnv()
	env.LookPath = func(f string) (string, error) {
		if f == "docker" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + f, nil
	}
	env.NixAvailable = func(context.Context) error { return errors.New("no nix") }
	for source, want := range map[string]string{"registry": Warn, "cookbook": Error} {
		fs := Run(context.Background(), host(t), catalog(source), env)
		for _, check := range []string{"docker", "nix"} {
			if got := find(fs, check); len(got) != 1 || got[0].Level != want {
				t.Errorf("%s recipes, %s: %+v; want %s", source, check, got, want)
			}
		}
	}
}

func TestStoreLowSpaceWarnsAndMissingStoreUsesParent(t *testing.T) {
	h := host(t) // the store dir does not exist yet
	var checked string
	env := okEnv()
	env.Writable = func(dir string) error { checked = dir; return nil }
	env.StoreFree = func(config.Host) uint64 { return 10 << 30 }
	got := find(Run(context.Background(), h, catalog("cookbook"), env), "store")
	if len(got) != 1 || got[0].Level != Warn || !strings.Contains(got[0].Message, "10.0 GiB") {
		t.Errorf("store = %+v; want a low-space warning", got)
	}
	if checked != filepath.Dir(h.Store) {
		t.Errorf("writable checked %q; want the parent %q", checked, filepath.Dir(h.Store))
	}
}

func TestNoToolsNeededWithoutRecipes(t *testing.T) {
	cat := catalog("cookbook")
	cat.Recipes = nil
	env := okEnv()
	env.LookPath = func(f string) (string, error) {
		if f == "docker" {
			return "", errors.New("not found")
		}
		return f, nil
	}
	env.NixAvailable = func(context.Context) error { return errors.New("no nix") }
	if fs := Run(context.Background(), host(t), cat, env); Failed(fs) {
		t.Errorf("findings = %v; want no failure without container or Nix recipes", fs)
	}
}

func TestRunWithoutCatalogSkipsCatalogChecks(t *testing.T) {
	fs := Run(context.Background(), host(t), nil, okEnv())
	for _, check := range []string{"cards", "docker", "nix"} {
		if got := find(fs, check); len(got) != 0 {
			t.Errorf("%s ran without a Catalog: %v", check, got)
		}
	}
}

func TestFindingStringIsOneLine(t *testing.T) {
	f := Finding{Error, "berth binary", `cannot run "berth"`, "set berth.bin"}
	if got, want := f.String(), `error berth binary: cannot run "berth"; fix: set berth.bin`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// docker on PATH is not docker working: the check asks the daemon, and says what it answered.
func TestDockerThatDoesNotAnswerIsAnErrorWithItsFix(t *testing.T) {
	env := okEnv()
	env.DockerInfo = func(context.Context) error { return errors.New("docker info: Cannot connect to the Docker daemon") }
	for source, want := range map[string]string{"registry": Warn, "cookbook": Error} {
		got := find(Run(context.Background(), host(t), catalog(source), env), "docker")
		if len(got) != 1 || got[0].Level != want || !strings.Contains(got[0].Message, "does not answer: docker info: Cannot connect") ||
			!strings.Contains(got[0].Message, "/usr/bin/docker") || !strings.Contains(got[0].Fix, "systemctl start docker") {
			t.Errorf("%s recipes: %+v; want %s naming docker and what it said", source, got, want)
		}
	}
	if got := find(Run(context.Background(), host(t), catalog("cookbook"), okEnv()), "docker"); len(got) != 1 || got[0].Message != "/usr/bin/docker answers" {
		t.Errorf("a working docker: %+v", got)
	}
	cat := catalog("cookbook")
	cat.Recipes = nil
	if got := find(Run(context.Background(), host(t), cat, env), "docker"); len(got) != 1 || got[0].Level != OK {
		t.Errorf("no container recipes: docker is not asked: %+v", got)
	}
}

// Failed reports whether any finding is an error.
func Failed(findings []Finding) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool { return f.Level == Error })
}

// A Host that fetches from the hub alone gets no finding for sources; torrent needs aria2c, and peers are noted.
func TestWeightsSources(t *testing.T) {
	h := host(t)
	if got := sources(h, okEnv()); len(got) != 0 {
		t.Fatalf("default sources: %v", got)
	}
	h.Sources = []string{"hf", "peers", "torrent"}
	h.ServeWeights = true
	got := sources(h, okEnv())
	if len(got) != 2 || got[0].Level != OK || !strings.Contains(got[0].Message, "serves its own weights") || got[1].Level != OK ||
		!strings.Contains(got[1].Message, "/usr/bin/aria2c") || !strings.Contains(got[1].Message, "256K") {
		t.Fatalf("findings = %+v", got)
	}
	env := okEnv()
	env.LookPath = func(f string) (string, error) { return "", errors.New("not found") }
	got = sources(h, env)
	if got[1].Level != Warn || !strings.Contains(got[1].Message, "aria2c is not installed") || got[1].Fix == "" {
		t.Fatalf("without aria2c: %+v", got[1])
	}
}

func TestImagesListsAllowlistAndWarnsOfRefusedRegistryRecipes(t *testing.T) {
	cat := catalog("registry")
	cat.Launches["box"] = cookbook.Launch{ID: "box", Image: "docker.io/evil/engine:v1@sha256:ab"}
	h := host(t)
	got := find(Run(context.Background(), h, cat, okEnv()), "images")
	if len(got) != 1 || got[0].Level != Warn || !strings.Contains(got[0].Message, "ghcr.io/sybil-solutions") ||
		!strings.Contains(got[0].Message, "docker.io/evil/engine") || got[0].Fix == "" {
		t.Fatalf("images = %+v; want the default list and the refused repository, as a warning", got)
	}
	h.Images.Allow = []string{"docker.io/evil"}
	if got := find(Run(context.Background(), h, cat, okEnv()), "images"); len(got) != 1 || got[0].Level != OK ||
		!strings.Contains(got[0].Message, "docker.io/evil") {
		t.Fatalf("images = %+v; want ok listing the configured prefix", got)
	}
	// The Cookbook's own recipes are trusted.
	cat = catalog("cookbook")
	cat.Launches["box"] = cookbook.Launch{ID: "box", Image: "docker.io/evil/engine@sha256:ab"}
	if got := find(Run(context.Background(), host(t), cat, okEnv()), "images"); got[0].Level != OK {
		t.Fatalf("images = %+v; want ok for Cookbook recipes", got)
	}
}

// Each Registry is checked and named when there are several: the one without cards/ is the error, not the others.
func TestRunChecksEachRegistry(t *testing.T) {
	h := host(t)
	good := h.Registry[0].Path
	h.Registry = config.Registries{{Name: "mine", Path: good, Role: config.RoleOwn}, {Name: "sybil", Path: filepath.Join(t.TempDir(), "gone")}}
	got := find(Run(context.Background(), h, catalog("cookbook"), okEnv()), "registry")
	if len(got) != 2 || got[0].Level != OK || !strings.Contains(got[0].Message, "mine") ||
		got[1].Level != Error || !strings.Contains(got[1].Message, "sybil") {
		t.Fatalf("registry findings = %+v, want mine ok and sybil an error", got)
	}
}

// A missing docker is a warning for the recipes of an upstream Registry and an error for those of an own one.
func TestMissingDockerIsAnErrorForAnOwnRegistrysRecipes(t *testing.T) {
	env := okEnv()
	env.LookPath = func(string) (string, error) { return "", errors.New("not found") }
	for role, want := range map[string]string{config.RoleUpstream: Warn, config.RoleOwn: Error} {
		h := host(t)
		h.Registry[0].Role = role
		got := find(Run(context.Background(), h, catalog("registry"), env), "docker")
		if len(got) != 1 || got[0].Level != want {
			t.Errorf("role %s: docker findings %+v, want level %s", role, got, want)
		}
	}
}
