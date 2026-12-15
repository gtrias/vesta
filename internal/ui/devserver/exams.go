//go:build uidev

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/exam"
)

// The Exams view's fixture: a small git repository ("sample-app", three commits: the import, a fix and a docs change) for
// the Add exercise form to take Exercises from, and an Exam "main" in the Cookbook that already holds two of them, one
// mined from the history and one written by hand. The real control routes serve them over the temporary Cookbook.

// seedExams writes the sample repository under dir and Exam main into the Cookbook at cookbookDir. It returns the
// repository's path.
func seedExams(dir, cookbookDir string) (string, error) {
	repo := filepath.Join(dir, "sample-app")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		return "", err
	}
	git := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=dev", "-c", "user.email=dev@localhost", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %v: %w: %s", args, err, out)
		}
		return strings.TrimSpace(string(out)), nil
	}
	step := func(file, body, msg string) error {
		if err := os.WriteFile(filepath.Join(repo, file), []byte(body), 0o644); err != nil {
			return err
		}
		if _, err := git("add", "-A"); err != nil {
			return err
		}
		_, err := git("commit", "-q", "-m", msg)
		return err
	}
	if _, err := git("init", "-q", "-b", "main"); err != nil {
		return "", err
	}
	for _, s := range [][3]string{
		{"src.txt", "broken\n", "Import the sample application with a greeting that does not work yet"},
		{"src.txt", "fixed\n", "Fix the greeting so that it says hello to the whole team, not only the first user"},
		{"notes.md", "The greeting is shown to everyone.\n", "Document the greeting in the notes, saying who is greeted and when it is shown"},
	} {
		if err := step(s[0], s[1], s[2]); err != nil {
			return "", err
		}
	}
	ctx := context.Background()
	r, err := exam.RepoAt(repo)
	if err != nil {
		return "", err
	}
	cands, _, err := exam.Mine(ctx, r, time.Time{})
	if err != nil {
		return "", err
	}
	var exs []exam.Exercise
	for _, c := range cands {
		if strings.HasPrefix(c.Instructions, "Document") { // the fix stays free for the form to add
			exs = append(exs, exam.Exercise{ID: c.Merge[:12], Repo: c.Repo, Parent: c.Parent, Merge: c.Merge, Kind: c.Kind,
				Instructions: c.Instructions, Reference: c.Reference, Files: c.Files, Lines: c.Lines, Graded: exam.GradedJudge})
		}
	}
	if len(exs) != 1 {
		return "", fmt.Errorf("the sample repository mined %d documentation Exercises, want 1", len(exs))
	}
	exDir := exam.Path(cookbookDir, "main")
	if _, _, err := exam.Save(exDir, "main", exs, time.Now(), false); err != nil {
		return "", err
	}
	root, err := git("rev-list", "--max-parents=0", "HEAD")
	if err != nil {
		return "", err
	}
	req := exam.Request{Repo: r, Base: root, Task: "Make src.txt say fixed instead of broken, the way a user would ask for it.", Reference: "HEAD~1", Check: "grep -q fixed src.txt"}
	c, err := req.Candidate(ctx)
	if err != nil {
		return "", err
	}
	out, err := exam.Add(ctx, c, req.Commands(), time.Minute)
	if err != nil {
		return "", err
	}
	if _, _, err := exam.Append(exDir, "main", out.Exercise, time.Now()); err != nil {
		return "", err
	}
	return repo, nil
}

// seedExamReports makes Exam main the evidence for omp's default Role: its bars.json and the saved reports of the
// Pool default's members and of one model outside it, so the Pools and Roles views show every status: the reference
// (omp's default model now), inkling passing against it, the Codex model failing, atlas with no report, and glimmer, a
// candidate that clears the bar and is not in the Pool.
func seedExamReports(cookbookDir string, cat *cookbook.Catalog) error {
	dir := exam.Path(cookbookDir, "main")
	e, err := exam.Load(dir)
	if err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(dir, "bars.json"), []byte(`{"roles": {"default": {"completion": 0.85}}}`+"\n"), 0o644); err != nil {
		return err
	}
	ptr := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		model string
		local bool
		pass  bool
		mode  exam.ModeReport
	}{
		{"anthropic/claude-opus-5-5", false, true, exam.ModeReport{CompletionRate: 0.78, Attempts: 6, Solved: 4.68, CostPerSolvedUSD: ptr(1.2)}},
		{"openai-codex/gpt-5-codex", false, true, exam.ModeReport{CompletionRate: 0.4, Attempts: 6, Solved: 2.4, CostPerSolvedUSD: ptr(0.9)}},
		{"inkling", true, true, exam.ModeReport{CompletionRate: 0.71, Attempts: 6, Solved: 4.26, CostPerSolvedUSD: ptr(0), GPUSeconds: 132, GPUPerSolved: ptr(31)}},
		{"glimmer", true, true, exam.ModeReport{CompletionRate: 0.74, Attempts: 6, Solved: 4.44, CostPerSolvedUSD: ptr(0), GPUSeconds: 90, GPUPerSolved: ptr(20)}},
	} {
		digest, _, err := exam.LaunchDigest(cat, c.model)
		if err != nil {
			return err
		}
		c.mode.Mode, c.mode.Exercises = exam.ModeStrict, []exam.ExerciseResult{}
		r := exam.Report{Exam: e.Name, Version: e.Version, Hash: e.Hash, Role: "default", Candidate: c.model, LaunchDigest: digest,
			Local: c.local, Harness: "omp dev", At: time.Now().UTC(), Modes: []exam.ModeReport{c.mode},
			Probe: &exam.ProbeSummary{Ran: 20, Passed: 20, Accuracy: 1, Pass: c.pass}}
		b, err := r.File()
		if err != nil {
			return err
		}
		p := filepath.Join(cookbookDir, filepath.FromSlash(r.Path()))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := atomicfile.Write(p, b, 0o644); err != nil {
			return err
		}
	}
	return nil
}
