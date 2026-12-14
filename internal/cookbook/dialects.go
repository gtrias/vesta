package cookbook

import (
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/strictjson"
)

// untranslated is the Dialect of a launch with neither an entry in vesta/dialects.json nor a built-in default: the
// request reaches the engine as the client sent it.
const untranslated = "passthrough"

// defaultDialectsJSON maps an engine family (a launch's or profile's "engine": "tabbyapi", "basalt") to the Dialect
// every launch of it is spoken to in. Only a family whose launches all take reasoning effort the same way is here; a
// family that serves models with different chat templates (llama.cpp, vLLM) is not, and its launches need an entry of
// their own in dialects.json to be translated.
//
//go:embed dialects.default.json
var defaultDialectsJSON []byte

// defaultDialects is defaultDialectsJSON read once.
var defaultDialects = func() map[string]string {
	m := map[string]string{}
	if err := strictjson.Decode(defaultDialectsJSON, &m); err != nil {
		panic("cookbook: dialects.default.json: " + err.Error())
	}
	return m
}()

// DialectOf names the Dialect launchID is spoken to in: its entry in dialects.json, else the built-in default of its
// engine family, else "passthrough". explicit is true only for the first.
func (c *Catalog) DialectOf(launchID string) (name string, explicit bool) {
	if name := c.Dialects[launchID]; name != "" {
		return name, true
	}
	if name, ok := defaultDialects[c.family(launchID)]; ok {
		return name, false
	}
	return untranslated, false
}

// family is the engine family of the launch or profile launchID, or "" when there is none.
func (c *Catalog) family(launchID string) string {
	if p, ok := c.Profiles[launchID]; ok {
		return p.Engine
	}
	return c.Launches[launchID].Engine
}

// Warnings returns one message per launch that the Cookbook's own recipes and the recipes an alias points at use
// without a Dialect that translates reasoning effort: no entry in dialects.json, no built-in default for its engine.
// Such a launch still answers, its requests going to the engine as sent; the Cookbook may add an entry. Never an error.
func (c *Catalog) Warnings() []string {
	byID := make(map[string]Recipe, len(c.Recipes))
	for _, r := range c.Recipes {
		byID[r.ID] = r
	}
	users := map[string][]string{} // launch id -> the recipes and aliases that use it
	use := func(r Recipe, who string) {
		id := r.LaunchID()
		if _, known := c.Profiles[id]; !known {
			if _, known = c.Launches[id]; !known {
				return // the launch check reports it
			}
		}
		if name, explicit := c.DialectOf(id); !explicit && name == untranslated && !slices.Contains(users[id], who) {
			users[id] = append(users[id], who)
		}
	}
	for _, r := range c.Recipes {
		if r.Source == "cookbook" {
			use(r, r.ID)
		}
	}
	for _, alias := range slices.Sorted(maps.Keys(c.Aliases)) {
		if r, ok := byID[c.Aliases[alias]]; ok {
			use(r, "alias "+alias)
		}
	}
	var msgs []string
	for _, id := range slices.Sorted(maps.Keys(users)) {
		msgs = append(msgs, fmt.Sprintf("launch %s (%s): reasoning effort is not translated, requests go to the engine as sent; add the launch to vesta/dialects.json to translate it",
			id, strings.Join(users[id], ", ")))
	}
	return msgs
}
