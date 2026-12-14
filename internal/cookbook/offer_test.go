package cookbook

import (
	"errors"
	"slices"
	"testing"
)

// offerCatalog has two recipes on rtx-5090-32gb and one on another card, aliased, plus an alias to a recipe whose
// launch has no dialect.
func offerCatalog() *Catalog {
	return &Catalog{
		Recipes: []Recipe{
			{ID: "rtx-5090-32gb/inkling.basalt", Model: "inkling", Engine: "basalt@abc", Card: "rtx-5090-32gb"},
			{ID: "rtx-5090-32gb/qwen.vllm", Model: "qwen", Engine: "vllm@abc", Card: "rtx-5090-32gb"},
			{ID: "rtx-3090-24gb/qwen.vllm", Model: "qwen", Engine: "vllm@abc", Card: "rtx-3090-24gb"},
			{ID: "rtx-3090-24gb/bare.raw", Model: "bare", Engine: "raw@abc", Card: "rtx-3090-24gb"},
		},
		Launches: map[string]Launch{
			"basalt": {ID: "basalt", Engine: "basalt", Ctx: 262144},
			"vllm":   {ID: "vllm", Engine: "vllm", Ctx: 65536},
			"raw":    {ID: "raw", Engine: "llama.cpp"},
		},
		Aliases: map[string]string{
			"inkling": "rtx-5090-32gb/inkling.basalt",
			"qwen":    "rtx-3090-24gb/qwen.vllm",
			"bare":    "rtx-3090-24gb/bare.raw",
		},
		Dialects: map[string]string{"basalt": "basalt", "vllm": "vllm-qwen3"},
		Models:   map[string]map[string]any{"inkling": {"reasoning": true}},
	}
}

func TestOffersListsAliasesOnTheCards(t *testing.T) {
	offers, err := offerCatalog().Offers([]string{"rtx-5090-32gb"})
	if err != nil {
		t.Fatal(err)
	}
	if len(offers) != 1 {
		t.Fatalf("offers = %+v; want inkling only", offers)
	}
	o := offers[0]
	if o.Alias != "inkling" || o.Recipe.ID != "rtx-5090-32gb/inkling.basalt" || o.Launch.Ctx != 262144 ||
		o.Dialect.Name() != "basalt" || !o.Reasoning {
		t.Fatalf("offer = %+v", o)
	}
}

func TestOffersFailsOnAnAliasItCannotServe(t *testing.T) {
	_, err := offerCatalog().Offers([]string{"rtx-3090-24gb"})
	if err == nil || errors.Is(err, ErrNoRecipe) {
		t.Fatalf("err = %v; want the alias without a dialect reported", err)
	}
}

func TestOfferResolvesEveryName(t *testing.T) {
	c := offerCatalog()
	cards := []string{"rtx-5090-32gb", "rtx-3090-24gb"}
	cases := []struct {
		name, alias, recipe, dialect string
		levels                       []string
	}{
		{"qwen", "qwen", "rtx-3090-24gb/qwen.vllm", "vllm-qwen3", []string{"none", "low", "medium", "xhigh"}},
		{"rtx-5090-32gb/qwen.vllm", "", "rtx-5090-32gb/qwen.vllm", "vllm-qwen3", nil},
		{"inkling.basalt", "", "rtx-5090-32gb/inkling.basalt", "basalt", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o, err := c.Offer(tc.name, cards)
			if err != nil {
				t.Fatal(err)
			}
			if o.Alias != tc.alias || o.Recipe.ID != tc.recipe || o.Dialect.Name() != tc.dialect {
				t.Fatalf("offer = alias %q, recipe %q, dialect %q", o.Alias, o.Recipe.ID, o.Dialect.Name())
			}
			if tc.levels != nil && !slices.Equal(o.Dialect.Levels(), tc.levels) {
				t.Fatalf("levels = %v, want %v", o.Dialect.Levels(), tc.levels)
			}
		})
	}
}

func TestOfferErrors(t *testing.T) {
	c := offerCatalog()
	cards := []string{"rtx-5090-32gb", "rtx-3090-24gb"}
	if _, err := c.Offer("qwen.vllm", cards); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("stem on two cards: err = %v, want ErrAmbiguous", err)
	}
	if _, err := c.Offer("nothing", cards); !errors.Is(err, ErrNoRecipe) {
		t.Errorf("unknown name: err = %v, want ErrNoRecipe", err)
	}
	// A model the cards run but cannot be served is a catalog fault, not an unknown model.
	if _, err := c.Offer("bare", cards); err == nil || errors.Is(err, ErrNoRecipe) || errors.Is(err, ErrAmbiguous) {
		t.Errorf("no dialect: err = %v, want an error wrapping neither sentinel", err)
	}
}
