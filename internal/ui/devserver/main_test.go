//go:build uidev

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/launch"
)

// TestFixturesLoadAndRender writes the fixture cookbook and renders one recipe with the real launch.Render. The
// command must be this binary's engine subcommand on the fixture's port.
func TestFixturesLoadAndRender(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	exe := "/usr/local/bin/vesta-devserver"
	root := t.TempDir()
	if err := writeFixtures(root, exe, 18300, fixtureFull); err != nil {
		t.Fatalf("writeFixtures: %v", err)
	}
	cat, err := cookbook.Load(root, "cookbook")
	if err != nil {
		t.Fatalf("cookbook.Load: %v", err)
	}
	if got, want := len(cat.Recipes), len(fakeModels)+len(fleetRecipes); got != want {
		t.Fatalf("recipes = %d, want %d", got, want)
	}
	rec, ok := findRecipe(cat, "inkling-2-mini.dev.256k")
	if !ok {
		t.Fatal("recipe inkling-2-mini.dev.256k not loaded")
	}
	h := config.Host{Name: host, Store: t.TempDir()}
	if err := writeStore(h.Store); err != nil {
		t.Fatal(err)
	}
	spec, url, err := launch.Render(h, cat, rec)
	if err != nil {
		t.Fatalf("launch.Render: %v", err)
	}
	if spec.Argv[0] != exe || spec.Argv[1] != "engine" || !slices.Contains(spec.Argv, "262144") {
		t.Errorf("Argv = %v, want %s engine ... --ctx 262144", spec.Argv, exe)
	}
	if url != "http://127.0.0.1:18301" {
		t.Errorf("URL = %q", url)
	}
	if spec.Name != "inkling-2-mini.dev.256k" {
		t.Errorf("Name = %q", spec.Name)
	}
}

// TestSmallFixturesLoad checks the single and empty fixtures: each loads as a Cookbook, single keeps the recipes on
// this Host's own card and none of a peer's, empty has the one recipe of the Get started card and no alias to run.
func TestSmallFixturesLoad(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for fx, want := range map[string]int{fixtureSingle: len(fakeModels) + len(recipesOf(fixtureSingle)), fixtureMac: len(fakeModels) + len(recipesOf(fixtureMac)), fixtureCPU: len(fakeModels) + len(recipesOf(fixtureCPU)), fixtureEmpty: 1} {
		root := t.TempDir()
		if err := writeFixtures(root, "/usr/local/bin/vesta-devserver", 18300, fx); err != nil {
			t.Fatalf("%s: writeFixtures: %v", fx, err)
		}
		cat, err := cookbook.Load(root, "cookbook")
		if err != nil {
			t.Fatalf("%s: cookbook.Load: %v", fx, err)
		}
		if len(cat.Recipes) != want {
			t.Errorf("%s: recipes = %d, want %d", fx, len(cat.Recipes), want)
		}
		for _, r := range cat.Recipes {
			if r.Card != cardID {
				t.Errorf("%s: recipe %s is on card %s, want only %s", fx, r.ID, r.Card, cardID)
			}
		}
	}
	if n := len(recipesOf(fixtureSingle)); n == 0 || n >= len(fleetRecipes) {
		t.Errorf("single keeps %d of %d fleet recipes, want some but not all", n, len(fleetRecipes))
	}
}

// TestEngineAnswersLoadingThenReady checks the fake engine's readiness contract: 503 while loading, then 200 with
// the model listed as loaded. The Manager's readiness probe depends on exactly this.
func TestEngineAnswersLoadingThenReady(t *testing.T) {
	ready := &atomic.Bool{}
	srv := httptest.NewServer(engineHandler("inkling-2-mini", ready))
	defer srv.Close()

	code, _ := get(t, srv.URL+"/v1/models")
	if code != http.StatusServiceUnavailable {
		t.Fatalf("before ready: status %d, want 503", code)
	}
	ready.Store(true)
	code, body := get(t, srv.URL+"/v1/models")
	if code != http.StatusOK {
		t.Fatalf("after ready: status %d, want 200", code)
	}
	if !strings.Contains(body, `"id":"inkling-2-mini"`) {
		t.Errorf("body %s does not list the model", body)
	}
}

func get(t *testing.T, url string) (int, string) {
	t.Helper()
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, string(b)
}

// TestPortBaseOf checks that the fake engines' ports count from the listen port and stay inside the port range.
func TestPortBaseOf(t *testing.T) {
	if base, err := portBaseOf("127.0.0.1:18400"); err != nil || base != 18400 {
		t.Errorf("portBaseOf(18400) = %d, %v", base, err)
	}
	for _, addr := range []string{"127.0.0.1:0", "127.0.0.1", "127.0.0.1:x", "127.0.0.1:65535"} {
		if _, err := portBaseOf(addr); err == nil {
			t.Errorf("portBaseOf(%q) = nil error", addr)
		}
	}
}

// findRecipe returns the loaded recipe with the given file stem.
func findRecipe(cat *cookbook.Catalog, stem string) (cookbook.Recipe, bool) {
	for _, r := range cat.Recipes {
		if r.Short() == stem {
			return r, true
		}
	}
	return cookbook.Recipe{}, false
}
