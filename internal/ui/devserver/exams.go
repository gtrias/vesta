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
