package cookbook

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A Cookbook entry in models.json overlays the Registry's entry field by field, so a Cookbook that only renames a model
// keeps the Registry's intelligence index.
func TestMergeModelsPerField(t *testing.T) {
	reg := &Catalog{Models: map[string]map[string]any{
		"qwen3.8-27b": {"name": "Qwen3.8 27B", "aa": map[string]any{"index": 27.6}, "vision": true},
		"only-reg":    {"name": "R"},
	}}
	cook := &Catalog{Models: map[string]map[string]any{
		"qwen3.8-27b": {"name": "Qwen3.8-27B", "vision": false},
		"only-cook":   {"name": "C"},
	}}
	m := Merge(cook, reg).Models
	q := m["qwen3.8-27b"]
	if q["name"] != "Qwen3.8-27B" || q["vision"] != false {
		t.Fatalf("Cookbook fields must win: %v", q)
	}
	if aa, _ := q["aa"].(map[string]any); aa["index"] != 27.6 {
		t.Fatalf("the Registry's aa was lost: %v", q)
	}
	if m["only-reg"]["name"] != "R" || m["only-cook"]["name"] != "C" {
		t.Fatalf("models only one side has: %v", m)
	}
	if reg.Models["qwen3.8-27b"]["name"] != "Qwen3.8 27B" {
		t.Fatal("Merge changed the Registry's own map")
	}
}

func TestProofReportedDecodes(t *testing.T) {
	var p Proof
	if err := json.Unmarshal([]byte(`{"at": "2026-09-30", "tps": 101.4, "reported": true}`), &p); err != nil || !p.Reported {
		t.Fatalf("Reported = %v, %v", p.Reported, err)
	}
}

// With several Registries the Cookbook wins, then the first Registry that has an id, over an entry of either kind;
// a recipe keeps the Source of the catalog that won it and the catalogs' order; a model's fields merge with the earlier
// ones winning.
func TestMergeRegistriesInOrder(t *testing.T) {
	empty := func() *Catalog {
		return &Catalog{Cards: map[string]Card{}, Launches: map[string]Launch{}, Profiles: map[string]Profile{},
			Models: map[string]map[string]any{}}
	}
	cook, first, second := empty(), empty(), empty()
	cook.Launches["x"] = Launch{ID: "x", Image: "cook"}
	cook.Recipes = []Recipe{{ID: "r/a", Source: "cookbook"}}
	first.Launches["x"], first.Launches["y"] = Launch{ID: "x", Image: "first"}, Launch{ID: "y", Image: "first"}
	first.Profiles["z"] = Profile{ID: "z"}
	first.Cards["c1"] = Card{ID: "c1", Vendor: "first"}
	first.Models["m"] = map[string]any{"name": "first"}
	first.Recipes = []Recipe{{ID: "r/a", Source: "first"}, {ID: "r/b", Source: "first"}}
	second.Launches["y"], second.Launches["z"] = Launch{ID: "y", Image: "second"}, Launch{ID: "z", Image: "second"}
	second.Profiles["x"] = Profile{ID: "x"}
	second.Cards["c1"], second.Cards["c2"] = Card{ID: "c1", Vendor: "second"}, Card{ID: "c2", Vendor: "second"}
	second.Models["m"] = map[string]any{"name": "second", "extra": 1}
	second.Recipes = []Recipe{{ID: "r/b", Source: "second"}, {ID: "r/c", Source: "second"}}

	m := Merge(cook, first, second)
	if m.Launches["x"].Image != "cook" || m.Launches["y"].Image != "first" {
		t.Fatalf("launches = %+v, want the Cookbook's x and the first Registry's y", m.Launches)
	}
	if _, ok := m.Profiles["x"]; ok {
		t.Fatalf("profiles = %+v: a Registry profile must not shadow the Cookbook's launch x", m.Profiles)
	}
	if _, ok := m.Profiles["z"]; !ok || len(m.Launches) != 2 {
		t.Fatalf("profiles %+v, launches %+v: the first Registry's profile z must beat the second's launch z", m.Profiles, m.Launches)
	}
	if m.Cards["c1"].Vendor != "first" || m.Cards["c2"].Vendor != "second" {
		t.Fatalf("cards = %+v", m.Cards)
	}
	if got := m.Models["m"]; got["name"] != "first" || got["extra"] != 1 {
		t.Fatalf("model m = %v, want the first Registry's name and the second's extra", got)
	}
	var got []string
	for _, r := range m.Recipes {
		got = append(got, r.ID+"@"+r.Source)
	}
	if want := []string{"r/a@cookbook", "r/b@first", "r/c@second"}; !slices.Equal(got, want) {
		t.Fatalf("recipes = %v, want %v", got, want)
	}
}

// Load marks each recipe with the name it is given, whatever it is.
func TestLoadNamesTheSourceOfItsRecipes(t *testing.T) {
	root := writeTree(t, map[string]string{"recipes/m/one.json": `{"model":"m","weights":"o/m@` + strings.Repeat("a", 40) +
		`","engine":"e@abc","set":{},"card":"c"}`})
	cat, err := Load(root, "sybil")
	if err != nil || len(cat.Recipes) != 1 || cat.Recipes[0].Source != "sybil" {
		t.Fatalf("Load = %+v, %v; want one recipe with Source sybil", cat, err)
	}
}
