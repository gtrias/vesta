// Package roles recommends the model each Role the Cookbook claims gets in each Harness (ADR 0013): the first member of the Role's Pool, strongest first,
// that the Strategies keep. It only recommends; it writes no Harness config.
package roles

import (
	"maps"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
)

// Choice is one claimed Role of one Harness: the model it uses now on this Host, the one its Pool recommends, and why.
type Choice struct {
	Harness string `json:"harness"`
	Role    string `json:"role"`
	Pool    string `json:"pool"`
	Current string `json:"current"` // in the Harness's terms; "" when the Harness sets none and uses its own default
	Member  string `json:"member"`  // the member kept, as alias or plan:model; "" when the Strategies drop them all
	Model   string `json:"model"`   // Member in the Harness's terms; "" when none
	Why     string `json:"why"`
	Change  bool   `json:"change"`  // Model is not Current
	Skipped []Skip `json:"skipped"` // the members ahead of Member that the Strategies dropped
	// Class and StepDropped are what the step Strategy did when the Harness sent the step's shape: the Class it took the
	// step to ask, and the members it dropped (or, in shadow, would drop). Both empty without it.
	Class       string   `json:"class,omitempty"`
	StepDropped []string `json:"step_dropped,omitempty"`
	// Exam is what the Exam covering this Role says of its Pool's members; nil when no Exam covers it, and until Attach
	// fills it.
	Exam *RoleExam `json:"exam,omitempty"`
}

// Skip is a member the Strategies dropped, and why.
type Skip struct {
	Member string `json:"member"`
	Why    string `json:"why"`
}

// Recommend computes the Choice of every Role roles.json claims, sorted by Harness then Role, from the Catalog's
// Pools and Plans, the Plans' states and the models each Harness's Roles use now (Harness -> Role -> model).
func Recommend(cat *cookbook.Catalog, states []quota.PlanState, current map[string]map[string]string) []Choice {
	out := []Choice{}
	for _, h := range slices.Sorted(maps.Keys(cat.Roles)) {
		for _, role := range slices.Sorted(maps.Keys(cat.Roles[h])) {
			c, _ := Decide(cat, states, h, role)
			c.Current = current[h][role]
			c.Change = c.Model != "" && c.Model != c.Current
			out = append(out, c)
		}
	}
	return out
}

// Decide computes the Choice of Harness h's Role role from its Pool, the Pool's members and the Plans' states,
// leaving Current and Change unset; ok is false when roles.json does not claim that Role.
func Decide(cat *cookbook.Catalog, states []quota.PlanState, h, role string) (c Choice, ok bool) {
	return DecideStep(cat, states, h, role, nil)
}

// DecideStep is Decide with the step Strategy applied for a step of the given shape (nil: none). The Strategy's own
// drops come after the others: a member the Plan's state drops is skipped for that reason. A Pool in shadow drops
// nothing, and the Choice's Class and Dropped say what it would.
func DecideStep(cat *cookbook.Catalog, states []quota.PlanState, h, role string, st *StepRequest) (c Choice, ok bool) {
	name, ok := cat.Roles[h][role]
	if !ok {
		return Choice{}, false
	}
	byPlan := make(map[string]quota.PlanState, len(states))
	for _, s := range states {
		byPlan[s.Name] = s
	}
	c = Choice{Harness: h, Role: role, Pool: name, Skipped: []Skip{}}
	pool := cat.Pools[name]
	var stepWhy map[string]string // member -> why the step Strategy drops it
	if on, shadow := pool.Step(); on && st != nil {
		var d StepDecision
		stepWhy, d = st.apply(cat, name, pool)
		c.Class, c.StepDropped = string(d.Class), d.Dropped
		if shadow {
			stepWhy = nil
		}
	}
	for _, m := range pool.Members {
		if why := drop(m, pool, h, cat.Plans, byPlan); why != "" {
			c.Skipped = append(c.Skipped, Skip{Member: m.String(), Why: why})
			continue
		}
		if why := stepWhy[m.String()]; why != "" {
			c.Skipped = append(c.Skipped, Skip{Member: m.String(), Why: why})
			continue
		}
		c.Member, c.Model = m.String(), inHarness(h, m, cat.Plans)
		c.Why = keepWhy(m, pool, byPlan)
		return c, true
	}
	c.Why = "the Strategies drop every member of Pool " + name + ": keep what it uses"
	return c, true
}

// drop says why the Strategies drop member m of pool for Harness h, "" to keep it. An Alias is always kept: a Fleet
// model costs no quota. A Provider member is dropped when h does not hold its Plan, one of the Plan's windows is full
// or exhausted, the Plan is ahead of Pace, it is kept only on a Surplus the Plan does not have, or what is left of the
// Plan is the reserve and pool may not spend it. A pool that may spend the reserve keeps a Plan's members while
// all but the reserve is used, ahead of Pace or not (only a full or exhausted window still drops them). A Plan with no
// fresh reading keeps its members, so nothing moves.
func drop(m cookbook.PoolMember, pool cookbook.Pool, h string, plans map[string]cookbook.Plan,
	states map[string]quota.PlanState) string {
	if m.Alias != "" {
		return ""
	}
	if !plans[m.Plan].Holds(h) {
		return h + " does not hold plan " + m.Plan
	}
	for _, c := range Checks(m, pool, states[m.Plan]) {
		if !c.Keep {
			return c.Why
		}
	}
	return ""
}

// The Strategies a Provider member passes through, in the order they apply.
const (
	StrategyCeiling  = "Ceiling"   // a short window of the Plan is full
	StrategyQuota    = "Quota"     // the Plan's quota is used up
	StrategyPace     = "Pace"      // the Plan is ahead of Pace, so its models give way
	StrategySurplus  = "Surplus"   // a member kept only on a Surplus the Plan has
	StrategyReserve  = "Reserve"   // what is left is the main session's reserve
	StrategyPlanHeld = "Plan held" // the Harness that asks holds the Plan (Checks leaves it to the caller)
	StrategyFits     = "Fits"      // an Alias member's Fit on the Host that serves it
	StrategyServed   = "Served"    // some Host of the Fleet serves an Alias member
)

// Check is what one Strategy says of one Pool member: keep it or drop it, and why.
type Check struct {
	Strategy string `json:"strategy"`
	Keep     bool   `json:"keep"`
	Why      string `json:"why"`
}

// Checks says what each of the Plan-state Strategies does to Provider member m of pool, for any Harness that holds
// the Plan: s is the Plan's state. The first Check that does not keep m is why drop drops it, so the two cannot
// disagree. A member with a Plan that has no fresh reading passes every Check.
func Checks(m cookbook.PoolMember, pool cookbook.Pool, s quota.PlanState) []Check {
	reserved := s.Quota != nil && s.Quota.Reserved
	var out []Check
	switch {
	case s.Effect == quota.EffectOut:
		strategy := StrategyQuota
		if s.Ceiling != nil && s.Ceiling.Reading != nil && !s.Ceiling.Stale && s.Ceiling.Full {
			strategy = StrategyCeiling
		}
		out = append(out, Check{strategy, false, "plan " + m.Plan + ": " + s.Why})
	case s.Effect == quota.EffectGiveWay && !(reserved && pool.Reserve):
		out = append(out, Check{StrategyPace, false, "plan " + m.Plan + ": " + s.Why})
	default:
		out = append(out, Check{StrategyPace, true, planWhy(m, s)})
	}
	if m.Surplus {
		if s.Effect != quota.EffectFirst {
			out = append(out, Check{StrategySurplus, false, "kept only on a Surplus; plan " + m.Plan + ": " + s.Why})
		} else {
			out = append(out, Check{StrategySurplus, true, "plan " + m.Plan + " has a Surplus: " + s.Why})
		}
	}
	if reserved && !pool.Reserve {
		out = append(out, Check{StrategyReserve, false, "what is left of plan " + m.Plan + " is the main session's reserve"})
	}
	return out
}

// planWhy is a Plan's state in words for a member that passes: its Why, or the Plan's name when it has none.
func planWhy(m cookbook.PoolMember, s quota.PlanState) string {
	if s.Why == "" {
		return "plan " + m.Plan
	}
	return "plan " + m.Plan + ": " + s.Why
}

// keepWhy says why the kept member m of pool answers.
func keepWhy(m cookbook.PoolMember, pool cookbook.Pool, states map[string]quota.PlanState) string {
	if m.Alias != "" {
		return "a Fleet model"
	}
	s := states[m.Plan]
	switch {
	case s.Effect == quota.EffectGiveWay && pool.Reserve && s.Quota != nil && s.Quota.Reserved:
		return "plan " + m.Plan + ": " + s.Why + ", but this Pool may spend the main session's reserve"
	case s.Why == "":
		return "plan " + m.Plan
	}
	return "plan " + m.Plan + ": " + s.Why
}

// inHarness names member m as Harness h names models: omp as provider/model, with vesta as the provider of an
// Alias; Claude Code and Codex by the model id alone, and an Alias as vesta/alias (Claude Code's Vesta settings
// file, Codex's vesta-<alias> profile).
func inHarness(h string, m cookbook.PoolMember, plans map[string]cookbook.Plan) string {
	switch {
	case m.Alias != "":
		return "vesta/" + m.Alias
	case h == "omp":
		return plans[m.Plan].Provider + "/" + m.Model
	}
	return m.Model
}

// ompModel strips omp's ":selector" (":auto", ":high") from a provider/model reference.
func ompModel(ref string) string {
	if prov, model, ok := strings.Cut(ref, "/"); ok {
		model, _, _ = strings.Cut(model, ":")
		return prov + "/" + model
	}
	return ref
}
