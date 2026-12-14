package roles

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
)

// rolesCatalog has Plans max (omp and Claude Code hold it) and codex-plus (omp and Codex), an Alias inkling, Pools
// plan (may spend the reserve), default and solo, and the Roles that point at them.
func rolesCatalog(t *testing.T) *cookbook.Catalog {
	t.Helper()
	c := &cookbook.Catalog{
		Aliases: map[string]string{"inkling": "x/inkling.chat"},
		Plans: map[string]cookbook.Plan{
			"max": {Provider: "anthropic", Kind: cookbook.PlanSubscription, Models: []string{"opus", "sonnet"},
				Harnesses: []string{"omp", "claude-code"}},
			"codex-plus": {Provider: "openai-codex", Kind: cookbook.PlanSubscription, Models: []string{"gpt"},
				Harnesses: []string{"omp", "codex"}},
		},
		Roles: map[string]map[string]string{
			"omp":         {"default": "default", "plan": "plan", "solo": "solo"},
			"claude-code": {"sonnet": "default"},
			"codex":       {"model": "default"},
		},
	}
	const pools = `{
		"plan": {"members": [{"plan": "max", "model": "opus"}], "reserve": true},
		"default": [{"plan": "max", "model": "opus", "surplus": true}, {"plan": "max", "model": "sonnet"}, "inkling"],
		"solo": [{"plan": "max", "model": "sonnet"}]
	}`
	if err := json.Unmarshal([]byte(pools), &c.Pools); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRecommend(t *testing.T) {
	current := map[string]map[string]string{"omp": {"default": "anthropic/sonnet", "plan": "anthropic/opus"}}
	state := func(effect string, reserved bool) []quota.PlanState {
		return []quota.PlanState{{Name: "max", Effect: effect, Why: effect + " why",
			Quota: &quota.QuotaState{Reserved: reserved}}}
	}
	for name, c := range map[string]struct {
		states []quota.PlanState
		want   map[string]string // harness/role -> model ("" for none kept)
		change map[string]bool   // harness/role -> Change, for the ones listed
		why    map[string]string // harness/role -> a part of a dropped member's Why
	}{
		"on Pace keeps the Role's model": {state(quota.EffectNone, false),
			map[string]string{"omp/default": "anthropic/sonnet", "omp/plan": "anthropic/opus",
				"claude-code/sonnet": "sonnet", "codex/model": "vesta/inkling"},
			map[string]bool{"omp/default": false, "claude-code/sonnet": true},
			map[string]string{"omp/default": "kept only on a Surplus", "codex/model": "codex does not hold plan max"}},
		"behind moves up to the surplus member": {state(quota.EffectFirst, false),
			map[string]string{"omp/default": "anthropic/opus", "claude-code/sonnet": "opus"},
			map[string]bool{"omp/default": true}, nil},
		"ahead gives way to the Fleet": {state(quota.EffectGiveWay, false),
			map[string]string{"omp/default": "vesta/inkling", "omp/solo": ""},
			map[string]bool{"omp/default": true, "omp/solo": false},
			map[string]string{"omp/default": "plan max: give-way why"}},
		"a full ceiling gives way too": {state(quota.EffectOut, false),
			map[string]string{"omp/default": "vesta/inkling"}, nil, nil},
		"the reserve is the plan Pool's": {state(quota.EffectNone, true),
			map[string]string{"omp/default": "vesta/inkling", "omp/plan": "anthropic/opus"},
			nil, map[string]string{"omp/default": "main session's reserve"}},
	} {
		got := map[string]Choice{}
		for _, ch := range Recommend(rolesCatalog(t), c.states, current) {
			got[ch.Harness+"/"+ch.Role] = ch
		}
		for key, model := range c.want {
			if got[key].Model != model {
				t.Errorf("%s: %s = %q (%s), want %q", name, key, got[key].Model, got[key].Why, model)
			}
		}
		for key, change := range c.change {
			if got[key].Change != change {
				t.Errorf("%s: %s change = %v, want %v", name, key, got[key].Change, change)
			}
		}
		for key, why := range c.why {
			if !strings.Contains(skipped(got[key]), why) {
				t.Errorf("%s: %s dropped %q, want %q", name, key, skipped(got[key]), why)
			}
		}
	}
}

func skipped(c Choice) string {
	var b strings.Builder
	for _, s := range c.Skipped {
		b.WriteString(s.Member + ": " + s.Why + "; ")
	}
	return b.String()
}

// The reserve Pool keeps a Plan's members while all but the reserve is used, which is almost always ahead of Pace:
// the quota's own States, not a state written by hand, say so.
func TestRecommendReservePoolKeepsMembersWhileReserved(t *testing.T) {
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	cat := rolesCatalog(t)
	p := cat.Plans["max"]
	p.Quota = &cookbook.Quota{Limit: "anthropic:7d", Days: 7}
	cat.Plans["max"] = p
	week := func(used float64, status string, left time.Duration) []quota.PlanState {
		return quota.States(quota.Default(), cat.Plans, []quota.Reading{{Provider: "anthropic", Limit: "anthropic:7d",
			Used: used, Status: status, ResetsAt: now.Add(left), RecordedAt: now.Add(-time.Minute)}}, now)
	}
	for name, c := range map[string]struct {
		states                []quota.PlanState
		wantPlan, wantDefault string
	}{
		// 48 h before the reset 92 % used is 20 points ahead of Pace and inside the reserve; 12 h before it the reserve is released
		// and 92 % is on Pace.
		"reserved and ahead":  {week(0.92, "ok", 48*time.Hour), "anthropic/opus", "vesta/inkling"},
		"reserve released":    {week(0.92, "ok", 12*time.Hour), "anthropic/opus", "anthropic/sonnet"},
		"ahead, not reserved": {week(0.85, "ok", 48*time.Hour), "", "vesta/inkling"},
		"exhausted":           {week(1, "exhausted", 48*time.Hour), "", "vesta/inkling"},
	} {
		got := map[string]Choice{}
		for _, ch := range Recommend(cat, c.states, nil) {
			got[ch.Harness+"/"+ch.Role] = ch
		}
		if m := got["omp/plan"].Model; m != c.wantPlan {
			t.Errorf("%s: omp/plan = %q (%s; %s), want %q", name, m, got["omp/plan"].Why, skipped(got["omp/plan"]), c.wantPlan)
		}
		if m := got["omp/default"].Model; m != c.wantDefault {
			t.Errorf("%s: omp/default = %q, want %q", name, m, c.wantDefault)
		}
	}
}

// Checks says what each Strategy does to a Provider member in the order drop applies them, and the first Check that
// does not keep the member is the reason drop gives.
func TestChecksNameTheStrategyThatDropsAMember(t *testing.T) {
	opus := cookbook.PoolMember{Plan: "max", Model: "opus"}
	surplus := cookbook.PoolMember{Plan: "max", Model: "opus", Surplus: true}
	ceiling := &quota.CeilingState{Limit: "anthropic:5h", Reading: &quota.Reading{}, Full: true}
	for name, c := range map[string]struct {
		m      cookbook.PoolMember
		pool   cookbook.Pool
		state  quota.PlanState
		want   []string // "Strategy keep", in order
		firstW string   // a part of the Why of the first Check that does not keep it
	}{
		"on Pace keeps it":           {opus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectNone, Why: "on Pace"}, []string{"Pace true"}, ""},
		"ahead of Pace gives way":    {opus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectGiveWay, Why: "ahead of Pace by 14 points"}, []string{"Pace false"}, "plan max: ahead of Pace by 14 points"},
		"a full ceiling is named":    {opus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectOut, Why: "anthropic:5h at 97%", Ceiling: ceiling}, []string{"Ceiling false"}, "anthropic:5h at 97%"},
		"an exhausted quota":         {opus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectOut, Why: "anthropic:7d exhausted"}, []string{"Quota false"}, "anthropic:7d exhausted"},
		"a Surplus member needs one": {surplus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectNone, Why: "on Pace"}, []string{"Pace true", "Surplus false"}, "kept only on a Surplus"},
		"behind with a Surplus":      {surplus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectFirst, Why: "behind Pace by 20 points"}, []string{"Pace true", "Surplus true"}, ""},
		"the reserve":                {opus, cookbook.Pool{}, quota.PlanState{Effect: quota.EffectNone, Quota: &quota.QuotaState{Reserved: true}}, []string{"Pace true", "Reserve false"}, "main session's reserve"},
		"a Pool that may spend it":   {opus, cookbook.Pool{Reserve: true}, quota.PlanState{Effect: quota.EffectGiveWay, Why: "ahead", Quota: &quota.QuotaState{Reserved: true}}, []string{"Pace true"}, ""},
	} {
		got := Checks(c.m, c.pool, c.state)
		var seen []string
		first := ""
		for _, k := range got {
			seen = append(seen, k.Strategy+" "+map[bool]string{true: "true", false: "false"}[k.Keep])
			if !k.Keep && first == "" {
				first = k.Why
			}
		}
		if strings.Join(seen, ", ") != strings.Join(c.want, ", ") || !strings.Contains(first, c.firstW) || (c.firstW != "" && first == "") {
			t.Errorf("%s: checks %v (first drop %q), want %v (%q)", name, seen, first, c.want, c.firstW)
		}
		state := map[string]quota.PlanState{"max": c.state}
		plans := map[string]cookbook.Plan{"max": {Harnesses: []string{"omp"}}}
		if why := drop(c.m, c.pool, "omp", plans, state); why != first {
			t.Errorf("%s: drop says %q, the first Check that does not keep it says %q", name, why, first)
		}
	}
}
