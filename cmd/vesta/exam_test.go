package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/exam"
)

func examGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=D", "-c", "user.email=d@e.f"}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestExamBuildFreezesAndLists(t *testing.T) {
	exam.GHBinary = ""
	repo, cook := t.TempDir(), t.TempDir()
	examGit(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "src.txt"), "broken\n")
	examGit(t, repo, "add", "-A")
	examGit(t, repo, "commit", "-q", "-m", "initial import of the fixture repository with one file in it")
	writeFile(t, filepath.Join(repo, "src.txt"), "fixed\n")
	writeFile(t, filepath.Join(repo, "a_test.go"), "package a\n")
	examGit(t, repo, "add", "-A")
	examGit(t, repo, "commit", "-q", "-m", "Fix the greeting so that it says hello to the whole team, not one user")
	prev := examCookbookDir
	examCookbookDir = func() (string, error) { return cook, nil }
	t.Cleanup(func() { examCookbookDir = prev })

	args := []string{"build", "--repo", repo, "--name", "t", "--test", "grep -q fixed src.txt", "--since", "30d"}
	var out bytes.Buffer
	if err := runExam(args, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "1 Exercises, 1 graded by tests") {
		t.Errorf("output:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(cook, "vesta/exams/t/exam.json")); err != nil {
		t.Error(err)
	}
	out.Reset()
	if err := runExam(args, &out); err != nil || !strings.Contains(out.String(), "unchanged") {
		t.Errorf("second build: %v\n%s", err, out.String())
	}
	out.Reset()
	if err := runExam([]string{"ls"}, &out); err != nil || !strings.Contains(out.String(), "t ") || !strings.Contains(out.String(), "1 by tests") {
		t.Errorf("ls: %v\n%s", err, out.String())
	}
	if err := runExam([]string{"build", "--repo", repo, "--since", "x"}, &out); err == nil || !strings.Contains(err.Error(), "--since") {
		t.Errorf("bad age: %v", err)
	}
}

func TestExamAddRmAndLsExercises(t *testing.T) {
	exam.GHBinary = ""
	repo, cook, sessions := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", sessions)
	examGit(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "src.txt"), "broken\n")
	examGit(t, repo, "add", "-A")
	examGit(t, repo, "commit", "-q", "-m", "initial import of the fixture repository with one file in it")
	writeFile(t, filepath.Join(repo, "src.txt"), "fixed\n")
	examGit(t, repo, "add", "-A")
	examGit(t, repo, "commit", "-q", "-m", "Fix the greeting so that it says hello to the whole team, not one user")
	prev := examCookbookDir
	examCookbookDir = func() (string, error) { return cook, nil }
	t.Cleanup(func() { examCookbookDir = prev })
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := runExam(args, &out)
		return out.String(), err
	}

	out, err := run("add", "mine", "--repo", repo, "--commit", "HEAD", "--check", "grep -q fixed src.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"added Exercise", "version 1", "1 Exercises", "graded by tests", "verified: its check fails at the base and passes at the reference"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	base := strings.TrimSpace(gitOut(t, repo, "rev-parse", "HEAD~1"))
	out, err = run("add", "mine", "--repo", repo, "--base", base, "--task", "Make src.txt say fixed.", "--check", "grep -q nothing src.txt", "--reference", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "version 2") || !strings.Contains(out, "graded by a judge: the check you gave was not verified (check fails at the merge)") {
		t.Errorf("an unusable check:\n%s", out)
	}
	if _, err := run("add", "mine", "--repo", repo, "--base", base, "--task", "x", "--commit", "HEAD"); err == nil {
		t.Error("two entry points")
	}
	if _, err := run("add", "mine", "--repo", repo); err == nil || !strings.Contains(err.Error(), "name one of") {
		t.Errorf("no entry point: %v", err)
	}

	listing, err := run("ls", "mine")
	if err != nil || !strings.Contains(listing, "mine v2") || !strings.Contains(listing, "commit") || !strings.Contains(listing, "Fix the greeting") ||
		!strings.Contains(listing, "scratch") {
		t.Errorf("ls mine: %v\n%s", err, listing)
	}
	id := strings.Fields(strings.Split(listing, "\n")[1])[0]
	out, err = run("rm", "mine", id)
	if err != nil || !strings.Contains(out, "now version 3") || !strings.Contains(out, "1 Exercises") {
		t.Errorf("rm: %v\n%s", err, out)
	}
	if _, err := run("rm", "mine", strings.Fields(strings.Split(func() string { s, _ := run("ls", "mine"); return s }(), "\n")[1])[0]); err == nil ||
		!strings.Contains(err.Error(), "no Exercise") {
		t.Errorf("the last Exercise: %v", err)
	}

	// A session: its first message is the task, the commits made while it ran are the base and the fix.
	writeFile(t, filepath.Join(sessions, "sessions", "--p--", "2020-01-01T00-00-00-000Z_cafe0001.jsonl"),
		`{"type":"session","id":"cafe0001","timestamp":"2020-01-01T00:00:00Z","cwd":"`+repo+`"}`+"\n"+
			`{"type":"message","timestamp":"2020-01-01T00:01:00Z","message":{"role":"user","content":"Make the greeting say fixed."}}`+"\n")
	if _, err := run("add", "mine", "--session", "cafe0001"); err == nil || !strings.Contains(err.Error(), "no commit from before the session") {
		t.Errorf("a session that began before the repo's first commit: %v", err)
	}
	if _, err := run("add", "mine", "--session", "nothing-like-it"); err == nil || !strings.Contains(err.Error(), "no omp session") {
		t.Errorf("an unknown session: %v", err)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
