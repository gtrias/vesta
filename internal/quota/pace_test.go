package quota

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
)

var max20 = cookbook.Plan{
	Provider: "anthropic", Kind: cookbook.PlanSubscription, Models: []string{"claude-opus-5-5"},
	Quota:   &cookbook.Quota{Limit: "anthropic:7d", Days: 7},
	Ceiling: &cookbook.Ceiling{Limit: "anthropic:5h"},
}

func TestState(t *testing.T) {
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	// rd is a reading of limit with used, resetting in resets and taken age ago on host.
	rd := func(host, limit string, used float64, status string, resets, age time.Duration) Reading {
		return Reading{Host: host, Provider: "anthropic", Limit: limit, Used: used, Status: status,
			ResetsAt: now.Add(resets), RecordedAt: now.Add(-age)}
	}
	week := func(used float64, resets, age time.Duration) Reading {
		return rd("alpaca", "anthropic:7d", used, "ok", resets, age)
	}
	hours := func(used float64, status string, age time.Duration) Reading {
		return rd("alpaca", "anthropic:5h", used, status, 3*time.Hour, age)
	}
	for name, c := range map[string]struct {
		plan     cookbook.Plan
		readings []Reading
		effect   string
		why      string  // a part of Why
		pace     float64 // checked when surplus is not NaN
		surplus  float64
	}{
		// 32 h before the reset 81 % of the week has passed: 58 % used is 23 points behind, and at that rate 72 % is
		// used by the reset, leaving 28 %, 18 % outside the reserve.
		"behind": {max20, []Reading{week(0.58, 32*time.Hour, time.Minute)}, EffectFirst, "behind Pace by 23 points",
			-23, 0.1835},
		"reserve released in the last day": {max20, []Reading{week(0.60, 12*time.Hour, time.Minute)}, EffectFirst,
			"behind", -32.9, 0.3538},
		"ahead":   {max20, []Reading{week(0.90, 84*time.Hour, time.Minute)}, EffectGiveWay, "ahead of Pace by 40", 40, 0},
		"on Pace": {max20, []Reading{week(0.55, 84*time.Hour, time.Minute)}, EffectNone, "on Pace", 5, 0},
		"ceiling full beats the quota": {max20, []Reading{week(0.90, 84*time.Hour, 0), hours(0.96, "ok", 0)},
			EffectOut, "anthropic:5h at 96%", math.NaN(), 0},
		"ceiling exhausted below the mark": {max20, []Reading{week(0.5, 84*time.Hour, 0), hours(0.9, "exhausted", 0)},
			EffectOut, "anthropic:5h", math.NaN(), 0},
		"stale ceiling moves nothing": {max20, []Reading{week(0.90, 84*time.Hour, 0), hours(1, "exhausted", 20*time.Minute)},
			EffectGiveWay, "ahead", 40, 0},
		"ceiling renewed since the reading moves nothing": {max20, []Reading{week(0.90, 84*time.Hour, 0),
			rd("alpaca", "anthropic:5h", 1, "exhausted", -time.Minute, time.Minute)}, EffectGiveWay, "ahead", 40, 0},
		"stale quota": {max20, []Reading{week(0.10, 84*time.Hour, 11*time.Minute)}, EffectNone, "is 11m old",
			math.NaN(), 0},
		"renewed since the reading": {max20, []Reading{week(0.99, -time.Minute, 2*time.Minute)}, EffectNone,
			"renewed since", math.NaN(), 0},
		"no reading": {max20, nil, EffectNone, "no reading of anthropic:7d", math.NaN(), 0},
		"freshest Host wins": {max20, []Reading{
			rd("vicuna", "anthropic:7d", 0.90, "ok", 32*time.Hour, 5*time.Minute),
			week(0.58, 32*time.Hour, time.Minute),
		}, EffectFirst, "behind", -23, 0.1835},
		"pay per token": {cookbook.Plan{Provider: "anthropic", Kind: cookbook.PlanPayPerToken}, nil, EffectNone,
			"pays per token", math.NaN(), 0},
	} {
		s := State(Default(), "max", c.plan, c.readings, now)
		if s.Effect != c.effect || !strings.Contains(s.Why, c.why) {
			t.Errorf("%s: effect %q why %q, want %q with %q", name, s.Effect, s.Why, c.effect, c.why)
			continue
		}
		if math.IsNaN(c.pace) {
			continue
		}
		if q := s.Quota; q == nil || q.Stale || math.Abs(q.Pace-c.pace) > 0.05 || math.Abs(q.Surplus-c.surplus) > 0.001 {
			t.Errorf("%s: quota %+v, want pace %v surplus %v", name, q, c.pace, c.surplus)
		}
	}
}

func TestStateFreshestReadingIsReported(t *testing.T) {
	now := time.Now()
	older := Reading{Host: "vicuna", Provider: "anthropic", Limit: "anthropic:7d", Used: 0.9,
		ResetsAt: now.Add(32 * time.Hour), RecordedAt: now.Add(-5 * time.Minute)}
	newer := older
	newer.Host, newer.Used, newer.RecordedAt = "alpaca", 0.58, now.Add(-time.Minute)
	s := State(Default(), "max", max20, []Reading{newer, older}, now)
	if s.Quota.Reading == nil || s.Quota.Reading.Host != "alpaca" {
		t.Fatalf("reading = %+v, want alpaca's", s.Quota.Reading)
	}
}

func TestStateReserved(t *testing.T) {
	now := time.Now()
	for name, c := range map[string]struct {
		used float64
		left time.Duration
		want bool
	}{
		"all but the reserve used": {0.92, 48 * time.Hour, true},
		"released in the last day": {0.92, 12 * time.Hour, false},
		"some left outside it":     {0.85, 48 * time.Hour, false},
	} {
		r := Reading{Provider: "anthropic", Limit: "anthropic:7d", Used: c.used, ResetsAt: now.Add(c.left),
			RecordedAt: now.Add(-time.Minute)}
		if got := State(Default(), "max", max20, []Reading{r}, now).Quota.Reserved; got != c.want {
			t.Errorf("%s: reserved = %v, want %v", name, got, c.want)
		}
	}
}

func TestSettingsOfDefaults(t *testing.T) {
	if got := SettingsOf(cookbook.Pace{}); got != Default() {
		t.Fatalf("no pace.json: %+v, want the defaults %+v", got, Default())
	}
	margin, reserve := 30.0, 0.0
	stale := duration.Duration(time.Hour)
	got := SettingsOf(cookbook.Pace{Margin: &margin, Reserve: &reserve, StaleAfter: &stale})
	want := Default()
	want.Margin, want.Reserve, want.StaleAfter = 30, 0, time.Hour
	if got != want {
		t.Fatalf("got %+v, want %+v: only the set values move", got, want)
	}
}

// 32 h before the reset 58 % used is 23 points behind Pace: a Surplus at the default margin of 10, on Pace at 30.
func TestSettingsChangeTheVerdict(t *testing.T) {
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	r := Reading{Host: "alpaca", Provider: "anthropic", Limit: "anthropic:7d", Used: 0.58, Status: "ok",
		ResetsAt: now.Add(32 * time.Hour), RecordedAt: now.Add(-time.Minute)}
	if s := State(Default(), "max", max20, []Reading{r}, now); s.Effect != EffectFirst || s.Quota.Surplus == 0 {
		t.Fatalf("default margin: %+v, want first with a Surplus", s)
	}
	wide := Default()
	wide.Margin = 30
	if s := State(wide, "max", max20, []Reading{r}, now); s.Effect != EffectNone || s.Quota.Surplus != 0 {
		t.Fatalf("margin 30: %+v, want none and no Surplus", s)
	}
	patient := Default()
	patient.StaleAfter = time.Hour
	old := r
	old.RecordedAt = now.Add(-30 * time.Minute)
	if s := State(Default(), "max", max20, []Reading{old}, now); s.Effect != EffectNone {
		t.Fatalf("30 min old at the default: %+v, want stale", s)
	}
	if s := State(patient, "max", max20, []Reading{old}, now); s.Effect != EffectFirst {
		t.Fatalf("30 min old with stale_after 1h: %+v, want first", s)
	}
	strict := Default()
	strict.CeilingFull = 0.5
	ceil := Reading{Provider: "anthropic", Limit: "anthropic:5h", Used: 0.6, Status: "ok", ResetsAt: now.Add(time.Hour), RecordedAt: now}
	if s := State(strict, "max", max20, []Reading{ceil}, now); s.Effect != EffectOut {
		t.Fatalf("ceiling 0.5 at 60 %%: %+v, want out", s)
	}
	if s := State(Default(), "max", max20, []Reading{ceil}, now); s.Effect == EffectOut {
		t.Fatalf("ceiling 0.95 at 60 %%: %+v, want not out", s)
	}
}

// A window with nothing left is out, even close to its reset where Used 1 is only a few points ahead of Pace.
func TestStateExhaustedQuotaIsOut(t *testing.T) {
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		used   float64
		status string
		left   time.Duration
		effect string
	}{
		"exhausted near the reset":   {1, "exhausted", 2 * time.Hour, EffectOut},
		"used 1 whatever omp says":   {1, "ok", 2 * time.Hour, EffectOut},
		"omp says exhausted at 99 %": {0.99, "exhausted", 50 * time.Hour, EffectOut},
		"99 % near the reset":        {0.99, "warning", 2 * time.Hour, EffectNone},
	} {
		r := Reading{Provider: "anthropic", Limit: "anthropic:7d", Used: c.used, Status: c.status,
			ResetsAt: now.Add(c.left), RecordedAt: now.Add(-time.Minute)}
		s := State(Default(), "max", max20, []Reading{r}, now)
		if s.Effect != c.effect {
			t.Errorf("%s: effect %q (%s), want %q", name, s.Effect, s.Why, c.effect)
		}
		if c.effect == EffectOut && !strings.HasPrefix(s.Why, "anthropic:7d exhausted until ") {
			t.Errorf("%s: why %q", name, s.Why)
		}
	}
	// An exhausted reading from before the window renewed is stale: the window has its quota back.
	old := Reading{Provider: "anthropic", Limit: "anthropic:7d", Used: 1, Status: "exhausted",
		ResetsAt: now.Add(-time.Minute), RecordedAt: now.Add(-2 * time.Minute)}
	if s := State(Default(), "max", max20, []Reading{old}, now); s.Effect != EffectNone {
		t.Errorf("renewed since an exhausted reading: effect %q, want none", s.Effect)
	}
}

// With a margin under the reserve's share, 60 % of the week gone and 54.5 % used is behind Pace, but at that rate the
// week ends with nothing outside the reserve: no Surplus, so nothing goes first.
func TestStateFirstNeedsASurplus(t *testing.T) {
	now := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	r := Reading{Provider: "anthropic", Limit: "anthropic:7d", Used: 0.545, Status: "ok",
		ResetsAt: now.Add(67*time.Hour + 12*time.Minute), RecordedAt: now.Add(-time.Minute)}
	narrow := Default()
	narrow.Margin = 5
	s := State(narrow, "max", max20, []Reading{r}, now)
	if s.Quota.Pace >= -5 || s.Quota.Surplus != 0 {
		t.Fatalf("quota %+v, want behind Pace by more than 5 with no Surplus", s.Quota)
	}
	if s.Effect != EffectNone || !strings.Contains(s.Why, "reserve") {
		t.Fatalf("effect %q (%s), want none", s.Effect, s.Why)
	}
}
