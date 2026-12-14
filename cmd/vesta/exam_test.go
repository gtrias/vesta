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
