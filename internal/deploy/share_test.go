package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

const (
	coder  = "inkling-2-mini-3d-coder.llama.cpp.64k"
	inkl   = "inkling-2-mini.basalt.256k"
	loner  = "loner.llama.cpp.8k"
	gib    = uint64(1) << 30
	cardGB = "rtx-5090-32gb/"
)

// groupManager is a Manager whose catalog groups coder and inkling as "pair" (headroom 1 GiB), with a third recipe in
// no Group, and a card that has free GiB free. peaks are the measured peak GiB by recipe Short; a recipe without one
// has never run here.
func groupManager(t *testing.T, free uint64, peaks map[string]uint64) (*Manager, *fakeExec) {
	t.Helper()
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	cat := testCatalog()
	cat.Recipes = append(cat.Recipes, cookbook.Recipe{ID: cardGB + loner, Card: "rtx-5090-32gb"})
	cat.Aliases["loner"] = cardGB + loner
	cat.Groups = map[string]cookbook.Group{"pair": {Members: []string{"coder-3d", "inkling"}, HeadroomMiB: 1024}}
	m.cat = cookbook.NewLive(cat)
	for short, g := range peaks {
		if err := m.st.AddEvent(telemetry.Event{At: time.Now(), Host: m.host.Name, Deployment: short, Recipe: cardGB + short,
			Kind: telemetry.KindReady, VRAM: g * gib}); err != nil {
			t.Fatal(err)
		}
	}
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		return fit.Verdict{Recipe: r, CardFree: free * gib, CardFreeKnown: true}, nil
	}
	return m, ex
}

func ensure(t *testing.T, m *Manager, name string) Status {
	t.Helper()
	st, err := m.Ensure(context.Background(), name, "cli")
	if err != nil {
		t.Fatalf("Ensure %s: %v", name, err)
	}
	return st
}

func TestGroupMembersStayLoadedTogetherWhenTheirNeedsFit(t *testing.T) {
	m, ex := groupManager(t, 30, map[string]uint64{coder: 10, inkl: 12})
	ensure(t, m, "coder-3d")
	ensure(t, m, "inkling")
	if len(ex.stops) != 0 {
		t.Fatalf("stops = %v: the members of one Group must stay loaded", ex.stops)
	}
	// Peak plus the Group's 1 GiB headroom, in MiB: what Berth is told to hold each engine to.
	if got := []uint64{ex.starts[0].NeedMiB, ex.starts[1].NeedMiB}; got[0] != 11*1024 || got[1] != 13*1024 {
		t.Fatalf("NeedMiB = %v, want [11264 13312]", got)
	}
	if n := len(m.Loaded()); n != 2 {
		t.Fatalf("Loaded = %d Deployments, want 2", n)
	}
}

func TestGroupStopsTheLongestIdleMemberOnlyAsFarAsNeeded(t *testing.T) {
	// 11 + 13 GiB does not fit in 20: coder, idle since it loaded, goes; inkling then has the card.
	m, ex := groupManager(t, 20, map[string]uint64{coder: 10, inkl: 12})
	ensure(t, m, "coder-3d")
	ensure(t, m, "inkling")
	if len(ex.stops) != 1 || ex.stops[0] != coder {
		t.Fatalf("stops = %v, want only %s", ex.stops, coder)
	}
	if st := m.statusOf(inkl); st.State != Ready {
		t.Fatalf("inkling = %+v", st)
	}
}

func TestGroupStopsAnIdleMemberBeforeOneServingARequest(t *testing.T) {
	// 11 + 2 + 13 = 26 GiB do not fit in 25: coder is the oldest but serves a request, so loner, idle, is what stops.
	m, ex := groupManager(t, 25, map[string]uint64{coder: 10, inkl: 12, loner: 1})
	m.cat.Current().Groups["pair"] = cookbook.Group{Members: []string{"coder-3d", "inkling", "loner"}, HeadroomMiB: 1024}
	_, release, err := m.Acquire(context.Background(), "coder-3d", "cli")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ensure(t, m, "loner")
	ensure(t, m, "inkling")
	if len(ex.stops) != 1 || ex.stops[0] != loner {
		t.Fatalf("stops = %v, want only %s", ex.stops, loner)
	}
}

func TestStartingOutsideTheGroupDrainsEverything(t *testing.T) {
	m, ex := groupManager(t, 30, map[string]uint64{coder: 10, inkl: 12})
	ensure(t, m, "coder-3d")
	ensure(t, m, "inkling")
	ensure(t, m, "loner")
	if len(ex.stops) != 2 {
		t.Fatalf("stops = %v, want both members stopped for a start outside the Group", ex.stops)
	}
	if got := ex.starts[2].NeedMiB; got != 0 {
		t.Fatalf("a Deployment in no Group takes the whole card, NeedMiB = %d", got)
	}
	if n := len(m.Loaded()); n != 1 {
		t.Fatalf("Loaded = %d, want 1", n)
	}
}

func TestUnmeasuredMemberCannotJoinLiveMembersAndSaysHowToMeasureIt(t *testing.T) {
	m, ex := groupManager(t, 30, map[string]uint64{coder: 10})
	ensure(t, m, "coder-3d")
	_, err := m.Ensure(context.Background(), "inkling", "cli")
	var u unmeasuredError
	if !errors.As(err, &u) || !errors.Is(err, ErrNoRoom) {
		t.Fatalf("err = %v, want unmeasuredError wrapping ErrNoRoom", err)
	}
	h, ok := HintOf(err)
	if !ok || h.Kind != HintUnmeasured || !h.Force || !strings.Contains(h.Next, "vesta down") || !strings.Contains(h.Next, "vesta up") {
		t.Fatalf("hint = %+v", h)
	}
	if len(ex.stops) != 0 || m.statusOf(coder).State != Ready {
		t.Fatalf("a refused start left coder alone: stops %v, %+v", ex.stops, m.statusOf(coder))
	}
}

func TestUnmeasuredMemberStartsAloneOnTheWholeCardToBeMeasured(t *testing.T) {
	m, ex := groupManager(t, 30, nil)
	ensure(t, m, "coder-3d")
	if got := ex.starts[0].NeedMiB; got != 0 {
		t.Fatalf("NeedMiB = %d, want 0: with no peak it takes the whole card, and Berth measures it", got)
	}
}

func TestForceStartsAMemberAloneAndStopsTheGroup(t *testing.T) {
	m, ex := groupManager(t, 30, map[string]uint64{coder: 10})
	ensure(t, m, "coder-3d")
	if _, err := m.Force(context.Background(), "inkling", "cli"); err != nil {
		t.Fatal(err)
	}
	if len(ex.stops) != 1 || ex.stops[0] != coder || ex.starts[1].NeedMiB != 0 {
		t.Fatalf("stops %v, NeedMiB %d: Force starts alone on the whole card", ex.stops, ex.starts[1].NeedMiB)
	}
}

func TestFreeStopsTheWholeGroup(t *testing.T) {
	m, ex := groupManager(t, 30, map[string]uint64{coder: 10, inkl: 12})
	ensure(t, m, "coder-3d")
	ensure(t, m, "inkling")
	halted, _, err := m.Free(context.Background())
	if err != nil || len(halted) != 2 || len(ex.stops) != 2 {
		t.Fatalf("Free halted %v (%v), stops %v: want both members", halted, err, ex.stops)
	}
}

func TestRequestsOnASharedCardAreFlagged(t *testing.T) {
	m, _ := groupManager(t, 30, map[string]uint64{coder: 10, inkl: 12})
	ensure(t, m, "coder-3d")
	before := time.Now()
	time.Sleep(2 * time.Millisecond)
	if m.SharedDuring(before, time.Now()) {
		t.Fatal("one Deployment on the card is not a shared card")
	}
	ensure(t, m, "inkling")
	if !m.SharedDuring(before, time.Now()) {
		t.Fatal("two Deployments held the card, the request is shared")
	}
	if _, _, err := m.Free(context.Background()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	if m.SharedDuring(time.Now(), time.Now().Add(time.Second)) {
		t.Fatal("a request that began after both stopped is not shared")
	}
}

func TestSharedCardRecordsNoPeakAtReady(t *testing.T) {
	m, ex := groupManager(t, 30, map[string]uint64{coder: 10})
	ex.usage[coder] = 10 * gib
	// inkling's engine holds memory once it starts (not before, or Reconcile would take it for an orphan).
	render := m.render
	m.render = func(h config.Host, c *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
		if r.Short() == inkl {
			ex.mu.Lock()
			ex.usage[inkl] = 7 * gib
			ex.mu.Unlock()
		}
		return render(h, c, r)
	}
	ensure(t, m, "coder-3d")
	// inkling has no peak: seed one so it may share, then check the ready event it records beside coder has no VRAM.
	if err := m.st.AddEvent(telemetry.Event{At: time.Now(), Host: m.host.Name, Deployment: inkl, Recipe: cardGB + inkl, Kind: telemetry.KindRequested}); err != nil {
		t.Fatal(err)
	}
	if err := m.st.AddSample(telemetry.Sample{At: time.Now(), Host: m.host.Name, Deployment: inkl, DeploymentVRAM: 12 * gib, Holders: 1}); err != nil {
		t.Fatal(err)
	}
	ensure(t, m, "inkling")
	var ready *telemetry.StoredEvent
	waitFor(t, "inkling's ready event", func() bool {
		evs, err := m.st.EventsBetween(m.host.Name, time.Time{}, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.Deployment == inkl && e.Kind == telemetry.KindReady {
				ready = &e
			}
		}
		return ready != nil
	})
	if ready.VRAM != 0 {
		t.Fatalf("ready event beside another Deployment recorded VRAM %d, want 0 (unknown)", ready.VRAM)
	}
}

// Two engines of a Group stay up together, so each publishes its own host port (a second docker -p on one port fails,
// and a readiness probe on the shared port would call the second one ready on the first one's answer).
func TestGroupMembersGetTheirOwnEnginePort(t *testing.T) {
	m, _ := groupManager(t, 30, map[string]uint64{coder: 10, inkl: 12})
	ports := map[string]int{}
	render := m.render
	m.render = func(h config.Host, c *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
		ports[r.Short()] = h.HostPort()
		return render(h, c, r)
	}
	ensure(t, m, "coder-3d")
	ensure(t, m, "inkling")
	ensure(t, m, "loner")
	if ports[coder] == ports[inkl] || ports[coder] != config.DefaultContainerPort || ports[loner] != config.DefaultContainerPort {
		t.Fatalf("ports = %v: members of one Group need distinct ports, the others keep the default", ports)
	}
}

// A Group whose headroom makes a member need more than the card has free is refused before anything is stopped, with a
// reason that names the numbers; Berth is never asked to hold an overcommit.
func TestGroupNeedBeyondTheFreeCardIsRefusedWithoutStoppingAnything(t *testing.T) {
	m, ex := groupManager(t, 12, map[string]uint64{coder: 10, inkl: 1})
	m.cat.Current().Groups["pair"] = cookbook.Group{Members: []string{"coder-3d", "inkling"}, HeadroomMiB: 4096}
	// coder alone needs 10 GiB + 4 GiB = 14336 MiB of the 12 GiB free.
	_, err := m.Ensure(context.Background(), "coder-3d", "cli")
	var s groupShortError
	if !errors.As(err, &s) || !errors.Is(err, ErrNoRoom) || s.needMiB != 14336 || s.freeMiB != 12288 {
		t.Fatalf("err = %v, want groupShortError needing 14336 of 12288 MiB", err)
	}
	for _, want := range []string{"14336 MiB", "12288 MiB", "headroom of 4096 MiB"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if ex.startCount() != 0 {
		t.Fatalf("starts = %d: an overcommit must not reach the executor", ex.startCount())
	}
	// Beside a member that stays: inkling (1 GiB + 4 GiB headroom) fits alone in 12 GiB, coder does not.
	ensure(t, m, "inkling")
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); !errors.As(err, &s) {
		t.Fatalf("second member err = %v, want groupShortError", err)
	}
	if len(ex.stops) != 0 {
		t.Fatalf("stops = %v: a refused start leaves the running member alone", ex.stops)
	}
}
