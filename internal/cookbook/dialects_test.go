package cookbook

import (
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/dialect"
)

// dialectCatalog has Registry recipes on three launches: a llama.cpp one (no built-in default), a TabbyAPI one
// (built-in default, a frozen launch) and a vLLM one the Cookbook names a Dialect for. Each recipe's alias is its launch's name.
func dialectCatalog() *Catalog {
	recipes := []Recipe{}
	aliases := map[string]string{}
	for _, l := range []string{"llama", "tabby", "vllm"} {
		id := "rtx-3090-24gb/m." + l
		recipes = append(recipes, Recipe{ID: id, Model: "m", Engine: l + "@abc", Card: "rtx-3090-24gb", Source: "registry"})
		aliases[l] = id
	}
	return &Catalog{
		Recipes: recipes,
		Launches: map[string]Launch{
			"llama": {ID: "llama", Engine: "llama.cpp", Ctx: 8192},
			"tabby": {ID: "tabby", Engine: "tabbyapi", Ctx: 8192},
			"vllm":  {ID: "vllm", Engine: "vllm", Ctx: 8192},
		},
		Profiles: map[string]Profile{"tabby-profile": {ID: "tabby-profile", Engine: "tabbyapi"}},
		Aliases:  aliases,
		Dialects: map[string]string{"vllm": "vllm-qwen3"},
	}
}

func TestDialectOf(t *testing.T) {
	c := dialectCatalog()
	for launch, want := range map[string]struct {
		name     string
		explicit bool
	}{
		"llama":         {"passthrough", false}, // no entry, no default for llama.cpp
		"tabby":         {"tabbyapi", false},    // the family's built-in default, from a frozen launch
		"tabby-profile": {"tabbyapi", false},    // and from an engine profile
		"vllm":          {"vllm-qwen3", true},   // the Cookbook's entry
		"nope":          {"passthrough", false}, // not a launch at all: the Launch lookup reports that
	} {
		if name, explicit := c.DialectOf(launch); name != want.name || explicit != want.explicit {
			t.Errorf("DialectOf(%q) = %q, %v; want %q, %v", launch, name, explicit, want.name, want.explicit)
		}
	}
	c.Dialects["tabby"] = "basalt"
	if name, explicit := c.DialectOf("tabby"); name != "basalt" || !explicit {
		t.Errorf("an entry in dialects.json must beat the built-in default: got %q, %v", name, explicit)
	}
}

// Every built-in default names a Dialect that exists.
func TestBuiltInDialectsAreKnown(t *testing.T) {
	for family, name := range defaultDialects {
		if _, err := dialect.Get(name); err != nil {
			t.Errorf("default for %s: %v", family, err)
		}
	}
}

// A Registry recipe an alias points at is offered with no Cookbook entry, as a chat model, and the check does not fail.
func TestRegistryRecipeRunsWithoutADialectsFile(t *testing.T) {
	c := dialectCatalog()
	if errs := c.Check(); len(errs) != 0 {
		t.Fatalf("Check = %v; want none", errs)
	}
	for _, alias := range []string{"llama", "tabby"} {
		o, err := c.Offer(alias, []string{"rtx-3090-24gb"})
		if err != nil {
			t.Fatalf("Offer(%s): %v", alias, err)
		}
		if !o.Chats() {
			t.Errorf("%s: dialect %s does not chat", alias, o.Dialect.Name())
		}
	}
	if d, _, _ := c.mustOffer(t, "llama").Dialect.Chat(map[string]any{"reasoning_effort": "high"}); !d.IsZero() {
		t.Errorf("the untranslated dialect changed the request: %+v", d)
	}
}

func (c *Catalog) mustOffer(t *testing.T, alias string) Offer {
	t.Helper()
	o, err := c.Offer(alias, []string{"rtx-3090-24gb"})
	if err != nil {
		t.Fatal(err)
	}
	return o
}

// Only a launch that ends up untranslated is a warning, named with the alias that uses it; a Registry recipe no alias
// points at is not.
func TestWarningsNameLaunchesWithoutADialect(t *testing.T) {
	c := dialectCatalog()
	c.Recipes = append(c.Recipes, Recipe{ID: "rtx-3090-24gb/other.llama", Engine: "llama@abc", Card: "rtx-3090-24gb", Source: "registry"})
	got := c.Warnings()
	if len(got) != 1 || !strings.Contains(got[0], "launch llama (alias llama)") || !strings.Contains(got[0], "vesta/dialects.json") {
		t.Fatalf("Warnings = %q; want one for launch llama, used by alias llama", got)
	}
	c.Dialects["llama"] = "llamacpp-inkling"
	if got := c.Warnings(); len(got) != 0 {
		t.Fatalf("Warnings = %q after the Cookbook named a dialect; want none", got)
	}
}

// The Cookbook's own recipes warn too, once per launch, whatever their aliases.
func TestWarningsCoverCookbookRecipes(t *testing.T) {
	c := dialectCatalog()
	c.Recipes = append(c.Recipes,
		Recipe{ID: "rtx-3090-24gb/mine.llama", Engine: "llama@abc", Card: "rtx-3090-24gb", Source: "cookbook"},
		Recipe{ID: "rtx-3090-24gb/mine2.llama", Engine: "llama@abc", Card: "rtx-3090-24gb", Source: "cookbook"})
	got := c.Warnings()
	if len(got) != 1 || !strings.Contains(got[0], "rtx-3090-24gb/mine.llama") || !strings.Contains(got[0], "rtx-3090-24gb/mine2.llama") {
		t.Fatalf("Warnings = %q; want one message naming both Cookbook recipes", got)
	}
}
