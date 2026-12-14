package cookbook

import (
	"strings"
	"testing"
)

func TestCheckPlans(t *testing.T) {
	sub := func(edit func(*Plan)) Plan {
		p := Plan{Provider: "anthropic", Kind: PlanSubscription, Models: []string{"claude-opus-5-5"},
			Quota: &Quota{Limit: "anthropic:7d", Days: 7}, Ceiling: &Ceiling{Limit: "anthropic:5h"}}
		edit(&p)
		return p
	}
	for name, c := range map[string]struct {
		plan Plan
		want string // "" for no error
	}{
		"fine":             {sub(func(*Plan) {}), ""},
		"pay per token":    {Plan{Provider: "anthropic", Kind: PlanPayPerToken, Models: []string{"m"}}, ""},
		"no provider":      {sub(func(p *Plan) { p.Provider = "" }), `plan "p" (vesta/plans.json) has no provider`},
		"unknown kind":     {sub(func(p *Plan) { p.Kind = "monthly" }), `has kind "monthly"`},
		"no models":        {sub(func(p *Plan) { p.Models = nil }), "has no models"},
		"model twice":      {sub(func(p *Plan) { p.Models = []string{"m", "m"} }), `lists model "m" twice`},
		"quota no limit":   {sub(func(p *Plan) { p.Quota.Limit = "" }), "has a quota with no limit"},
		"quota no days":    {sub(func(p *Plan) { p.Quota.Days = 0 }), "has a quota of 0 days"},
		"ceiling no limit": {sub(func(p *Plan) { p.Ceiling.Limit = "" }), "has a ceiling with no limit"},
		"per token with a window": {sub(func(p *Plan) { p.Kind = PlanPayPerToken }),
			"is pay-per-token and has a quota window"},
		"harness without Roles": {sub(func(p *Plan) { p.Harnesses = []string{"omp", "opencode"} }),
			`names harness "opencode", whose Roles Vesta does not read`},
	} {
		errs := (&Catalog{Plans: map[string]Plan{"p": c.plan}}).checkPlans()
		switch {
		case c.want == "" && len(errs) > 0:
			t.Errorf("%s: %v", name, errs)
		case c.want != "" && (len(errs) != 1 || !strings.Contains(errs[0].Error(), c.want)):
			t.Errorf("%s: errors %v, want one with %q", name, errs, c.want)
		}
	}
}
