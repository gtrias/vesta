package cookbook

import (
	"github.com/vestahq/vesta/internal/duration"
	"strings"
	"testing"
	"time"
)

func TestLoadPace(t *testing.T) {
	// no pace.json: nothing set
	c, err := Load(writeTree(t, map[string]string{"models.json": `{"models": {}}`}), "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	if c.Pace != (Pace{}) || len(c.checkPace()) != 0 {
		t.Fatalf("absent pace.json: %+v", c.Pace)
	}

	c, err = Load(writeTree(t, map[string]string{"vesta/pace.json": `{"margin": 20, "stale_after": "30m", "reserve": 0}`}), "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	p := c.Pace
	if p.Margin == nil || *p.Margin != 20 || p.StaleAfter.D() != 30*time.Minute || p.Reserve == nil || *p.Reserve != 0 ||
		p.Ceiling != nil || p.ReserveRelease != nil {
		t.Fatalf("pace = %+v: want margin 20, stale_after 30m, reserve 0 set and the rest unset", p)
	}
	if errs := c.checkPace(); len(errs) != 0 {
		t.Fatalf("valid pace.json: %v", errs)
	}
	if Merge(c, &Catalog{}).Pace != p {
		t.Fatal("Merge drops the Cookbook's pace.json")
	}
}

func TestLoadPaceErrors(t *testing.T) {
	for name, body := range map[string]string{
		"duration without a unit": `{"stale_after": "10"}`,
		"duration as number":      `{"reserve_release": 86400}`,
		"unknown shape":           `{"margin": "wide"}`,
	} {
		_, err := Load(writeTree(t, map[string]string{"vesta/pace.json": body}), "cookbook")
		if err == nil || !strings.Contains(err.Error(), "pace.json") {
			t.Errorf("%s: err = %v, want one naming pace.json", name, err)
		}
	}
}

func TestCheckPaceRanges(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	d := func(v time.Duration) *duration.Duration { x := duration.Duration(v); return &x }
	for name, c := range map[string]struct {
		pace Pace
		want string // "" for none
	}{
		"margin at both ends": {Pace{Margin: f(0)}, ""},
		"margin 50":           {Pace{Margin: f(50)}, ""},
		"margin 51":           {Pace{Margin: f(51)}, "margin is 51; it must be 0 to 50"},
		"margin negative":     {Pace{Margin: f(-1)}, "margin is -1"},
		"ceiling 0.5":         {Pace{Ceiling: f(0.5)}, ""},
		"ceiling 1":           {Pace{Ceiling: f(1)}, ""},
		"ceiling 0.4":         {Pace{Ceiling: f(0.4)}, "ceiling is 0.4; it must be 0.5 to 1"},
		"ceiling 95":          {Pace{Ceiling: f(95)}, "ceiling is 95"},
		"reserve 0.5":         {Pace{Reserve: f(0.5)}, ""},
		"reserve 0.6":         {Pace{Reserve: f(0.6)}, "reserve is 0.6; it must be 0 to 0.5"},
		"stale_after 0":       {Pace{StaleAfter: d(0)}, "stale_after is 0s; it must be longer than 0"},
		"reserve_release < 0": {Pace{ReserveRelease: d(-time.Hour)}, "reserve_release is -1h0m0s"},
		"all valid":           {Pace{Margin: f(5), Ceiling: f(0.9), Reserve: f(0.2), StaleAfter: d(time.Hour), ReserveRelease: d(time.Hour)}, ""},
	} {
		errs := (&Catalog{Pace: c.pace}).checkPace()
		switch {
		case c.want == "" && len(errs) > 0:
			t.Errorf("%s: %v", name, errs)
		case c.want != "" && (len(errs) != 1 || !strings.Contains(errs[0].Error(), "pace (vesta/pace.json) ") ||
			!strings.Contains(errs[0].Error(), c.want)):
			t.Errorf("%s: errors %v, want one with %q", name, errs, c.want)
		}
	}
}

// A pace.json with a value out of range is not applied: Pace keeps its defaults, and Check still names the values.
func TestLoadRefusesOutOfRangePace(t *testing.T) {
	c, err := Load(writeTree(t, map[string]string{"vesta/pace.json": `{"margin": 80, "ceiling": 0.2, "reserve": 0.1}`}), "cookbook")
	if err != nil {
		t.Fatalf("a bad pace.json must not stop the Cookbook loading: %v", err)
	}
	if c.Pace != (Pace{}) {
		t.Fatalf("Pace = %+v, want the defaults (zero)", c.Pace)
	}
	for _, m := range []*Catalog{c, Merge(c, &Catalog{})} {
		errs := m.checkPace()
		if len(errs) != 2 || !strings.Contains(errs[0].Error(), "margin is 80") || !strings.Contains(errs[1].Error(), "ceiling is 0.2") {
			t.Errorf("checkPace = %v, want margin and ceiling named", errs)
		}
	}
}
