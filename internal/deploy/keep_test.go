package deploy

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// clock is a Manager's now that a test moves.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

// While a unit is kept, a start the card cannot host is refused (ErrKept, which a Pool treats as ErrNoRoom) and the
// unit is not stopped, forced or not; releasing the Keep lets the start stop it again.
func TestKeepRefusesStartsAndKeepsTheUnitRunning(t *testing.T) {
	y := &fakeYielder{active: map[string]bool{"idol.service": true}}
	m := yieldManager(t, []string{"idol.service"}, y)

	if _, err := m.Keep("idol.service", 0, "assets for Mike"); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		var err error
		if force {
			_, err = m.Force(context.Background(), "coder-3d", "client:hermes")
		} else {
			_, err = m.Ensure(context.Background(), "coder-3d", "client:hermes")
		}
		if !errors.Is(err, ErrKept) || !errors.Is(err, ErrNoRoom) {
			t.Fatalf("Ensure(force=%v) = %v, want ErrKept and ErrNoRoom", force, err)
		}
		if !strings.Contains(err.Error(), "idol.service") || !strings.Contains(err.Error(), "assets for Mike") {
			t.Fatalf("err = %q, want it to name the unit and the note", err)
		}
		h, ok := HintOf(err)
		if !ok || h.Kind != HintKept || h.Unit != "idol.service" || h.Force {
			t.Fatalf("hint = %+v, %v, want kind kept for idol.service, not forced", h, ok)
		}
	}
	if len(y.calls) != 0 || !y.isActive("idol.service") || len(m.Yielded()) != 0 {
		t.Fatalf("calls = %v, active = %v, yielded = %v: a kept unit must be left alone", y.calls, y.isActive("idol.service"), m.Yielded())
	}

	if ok, err := m.Unkeep("idol.service"); !ok || err != nil {
		t.Fatalf("Unkeep = %v, %v", ok, err)
	}
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:hermes"); err != nil {
		t.Fatalf("Ensure after release: %v", err)
	}
	if y.isActive("idol.service") {
		t.Fatal("a released unit is stopped for a contested start again")
	}
}

// A Deployment that is already serving keeps serving while a unit is kept: the Keep refuses starts, it does not stop
// what runs.
func TestKeepLeavesARoutableDeploymentServing(t *testing.T) {
	y := &fakeYielder{}
	m := yieldManager(t, []string{"idol.service"}, y)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Keep("idol.service", 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Ensure(context.Background(), "coder-3d", "client:hermes"); err != nil {
		t.Fatalf("Ensure of the running Deployment = %v, want it served", err)
	}
}

// A Keep with a duration ends by itself: the clock passing it lets starts through, and Kept no longer lists it.
func TestKeepEndsAtItsTime(t *testing.T) {
	y := &fakeYielder{active: map[string]bool{"idol.service": true}}
	m := yieldManager(t, []string{"idol.service"}, y)
	c := &clock{t: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)}
	m.now = c.now

	k, err := m.Keep("idol.service", time.Hour, "")
	if err != nil || k.Until == nil || !k.Until.Equal(c.t.Add(time.Hour)) {
		t.Fatalf("Keep = %+v, %v, want it to end in an hour", k, err)
	}
	c.t = c.t.Add(59 * time.Minute)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); !errors.Is(err, ErrKept) {
		t.Fatalf("Ensure before the end = %v, want ErrKept", err)
	}
	c.t = c.t.Add(time.Minute)
	if got := m.Kept(); len(got) != 0 {
		t.Fatalf("Kept at the end = %+v, want none", got)
	}
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatalf("Ensure after the end: %v", err)
	}
}

// A unit that host.json does not list cannot be kept: there is nothing vesta would stop, and a typo must not look kept.
func TestKeepRefusesAnUnlistedUnit(t *testing.T) {
	m := yieldManager(t, []string{"idol.service"}, &fakeYielder{})
	if _, err := m.Keep("other.service", 0, ""); !errors.Is(err, ErrUnknownUnit) {
		t.Fatalf("Keep = %v, want ErrUnknownUnit", err)
	}
	if _, err := m.Keep("idol.service", 0, "two\nlines"); err == nil {
		t.Fatal("Keep accepted a note with a line break")
	}
	if got := m.Kept(); len(got) != 0 {
		t.Fatalf("Kept = %+v, want none", got)
	}
}

// A Keep outlasts a restart; one that ended, or whose unit host.json no longer lists, does not come back, and a release
// is recorded too.
func TestKeepsOutlastARestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keeps")
	c := &clock{t: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)}
	open := func(units ...string) *Manager {
		m := yieldManager(t, units, &fakeYielder{})
		m.now = c.now
		if err := m.PersistKeeps(path); err != nil {
			t.Fatal(err)
		}
		return m
	}

	m1 := open("idol.service", "demo.service", "gone.service")
	for unit, d := range map[string]time.Duration{"idol.service": 0, "demo.service": time.Hour, "gone.service": 0} {
		if _, err := m1.Keep(unit, d, unit); err != nil {
			t.Fatal(err)
		}
	}

	c.t = c.t.Add(2 * time.Hour)
	m2 := open("idol.service", "demo.service")
	got := m2.Kept()
	if len(got) != 1 || got[0].Unit != "idol.service" || got[0].Note != "idol.service" {
		t.Fatalf("Kept after a restart = %+v, want only idol.service", got)
	}

	if _, err := m2.Unkeep("idol.service"); err != nil {
		t.Fatal(err)
	}
	if got := open("idol.service").Kept(); len(got) != 0 {
		t.Fatalf("Kept after a release and a restart = %+v, want none", got)
	}
}

// countingYielder counts the systemctl reads Units makes.
type countingYielder struct {
	*fakeYielder
	reads atomic.Int32
}

func (c *countingYielder) Active(ctx context.Context, unit string) (bool, error) {
	c.reads.Add(1)
	return c.fakeYielder.Active(ctx, unit)
}

// Units reports each listed unit's state and Keep in the host.json order, and asks the units only once per unitsTTL:
// the web UI's stream asks every second.
func TestUnitsReportStateAndKeepAndCacheTheReads(t *testing.T) {
	y := &countingYielder{fakeYielder: &fakeYielder{active: map[string]bool{"idol.service": true}}}
	m := yieldManager(t, []string{"idol.service", "demo.service"}, y.fakeYielder)
	m.yielder = y
	c := &clock{t: time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)}
	m.now = c.now

	if _, err := m.Keep("idol.service", 0, "batch"); err != nil {
		t.Fatal(err)
	}
	got := m.Units()
	if len(got) != 2 || got[0].Unit != "idol.service" || !got[0].Active || got[0].Kept == nil || got[0].Kept.Note != "batch" ||
		got[1].Unit != "demo.service" || got[1].Active || got[1].Kept != nil {
		t.Fatalf("Units = %+v", got)
	}
	m.Units()
	if n := y.reads.Load(); n != 2 {
		t.Fatalf("%d reads for two Units calls inside the TTL, want one per unit", n)
	}
	c.t = c.t.Add(unitsTTL)
	m.Units()
	if n := y.reads.Load(); n != 4 {
		t.Fatalf("%d reads after the TTL, want the units read again", n)
	}
}

// A Host that lists no unit has no Units, and an empty list is an array.
func TestUnitsOfAHostWithoutYield(t *testing.T) {
	m := yieldManager(t, nil, &fakeYielder{})
	if got := m.Units(); got == nil || len(got) != 0 {
		t.Fatalf("Units = %#v, want an empty array", got)
	}
}
