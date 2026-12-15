package telemetry

import (
	"reflect"
	"testing"
	"time"
)

// stepAt is a Step of omp's default Role that Vesta chose from Pool "auto", ending at t0+sec seconds.
func stepAt(t0 time.Time, sec int, mutate func(*Step)) Step {
	x := Step{At: t0.Add(time.Duration(sec) * time.Second), Host: "h", Client: "omp", Harness: "omp", Role: "default",
		Pool: "auto", Member: "inkling", Model: "vesta/inkling", Outcome: "ok", DurationMS: 1000}
	if mutate != nil {
		mutate(&x)
	}
	return x
}

func addSteps(t *testing.T, st *Store, steps ...Step) {
	t.Helper()
	for _, x := range steps {
		if err := st.AddStep(x); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMemberSignalsCountEachSignalOfAMember(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-time.Hour)
	cancel := func(x *Step) { x.Outcome = "cancelled" }
	fail := func(x *Step) { x.Outcome = "error" }
	addSteps(t, st,
		stepAt(t0, 0, nil),
		stepAt(t0, 100, cancel),
		stepAt(t0, 200, fail),
		stepAt(t0, 400, nil),
		// the owner put another model in place of inkling, twice: an override each, and no use of inkling
		stepAt(t0, 500, func(x *Step) { x.Override, x.Model = OverridePicked, "anthropic/claude-opus-5-5" }),
		stepAt(t0, 520, func(x *Step) { x.Override, x.Model, x.Outcome = OverrideOff, "anthropic/claude-opus-5-5", "error" }),
		// another Role of another Client, another member of the Pool, another Pool, and another Host
		stepAt(t0, 30, func(x *Step) { x.Client, x.Role, x.Member = "pi", "task", "max:claude-opus-5-5" }),
		stepAt(t0, 30, func(x *Step) { x.Pool = "small" }),
		stepAt(t0, 30, func(x *Step) { x.Host = "other" }),
		stepAt(t0, 30, func(x *Step) { x.Pool, x.Member = "", "" }), // Vesta chose nothing: no member to count it on
		stepAt(t0.Add(-48*time.Hour), 0, nil),                       // outside the window
	)
	got, err := st.MemberSignals("h", t0.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// inkling answered four calls (0, 100, 200 and 400 s), one cancelled and one failed, none followed within a minute.
	want := Signals{Steps: 4, Overrides: 2, Cancels: 1, Errors: 1}
	if g := got[MemberKey{"auto", "inkling"}]; g != want {
		t.Errorf("auto/inkling = %+v, want %+v", g, want)
	}
	if g := got[MemberKey{"auto", "max:claude-opus-5-5"}]; g != (Signals{Steps: 1}) {
		t.Errorf("auto/max:claude-opus-5-5 = %+v, want one step", g)
	}
	if g := got[MemberKey{"small", "inkling"}]; g != (Signals{Steps: 1}) {
		t.Errorf("small/inkling = %+v", g)
	}
	if _, ok := got[MemberKey{"", ""}]; ok || len(got) != 3 {
		t.Errorf("members %v, want the three that a Pool chose on this Host", got)
	}
}

func TestAStepRetriedWithinTheWindowCountsOnTheMemberThatFailedIt(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-time.Hour)
	moveTo := func(m string) func(*Step) { return func(x *Step) { x.Member = m } }
	addSteps(t, st,
		// cancelled at 10 s, retried 30 s later on another member: the first is retried, not the second
		stepAt(t0, 10, func(x *Step) { x.Outcome = "cancelled" }),
		stepAt(t0, 41, moveTo("max:claude-opus-5-5")),
		// failed at 200 s; the next step begins 90 s after: too late for a retry
		stepAt(t0, 200, func(x *Step) { x.Outcome = "error" }),
		stepAt(t0, 291, nil),
		// failed at 400 s while a parallel step of the same Role, which began before it ended, finishes after: no retry
		stepAt(t0, 400, func(x *Step) { x.Outcome = "error" }),
		stepAt(t0, 405, func(x *Step) { x.DurationMS = 20000 }),
		// a successful step is never retried, whatever follows it at once
		stepAt(t0, 500, nil),
		stepAt(t0, 502, nil),
		// a failure followed at once by another Client's step is not retried
		stepAt(t0, 600, func(x *Step) { x.Outcome = "error" }),
		stepAt(t0, 601, func(x *Step) { x.Client = "pi" }),
		// the one failure of an overridden step is not a retry of the member
		stepAt(t0, 700, func(x *Step) { x.Outcome, x.Override = "error", OverridePicked }),
		stepAt(t0, 701, nil),
	)
	got, err := st.MemberSignals("h", t0.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if g := got[MemberKey{"auto", "inkling"}].Retries; g != 1 {
		t.Errorf("inkling retries = %d, want 1 (the cancelled step at 10 s)", g)
	}
	if g := got[MemberKey{"auto", "max:claude-opus-5-5"}].Retries; g != 0 {
		t.Errorf("the retry itself counts %d retries, want 0", g)
	}
}

func TestRolesKeptIsTheShareOfStepsVestaChoseAndTheOwnerKept(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-time.Hour)
	addSteps(t, st,
		stepAt(t0, 0, nil),   // kept
		stepAt(t0, 100, nil), // kept
		stepAt(t0, 200, func(x *Step) { x.Outcome = "cancelled" }), // cancelled
		stepAt(t0, 300, func(x *Step) { x.Outcome = "error" }),     // failed, then retried
		stepAt(t0, 330, nil), // the retry: kept
		stepAt(t0, 400, func(x *Step) { x.Outcome = "error" }), // failed and left: kept, errors are the model's
		stepAt(t0, 500, func(x *Step) { x.Override = OverridePicked }),
		stepAt(t0, 600, func(x *Step) { x.Pool, x.Member = "", "" }), // Vesta had made no choice
		stepAt(t0, 0, func(x *Step) { x.Role = "task" }),
		stepAt(t0, 0, func(x *Step) { x.Harness, x.Client = "claude-code", "cc" }),
		stepAt(t0, 0, func(x *Step) { x.Role = "" }), // no Role
	)
	got, err := st.RolesKept("h", t0.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	want := []RoleKept{
		{Harness: "claude-code", Role: "default", Steps: 1, Kept: 1},
		{Harness: "omp", Role: "default", Steps: 8, Kept: 4},
		{Harness: "omp", Role: "task", Steps: 1, Kept: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roles = %+v, want %+v", got, want)
	}
	if s := got[1].Share(); s != 0.5 {
		t.Errorf("share = %v, want 0.5", s)
	}
	if s := (RoleKept{}).Share(); s != 0 {
		t.Errorf("share of nothing = %v", s)
	}
}

func TestMemberKeptCountsOverriddenAndRetriedStepsAsNotKept(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-time.Hour)
	addSteps(t, st,
		stepAt(t0, 0, func(x *Step) { x.Outcome = "error" }), // retried 5 s later: not kept
		stepAt(t0, 6, nil), // kept
		stepAt(t0, 300, func(x *Step) { x.Override, x.Model = OverridePicked, "anthropic/claude-opus-5-5" }),
		stepAt(t0, 900, func(x *Step) { x.Outcome = "cancelled" }),
		stepAt(t0, 1200, nil),
		stepAt(t0, 1300, func(x *Step) { x.Role = "task" }),
		stepAt(t0, 1300, func(x *Step) { x.Pool, x.Member = "", "" }),
	)
	got, err := st.MemberKept("h", t0.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if g, want := got[RoleMember{"default", "auto", "inkling"}], (Kept{Steps: 5, Kept: 2}); g != want {
		t.Errorf("default/auto/inkling = %+v, want %+v", g, want)
	}
	if g, want := got[RoleMember{"task", "auto", "inkling"}], (Kept{Steps: 1, Kept: 1}); g != want {
		t.Errorf("task/auto/inkling = %+v, want %+v", g, want)
	}
	if len(got) != 2 {
		t.Errorf("a Step with no Pool counts for no member: %v", got)
	}
}

func TestStrugglesListSessionStepsWithASignal(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Now().Add(-time.Hour)
	in := func(x *Step) { x.Session, x.Cwd = "s1", "/src/vesta" }
	addSteps(t, st,
		stepAt(t0, 0, func(x *Step) { in(x); x.Outcome = "error" }), // failed, then retried
		stepAt(t0, 6, in), // fine
		stepAt(t0, 300, func(x *Step) { in(x); x.Override, x.Model = OverridePicked, "anthropic/claude-opus-5-5" }),
		stepAt(t0, 900, func(x *Step) { x.Outcome = "cancelled" }), // no session reported: no use for an Exercise
	)
	got, err := st.Struggles("h", t0.Add(-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %+v, want the failed and the overridden Step", got)
	}
	if !reflect.DeepEqual(got[0].Signals, []string{SignalError, SignalRetried}) || got[0].Session != "s1" || got[0].Cwd != "/src/vesta" {
		t.Errorf("first = %+v", got[0])
	}
	if !reflect.DeepEqual(got[1].Signals, []string{SignalOverride}) {
		t.Errorf("second = %+v", got[1])
	}
}
