// Package draft makes Drafts from the web UI: a variant of an existing recipe on a template profile with other
// settings, written into the Cookbook checkout, committed and pushed.
package draft

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
)

var (
	// ErrInvalid is wrapped by the errors Build returns for a request it refuses.
	ErrInvalid = errors.New("invalid draft")
	// ErrConflict is wrapped when the Draft's id is taken, or a Draft cannot be removed.
	ErrConflict = errors.New("draft conflict")
	// ErrNotFound is wrapped when the id to delete is not a Draft in the Cookbook.
	ErrNotFound = errors.New("no such draft")
)

var variantRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)

// Request is a Draft to make: a variant of the recipe Base with Values for the profile's settings (a missing key
// keeps the default), an optional LoRA Adapter (nil or empty for none) and an optional file-name Variant.
type Request struct {
	Base    string            `json:"base"`
	Values  map[string]any    `json:"values"`
	Adapter *cookbook.Adapter `json:"adapter"`
	Variant string            `json:"variant"`
}

// Plan is what saving a Request writes.
type Plan struct {
	ID       string          `json:"id"`       // "<card>/<file stem>"
	Path     string          `json:"path"`     // relative to the Cookbook, "drafts/<vendor>/<card>/<stem>.json"
	Set      map[string]any  `json:"set"`      // the settings that differ from the profile's defaults
	Launch   cookbook.Launch `json:"launch"`   // what the Draft runs
	Exists   bool            `json:"exists"`   // the same Draft is already in the Cookbook; saving does nothing
	Conflict string          `json:"conflict"` // why the id is taken by another recipe; saving is refused
	Recipe   cookbook.Recipe `json:"-"`
	File     []byte          `json:"-"`
}

// Build checks req against c and returns the Draft it makes. It touches no file. base resolves on cards; the Draft
// keeps its model, weights and card, applies req's adapter, runs the profile's current pin, and is named as lab.py
// names recipes: <model>.<engine>.<ctx/1024>k[.<variant>].
func Build(c *cookbook.Catalog, cards []string, req Request) (Plan, error) {
	invalid := func(format string, a ...any) (Plan, error) {
		return Plan{}, fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
	}
	base, err := c.Resolve(req.Base, cards)
	if err != nil {
		return invalid("base: %v", err)
	}
	p, ok := c.Profiles[base.LaunchID()]
	if !ok {
		return invalid("%s runs launch %s, which has no settings to change", base.ID, base.LaunchID())
	}
	if req.Variant != "" && !variantRE.MatchString(req.Variant) {
		return invalid("variant %q: use 1 to 24 of a-z, 0-9 and -, starting with a letter or digit", req.Variant)
	}
	set, err := minimize(p.Defaults, req.Values)
	if err != nil {
		return invalid("%v", err)
	}
	pin, err := p.Pin()
	if err != nil {
		return invalid("%v", err)
	}
	card, ok := c.Cards[base.Card]
	if !ok {
		return invalid("card %q not found", base.Card)
	}
	var adapter *cookbook.Adapter
	if a := req.Adapter; a != nil && *a != (cookbook.Adapter{}) {
		adapter = &cookbook.Adapter{Weights: strings.TrimSpace(a.Weights), Path: strings.TrimSpace(a.Path)}
	}
	r := cookbook.Recipe{Model: base.Model, Weights: base.Weights, Adapter: adapter,
		Engine: p.ID + "@" + pin[:min(12, len(pin))], Set: set, Card: base.Card, Draft: true, Source: "cookbook"}
	l, err := p.Render(r, card)
	if err != nil {
		return invalid("%v", err)
	}
	stem := fmt.Sprintf("%s.%s.%dk", r.Model, p.Engine, l.Ctx/1024)
	if req.Variant != "" {
		stem += "." + req.Variant
	}
	r.ID = r.Card + "/" + stem
	r.Path = path.Join("drafts", card.Vendor, r.Card, stem+".json")
	if msgs := c.CheckRecipe(r); len(msgs) > 0 {
		return invalid("%s", strings.Join(msgs, "; "))
	}
	file, err := encode(r)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{ID: r.ID, Path: r.Path, Set: set, Launch: l, Recipe: r, File: file}
	for _, x := range c.Recipes {
		if x.ID != r.ID {
			continue
		}
		if x.Source == "cookbook" && x.Draft && sameRecipe(x, r) {
			plan.Exists = true
		} else {
			plan.Conflict = fmt.Sprintf("%s is already %s; give this Draft a variant", r.ID, describe(x))
		}
		break
	}
	return plan, nil
}

// minimize returns the values that differ from the profile's defaults, as lab.py cmd_try keeps them. A key that is
// not one of the defaults is an error.
func minimize(defaults, values map[string]any) (map[string]any, error) {
	set := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(values)) {
		d, ok := defaults[k]
		if !ok {
			return nil, fmt.Errorf("%q is not a setting (settings: %s)", k,
				strings.Join(slices.Sorted(maps.Keys(defaults)), ", "))
		}
		if !sameValue(values[k], d) {
			set[k] = values[k]
		}
	}
	return set, nil
}

// sameValue is Python's == for setting values: numbers by value, anything else by type and value.
func sameValue(a, b any) bool {
	an, aok := a.(json.Number)
	bn, bok := b.(json.Number)
	if aok && bok {
		af, aerr := an.Float64()
		bf, berr := bn.Float64()
		return aerr == nil && berr == nil && af == bf
	}
	return reflect.DeepEqual(a, b)
}

// sameRecipe reports whether a and b are the same Draft: model, weights, adapter, engine, card and settings.
func sameRecipe(a, b cookbook.Recipe) bool {
	if a.Model != b.Model || a.Weights != b.Weights || a.Engine != b.Engine || a.Card != b.Card || len(a.Set) != len(b.Set) {
		return false
	}
	if (a.Adapter == nil) != (b.Adapter == nil) || a.Adapter != nil && *a.Adapter != *b.Adapter {
		return false
	}
	for k, v := range a.Set {
		w, ok := b.Set[k]
		if !ok || !sameValue(v, w) {
			return false
		}
	}
	return true
}

// describe names the recipe that holds an id, for a conflict message.
func describe(r cookbook.Recipe) string {
	switch {
	case r.Source != "cookbook":
		return "a Registry recipe"
	case r.Draft:
		return "a Draft with other settings"
	default:
		return "a proven recipe in the Cookbook"
	}
}

// encode writes r as lab.py writes a recipe: its six fields in order, compact, with a trailing newline. Vesta's own
// adapter follows weights when r has one.
func encode(r cookbook.Recipe) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(struct {
		Model   string            `json:"model"`
		Weights string            `json:"weights"`
		Adapter *cookbook.Adapter `json:"adapter,omitempty"`
		Engine  string            `json:"engine"`
		Set     map[string]any    `json:"set"`
		Card    string            `json:"card"`
		Proof   []cookbook.Proof  `json:"proof"`
	}{r.Model, r.Weights, r.Adapter, r.Engine, r.Set, r.Card, []cookbook.Proof{}})
	return buf.Bytes(), err
}
