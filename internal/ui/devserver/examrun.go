//go:build uidev

package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/exam"
)

// The Roles view's Exam runs over fakes: a Probe and Attempts that take a moment and end the way the candidate's name
// says, graded by the real Grader (the sample repository's check runs for real), and saved reports of a fresh, a stale
// and a Probe-failed candidate so the evidence card has rows. The real control routes and Runner serve them.

// fakeExamEnv is the exam.Env of the dev server. A candidate named "broken..." fails the Probe; one with a "/" runs on a
// Plan; every other is a local alias. Attempt 1 of a strict run leaves nothing, so it fails.
type fakeExamEnv struct {
	delay time.Duration
	cat   func() *cookbook.Catalog
}

func (e fakeExamEnv) wait(ctx context.Context) error {
	select {
	case <-time.After(e.delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e fakeExamEnv) Probe(ctx context.Context, candidate string, progress func(exam.ProbeResult)) (exam.ProbeReport, error) {
	rep := exam.ProbeReport{Model: candidate, At: time.Now().UTC(), Total: 20, Results: []exam.ProbeResult{}}
	broken := strings.HasPrefix(candidate, "broken")
	for i := 0; i < rep.Total; i++ {
		if err := e.wait(ctx); err != nil {
			return rep, err
		}
		res := exam.ProbeResult{Case: fmt.Sprintf("case-%d", i+1), Outcome: exam.OutcomePass, Millis: 40}
		if broken && i%2 == 1 {
			res.Outcome = exam.OutcomeProse
		}
		rep.Results = append(rep.Results, res)
		rep.Ran++
		if res.Outcome == exam.OutcomePass {
			rep.Passed++
		}
		progress(res)
		if broken && rep.Ran == 6 {
			rep.Stopped = "so many wrong turns that 90 % is out of reach"
			break
		}
	}
	rep.Accuracy = float64(rep.Passed) / float64(rep.Ran)
	rep.Pass = rep.Stopped == "" && rep.Accuracy >= exam.MinAccuracy
	return rep, nil
}

func (e fakeExamEnv) Attempt(ctx context.Context, x exam.Exercise, n int, candidate, mode string) (exam.Attempt, error) {
	a := exam.Attempt{Exercise: x.ID, Number: n, Model: candidate, Mode: mode, Stop: exam.StopDone, Turns: 5, ToolCalls: 8, ToolErrors: 1,
		OutputTokens: 900, WallMillis: 20000, Harness: "omp dev"}
	if err := e.wait(ctx); err != nil {
		a.Stop = exam.StopCancelled
		return a, nil
	}
	if mode == exam.ModeStrict && n == 1 {
		return a, nil // nothing changed: fails
	}
	if x.Check != nil {
		a.Diff = x.Reference // the reference's own change passes the Exercise's check
	} else {
		a.Diff = "diff --git a/notes.md b/notes.md\n--- a/notes.md\n+++ b/notes.md\n@@ -1 +1 @@\n-The greeting is shown.\n+The greeting is shown to everyone.\n"
	}
	a.Files = []string{"src.txt"}
	return a, nil
}

func (e fakeExamEnv) Judge(model, candidate string, confirmQuota bool) (exam.Judge, error) {
	if exam.SameFamily(model, candidate) {
		return nil, errors.New("the judge " + model + " is of the family of the candidate " + candidate)
	}
	if strings.HasPrefix(model, "anthropic/") && !confirmQuota {
		return nil, errors.New(model + " spends the quota of Plan claude-max; a run that spends a Plan's quota needs your confirmation")
	}
	return fakeJudge{model}, nil
}

// Launch is the real digest of a model the Cookbook knows and "model:NAME" for any other, which the Probe and the saved
// reports below take for a local alias.
func (e fakeExamEnv) Launch(candidate string) (string, bool, error) {
	digest, _, err := exam.LaunchDigest(e.cat(), candidate)
	return digest, !strings.Contains(candidate, "/"), err
}

func (e fakeExamEnv) Plan(model string) string {
	if strings.HasPrefix(model, "anthropic/") {
		return "claude-max"
	}
	return ""
}

func (e fakeExamEnv) OutputPrice(string) *float64 { p := 15.0; return &p }

// fakeJudge accepts a change to notes.md that says "everyone", and fails the rest.
type fakeJudge struct{ model string }

func (j fakeJudge) Model() string { return j.model }
func (j fakeJudge) Ask(_ context.Context, prompt string) (string, float64, error) {
	if strings.Contains(prompt, "+The greeting is shown to everyone.") {
		return `{"verdict":"accept","reason":"It says who is greeted, as the reference does."}`, 0, nil
	}
	return `{"verdict":"fail","reason":"The candidate changed nothing the task asked for."}`, 0, nil
}

// seedRunReports writes three saved reports of Exam main for a Role no Harness claims ("review", so no Pool shows an Exam status for it): a fresh one, one whose launch has changed
// since and one that failed the Probe.
func seedRunReports(cookbookDir string) error {
	e, err := exam.Load(exam.Path(cookbookDir, "main"))
	if err != nil {
		return err
	}
	mode := func(name string, rate float64, gpuPer float64) exam.ModeReport {
		g := gpuPer
		return exam.ModeReport{Mode: name, Attempts: 12, Solved: math.Round(rate*12*2) / 2, CompletionRate: rate, ToolAccuracy: 0.94, SilentRate: 0.01,
			MedianWallMS: 64000, MedianWallSolvedMS: 58000, MedianTurns: 9, MedianOutputTokens: 2400, GPUSeconds: 900, GPUPerSolved: &g,
			Exercises: []exam.ExerciseResult{{Exercise: "a", Kind: "fix", Attempts: 6, SolvedIn: 4, Solved: 4}, {Exercise: "b", Kind: "docs", Attempts: 6, SolvedIn: 5, Solved: 5}}}
	}
	base := exam.Report{Exam: e.Name, Version: e.Version, Hash: e.Hash, Role: "review", Local: true, Harness: "omp dev", At: time.Now().Add(-48 * time.Hour).UTC()}
	fresh := base
	fresh.Candidate, fresh.LaunchDigest, fresh.Reference = "qwen4", "model:qwen4", "anthropic/claude-haiku-4-5"
	fresh.Probe = &exam.ProbeSummary{Ran: 20, Passed: 19, Accuracy: 0.95, Pass: true}
	q := 4.2
	fresh.Modes = []exam.ModeReport{mode("forgiving", 0.75, 160), mode("strict", 0.58, 290)}
	fresh.Modes[0].QuotaSavedUSD = &q
	stale := base
	stale.Candidate, stale.LaunchDigest = "gemma2", "model:gemma2-old-pin"
	stale.Probe = &exam.ProbeSummary{Ran: 20, Passed: 20, Accuracy: 1, Pass: true}
	stale.Modes = []exam.ModeReport{mode("strict", 0.42, 410)}
	broken := base
	broken.Candidate, broken.LaunchDigest = "broken-template", "model:broken-template"
	broken.Probe = &exam.ProbeSummary{Ran: 6, Passed: 3, Silent: 1, Accuracy: 0.5, Pass: false}
	broken.Modes = []exam.ModeReport{}
	for _, r := range []exam.Report{fresh, stale, broken} {
		b, err := r.File()
		if err != nil {
			return err
		}
		p := filepath.Join(cookbookDir, filepath.FromSlash(r.Path()))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}
