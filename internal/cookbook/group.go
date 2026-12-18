package cookbook

import (
	"fmt"
	"maps"
	"slices"
)

// DefaultHeadroomMiB is Group.HeadroomMiB when it is 0: what each member needs beyond its measured peak.
const DefaultHeadroomMiB = 1024

// Group is one entry of vesta/groups.json: Deployments that may stay loaded on one card together (ADR 0021). Members
// are Aliases, recipe IDs or recipe short names. A Deployment in no Group never shares the card.
type Group struct {
	Members []string `json:"members"`
	// HeadroomMiB is added to each member's measured peak to form the memory Berth holds it to (0: DefaultHeadroomMiB).
	HeadroomMiB int `json:"headroom_mib,omitempty"`
}

// Headroom is HeadroomMiB, or DefaultHeadroomMiB when it is 0.
func (g Group) Headroom() int {
	if g.HeadroomMiB > 0 {
		return g.HeadroomMiB
	}
	return DefaultHeadroomMiB
}

// memberID resolves a Group member to a recipe ID: an Alias, a recipe ID or a recipe's short name. ok is false when it
// names none.
func (c *Catalog) memberID(m string) (id string, ok bool) {
	if id, ok := c.Aliases[m]; ok {
		return id, true
	}
	for _, r := range c.Recipes {
		if r.ID == m || r.Short() == m {
			return r.ID, true
		}
	}
	return "", false
}

// GroupOf is the Group that lists recipeID among its members, with its name. ok is false for a recipe in no Group.
func (c *Catalog) GroupOf(recipeID string) (name string, g Group, ok bool) {
	for _, n := range slices.Sorted(maps.Keys(c.Groups)) {
		for _, m := range c.Groups[n].Members {
			if id, found := c.memberID(m); found && id == recipeID {
				return n, c.Groups[n], true
			}
		}
	}
	return "", Group{}, false
}

// checkGroups reports, per Group in groups.json: no members, a member that is no Alias or recipe, a member listed
// twice, a recipe that is a member of this or another Group twice over, and a negative headroom.
func (c *Catalog) checkGroups() []error {
	var errs []error
	in := map[string]string{} // recipe ID -> the Group that holds it
	for _, name := range slices.Sorted(maps.Keys(c.Groups)) {
		g := c.Groups[name]
		bad := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("group %q (vesta/groups.json) "+format, append([]any{name}, a...)...))
		}
		if len(g.Members) == 0 {
			bad("has no members")
		}
		if g.HeadroomMiB < 0 {
			bad("has headroom_mib %d: it must not be negative", g.HeadroomMiB)
		}
		for _, m := range g.Members {
			id, ok := c.memberID(m)
			if !ok {
				bad("member %q is neither an alias nor a recipe", m)
				continue
			}
			if other, dup := in[id]; dup {
				if other == name {
					bad("lists %s twice", id)
				} else {
					bad("member %q (%s) is also in group %q: a Deployment is in at most one Group", m, id, other)
				}
				continue
			}
			in[id] = name
		}
	}
	return errs
}
