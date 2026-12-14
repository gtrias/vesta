package deploy

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

const inklingName = "inkling-2-mini.basalt.256k"

// stoppedEvents returns "recipe cause" for each stopped event recorded for deployment name, oldest first.
func stoppedEvents(t *testing.T, dbPath, name string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT recipe, cause FROM events WHERE kind = 'stopped' AND deployment = ? ORDER BY id`, name)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var recipe, cause string
		if err := rows.Scan(&recipe, &cause); err != nil {
			t.Fatal(err)
		}
		out = append(out, recipe+" "+cause)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReconcileStopsOrphanOfHostCard(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{inklingName: 1 << 30, "someone-else": 5}
	m, dbPath := newTestManager(t, ex, "http://127.0.0.1:1")

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if !slices.Equal(ex.stops, []string{inklingName}) {
		t.Fatalf("stops = %v, want only %s", ex.stops, inklingName)
	}
	want := []string{"rtx-5090-32gb/" + inklingName + " orphan"}
	if got := stoppedEvents(t, dbPath, inklingName); !slices.Equal(got, want) {
		t.Fatalf("stopped events = %v, want %v", got, want)
	}
}

func TestReconcileJoinsStopFailureAndStopsOthers(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{coderName: 1 << 30, inklingName: 1 << 30}
	ex.stopErrs = map[string]error{coderName: errors.New("berth refused")}
	m, dbPath := newTestManager(t, ex, "http://127.0.0.1:1")

	err := m.Reconcile(context.Background())
	if err == nil || !strings.Contains(err.Error(), coderName) || !strings.Contains(err.Error(), "berth refused") {
		t.Fatalf("Reconcile err = %v, want the failed stop of %s", err, coderName)
	}
	if len(ex.stops) != 2 || !slices.Contains(ex.stops, coderName) || !slices.Contains(ex.stops, inklingName) {
		t.Fatalf("stops = %v, want both orphans attempted", ex.stops)
	}
	want := []string{"rtx-5090-32gb/" + inklingName + " orphan"}
	if got := stoppedEvents(t, dbPath, inklingName); !slices.Equal(got, want) {
		t.Fatalf("stopped events for %s = %v, want %v", inklingName, got, want)
	}
	if got := stoppedEvents(t, dbPath, coderName); len(got) != 0 {
		t.Fatalf("stopped events for failed %s = %v, want none", coderName, got)
	}
}

func TestReconcileLeavesOwnRunAlone(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, dbPath := newTestManager(t, ex, eng.URL)

	if _, err := m.Ensure(context.Background(), "inkling", "cli"); err != nil {
		t.Fatal(err)
	}
	// The lease of the run started above: before the start, a lease with no run was an orphan.
	ex.mu.Lock()
	ex.usage = map[string]uint64{inklingName: 1 << 30}
	ex.mu.Unlock()
	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %d, want none for the Deployment this process runs", n)
	}
	if got := stoppedEvents(t, dbPath, inklingName); len(got) != 0 {
		t.Fatalf("stopped events = %v, want none", got)
	}
	if st := m.statusOf(inklingName); st.State != Ready {
		t.Fatalf("status = %+v, want still ready", st)
	}
}

func TestReconcileIgnoresRecipesOffHostCards(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{"elsewhere.x": 1 << 30}
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	cat := m.cat.Current()
	cat.Recipes = append(cat.Recipes, cookbook.Recipe{ID: "other-card/elsewhere.x", Card: "other-card"})

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if n := ex.stopCount(); n != 0 {
		t.Fatalf("stops = %v, want none for a recipe on a card this Host lacks", ex.stops)
	}
}

// A Deployment whose start failed keeps its Failed run in the table, but no engine runs under it. Its lease is
// an orphan and Reconcile must stop it.
func TestReconcileStopsLeaseOfFailedRun(t *testing.T) {
	ex := newFakeExec()
	ex.startErr = errors.New("engine exited before ready")
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")

	if _, err := m.Ensure(context.Background(), "inkling", "cli"); err == nil {
		t.Fatal("Ensure succeeded, want the start to fail")
	}
	if st := m.statusOf(inklingName); st.State != Failed {
		t.Fatalf("status = %+v, want a failed run", st)
	}
	ex.mu.Lock()
	ex.startErr = nil
	ex.usage = map[string]uint64{inklingName: 1 << 30}
	ex.mu.Unlock()

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if !slices.Equal(ex.stops, []string{inklingName}) {
		t.Fatalf("stops = %v, want the lease of the failed run stopped", ex.stops)
	}
}

// Reconcile logs one line naming the orphans it stopped, and none when it stopped nothing.
func TestReconcileLogsStoppedOrphans(t *testing.T) {
	ex := newFakeExec()
	ex.usage = map[string]uint64{coderName: 1 << 30, inklingName: 1 << 30}
	m, _ := newTestManager(t, ex, "http://127.0.0.1:1")
	logs := captureLogs(t)

	if err := m.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	names := []string{coderName, inklingName}
	slices.Sort(names)
	want := fmt.Sprintf("reconciled: stopped 2 orphan engine(s): %s", strings.Join(names, ", "))
	if !strings.Contains(logs.String(), want) {
		t.Fatalf("logs = %q, want line %q", logs.String(), want)
	}

	quiet := newFakeExec()
	mq, _ := newTestManager(t, quiet, "http://127.0.0.1:1")
	before := logs.String()
	if err := mq.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if got := strings.TrimPrefix(logs.String(), before); strings.Contains(got, "reconciled:") {
		t.Fatalf("logs = %q, want no reconcile line when nothing was stopped", got)
	}
}
