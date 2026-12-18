package cookbook

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Merge returns a catalog holding the cookbook and the registries, which are in order of precedence: on an ID clash the
// cookbook wins, then the first registry that has it, also over an entry of the other kind (a Cookbook launch replaces a
// Registry profile with its id, and the other way round). A model's metadata merges field by field, an earlier
// catalog's fields over a later one's. Recipes keep that order too: the cookbook's, then each registry's, the first of an
// id kept, so a recipe's Source names the catalog that won it. Aliases, the default alias, Groups, Pools, Pace and dialects come
// from the cookbook only; nothing in vesta/ is ever published, so a Registry has none.
func Merge(cookbook *Catalog, registries ...*Catalog) *Catalog {
	m := &Catalog{
		Cards:       map[string]Card{},
		Launches:    map[string]Launch{},
		Profiles:    map[string]Profile{},
		Models:      map[string]map[string]any{},
		Aliases:     cookbook.Aliases,
		Default:     cookbook.Default,
		Groups:      cookbook.Groups,
		Pools:       cookbook.Pools,
		Roles:       cookbook.Roles,
		Plans:       cookbook.Plans,
		Pace:        cookbook.Pace,
		PaceRefused: cookbook.PaceRefused,
		Dialects:    cookbook.Dialects,
	}
	byPrecedence := append([]*Catalog{cookbook}, registries...)
	// The lowest precedence is copied first, so each later source overrides what it shares with those before it.
	for _, src := range slices.Backward(byPrecedence) {
		maps.Copy(m.Cards, src.Cards)
		for id, l := range src.Launches {
			delete(m.Profiles, id)
			m.Launches[id] = l
		}
		for id, p := range src.Profiles {
			delete(m.Launches, id)
			m.Profiles[id] = p
		}
		for id, fields := range src.Models {
			merged := maps.Clone(m.Models[id])
			if merged == nil {
				merged = make(map[string]any, len(fields))
			}
			maps.Copy(merged, fields)
			m.Models[id] = merged
		}
	}
	seen := map[string]bool{}
	for _, src := range byPrecedence {
		for _, r := range src.Recipes {
			if !seen[r.ID] {
				seen[r.ID] = true
				m.Recipes = append(m.Recipes, r)
			}
		}
	}
	return m
}

// Launch returns what r runs: its template profile rendered with r's settings, or its frozen launch. A frozen launch
// applies no LoRA adapter, so a recipe with one on it is an error.
func (c *Catalog) Launch(r Recipe) (Launch, error) {
	if p, ok := c.Profiles[r.LaunchID()]; ok {
		return p.Render(r, c.Cards[r.Card])
	}
	if l, ok := c.Launches[r.LaunchID()]; ok {
		if r.Adapter != nil {
			return Launch{}, fmt.Errorf("launch %s %s", l.ID, noAdapter)
		}
		if err := l.unsupported(); err != nil {
			return Launch{}, err
		}
		return l, nil
	}
	return Launch{}, fmt.Errorf("launch %q not found", r.LaunchID())
}

var errUnsupported = errors.New("unsupported launch")

// unsupported refuses a frozen launch that asks for what Vesta does not do: container resource limits, a prepare
// step or a companion container. Starting it without them would run a different engine than the Registry's lab proved.
func (l Launch) unsupported() error {
	var what []string
	if len(l.Resources) > 0 {
		what = append(what, "resources")
	}
	if len(l.Companion) > 0 {
		what = append(what, "companion")
	}
	if len(l.Prepare) > 0 {
		what = append(what, "prepare")
	}
	if len(what) == 0 {
		return nil
	}
	return fmt.Errorf("launch %s needs %s, which Vesta does not apply; it cannot start it faithfully: %w",
		l.ID, strings.Join(what, " and "), errUnsupported)
}

// PinOf returns the full pin of the profile or frozen launch id.
func (c *Catalog) PinOf(id string) (string, error) {
	if p, ok := c.Profiles[id]; ok {
		return p.Pin()
	}
	if l, ok := c.Launches[id]; ok {
		return Pin(l)
	}
	return "", fmt.Errorf("launch %q not found", id)
}

// ErrNoRecipe is wrapped by the error Resolve returns when no recipe matches a name.
var ErrNoRecipe = errors.New("no recipe")

// ErrAmbiguous is wrapped by the error Resolve returns when more than one recipe matches a name.
var ErrAmbiguous = errors.New("ambiguous recipe name")

// Resolve maps name to a recipe. name is an alias, a full recipe ID, or a Short() name that is unique
// among recipes for the given cards. A name that matches only recipes on other cards returns an
// error wrapping ErrNoRecipe that names the card.
func (c *Catalog) Resolve(name string, cards []string) (Recipe, error) {
	requested := name
	if id, ok := c.Aliases[name]; ok {
		name = id
	}
	var matches []Recipe
	elsewhere := ""
	for _, r := range c.Recipes {
		idMatch := r.ID == name
		if !idMatch && r.Short() != name {
			continue
		}
		if !slices.Contains(cards, r.Card) {
			elsewhere = r.Card
			continue
		}
		if idMatch {
			return r, nil
		}
		matches = append(matches, r)
	}
	switch len(matches) {
	case 0:
		if elsewhere != "" {
			return Recipe{}, fmt.Errorf("%w: %q runs on card %s, not on this host", ErrNoRecipe, requested, elsewhere)
		}
		return Recipe{}, fmt.Errorf("%w %q", ErrNoRecipe, name)
	case 1:
		return matches[0], nil
	default:
		return Recipe{}, fmt.Errorf("%w %q: %d recipes", ErrAmbiguous, name, len(matches))
	}
}

// AliasesFor returns every alias (sorted) that points at recipeID.
func (c *Catalog) AliasesFor(recipeID string) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(c.Aliases)) {
		if c.Aliases[name] == recipeID {
			out = append(out, name)
		}
	}
	return out
}

// AliasFor returns the first alias (in sorted order) that points at recipeID, or "".
func (c *Catalog) AliasFor(recipeID string) string {
	if all := c.AliasesFor(recipeID); len(all) > 0 {
		return all[0]
	}
	return ""
}
