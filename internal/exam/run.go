package exam

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Statuses of a Run, and the phase a running one is in.
const (
	RunRunning   = "running"
	RunDone      = "done"
	RunFailed    = "failed"
	RunCancelled = "cancelled"

	PhaseProbe    = "probe"
	PhaseAttempts = "attempts"
)

// keptRuns is how many finished Runs the Runner remembers for the web UI: their human-check list needs the Attempts.
const keptRuns = 8

// DefaultAttempts is the Attempts per Exercise and mode a Run asks for when its request says none.
const DefaultAttempts = 3

// RunRequest is what one Exam run is asked to do: `vesta exam probe`, `attempt`, `grade` and `report` in one go, for one
// candidate and one Role.
type RunRequest struct {
	Exam      string `json:"exam"`
	Role      string `json:"role"`
	Candidate string `json:"candidate"`
	// Reference is the model the Role uses now, which the quota a local candidate saves is priced at; "" prices none.
	Reference string `json:"reference"`
	// Judge grades the judge-graded Exercises and gives a second opinion on a failed check; "" grades by tests only.
	Judge string `json:"judge"`
	// ConfirmQuota says that spending the quota of the judge's Plan is agreed. A Plan model is never used without it.
	ConfirmQuota bool   `json:"confirm_quota"`
	Attempts     int    `json:"attempts"` // per Exercise and mode; 0 means DefaultAttempts
	Mode         string `json:"mode"`     // ModeStrict, ModeForgiving or "both" (also ""): the Harness modes to run
}

// Env is everything a Run needs from the Host it runs on: the endpoint, the Harness and the catalog. The CLI brings
// real ones, the dev server fake ones.
type Env interface {
	// Probe asks the candidate the Probe's turns; progress is told each result as it comes.
	Probe(ctx context.Context, candidate string, progress func(ProbeResult)) (ProbeReport, error)
	// Attempt runs one Attempt of x as the candidate in the Harness mode.
	Attempt(ctx context.Context, x Exercise, number int, candidate, mode string) (Attempt, error)
	// Judge returns the judge model asks for, or an error when it may not be used: a family of a candidate, a model this
	// Host cannot ask, a Plan's quota spent without confirm.
	Judge(model, candidate string, confirmQuota bool) (Judge, error)
	// Launch names the launch the candidate runs on (a new quant or an engine bump changes it) and whether it runs on
	// this Host's cards.
	Launch(candidate string) (digest string, local bool, err error)
	// Plan is the Plan whose quota a run of model spends, or "" for a model that spends none (a local one).
	Plan(model string) string
	// OutputPrice is the price per million output tokens of a Provider model, when learned.
	OutputPrice(model string) *float64
}

// BadRequestError is the refusal of a request that cannot be run as asked.
type BadRequestError struct{ Msg string }

func (e *BadRequestError) Error() string { return e.Msg }

func badf(format string, a ...any) error { return &BadRequestError{fmt.Sprintf(format, a...)} }

// ErrBusy is the refusal to start a Run while another one holds the cards: Attempts run one at a time.
var ErrBusy = errors.New("another Exam run is in progress: cancel it or wait for it to end")

// ErrNoRun is the answer for a Run the Runner does not hold (never started, or forgotten after a restart).
var ErrNoRun = errors.New("no such Exam run")

// Runner runs Exams for the web UI: one at a time, in the background, with progress and a cancel, and keeps the last
// few so their report can be saved and their human-check list looked at.
type Runner struct {
	// Cookbook is the Cookbook directory the Exams are read from.
	Cookbook string
	Env      Env
	// Seed picks the random sample of the human-check list; nil uses the time.
	Seed func() uint64
	Now  func() time.Time

	ctx  context.Context
	mu   sync.Mutex
	runs []*Run // oldest first
}

// NewRunner makes a Runner whose Runs end when ctx does.
func NewRunner(ctx context.Context, cookbook string, env Env) *Runner {
	return &Runner{Cookbook: cookbook, Env: env, ctx: ctx, Now: time.Now}
}

// Run is one Exam run of a candidate.
type Run struct {
	mu     sync.Mutex
	id     string
	req    RunRequest
	cancel context.CancelFunc

	status, phase, err string
	started, finished  time.Time
	saved              bool

	exam      Exam
	exercises []Exercise
	modes     []string
	attempts  int

	probe  *ProbeReport
	steps  []StepView
	runs   []Attempt
	grades []Grade
	cur    *Position
	review []Review
	report *Report
}

// Position is the Attempt a Run is on.
type Position struct {
	Exercise  string `json:"exercise"`
	Number    int    `json:"exercise_n"` // the Exercise's place among the Exam's, from 1
	Mode      string `json:"mode"`
	Attempt   int    `json:"attempt"`
	Attempts  int    `json:"attempts"` // Attempts per Exercise and mode
	Exercises int    `json:"exercises"`
}

// StepView is one finished Attempt of a Run, with how it was graded.
type StepView struct {
	Exercise string  `json:"exercise"`
	Kind     string  `json:"kind"`
	Mode     string  `json:"mode"`
	Attempt  int     `json:"attempt"`
	Stop     string  `json:"stop"`
	WallMS   int64   `json:"wall_ms"`
	Graded   string  `json:"graded"`
	Solved   float64 `json:"solved"`
	Verdict  string  `json:"verdict,omitempty"` // the judge's, when it gave one
	Disagree bool    `json:"disagree,omitempty"`
	Ungraded bool    `json:"ungraded,omitempty"`
}

// RunView is a Run as GET /exams/runs shows it.
type RunView struct {
	ID       string       `json:"id"`
	Request  RunRequest   `json:"request"`
	Status   string       `json:"status"`
	Phase    string       `json:"phase,omitempty"`
	Error    string       `json:"error,omitempty"`
	Started  time.Time    `json:"started"`
	Finished *time.Time   `json:"finished,omitempty"`
	Hash     string       `json:"hash"`
	Version  int          `json:"version"`
	Modes    []string     `json:"modes"`
	Planned  int          `json:"planned"` // Attempts the Run will make
	Done     int          `json:"done"`
	Probe    *ProbeReport `json:"probe,omitempty"`
	Current  *Position    `json:"current,omitempty"`
	Steps    []StepView   `json:"steps"`
	Report   *Report      `json:"report,omitempty"`
	Review   []Review     `json:"human_check"`
	Saved    bool         `json:"saved"`
}

// ReviewDetail is one Attempt of the human-check list with everything a human needs to judge it: the task, the
// reference, the candidate's diff and how it was graded.
type ReviewDetail struct {
	Review
	Kind         string   `json:"kind"`
	Repo         string   `json:"repo"`
	Instructions string   `json:"instructions"`
	Reference    string   `json:"reference_diff"`
	Diff         string   `json:"diff"`
	Files        []string `json:"files_changed"`
	Stop         string   `json:"stop"`
	Detail       string   `json:"detail,omitempty"`
	Grade        Grade    `json:"grade"`
}

// Start validates req and starts the Run in the background. A BadRequestError says the request cannot be run; ErrBusy
// that another Run is going.
func (r *Runner) Start(req RunRequest) (RunView, error) {
	if !ValidName(req.Exam) {
		return RunView{}, badf("exam %q: use lowercase letters, digits and - _ . for an Exam's name", req.Exam)
	}
	if !ValidName(req.Role) {
		return RunView{}, badf("role %q: use lowercase letters, digits and - _ . for a Role's name", req.Role)
	}
	if req.Candidate == "" {
		return RunView{}, badf("a candidate model is required")
	}
	if req.Attempts == 0 {
		req.Attempts = DefaultAttempts
	}
	if req.Attempts < 1 || req.Attempts > 10 {
		return RunView{}, badf("attempts is a number from 1 to 10")
	}
	var modes []string
	switch req.Mode {
	case "", "both":
		req.Mode = "both"
		modes = []string{ModeStrict, ModeForgiving}
	case ModeStrict, ModeForgiving:
		modes = []string{req.Mode}
	default:
		return RunView{}, badf("mode %q: use strict, forgiving or both", req.Mode)
	}
	dir := Path(r.Cookbook, req.Exam)
	e, err := Load(dir)
	if errors.Is(err, os.ErrNotExist) {
		return RunView{}, badf("no Exam %q in the Cookbook: add Exercises on the Exams view first", req.Exam)
	}
	if err != nil {
		return RunView{}, err
	}
	run := &Run{id: newRunID(), req: req, exam: e, modes: modes, attempts: req.Attempts, status: RunRunning, phase: PhaseProbe}
	needJudge := false
	for _, en := range e.Exercises {
		x, err := LoadExercise(dir, en.ID)
		if err != nil {
			return RunView{}, err
		}
		run.exercises = append(run.exercises, x)
		needJudge = needJudge || x.Graded != GradedTests || x.Check == nil
	}
	if len(run.exercises) == 0 {
		return RunView{}, badf("the Exam %s holds no Exercise", req.Exam)
	}
	if plan := r.Env.Plan(req.Candidate); plan != "" && !req.ConfirmQuota {
		return RunView{}, badf("the candidate %s spends the quota of Plan %s; a run that spends a Plan's quota needs your confirmation", req.Candidate, plan)
	}
	var judge Judge
	switch {
	case req.Judge != "":
		if judge, err = r.Env.Judge(req.Judge, req.Candidate, req.ConfirmQuota); err != nil {
			return RunView{}, &BadRequestError{err.Error()}
		}
	case needJudge:
		return RunView{}, badf("some Exercises are judge-graded: name a judge, a model of another family than the candidate")
	}
	r.mu.Lock()
	for _, o := range r.runs {
		if o.snapshot().Status == RunRunning {
			r.mu.Unlock()
			return RunView{}, ErrBusy
		}
	}
	ctx, cancel := context.WithCancel(r.ctx)
	run.cancel = cancel
	run.started = r.Now()
	r.runs = append(r.runs, run)
	if len(r.runs) > keptRuns {
		r.runs = r.runs[len(r.runs)-keptRuns:]
	}
	r.mu.Unlock()
	go r.execute(ctx, run, judge)
	return run.snapshot(), nil
}

func newRunID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Runs lists the Runs the Runner holds, newest first.
func (r *Runner) Runs() []RunView {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RunView, 0, len(r.runs))
	for _, run := range slices.Backward(r.runs) {
		out = append(out, run.snapshot())
	}
	return out
}

func (r *Runner) find(id string) (*Run, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, run := range r.runs {
		if run.id == id {
			return run, nil
		}
	}
	return nil, ErrNoRun
}

// Get is the Run id.
func (r *Runner) Get(id string) (RunView, error) {
	run, err := r.find(id)
	if err != nil {
		return RunView{}, err
	}
	return run.snapshot(), nil
}

// Cancel ends Run id: the Attempt on screen is stopped and its checkout deleted. Cancelling a finished Run changes nothing.
func (r *Runner) Cancel(id string) (RunView, error) {
	run, err := r.find(id)
	if err != nil {
		return RunView{}, err
	}
	run.cancel()
	return run.snapshot(), nil
}

// Review is item n of Run id's human-check list.
func (r *Runner) Review(id string, n int) (ReviewDetail, error) {
	run, err := r.find(id)
	if err != nil {
		return ReviewDetail{}, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if n < 0 || n >= len(run.review) {
		return ReviewDetail{}, fmt.Errorf("the human-check list of Run %s has %d items", id, len(run.review))
	}
	rv := run.review[n]
	d := ReviewDetail{Review: rv}
	for _, x := range run.exercises {
		if x.ID == rv.Exercise {
			d.Kind, d.Repo, d.Instructions, d.Reference = x.Kind, x.Repo.Name, x.Instructions, x.Reference
		}
	}
	for _, a := range run.runs {
		if a.Exercise == rv.Exercise && a.Number == rv.Attempt && a.Mode == rv.Mode && a.Model == rv.Model {
			d.Diff, d.Files, d.Stop, d.Detail = a.Diff, a.Files, a.Stop, a.Detail
		}
	}
	for _, g := range run.grades {
		if g.Exercise == rv.Exercise && g.Attempt == rv.Attempt && g.Mode == rv.Mode && g.Model == rv.Model {
			d.Grade = g
		}
	}
	return d, nil
}

// SavedReport returns the finished Run id's report for saving; ErrNoReport when it has none (it failed or was cancelled).
func (r *Runner) SavedReport(id string) (Report, error) {
	run, err := r.find(id)
	if err != nil {
		return Report{}, err
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.report == nil {
		return Report{}, ErrNoReport
	}
	return *run.report, nil
}

// MarkSaved records that Run id's report is in the Cookbook.
func (r *Runner) MarkSaved(id string) {
	if run, err := r.find(id); err == nil {
		run.mu.Lock()
		run.saved = true
		run.mu.Unlock()
	}
}

// ErrNoReport is the answer for a Run that has no report to save: it ended before it had one.
var ErrNoReport = errors.New("this Exam run has no report: it did not finish")

func (run *Run) snapshot() RunView {
	run.mu.Lock()
	defer run.mu.Unlock()
	v := RunView{ID: run.id, Request: run.req, Status: run.status, Phase: run.phase, Error: run.err, Started: run.started,
		Hash: run.exam.Hash, Version: run.exam.Version, Modes: run.modes, Probe: run.probe, Report: run.report, Saved: run.saved,
		Planned: len(run.exercises) * len(run.modes) * run.attempts, Done: len(run.steps),
		Steps: slices.Clone(run.steps), Review: slices.Clone(run.review)}
	if v.Steps == nil {
		v.Steps = []StepView{}
	}
	if v.Review == nil {
		v.Review = []Review{}
	}
	if !run.finished.IsZero() {
		f := run.finished
		v.Finished = &f
	}
	if run.status == RunRunning && run.cur != nil {
		c := *run.cur
		v.Current = &c
	}
	return v
}

func (run *Run) set(f func()) {
	run.mu.Lock()
	f()
	run.mu.Unlock()
}

// end closes the Run with a status, and why.
func (run *Run) end(now time.Time, status, why string) {
	run.set(func() {
		run.status, run.err, run.phase, run.cur, run.finished = status, why, "", nil, now
	})
}

func (r *Runner) execute(ctx context.Context, run *Run, judge Judge) {
	defer run.cancel()
	stopped := func() bool {
		if ctx.Err() == nil {
			return false
		}
		run.end(r.Now(), RunCancelled, "cancelled")
		return true
	}
	req := run.req
	probe, err := r.Env.Probe(ctx, req.Candidate, func(res ProbeResult) {
		run.set(func() {
			if run.probe == nil {
				run.probe = &ProbeReport{Model: req.Candidate, Total: len(ProbeCases()), Results: []ProbeResult{}}
			}
			run.probe.Results = append(run.probe.Results, res)
			run.probe.Ran++
			if res.Outcome == OutcomePass {
				run.probe.Passed++
			}
		})
	})
	if err != nil {
		if !stopped() {
			run.end(r.Now(), RunFailed, "the Probe could not run: "+err.Error())
		}
		return
	}
	run.set(func() { p := probe; run.probe = &p })
	digest, local, err := r.Env.Launch(req.Candidate)
	if err != nil {
		run.end(r.Now(), RunFailed, err.Error())
		return
	}
	in := ReportInput{Exam: run.exam, Exercises: map[string]Exercise{}, Role: req.Role, Candidate: req.Candidate,
		Reference: req.Reference, LaunchDigest: digest, Local: local, Judge: req.Judge, At: r.Now(), Probe: &probe}
	if !probe.Pass {
		// The Exam ends at the Probe: no Exercise runs, and the report says so.
		rep := in.failedProbe()
		run.set(func() { run.report = &rep })
		run.end(r.Now(), RunDone, "")
		return
	}
	run.set(func() { run.phase = PhaseAttempts })
	grader := Grader{Judge: judge}
	for _, x := range run.exercises {
		in.Exercises[x.ID] = x
	}
	for i, x := range run.exercises {
		for _, mode := range run.modes {
			for n := 1; n <= run.attempts; n++ {
				run.set(func() {
					run.cur = &Position{Exercise: x.ID, Number: i + 1, Mode: mode, Attempt: n, Attempts: run.attempts, Exercises: len(run.exercises)}
				})
				a, err := r.Env.Attempt(ctx, x, n, req.Candidate, mode)
				if err != nil {
					if !stopped() {
						run.end(r.Now(), RunFailed, fmt.Sprintf("Exercise %s, %s Attempt %d: %v", x.ID, mode, n, err))
					}
					return
				}
				if a.Stop == StopCancelled || ctx.Err() != nil {
					run.end(r.Now(), RunCancelled, "cancelled")
					return
				}
				g, err := grader.Grade(ctx, x, a)
				if err != nil {
					if !stopped() {
						run.end(r.Now(), RunFailed, fmt.Sprintf("grading Exercise %s, %s Attempt %d: %v", x.ID, mode, n, err))
					}
					return
				}
				st := StepView{Exercise: x.ID, Kind: x.Kind, Mode: mode, Attempt: n, Stop: a.Stop, WallMS: a.WallMillis, Graded: g.Graded,
					Solved: g.Solved, Disagree: g.Disagree, Ungraded: g.Ungraded()}
				if g.Judge != nil {
					st.Verdict = g.Judge.Verdict
				}
				run.set(func() {
					run.runs = append(run.runs, a)
					run.grades = append(run.grades, g)
					run.steps = append(run.steps, st)
				})
			}
		}
	}
	run.mu.Lock()
	in.Attempts, in.Grades = slices.Clone(run.runs), slices.Clone(run.grades)
	run.mu.Unlock()
	seed := uint64(r.Now().UnixNano())
	if r.Seed != nil {
		seed = r.Seed()
	}
	in.Review = HumanCheck(in.Grades, seed)
	in.Harness = in.Attempts[0].Harness
	if req.Reference != "" && local {
		in.ReferenceOutputPrice = r.Env.OutputPrice(req.Reference)
	}
	rep, err := BuildReport(in)
	if err != nil {
		run.end(r.Now(), RunFailed, err.Error())
		return
	}
	run.set(func() { run.report, run.review = &rep, in.Review })
	run.end(r.Now(), RunDone, "")
}

// failedProbe is the report of an Exam that ended at the Probe: the Probe's result and no Harness mode.
func (in ReportInput) failedProbe() Report {
	p := in.Probe
	return Report{Exam: in.Exam.Name, Version: in.Exam.Version, Hash: in.Exam.Hash, Role: in.Role, Candidate: in.Candidate,
		Reference: in.Reference, LaunchDigest: in.LaunchDigest, Local: in.Local, Judge: in.Judge, At: in.At.UTC(),
		Probe: &ProbeSummary{Ran: p.Ran, Passed: p.Passed, Silent: p.Silent, Accuracy: p.Accuracy, Pass: p.Pass}, Modes: []ModeReport{}}
}

// SavedReport is a report the Cookbook holds and whether it still describes the Exam and the candidate's launch.
type SavedReport struct {
	Report
	Stale string `json:"stale"` // "" when fresh, else why not
}

// Saved lists the saved reports of every readable Exam in the Cookbook, each with why it is stale, if it is. launch
// gives the digest of a candidate's launch on this Host; an error (the candidate is gone from this Host) leaves only the
// Exam's hash to say.
func Saved(cookbook string, launch func(candidate string) (string, error)) ([]SavedReport, error) {
	out := []SavedReport{}
	paths, _ := filepath.Glob(filepath.Join(cookbook, "vesta", "exams", "*", "exam.json"))
	for _, p := range paths {
		e, err := Load(filepath.Dir(p))
		if err != nil {
			continue // GET /exams names the Exams that cannot be read
		}
		reps, err := LoadReports(cookbook, e.Name)
		if err != nil {
			return nil, err
		}
		for _, rep := range reps {
			digest, err := launch(rep.Candidate)
			if err != nil {
				digest = ""
			}
			out = append(out, SavedReport{Report: rep, Stale: rep.Stale(e.Hash, digest)})
		}
	}
	return out, nil
}

// Saved is Saved over this Runner's Cookbook and Host.
func (r *Runner) Saved() ([]SavedReport, error) {
	return Saved(r.Cookbook, func(c string) (string, error) {
		d, _, err := r.Env.Launch(c)
		return d, err
	})
}
