package cookbook

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/vestahq/vesta/internal/dialect"
)

// Offer is one model as a set of cards serves it: the recipe a name resolves to there, the launch that recipe pins,
// and the Dialect its engine speaks.
type Offer struct {
	Alias     string // the alias the model was asked for or listed under; "" when asked for by recipe ID or file stem
	Recipe    Recipe
	Launch    Launch
	Dialect   dialect.Dialect
	Reasoning bool // models.json's "reasoning" flag; a model missing from models.json is not a reasoning model
}

// Offers returns one Offer per alias whose recipe runs on cards, sorted by alias. Aliases for other cards, or for no
// recipe, are left out. An alias whose recipe has no launch or no known Dialect is an error; Check reports the same.
// The result is never nil.
func (c *Catalog) Offers(cards []string) ([]Offer, error) {
	offers := []Offer{}
	for _, alias := range slices.Sorted(maps.Keys(c.Aliases)) {
		o, err := c.Offer(alias, cards)
		if errors.Is(err, ErrNoRecipe) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("alias %s: %w", alias, err)
		}
		offers = append(offers, o)
	}
	return offers, nil
}

// Offer resolves name as Resolve does and returns what serves it on cards. Resolve's errors come back as they are, so
// errors.Is finds ErrNoRecipe and ErrAmbiguous; a recipe without a launch or a known Dialect is an error wrapping
// neither.
func (c *Catalog) Offer(name string, cards []string) (Offer, error) {
	r, err := c.Resolve(name, cards)
	if err != nil {
		return Offer{}, err
	}
	alias := ""
	if _, ok := c.Aliases[name]; ok {
		alias = name
	}
	return c.offer(alias, r)
}

// offer completes r with its launch, Dialect and reasoning flag.
func (c *Catalog) offer(alias string, r Recipe) (Offer, error) {
	l, err := c.Launch(r)
	if err != nil {
		return Offer{}, fmt.Errorf("%s: %w", r.ID, err)
	}
	name := c.Dialects[r.LaunchID()]
	if name == "" {
		return Offer{}, fmt.Errorf("%s: no dialect for launch %q", r.ID, r.LaunchID())
	}
	d, err := dialect.Get(name)
	if err != nil {
		return Offer{}, fmt.Errorf("%s: %w", r.ID, err)
	}
	reasoning, _ := c.Models[r.Model]["reasoning"].(bool)
	return Offer{Alias: alias, Recipe: r, Launch: l, Dialect: d, Reasoning: reasoning}, nil
}
