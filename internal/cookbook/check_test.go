package cookbook

import (
	"fmt"
	"strings"
	"testing"
)

func checkCase(t *testing.T, engine, weights, card, dialects string) []error {
	t.Helper()
	recipe := fmt.Sprintf(`{"model":"m","weights":%q,"engine":%q,"set":{},"card":%q,"proof":[]}`, weights, engine, card)
	root := writeTree(t, map[string]string{
		"cards/nvidia/rtx-5090-32gb.json":                  cardJSON,
		"launches/llama.cpp-test.json":                     containerLaunchJSON,
		"drafts/nvidia/rtx-5090-32gb/m.llama.cpp.64k.json": recipe,
		"vesta/dialects.json":                              dialects,
	})
	c, err := Load(root, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	return c.Check()
}

func TestCheckCases(t *testing.T) {
	const good = `{"llama.cpp-test": "llamacpp-inkling"}`
	const goodWeights = "ccore/Model@" + testRev
	cases := []struct {
		name, engine, weights, card, dialects string
		want                                  int
	}{
		{"valid", "llama.cpp-test@abcdef", goodWeights, "rtx-5090-32gb", good, 0},
		{"wrong pin", "llama.cpp-test@ffffff", goodWeights, "rtx-5090-32gb", good, 1},
		{"no pin suffix", "llama.cpp-test", goodWeights, "rtx-5090-32gb", good, 1},
		{"missing dialect", "llama.cpp-test@abcdef", goodWeights, "rtx-5090-32gb", `{}`, 1},
		{"bad weights", "llama.cpp-test@abcdef", "ccore/Model@main", "rtx-5090-32gb", good, 1},
		{"unknown card", "llama.cpp-test@abcdef", goodWeights, "nope", good, 1},
		// launch "missing" is absent, and so is its dialect: two problems.
		{"unknown launch", "missing@abcdef", goodWeights, "rtx-5090-32gb", good, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := checkCase(t, tc.engine, tc.weights, tc.card, tc.dialects)
			if len(errs) != tc.want {
				t.Fatalf("got %d problems %v, want %d", len(errs), errs, tc.want)
			}
		})
	}
}

// A Nix launch needs a package and an install that pins a store path; the store path feeds the launch's pin.
func TestCheckNixLaunch(t *testing.T) {
	const out = "/nix/store/5n89s7534bd7c8zarvrjyxxdah72cmiw-strata-0.1.40.3"
	launch := func(install, pkg string) Launch {
		t.Helper()
		l, err := parseLaunch([]byte(fmt.Sprintf(`{"id":"l","kind":"host","command":[".venv/bin/python"],"port":8080,
			"install":%q,"nix":{"package":%q},"weights":[],"ctx":131072}`, install, pkg)))
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	check := func(l Launch) []string {
		t.Helper()
		pin, err := Pin(l)
		if err != nil {
			t.Fatal(err)
		}
		c := &Catalog{Launches: map[string]Launch{"l": l}, Dialects: map[string]string{"l": "vllm-qwen3"},
			Cards: map[string]Card{"rtx-3090-24gb": {ID: "rtx-3090-24gb"}}}
		return c.CheckRecipe(Recipe{ID: "rtx-3090-24gb/m.strata.128k", Engine: "l@" + pin[:12],
			Weights: "org/m@" + testRev, Card: "rtx-3090-24gb", Source: "cookbook"})
	}
	if msgs := check(launch("nix:"+out, "strata")); len(msgs) != 0 {
		t.Fatalf("a good Nix launch: %v", msgs)
	}
	if msgs := check(launch("git clone x && ./setup.sh", "strata")); len(msgs) != 1 ||
		!strings.Contains(msgs[0], "run vesta cookbook pin l") {
		t.Fatalf("an install that pins no store path: %v", msgs)
	}
	if msgs := check(launch("nix:"+out, "")); len(msgs) != 1 || !strings.Contains(msgs[0], "no package") {
		t.Fatalf("no package: %v", msgs)
	}
	a, _ := Pin(launch("nix:"+out, "strata"))
	b, _ := Pin(launch("nix:/nix/store/0000000000000000000000000000000-strata-0.1.40.3", "strata"))
	if a == b {
		t.Fatal("two store paths pin alike: a changed engine must change the launch's pin")
	}
}

func TestCheckIgnoresRegistryRecipes(t *testing.T) {
	c := &Catalog{
		Recipes: []Recipe{{ID: "rtx-5090-32gb/x", Engine: "missing", Weights: "bad", Card: "nope", Source: "registry"}},
	}
	if errs := c.Check(); len(errs) != 0 {
		t.Fatalf("registry recipe checked: %v", errs)
	}
}

func TestCheckReportsAliasToMissingRecipe(t *testing.T) {
	c := &Catalog{Aliases: map[string]string{"coder": "rtx-5090-32gb/gone"}}
	errs := c.Check()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "gone") {
		t.Fatalf("errs = %v; want one error naming the missing recipe", errs)
	}
}

// An alias makes a Registry recipe one this Host offers, so its launch needs a dialect like a cookbook recipe's does.
func TestCheckReportsAliasToRegistryRecipeWithoutDialect(t *testing.T) {
	c := &Catalog{
		Recipes:  []Recipe{{ID: "rtx-5090-32gb/x.l", Engine: "l@abc", Card: "rtx-5090-32gb", Source: "registry"}},
		Launches: map[string]Launch{"l": {ID: "l"}},
		Aliases:  map[string]string{"x": "rtx-5090-32gb/x.l"},
	}
	errs := c.Check()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "no dialect") {
		t.Fatalf("errs = %v; want one error for the alias's missing dialect", errs)
	}
}

func TestDefaultAliasLoadsAndMustBeAnAlias(t *testing.T) {
	dir := writeTree(t, map[string]string{
		"vesta/aliases.json": `{}`,
		"vesta/default.json": `{"alias": "inkling-pi"}`,
	})
	c, err := Load(dir, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	if c.Default != "inkling-pi" {
		t.Fatalf("Default = %q, want inkling-pi", c.Default)
	}
	errs := c.Check()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), `default alias "inkling-pi"`) {
		t.Fatalf("errs = %v; want one error for the default alias that is not an alias", errs)
	}
}
