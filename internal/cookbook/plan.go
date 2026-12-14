package cookbook

import (
	"fmt"
	"maps"
	"slices"
)

// Plan kinds: how one pays a Provider for its models.
const (
	PlanSubscription = "subscription"  // a quota that renews each window, called only by the Harness that holds it
	PlanCodingPlan   = "coding-plan"   // a key with a quota that renews
	PlanPayPerToken  = "pay-per-token" // a key billed per token, no quota
)

// Plan is how one pays a Provider for its models (vesta/plans.json, keyed by the Plan's name). Keys never live here.
type Plan struct {
	Provider  string   `json:"provider"`            // the Provider as omp names it: anthropic, openai-codex, zai
	Kind      string   `json:"kind"`                // PlanSubscription, PlanCodingPlan or PlanPayPerToken
	Models    []string `json:"models"`              // the Provider's model ids the Plan pays for
	Harnesses []string `json:"harnesses,omitempty"` // the Harnesses that hold the Plan and so may call its models
	Quota     *Quota   `json:"quota,omitempty"`     // the window Pace is computed on; nil for none
	Ceiling   *Ceiling `json:"ceiling,omitempty"`   // a short window that only stops the Plan's models while full; nil for none
}

// Holds reports whether Harness h holds the Plan.
func (p Plan) Holds(h string) bool { return slices.Contains(p.Harnesses, h) }

// Quota is the window a Plan's quota renews on, as omp's usage readings name it.
type Quota struct {
	Limit string `json:"limit"` // omp's limit id, e.g. anthropic:7d
	Days  int    `json:"days"`  // the window's length
}

// Ceiling is a short window whose reading only takes a Plan's models out while it is full.
type Ceiling struct {
	Limit string `json:"limit"` // omp's limit id, e.g. anthropic:5h
}

// checkPlans reports, per Plan in plans.json: no Provider, an unknown kind, no models or one listed twice, a Harness
// whose Roles Vesta does not read, a quota or ceiling with no limit, a quota window that is not a whole number of
// days, and a pay-per-token Plan with a window.
func (c *Catalog) checkPlans() []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.Plans)) {
		p := c.Plans[name]
		bad := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("plan %q (vesta/plans.json) "+format, append([]any{name}, a...)...))
		}
		if p.Provider == "" {
			bad("has no provider")
		}
		switch p.Kind {
		case PlanSubscription, PlanCodingPlan:
		case PlanPayPerToken:
			if p.Quota != nil || p.Ceiling != nil {
				bad("is pay-per-token and has a quota window")
			}
		default:
			bad("has kind %q, not %s, %s or %s", p.Kind, PlanSubscription, PlanCodingPlan, PlanPayPerToken)
		}
		if len(p.Models) == 0 {
			bad("has no models")
		}
		seen := map[string]bool{}
		for _, m := range p.Models {
			if seen[m] {
				bad("lists model %q twice", m)
			}
			seen[m] = true
		}
		for _, h := range p.Harnesses {
			if _, ok := RoleHarnesses[h]; !ok {
				bad("names harness %q, whose Roles Vesta does not read", h)
			}
		}
		if p.Quota != nil {
			if p.Quota.Limit == "" {
				bad("has a quota with no limit")
			}
			if p.Quota.Days < 1 {
				bad("has a quota of %d days", p.Quota.Days)
			}
		}
		if p.Ceiling != nil && p.Ceiling.Limit == "" {
			bad("has a ceiling with no limit")
		}
	}
	return errs
}
