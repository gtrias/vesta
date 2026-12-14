package cookbook

import (
	"fmt"
	"maps"
	"slices"
)

// RoleHarnesses are the Harnesses whose Roles Vesta reads, each with the Roles it has: omp's are whatever its
// modelRoles name (nil), Claude Code's are its opus, sonnet and haiku models, and Codex has one model.
var RoleHarnesses = map[string][]string{
	"omp":         nil,
	"claude-code": {"opus", "sonnet", "haiku"},
	"codex":       {"model"},
}

// checkRoles reports, per Harness in roles.json: a Harness whose Roles Vesta does not read, a Role that Harness does
// not have, and a Role that points at no Pool.
func (c *Catalog) checkRoles() []error {
	var errs []error
	for _, h := range slices.Sorted(maps.Keys(c.Roles)) {
		known, ok := RoleHarnesses[h]
		if !ok {
			errs = append(errs, fmt.Errorf("roles.json: Vesta does not read the Roles of harness %q", h))
			continue
		}
		for _, role := range slices.Sorted(maps.Keys(c.Roles[h])) {
			if known != nil && !slices.Contains(known, role) {
				errs = append(errs, fmt.Errorf("roles.json: %s has no Role %q (it has %v)", h, role, known))
			}
			if _, ok := c.Pools[c.Roles[h][role]]; !ok {
				errs = append(errs, fmt.Errorf("roles.json: %s's Role %q points at %q, which is not a Pool", h, role,
					c.Roles[h][role]))
			}
		}
	}
	return errs
}
