package cookbook

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const testRev = "4f0da7ac82069f402dc4efe401c40374c288350a"

const cardJSON = `{"id":"rtx-5090-32gb","name":"GeForce RTX 5090","vendor":"nvidia","backend":"nvidia","vram_gb":32,"bandwidth_gb_s":1792}`

const containerLaunchJSON = `{
  "id": "llama.cpp-test",
  "engine": "llama.cpp",
  "image": "llama-server:latest@sha256:abcdef",
  "entrypoint": "/app/llama-server",
  "args": ["-m", "x.gguf"],
  "port": 8080,
  "weights": [{"repo": "ccore/Model", "revision": "` + testRev + `", "at": "/models/coder", "layout": "dir", "files": ""}],
  "ctx": 65536,
  "seqs": 1,
  "vision": false,
  "backend": "nvidia"
}`

const recipeJSON = `{"model":"m","weights":"ccore/Model@` + testRev + `","engine":"llama.cpp-test@abcdef","set":{},"card":"rtx-5090-32gb","proof":[]}`

// writeTree writes files (relative path -> content) under a fresh temp dir and returns its root.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestOneOrManyForms(t *testing.T) {
	cases := map[string]OneOrMany{
		`"/app/llama-server"`: {"/app/llama-server"},
		`["a","b"]`:           {"a", "b"},
		`""`:                  nil,
		`null`:                nil,
	}
	for in, want := range cases {
		var got OneOrMany
		if err := json.Unmarshal([]byte(in), &got); err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", in, got, want)
		}
	}
}

func TestLoadAndResolve(t *testing.T) {
	root := writeTree(t, map[string]string{
		"cards/nvidia/rtx-5090-32gb.json":                  cardJSON,
		"launches/llama.cpp-test.json":                     containerLaunchJSON,
		"drafts/nvidia/rtx-5090-32gb/m.llama.cpp.64k.json": recipeJSON,
		"vesta/aliases.json":                               `{"coder": "rtx-5090-32gb/m.llama.cpp.64k"}`,
		"vesta/dialects.json":                              `{"llama.cpp-test": "llamacpp-inkling"}`,
		"models.json":                                      `{"models": {"m": {"name": "M"}}}`,
	})
	c, err := Load(root, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	if c.Cards["rtx-5090-32gb"].VRAMGB != 32 {
		t.Fatalf("card not loaded: %+v", c.Cards)
	}
	l := c.Launches["llama.cpp-test"]
	if !slices.Equal(l.Entrypoint, OneOrMany{"/app/llama-server"}) {
		t.Fatalf("entrypoint = %v", l.Entrypoint)
	}
	if len(l.Weights) != 1 || len(l.Weights[0].Files) != 0 {
		t.Fatalf("weights = %+v", l.Weights)
	}
	if l.Raw == nil {
		t.Fatal("Raw not set")
	}
	if len(c.Recipes) != 1 {
		t.Fatalf("recipes = %d, want 1", len(c.Recipes))
	}
	r := c.Recipes[0]
	if r.ID != "rtx-5090-32gb/m.llama.cpp.64k" || !r.Draft || r.Source != "cookbook" {
		t.Fatalf("recipe = %+v", r)
	}
	if r.Short() != "m.llama.cpp.64k" || r.LaunchID() != "llama.cpp-test" || r.PinPrefix() != "abcdef" || r.Proven() {
		t.Fatalf("recipe helpers wrong: short=%q launch=%q pin=%q proven=%v",
			r.Short(), r.LaunchID(), r.PinPrefix(), r.Proven())
	}
	if c.Models["m"]["name"] != "M" {
		t.Fatalf("models = %v", c.Models)
	}
	if c.Dialects["llama.cpp-test"] != "llamacpp-inkling" {
		t.Fatalf("dialects = %v", c.Dialects)
	}

	for _, name := range []string{"coder", "rtx-5090-32gb/m.llama.cpp.64k", "m.llama.cpp.64k"} {
		got, err := c.Resolve(name, []string{"rtx-5090-32gb"})
		if err != nil {
			t.Fatalf("Resolve(%q): %v", name, err)
		}
		if got.ID != "rtx-5090-32gb/m.llama.cpp.64k" {
			t.Fatalf("Resolve(%q) = %q", name, got.ID)
		}
	}
	if _, err := c.Resolve("m.llama.cpp.64k", []string{"other-card"}); err == nil {
		t.Fatal("short name on an unlisted card: want error")
	}
	if got := c.AliasFor("rtx-5090-32gb/m.llama.cpp.64k"); got != "coder" {
		t.Fatalf("AliasFor = %q, want coder", got)
	}
	if got := c.AliasesFor("rtx-5090-32gb/m.llama.cpp.64k"); len(got) != 1 || got[0] != "coder" {
		t.Fatalf("AliasesFor = %v, want [coder]", got)
	}
	if got := c.AliasFor("nothing"); got != "" {
		t.Fatalf("AliasFor(nothing) = %q, want empty", got)
	}
}

func TestMergeCookbookWins(t *testing.T) {
	cook := &Catalog{
		Cards:    map[string]Card{},
		Launches: map[string]Launch{"x": {ID: "x", Image: "cook"}},
		Aliases:  map[string]string{"a": "r/one"},
		Dialects: map[string]string{"x": "basalt"},
		Models:   map[string]map[string]any{},
	}
	reg := &Catalog{
		Cards:    map[string]Card{},
		Launches: map[string]Launch{"x": {ID: "x", Image: "reg"}, "y": {ID: "y"}},
		Aliases:  map[string]string{"zz": "r/two"},
		Dialects: map[string]string{},
		Models:   map[string]map[string]any{},
	}
	m := Merge(cook, reg)
	if m.Launches["x"].Image != "cook" || m.Launches["y"].ID != "y" {
		t.Fatalf("launches = %+v", m.Launches)
	}
	if _, ok := m.Aliases["zz"]; ok {
		t.Fatal("registry alias leaked into merged catalog")
	}
	if m.Dialects["x"] != "basalt" {
		t.Fatalf("dialects = %v", m.Dialects)
	}
}

func TestLoadNamesFileOnDecodeError(t *testing.T) {
	for _, name := range []string{"cards/bad.json", "launches/bad.json", "recipes/m/bad.json", "drafts/m/bad.json"} {
		root := writeTree(t, map[string]string{name: `{"id": `})
		_, err := Load(root, "cookbook")
		want := filepath.Join(root, name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v, want it to name %s", name, err, want)
		}
	}
}

func TestLoadLaunchWithoutIDNamesFile(t *testing.T) {
	root := writeTree(t, map[string]string{"launches/noid.json": `{"engine": "llama.cpp"}`})
	_, err := Load(root, "cookbook")
	want := filepath.Join(root, "launches/noid.json")
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v, want it to name %s", err, want)
	}
}

func TestResolveRefusesRecipeOnOtherCard(t *testing.T) {
	c := &Catalog{
		Cards:   map[string]Card{"rtx-5090-32gb": {ID: "rtx-5090-32gb"}},
		Recipes: []Recipe{{ID: "other-card/m.llama.cpp.64k", Card: "other-card"}},
		Aliases: map[string]string{"elsewhere": "other-card/m.llama.cpp.64k"},
	}
	for _, name := range []string{"elsewhere", "other-card/m.llama.cpp.64k"} {
		_, err := c.Resolve(name, []string{"rtx-5090-32gb"})
		if !errors.Is(err, ErrNoRecipe) {
			t.Fatalf("Resolve(%q) = %v; want ErrNoRecipe", name, err)
		}
		if !strings.Contains(err.Error(), "not on this host") {
			t.Fatalf("Resolve(%q) = %v; want the card named", name, err)
		}
	}
}

// Proven needs a proof that is not withdrawn. The withdrawn proof is decoded from the Registry's own JSON shape.
func TestProven(t *testing.T) {
	var withdrawn Proof
	if err := json.Unmarshal([]byte(`{"at":"2026-10-07","on":"issue89","gates":"","tps":null,"withdrawn":true,"reason":"OOM"}`), &withdrawn); err != nil {
		t.Fatal(err)
	}
	if !withdrawn.Withdrawn {
		t.Fatal("withdrawn proof: Withdrawn = false")
	}
	proof := Proof{At: "2026-11-30", Gates: "pass"}
	cases := map[string]struct {
		r    Recipe
		want bool
	}{
		"no proof":            {Recipe{}, false},
		"only withdrawn":      {Recipe{Proof: []Proof{withdrawn}}, false},
		"withdrawn and proof": {Recipe{Proof: []Proof{withdrawn, proof}}, true},
		"draft":               {Recipe{Draft: true, Proof: []Proof{proof}}, false},
	}
	for name, c := range cases {
		if got := c.r.Proven(); got != c.want {
			t.Errorf("%s: Proven() = %v, want %v", name, got, c.want)
		}
	}
}

func TestLoadRefusesUnknownKeysInVestaFiles(t *testing.T) {
	for _, c := range []struct{ file, body, key string }{
		{"default.json", `{"alais": "inkling"}`, "alais"},
		{"pools.json", `{"auto": {"memebers": ["a"]}}`, "memebers"},
		{"pools.json", `{"auto": [{"plan": "max", "modle": "m"}]}`, "modle"},
		{"plans.json", `{"max": {"provider": "anthropic", "harnesess": ["omp"]}}`, "harnesess"},
		{"plans.json", `{"max": {"quota": {"limit": "a:7d", "day": 7}}}`, "day"},
		{"pace.json", `{"marginn": 20}`, "marginn"},
	} {
		dir := writeTree(t, map[string]string{"vesta/" + c.file: c.body})
		_, err := Load(dir, "cookbook")
		if err == nil || !strings.Contains(err.Error(), filepath.Join(dir, "vesta", c.file)) ||
			!strings.Contains(err.Error(), `"`+c.key+`"`) {
			t.Errorf("%s: err = %v, want one naming the file and %q", c.file, err, c.key)
		}
	}
	// models.json is the Registry's file: keys Vesta does not read stay legal.
	if _, err := Load(writeTree(t, map[string]string{"models.json": `{"models": {}, "generated": "today"}`}), "cookbook"); err != nil {
		t.Errorf("models.json with an extra key: %v", err)
	}
}
