package quota

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/units"
)

// Settings are the thresholds Pace is judged by.
type Settings struct {
	Margin         float64       // Pace points either side of the share of the window passed that count as on Pace
	StaleAfter     time.Duration // a reading older than this moves nothing
	CeilingFull    float64       // a ceiling window used this much takes the Plan's models out
	Reserve        float64       // share of the quota kept for the main session, outside the Surplus
	ReserveRelease time.Duration // the reserve counts as Surplus this close to the reset
}

// Default is the defaults of the spec.
func Default() Settings {
	return Settings{Margin: 10, StaleAfter: 10 * time.Minute, CeilingFull: 0.95, Reserve: 0.10, ReserveRelease: 24 * time.Hour}
}

// SettingsOf is Default with each value vesta/pace.json sets over it.
func SettingsOf(p cookbook.Pace) Settings {
	s := Default()
	if p.Margin != nil {
		s.Margin = *p.Margin
	}
	s.StaleAfter = p.StaleAfter.Or(s.StaleAfter)
	if p.Ceiling != nil {
		s.CeilingFull = *p.Ceiling
	}
	if p.Reserve != nil {
		s.Reserve = *p.Reserve
	}
	s.ReserveRelease = p.ReserveRelease.Or(s.ReserveRelease)
	return s
}

// What a Plan's state does to its models.
const (
	EffectNone    = "none"     // nothing moves: on Pace, no quota, no fresh reading, or behind with no Surplus
	EffectFirst   = "first"    // behind Pace with a Surplus: its models go first and Roles may move up to stronger ones
	EffectGiveWay = "give-way" // ahead of Pace: its models give way to others
	EffectOut     = "out"      // a window is full or exhausted: its models are out until it resets
)

// PlanState is one Plan's quota as the freshest readings in the Fleet tell it, and what that does to its models.
type PlanState struct {
	Name     string        `json:"name"`
	Provider string        `json:"provider"`
	Kind     string        `json:"kind"`
	Quota    *QuotaState   `json:"quota"`   // nil when the Plan declares no quota window
	Ceiling  *CeilingState `json:"ceiling"` // nil when the Plan declares no ceiling window
	Effect   string        `json:"effect"`  // one of the Effect constants
	Why      string        `json:"why"`     // the Effect in words
}

// QuotaState is the Pace of a Plan's quota window.
type QuotaState struct {
	Limit   string   `json:"limit"`
	Reading *Reading `json:"reading"` // the freshest in the Fleet; nil when no Host has one
	Stale   bool     `json:"stale"`   // the reading is older than Settings.StaleAfter or from before the window renewed
	Elapsed float64  `json:"elapsed"` // share of the window passed, 0 to 1
	Pace    float64  `json:"pace"`    // points the used share is ahead of the share passed (negative: behind)
	Surplus float64  `json:"surplus"` // share of the quota that will be left at the reset, outside the reserve
	// Reserved: all but the reserve is used and the reset is more than Settings.ReserveRelease away, so only a Pool that may
	// spend the reserve keeps the Plan's models.
	Reserved bool `json:"reserved"`
}

// CeilingState is a Plan's ceiling window.
type CeilingState struct {
	Limit   string   `json:"limit"`
	Reading *Reading `json:"reading"` // the freshest in the Fleet; nil when no Host has one
	Stale   bool     `json:"stale"`
	Full    bool     `json:"full"` // used at least Settings.CeilingFull, or omp says it is exhausted
}

// States computes every Plan's state at now from readings, which may come from several Hosts, sorted by Plan name.
func States(s Settings, plans map[string]cookbook.Plan, readings []Reading, now time.Time) []PlanState {
	out := make([]PlanState, 0, len(plans))
	for _, name := range slices.Sorted(maps.Keys(plans)) {
		out = append(out, State(s, name, plans[name], readings, now))
	}
	return out
}

// State computes Plan p's state at now. Per window it takes the freshest reading of the Plan's Provider and limit
// among readings. A full ceiling, or a quota used up, takes the Plan's models out whatever the Pace says; a quota
// with no fresh reading moves nothing.
func State(set Settings, name string, p cookbook.Plan, readings []Reading, now time.Time) PlanState {
	s := PlanState{Name: name, Provider: p.Provider, Kind: p.Kind, Effect: EffectNone}
	if p.Ceiling != nil {
		c := &CeilingState{Limit: p.Ceiling.Limit, Reading: freshest(readings, p.Provider, p.Ceiling.Limit)}
		if c.Reading != nil {
			c.Stale = stale(set, *c.Reading, now) || c.Reading.ResetPassed(now)
			c.Full = c.Reading.Used >= set.CeilingFull || c.Reading.Status == "exhausted"
		}
		s.Ceiling = c
	}
	if p.Quota != nil {
		s.Quota = quotaState(set, *p.Quota, freshest(readings, p.Provider, p.Quota.Limit), now)
	}
	if c := s.Ceiling; c != nil && c.Reading != nil && !c.Stale && c.Full {
		s.Effect = EffectOut
		s.Why = fmt.Sprintf("%s at %s until %s", c.Limit, units.Pct(c.Reading.Used), clock(c.Reading.ResetsAt))
		return s
	}
	q := s.Quota
	switch {
	case p.Kind == cookbook.PlanPayPerToken:
		s.Why = "pays per token: no quota"
	case q == nil:
		s.Why = "declares no quota window"
	case q.Reading == nil:
		s.Why = "no reading of " + q.Limit + " from omp on any Host reached"
	case q.Stale && q.Reading.ResetsAt.IsZero():
		s.Why = "newest reading of " + q.Limit + " has no reset time"
	case q.Stale && !q.Reading.ResetsAt.After(now):
		s.Why = q.Limit + " renewed since its newest reading"
	case q.Stale:
		s.Why = fmt.Sprintf("newest reading of %s is %s old", q.Limit, duration.Short(now.Sub(q.Reading.RecordedAt).Round(time.Minute)))
	case q.Reading.Used >= 1 || q.Reading.Status == "exhausted":
		// Whatever the Pace says, a window with nothing left cannot serve a request until it renews.
		s.Effect = EffectOut
		s.Why = fmt.Sprintf("%s exhausted until %s", q.Limit, clock(q.Reading.ResetsAt))
	case q.Pace > set.Margin:
		s.Effect = EffectGiveWay
		s.Why = fmt.Sprintf("ahead of Pace by %.0f points", q.Pace)
	case q.Pace < -set.Margin && q.Surplus > 0:
		s.Effect = EffectFirst
		s.Why = fmt.Sprintf("behind Pace by %.0f points: %s would be left when it resets %s", -q.Pace,
			units.Pct(q.Surplus), clock(q.Reading.ResetsAt))
	case q.Pace < -set.Margin:
		// A margin under the reserve's share lets Pace be behind with all of what would be left inside the reserve.
		s.Why = fmt.Sprintf("behind Pace by %.0f points, but what would be left is the reserve", -q.Pace)
	default:
		s.Why = "on Pace"
	}
	return s
}

// quotaState computes a quota window's Pace and Surplus from its freshest reading r (nil for none). A reading from
// before the window renewed, or with no reset time, is stale: its share belongs to another window.
func quotaState(set Settings, w cookbook.Quota, r *Reading, now time.Time) *QuotaState {
	q := &QuotaState{Limit: w.Limit, Reading: r}
	if r == nil {
		return q
	}
	q.Stale = stale(set, *r, now) || !r.ResetsAt.After(now)
	if q.Stale {
		return q
	}
	window := time.Duration(w.Days) * 24 * time.Hour
	left := r.ResetsAt.Sub(now)
	q.Elapsed = min(max(1-left.Seconds()/window.Seconds(), 0), 1)
	q.Pace = math.Round((r.Used-q.Elapsed)*1000) / 10
	q.Reserved = r.Used >= 1-set.Reserve && left > set.ReserveRelease
	if q.Pace < -set.Margin {
		// At the rate used so far, the window ends having used Used/Elapsed of its quota; the reserve stays out of
		// the Surplus until its release.
		reserve := set.Reserve
		if left <= set.ReserveRelease {
			reserve = 0
		}
		q.Surplus = max(1-r.Used/q.Elapsed-reserve, 0)
	}
	return q
}

// freshest returns the newest reading of provider's limit, nil for none.
func freshest(readings []Reading, provider, limit string) *Reading {
	var best *Reading
	for i, r := range readings {
		if r.Provider == provider && r.Limit == limit && (best == nil || r.RecordedAt.After(best.RecordedAt)) {
			best = &readings[i]
		}
	}
	if best == nil {
		return nil
	}
	r := *best
	return &r
}

// ResetPassed reports whether r's window renewed since it was read; a reading with no reset time never has.
func (r Reading) ResetPassed(now time.Time) bool {
	return !r.ResetsAt.IsZero() && !r.ResetsAt.After(now)
}

func stale(set Settings, r Reading, now time.Time) bool {
	return now.Sub(r.RecordedAt) > set.StaleAfter
}

// clock names a reset time in the reader's terms: the local weekday and time, or "an unknown time".
func clock(t time.Time) string {
	if t.IsZero() {
		return "an unknown time"
	}
	return t.Local().Format("Mon 2006-01-02 15:04")
}
