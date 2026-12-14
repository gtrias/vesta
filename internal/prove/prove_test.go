package prove

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/telemetry"
)

const deployment = "m.fake.256k"

type fakeManager struct {
	ensured, downed []string
	err             error
}

func (m *fakeManager) Ensure(_ context.Context, name string, _ deploy.Cause) (deploy.Status, error) {
	m.ensured = append(m.ensured, name)
	if m.err != nil {
		return deploy.Status{}, m.err
	}
	return deploy.Status{Name: deployment, URL: "http://127.0.0.1:18101", Key: "engine-key"}, nil
}

func (m *fakeManager) Down(_ context.Context, name string) ([]deploy.Halted, error) {
	m.downed = append(m.downed, name)
	return nil, nil
}

type fakeLab struct {
	openErr error
	out     Outcome
	runErr  error
	ran     [][2]string // url, key of each run
	closed  int
}

func (l *fakeLab) Open(context.Context, cookbook.Recipe, cookbook.Launch) (Session, error) {
	if l.openErr != nil {
		return nil, l.openErr
	}
	return l, nil
}

func (l *fakeLab) Run(_ context.Context, url, key string) (Outcome, error) {
	l.ran = append(l.ran, [2]string{url, key})
	return l.out, l.runErr
}

func (l *fakeLab) Close() error { l.closed++; return nil }

type fakeStore struct {
	peak   uint64
	events []telemetry.Event
}

func (s *fakeStore) DeploymentPeakVRAM(host, name string, from, to time.Time) (uint64, error) {
	if host != "alpaca" || name != deployment || !from.Before(to) {
		return 0, nil
	}
	return s.peak, nil
}

func (s *fakeStore) AddEvent(e telemetry.Event) error { s.events = append(s.events, e); return nil }

type world struct {
	p     *Prover
	m     *fakeManager
	lab   *fakeLab
	store *fakeStore
	f     cookbooktest.Fixture
}

// newWorld proves models of the cookbooktest Cookbook, whose one recipe is a Draft on the Host's card.
func newWorld(t *testing.T, source string) world {
	t.Helper()
	f := cookbooktest.New(t)
	cat, err := cookbook.Load(f.Dir, source)
	if err != nil {
		t.Fatal(err)
	}
	w := world{m: &fakeManager{}, lab: &fakeLab{}, store: &fakeStore{peak: 30 << 30}, f: f}
	clock := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	w.p = &Prover{
		Host:     config.Host{Name: "alpaca", Cards: []string{cookbooktest.Card}, Cookbook: f.Dir},
		Catalog:  func() *cookbook.Catalog { return cat },
		Manager:  w.m,
		Store:    w.store,
		Lab:      w.lab,
		Cookbook: &draft.Store{Dir: f.Dir},
		Evidence: t.TempDir(),
		Now:      func() time.Time { clock = clock.Add(time.Minute); return clock },
	}
	return w
}

func passing() Outcome {
	return Outcome{Passed: true, Gates: "load chat reasoning tools context speed", TPS: 360, Served: "m",
		Proof:      json.RawMessage(`{"at":"2026-12-09","on":"owner","gates":"load chat reasoning tools context speed","tps":360,"log":"sha256:0123456789abcdef"}`),
		Record:     []byte("{}\n"),
		RecordName: "rtx-5090-32gb.m.run.json"}
}

func TestProveWritesThePassingProofAndThePeak(t *testing.T) {
	w := newWorld(t, "cookbook")
	w.lab.out = passing()
	res, err := w.p.Run(context.Background(), Request{Model: cookbooktest.Alias})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed || res.Recipe != cookbooktest.BaseID || res.PeakVRAM != 30<<30 || res.Commit == "" || res.PushError != "" {
		t.Fatalf("Result = %+v", res)
	}
	// The engine's key reaches the lab, and the Deployment stops afterwards.
	if !slices.Equal(w.lab.ran, [][2]string{{"http://127.0.0.1:18101", "engine-key"}}) || w.lab.closed != 1 {
		t.Fatalf("lab ran %v, closed %d", w.lab.ran, w.lab.closed)
	}
	if !slices.Equal(w.m.downed, []string{deployment}) {
		t.Fatalf("downed %v, want the Deployment stopped", w.m.downed)
	}
	// The proof is the first of the recipe's proofs, committed and pushed.
	file, err := os.ReadFile(filepath.Join(w.f.Dir, filepath.FromSlash(res.Path)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(file), `"proof":[`+string(w.lab.out.Proof)+`]`) {
		t.Fatalf("recipe file = %s", file)
	}
	if got := w.f.RemoteGit(t, "log", "-1", "--format=%s"); !strings.HasPrefix(got, "Prove "+cookbooktest.BaseID) {
		t.Fatalf("origin's last commit = %q", got)
	}
	// The measured peak is a measured event of the recipe, and the run record is kept.
	if len(w.store.events) != 1 || w.store.events[0].Kind != telemetry.KindMeasured || w.store.events[0].VRAM != 30<<30 ||
		w.store.events[0].Recipe != cookbooktest.BaseID {
		t.Fatalf("events = %+v", w.store.events)
	}
	if _, err := os.Stat(res.Evidence); err != nil {
		t.Fatalf("evidence: %v", err)
	}
}

// A recipe the lab refuses (the KV floor, a card it does not know) loads nothing.
func TestProveRefusedByTheLabLoadsNothing(t *testing.T) {
	w := newWorld(t, "cookbook")
	w.lab.openErr = errors.New("the lab refuses it: below the KV floor")
	if _, err := w.p.Run(context.Background(), Request{Model: cookbooktest.Alias}); err == nil || !strings.Contains(err.Error(), "KV floor") {
		t.Fatalf("Run error = %v, want the lab's refusal", err)
	}
	if len(w.m.ensured) != 0 {
		t.Fatalf("ensured %v, want nothing started", w.m.ensured)
	}
}

// Failed gates write no proof, but the peak the run reached is still measured and the Deployment still stops.
func TestProveWithFailedGatesRecordsThePeakAndWritesNothing(t *testing.T) {
	w := newWorld(t, "cookbook")
	w.lab.out = passing()
	w.lab.out.Passed, w.lab.out.Failed = false, "tools"
	before := w.f.Git(t, "rev-parse", "HEAD")
	res, err := w.p.Run(context.Background(), Request{Model: cookbooktest.Alias})
	if err != nil {
		t.Fatal(err)
	}
	if res.Passed || res.Failed != "tools" || res.Path != "" || w.f.Git(t, "rev-parse", "HEAD") != before {
		t.Fatalf("Result = %+v, want no proof written", res)
	}
	if len(w.store.events) != 1 || len(w.m.downed) != 1 {
		t.Fatalf("events %d, downed %v", len(w.store.events), w.m.downed)
	}
}

// A lab that breaks mid-run is an error, and the card is still freed.
func TestProveStopsTheDeploymentWhenTheLabBreaks(t *testing.T) {
	w := newWorld(t, "cookbook")
	w.lab.runErr = errors.New("the lab wrote no run record: connection refused")
	if _, err := w.p.Run(context.Background(), Request{Model: cookbooktest.Alias}); err == nil {
		t.Fatal("Run succeeded, want the lab's error")
	}
	if len(w.m.downed) != 1 || w.lab.closed != 1 {
		t.Fatalf("downed %v, closed %d", w.m.downed, w.lab.closed)
	}
}

func TestProveKeepRunningLeavesTheDeploymentUp(t *testing.T) {
	w := newWorld(t, "cookbook")
	w.lab.out = passing()
	res, err := w.p.Run(context.Background(), Request{Model: cookbooktest.Alias, KeepRunning: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Running || len(w.m.downed) != 0 {
		t.Fatalf("Running %v, downed %v", res.Running, w.m.downed)
	}
}

// A Registry recipe has no file of ours: a passing proof is reported with its evidence, not written.
func TestProveReportsARegistryRecipesProof(t *testing.T) {
	w := newWorld(t, "registry")
	w.lab.out = passing()
	before := w.f.Git(t, "rev-parse", "HEAD")
	res, err := w.p.Run(context.Background(), Request{Model: cookbooktest.BaseID})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed || res.Path != "" || !strings.Contains(res.Note, "Registry recipe") || w.f.Git(t, "rev-parse", "HEAD") != before {
		t.Fatalf("Result = %+v", res)
	}
}
