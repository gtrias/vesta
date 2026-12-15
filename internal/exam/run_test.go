package exam

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// runEnv is an Env that answers from fields: the Probe's result, how an Attempt ends, and what the judge says.
type runEnv struct {
	probePass bool
	attempts  chan struct{} // when set, each Attempt waits for a token or the context
	verdicts  map[string]string
	plan      string
}

func (e *runEnv) Probe(_ context.Context, c string, progress func(ProbeResult)) (ProbeReport, error) {
	progress(ProbeResult{Case: "read", Outcome: OutcomePass})
	return ProbeReport{Model: c, Total: 1, Ran: 1, Passed: 1, Accuracy: 1, Pass: e.probePass}, nil
}

func (e *runEnv) Attempt(ctx context.Context, x Exercise, n int, c, mode string) (Attempt, error) {
	if e.attempts != nil {
		select {
		case <-e.attempts:
		case <-ctx.Done():
			return Attempt{Exercise: x.ID, Number: n, Model: c, Mode: mode, Stop: StopCancelled}, nil
		}
	}
	return Attempt{Exercise: x.ID, Number: n, Model: c, Mode: mode, Stop: StopDone, WallMillis: 1000, Turns: 3, ToolCalls: 4,
		OutputTokens: 100, Harness: "omp 1", Diff: "diff --git a/f b/f\n+candidate " + mode + "\n", Files: []string{"f"}}, nil
}

func (e *runEnv) Judge(model, candidate string, confirm bool) (Judge, error) {
	if SameFamily(model, candidate) {
		return nil, errors.New("same family")
	}
	return runJudge{e.verdicts}, nil
}
func (e *runEnv) Launch(string) (string, bool, error) { return "digest", true, nil }
func (e *runEnv) Plan(string) string                  { return e.plan }
func (e *runEnv) OutputPrice(string) *float64         { return nil }

type runJudge struct{ verdicts map[string]string }

func (runJudge) Model() string { return "anthropic/claude-x" }
func (j runJudge) Ask(_ context.Context, prompt string) (string, float64, error) {
	for key, v := range j.verdicts {
		if strings.Contains(prompt, key) {
			return `{"verdict":"` + v + `","reason":"Because."}`, 0, nil
		}
	}
	return `{"verdict":"fail","reason":"No."}`, 0, nil
}

func runCookbook(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	xs := []Exercise{
		{ID: "one", Repo: Repo{Name: "r"}, Parent: "p1", Merge: "m1", Kind: KindFix, Instructions: "Fix one", Reference: "ref one", Graded: GradedJudge},
		{ID: "two", Repo: Repo{Name: "r"}, Parent: "p2", Merge: "m2", Kind: KindDocs, Instructions: "Document two", Reference: "ref two", Graded: GradedJudge},
	}
	if _, _, err := Save(Path(dir, "main"), "main", xs, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	return dir
}

func waitRun(t *testing.T, r *Runner, id string) RunView {
	t.Helper()
	for i := 0; i < 500; i++ {
		v, err := r.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Status != RunRunning {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the Run did not end")
	return RunView{}
}

func TestRunGradesAttemptsAsTheyFinishAndReportsBothModes(t *testing.T) {
	env := &runEnv{probePass: true, verdicts: map[string]string{"candidate strict": "accept"}}
	r := NewRunner(context.Background(), runCookbook(t), env)
	r.Seed = func() uint64 { return 1 }
	v, err := r.Start(RunRequest{Exam: "main", Role: "task", Candidate: "local-model", Judge: "anthropic/claude-x", Attempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	if v.Planned != 8 {
		t.Fatalf("2 Exercises x 2 modes x 2 Attempts = 8 planned, got %d", v.Planned)
	}
	v = waitRun(t, r, v.ID)
	if v.Status != RunDone || v.Report == nil || len(v.Steps) != 8 {
		t.Fatalf("run = %+v", v)
	}
	if len(v.Report.Modes) != 2 {
		t.Fatalf("both modes are reported: %+v", v.Report.Modes)
	}
	for _, m := range v.Report.Modes {
		want := map[string]float64{ModeStrict: 1, ModeForgiving: 0}[m.Mode]
		if m.CompletionRate != want {
			t.Fatalf("%s completion = %v, want %v", m.Mode, m.CompletionRate, want)
		}
	}
	if len(v.Review) != SampleSize {
		t.Fatalf("every Attempt is judge-graded, so the human-check list is the %d-item sample: %+v", SampleSize, v.Review)
	}
	d, err := r.Review(v.ID, 0)
	if err != nil || d.Reference == "" || d.Diff == "" || d.Instructions == "" || d.Grade.Judge == nil {
		t.Fatalf("review detail = %+v, %v", d, err)
	}
	if _, err := r.Review(v.ID, len(v.Review)); err == nil {
		t.Fatal("an item past the list must be refused")
	}
	rep, err := r.SavedReport(v.ID)
	if err != nil || rep.Hash != v.Hash || rep.Role != "task" {
		t.Fatalf("saved report = %+v, %v", rep, err)
	}
	saved, err := r.Saved()
	if err != nil || len(saved) != 0 {
		t.Fatalf("nothing is saved until the route commits it: %+v, %v", saved, err)
	}
}

func TestRunEndsAtAFailedProbeWithoutRunningAnExercise(t *testing.T) {
	env := &runEnv{probePass: false}
	r := NewRunner(context.Background(), runCookbook(t), env)
	v, err := r.Start(RunRequest{Exam: "main", Role: "task", Candidate: "broken", Judge: "anthropic/claude-x"})
	if err != nil {
		t.Fatal(err)
	}
	v = waitRun(t, r, v.ID)
	if v.Status != RunDone || len(v.Steps) != 0 || v.Report == nil || v.Report.Probe.Pass || len(v.Report.Modes) != 0 {
		t.Fatalf("run = %+v", v)
	}
	if _, err := v.Report.File(); err != nil {
		t.Fatalf("a failed-Probe report can be saved: %v", err)
	}
}

func TestRunCancelAndOneAtATime(t *testing.T) {
	env := &runEnv{probePass: true, attempts: make(chan struct{})}
	r := NewRunner(context.Background(), runCookbook(t), env)
	req := RunRequest{Exam: "main", Role: "task", Candidate: "m", Judge: "anthropic/claude-x", Attempts: 1}
	v, err := r.Start(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(req); !errors.Is(err, ErrBusy) {
		t.Fatalf("second Run while one is going: %v", err)
	}
	env.attempts <- struct{}{} // one Attempt finishes
	for i := 0; i < 500; i++ {
		if g, _ := r.Get(v.ID); len(g.Steps) == 1 && g.Current != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := r.Cancel(v.ID); err != nil {
		t.Fatal(err)
	}
	v = waitRun(t, r, v.ID)
	if v.Status != RunCancelled || v.Report != nil || len(v.Steps) != 1 {
		t.Fatalf("cancelled run = %+v", v)
	}
	if _, err := r.SavedReport(v.ID); !errors.Is(err, ErrNoReport) {
		t.Fatalf("a cancelled Run has no report to save: %v", err)
	}
	if _, err := r.Start(req); err != nil {
		t.Fatalf("a new Run may start once the last ended: %v", err)
	}
}

func TestRunRefusesWhatCannotBeRun(t *testing.T) {
	env := &runEnv{probePass: true}
	r := NewRunner(context.Background(), runCookbook(t), env)
	for name, req := range map[string]RunRequest{
		"no judge for judge-graded Exercises": {Exam: "main", Role: "task", Candidate: "m"},
		"judge of the candidate's family":     {Exam: "main", Role: "task", Candidate: "anthropic/claude-y", Judge: "anthropic/claude-x"},
		"unknown Exam":                        {Exam: "nope", Role: "task", Candidate: "m", Judge: "anthropic/claude-x"},
		"bad mode":                            {Exam: "main", Role: "task", Candidate: "m", Judge: "anthropic/claude-x", Mode: "lax"},
		"no candidate":                        {Exam: "main", Role: "task", Judge: "anthropic/claude-x"},
	} {
		var bad *BadRequestError
		if _, err := r.Start(req); !errors.As(err, &bad) {
			t.Errorf("%s: err = %v, want a BadRequestError", name, err)
		}
	}
	env.plan = "claude-max"
	var bad *BadRequestError
	if _, err := r.Start(RunRequest{Exam: "main", Role: "task", Candidate: "anthropic/claude-sonnet", Judge: "openai/gpt-x"}); !errors.As(err, &bad) ||
		!strings.Contains(err.Error(), "confirmation") {
		t.Errorf("a candidate that spends a Plan's quota needs confirmation: %v", err)
	}
}
