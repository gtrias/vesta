package cookbook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Registry format drift: scripts/registrydrift.sh runs TestRegistryDrift against a fresh clone of the Registry (CI,
// daily). Outside it the test skips; TestUnknownKeys keeps the key check itself honest on a fixture.
//
//	VESTA_DRIFT_REGISTRY  the clone's registry/ directory
//	VESTA_DRIFT_RENDER    a directory written by testdata/render/gen.sh with ALL=1 and OUT set

// ignoredKeys is testdata/registry-ignored-keys.json: the top-level keys of each kind of Registry file that Vesta
// knowingly does not read.
type ignoredKeys struct {
	Launch []string `json:"launch"`
	Recipe []string `json:"recipe"`
	Card   []string `json:"card"`
}

// jsonKeys is the set of top-level keys v's struct type reads.
func jsonKeys(v any) map[string]bool {
	keys := map[string]bool{}
	rt := reflect.TypeOf(v)
	for i := range rt.NumField() {
		if name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ","); name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}

// unknownKeys lists, as "<kind> <file>: <key>", the top-level keys of the Registry's launches (frozen ones; template
// profiles are Vesta's engine profiles), recipes and cards under dir that neither the Go types read nor ignored allows.
func unknownKeys(t *testing.T, dir string, ignored ignoredKeys) []string {
	t.Helper()
	var out []string
	scan := func(kind, sub string, known map[string]bool, allowed []string, skip func(map[string]any) bool) {
		err := forEachJSON(filepath.Join(dir, sub), func(p string, b []byte) error {
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				return err
			}
			if skip != nil && skip(m) {
				return nil
			}
			rel, _ := filepath.Rel(dir, p)
			for _, k := range slices.Sorted(mapKeys(m)) {
				if !known[k] && !slices.Contains(allowed, k) {
					out = append(out, kind+" "+filepath.ToSlash(rel)+": "+k)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	isProfile := func(m map[string]any) bool { return m["defaults"] != nil }
	for _, sub := range []string{"launches", "engines"} {
		scan("launch", sub, jsonKeys(Launch{}), ignored.Launch, isProfile)
	}
	scan("recipe", "recipes", jsonKeys(Recipe{}), ignored.Recipe, nil)
	scan("card", "cards", jsonKeys(Card{}), ignored.Card, nil)
	return out
}

func mapKeys(m map[string]any) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func readIgnored(t *testing.T, path string) ignoredKeys {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var ig ignoredKeys
	if err := json.Unmarshal(b, &ig); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return ig
}

func TestUnknownKeys(t *testing.T) {
	dir := filepath.Join("testdata", "drift", "registry")
	got := unknownKeys(t, dir, ignoredKeys{})
	if want := []string{"launch launches/l1.json: surprise"}; !slices.Equal(got, want) {
		t.Fatalf("unknown keys %q, want %q", got, want)
	}
	if got := unknownKeys(t, dir, ignoredKeys{Launch: []string{"surprise"}}); len(got) != 0 {
		t.Fatalf("an allowed key was reported: %q", got)
	}
}

func TestRegistryDrift(t *testing.T) {
	reg := os.Getenv("VESTA_DRIFT_REGISTRY")
	if reg == "" {
		t.Skip("VESTA_DRIFT_REGISTRY is not set (scripts/registrydrift.sh sets it)")
	}
	if _, err := Load(reg, "registry"); err != nil {
		t.Errorf("the Registry no longer loads: %v", err)
	}
	if unknown := unknownKeys(t, reg, readIgnored(t, filepath.Join("testdata", "registry-ignored-keys.json"))); len(unknown) > 0 {
		t.Errorf("keys Vesta neither reads nor lists in testdata/registry-ignored-keys.json:\n  %s", strings.Join(unknown, "\n  "))
	}
	if render := os.Getenv("VESTA_DRIFT_RENDER"); render != "" {
		checkRender(t, render, true)
	}
}

// A launch asking for resource limits, a prepare step or a companion container is refused, not started without them.
func TestLaunchRefusesWhatVestaDoesNotApply(t *testing.T) {
	for key, body := range map[string]string{
		"resources": `{"memoryBytes": 1}`, "prepare": `{"at": "/nvx"}`, "companion": `{"image": "x"}`,
	} {
		l, err := parseLaunch([]byte(`{"id":"l","` + key + `":` + body + `}`))
		if err != nil {
			t.Fatal(err)
		}
		c := &Catalog{Launches: map[string]Launch{"l": l}}
		r := Recipe{Engine: "l@000000000000"}
		if _, err := c.Launch(r); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: Launch error %v, want one naming it", key, err)
		}
		if msgs := c.CheckRecipe(r); !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, key) }) {
			t.Errorf("%s: CheckRecipe did not report it: %q", key, msgs)
		}
	}
}
