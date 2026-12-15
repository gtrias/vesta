package cookbook

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/dialect"
)

var weightsRE = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+@[0-9a-f]{40}$`)

// Check returns one error per problem in the cookbook's own recipes (Source "cookbook"), one per alias that points at
// no recipe or at a Registry recipe it cannot offer (no launch or no known Dialect), one for a default alias that is
// not an alias, one per problem with a Pool (checkPools), a Plan (checkPlans), a value of pace.json out of range (checkPace) or a claimed Role (checkRoles), and one
// per dialect name in dialects.json that vesta does not know. Registry recipes no alias points at are not checked.
func (c *Catalog) Check() []error {
	var errs []error
	byID := make(map[string]Recipe, len(c.Recipes))
	for _, r := range c.Recipes {
		byID[r.ID] = r
	}
	for _, name := range slices.Sorted(maps.Keys(c.Aliases)) {
		id := c.Aliases[name]
		r, ok := byID[id]
		if !ok {
			errs = append(errs, fmt.Errorf("alias %q points at %q, which is not a known recipe", name, id))
			continue
		}
		if r.Source == "cookbook" {
			continue // checkRecipe reports its launch and dialect
		}
		if _, err := c.offer(name, r); err != nil {
			errs = append(errs, fmt.Errorf("alias %q: %w", name, err))
		}
	}
	if _, ok := c.Aliases[c.Default]; c.Default != "" && !ok {
		errs = append(errs, fmt.Errorf("default alias %q (vesta/default.json) is not an alias", c.Default))
	}
	errs = append(errs, c.checkPools(byID)...)
	errs = append(errs, c.checkPlans()...)
	errs = append(errs, c.checkPace()...)
	errs = append(errs, c.checkRoles()...)
	seen := map[string]bool{}
	for _, launch := range slices.Sorted(maps.Keys(c.Dialects)) {
		d := c.Dialects[launch]
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		if _, err := dialect.Get(d); err != nil {
			errs = append(errs, fmt.Errorf("dialects.json: %w", err))
		}
	}
	for _, r := range c.Recipes {
		if r.Source != "cookbook" {
			continue
		}
		for _, msg := range c.CheckRecipe(r) {
			errs = append(errs, errors.New(r.ID+": "+msg))
		}
	}
	return errs
}

// CheckRecipe returns one message per problem with r: its engine pin, its settings and adapter when it runs a template
// profile, an adapter on a frozen launch, a Nix launch's package and pinned store path, its weights and its card. A
// launch with no Dialect is not a problem (Warnings).
func (c *Catalog) CheckRecipe(r Recipe) []string {
	var msgs []string
	if r.PinPrefix() == "" {
		msgs = append(msgs, fmt.Sprintf("engine %q has no @<pin> suffix", r.Engine))
	} else if pin, err := c.PinOf(r.LaunchID()); err != nil {
		msgs = append(msgs, err.Error())
	} else if !strings.HasPrefix(pin, r.PinPrefix()) {
		msgs = append(msgs, fmt.Sprintf("engine pin %q does not match Pin(%s) = %s", r.PinPrefix(), r.LaunchID(), pin))
	}
	if p, ok := c.Profiles[r.LaunchID()]; ok {
		msgs = append(msgs, c.checkTemplate(p, r)...)
	} else if r.Adapter != nil {
		msgs = append(msgs, fmt.Sprintf("launch %s %s", r.LaunchID(), noAdapter))
	}
	if l, ok := c.Launches[r.LaunchID()]; ok && l.Nix != nil {
		msgs = append(msgs, checkNix(l)...)
	}
	if l, ok := c.Launches[r.LaunchID()]; ok && l.Archive != nil {
		msgs = append(msgs, checkArchive(l)...)
	}
	if l, ok := c.Launches[r.LaunchID()]; ok {
		msgs = append(msgs, checkPythonReady(l)...)
	}
	if l, ok := c.Launches[r.LaunchID()]; ok {
		if m := checkCapability(l.ID, l.Capability); m != "" {
			msgs = append(msgs, m)
		}
	}
	if p, ok := c.Profiles[r.LaunchID()]; ok {
		if m := checkCapability(p.ID, p.Capability); m != "" {
			msgs = append(msgs, m)
		}
	}
	if l, ok := c.Launches[r.LaunchID()]; ok {
		if err := l.unsupported(); err != nil {
			msgs = append(msgs, err.Error())
		}
	}
	if !weightsRE.MatchString(r.Weights) {
		msgs = append(msgs, fmt.Sprintf("weights %q is not org/repo@<40 hex>", r.Weights))
	}
	if _, ok := c.Cards[r.Card]; !ok {
		msgs = append(msgs, fmt.Sprintf("card %q not found", r.Card))
	}
	return msgs
}

// checkNix reports a Nix launch without a package, or whose install does not pin a store path.
func checkNix(l Launch) []string {
	var msgs []string
	if l.Nix.Package == "" {
		msgs = append(msgs, fmt.Sprintf("launch %s: nix: no package", l.ID))
	}
	if _, ok := l.NixOut(); !ok {
		msgs = append(msgs, fmt.Sprintf("launch %s: install %q is not nix:/nix/store/<path>: run vesta cookbook pin %s",
			l.ID, l.Install, l.ID))
	}
	return msgs
}

// checkArchive reports an archive launch whose install does not pin a URL and a sha256.
func checkArchive(l Launch) []string {
	if _, _, ok := l.ArchivePin(); ok {
		return nil
	}
	return []string{fmt.Sprintf("launch %s: install %q is not archive:<http(s) url>#sha256=<64 hex>", l.ID, l.Install)}
}

// checkTemplate reports what is wrong with r's settings on engine profile p: a setting p does not have, a value of
// another type or a flag a native engine's command must not take (checkSettings), a launch
// that does not render, and on a native engine profile weights other than the profile's or slots that overflow its pool.
func (c *Catalog) checkTemplate(p Profile, r Recipe) []string {
	var msgs []string
	for _, k := range slices.Sorted(maps.Keys(r.Set)) {
		if _, ok := p.Defaults[k]; !ok {
			msgs = append(msgs, fmt.Sprintf("set: %q is not a setting of %s (settings: %s)",
				k, p.ID, strings.Join(slices.Sorted(maps.Keys(p.Defaults)), ", ")))
		}
	}
	if m := p.checkSettings(r.Set); len(m) > 0 {
		return append(msgs, m...)
	}
	l, err := p.Render(r, c.Cards[r.Card])
	if err != nil {
		return append(msgs, err.Error())
	}
	if p.Kind != "host" {
		return msgs
	}
	if l.Archive != nil {
		msgs = append(msgs, checkArchive(l)...)
	}
	msgs = append(msgs, checkPythonReady(l)...)
	if len(p.Weights) == 0 {
		msgs = append(msgs, fmt.Sprintf("native engine profile %s has no weights", p.ID))
	} else if w := p.Weights[0].Repo + "@" + p.Weights[0].Revision; r.Weights != w {
		msgs = append(msgs, fmt.Sprintf("weights %q are not %s's %q", r.Weights, p.ID, w))
	}
	if pool, ok := p.Settings(r)["pool"]; ok {
		n, err := settingInt(pool)
		if err != nil {
			msgs = append(msgs, "setting pool: "+err.Error())
		} else if l.Ctx*l.Seqs > n {
			msgs = append(msgs, fmt.Sprintf("ctx %d x seqs %d = %d tokens exceed pool %d", l.Ctx, l.Seqs, l.Ctx*l.Seqs, n))
		}
	}
	return msgs
}
