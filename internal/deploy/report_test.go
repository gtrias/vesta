package deploy

import (
	"context"
	"reflect"
	"testing"
)

func TestDownSaysWhatItStopped(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	got, err := m.Down(context.Background(), "coder-3d")
	if want := []Halted{{Name: coderName, Alias: "coder-3d", State: Ready}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Down = %+v, %v; want %+v", got, err, want)
	}
	// It is not running now: a second down, named or not, stops nothing.
	for _, name := range []string{"coder-3d", ""} {
		if got, err := m.Down(context.Background(), name); err != nil || len(got) != 0 {
			t.Fatalf("Down(%q) of nothing running = %+v, %v; want nothing stopped", name, got, err)
		}
	}
}

func TestDownOfAnotherModelStopsNothing(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Down(context.Background(), "inkling"); err != nil || len(got) != 0 {
		t.Fatalf("Down(inkling) = %+v, %v; want nothing stopped", got, err)
	}
	if st := m.statusOf(coderName); st.State != Ready {
		t.Fatalf("status = %+v, want coder-3d still ready", st)
	}
}

// A start waiting for the cards counts as stopped, in the state Starting.
func TestDownReportsACancelledStart(t *testing.T) {
	ex, m, dbPath, done := pendingStart(t)
	got, err := m.Down(context.Background(), "coder-3d")
	if want := []Halted{{Name: coderName, Alias: "coder-3d", State: Starting}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Down = %+v, %v; want %+v", got, err, want)
	}
	assertCancelledStart(t, ex, m, dbPath, done)
}

func TestFreeSaysWhatItStoppedAndWhetherItWasHeld(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
		t.Fatal(err)
	}

	halted, already, err := m.Free(context.Background())
	if want := []Halted{{Name: coderName, Alias: "coder-3d", State: Ready}}; err != nil || already || !reflect.DeepEqual(halted, want) {
		t.Fatalf("Free = %+v, %v, %v; want %+v, not held before", halted, already, err, want)
	}
	halted, already, err = m.Free(context.Background())
	if err != nil || !already || len(halted) != 0 {
		t.Fatalf("second Free = %+v, %v, %v; want nothing stopped, already held", halted, already, err)
	}
	released, err := m.Release()
	if err != nil || !released {
		t.Fatalf("Release = %v, %v; want a hold dropped", released, err)
	}
	released, err = m.Release()
	if err != nil || released {
		t.Fatalf("second Release = %v, %v; want no hold to drop", released, err)
	}
}
