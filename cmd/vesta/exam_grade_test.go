package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/quota"
)

const examFixDiff = "diff --git a/src.txt b/src.txt\n--- a/src.txt\n+++ b/src.txt\n@@ -1 +1 @@\n-broken\n+fixed\n"

// gradeCLIFixture is a Cookbook with an alias "judge" and a Plan that pays for Sonnet, an Exam "main" of two Exercises
// (one test-graded, one judge-graded), a fake omp that answers every judge call with reply, and a file of one Attempt
// at each by the model vesta/qwen3-coder. It returns the Attempts' file and the judge's calls file.
func gradeCLIFixture(t *testing.T, reply string) (attempts, calls string) {
	t.Helper()
	exam.GHBinary = ""
	cook := fixture(t, `{"l": "basalt"}`)
	writeFile(t, filepath.Join(cook, "vesta/plans.json"),
		`{"max": {"provider": "anthropic", "kind": "subscription", "models": ["claude-sonnet-5-5"], "harnesses": ["omp"]}}`)
	writeFile(t, filepath.Join(cook, "vesta/aliases.json"), `{"judge": "m.l", "qwen3-coder": "m.l"}`)
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /plans": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(control.PlansReply{Plans: []quota.PlanState{{Name: "max", Provider: "anthropic", Effect: quota.EffectNone}}})
		},
	})
	repo := t.TempDir()
	examGit(t, repo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, "src.txt"), "broken\n")
	examGit(t, repo, "add", "-A")
	examGit(t, repo, "commit", "-q", "-m", "initial import of the fixture repository with one file in it")
	writeFile(t, filepath.Join(repo, "src.txt"), "fixed\n")
	examGit(t, repo, "add", "-A")
	examGit(t, repo, "commit", "-q", "-m", "Fix the greeting so that it says hello to the whole team, not one user")
	base := strings.TrimSpace(gitOut(t, repo, "rev-parse", "HEAD~1"))
	var out bytes.Buffer
	if err := runExam([]string{"add", "main", "--repo", repo, "--commit", "HEAD", "--check", "grep -q fixed src.txt"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runExam([]string{"add", "main", "--repo", repo, "--base", base, "--task", "Make src.txt say fixed."}, &out); err != nil {
		t.Fatal(err)
	}
	e, err := exam.Load(exam.Path(cook, "main"))
	if err != nil || len(e.Exercises) != 2 {
		t.Fatalf("exam %+v, %v", e, err)
	}
	var list []exam.Attempt
	for _, en := range e.Exercises {
		list = append(list, exam.Attempt{Exercise: en.ID, Number: 1, Model: "vesta/qwen3-coder", Mode: exam.ModeStrict, Diff: examFixDiff})
	}
	b, _ := json.Marshal(list)
	attempts = filepath.Join(t.TempDir(), "attempts.json")
	writeFile(t, attempts, string(b))

	calls = filepath.Join(t.TempDir(), "calls")
	omp := filepath.Join(t.TempDir(), "omp")
	script := "#!/bin/sh\necho \"$@\" >> " + calls + "\n" +
		`echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":` + jsonString(reply) +
		`}],"usage":{"cost":{"total":0.5}}}}'` + "\n"
	writeFile(t, omp, script)
	if err := os.Chmod(omp, 0o755); err != nil {
		t.Fatal(err)
	}
	prev := ompBinary
	ompBinary = omp
	t.Cleanup(func() { ompBinary = prev })
	return attempts, calls
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestExamGradeTestsThenJudgeAndListsForAHuman(t *testing.T) {
	attempts, calls := gradeCLIFixture(t, `{"verdict":"partial","reason":"It does half."}`)
	var out bytes.Buffer
	if err := runExam([]string{"grade", "--attempts", attempts, "--judge", "vesta/judge", "--seed", "3"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	for _, want := range []string{"tests 1.0", "the check passed.", "judge 0.5", "judge partial: It does half.",
		"2 Attempts graded, 1.5 solved", "human check (1; sample seed 3)", "judge-graded sample"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if len(line) > 119 {
			t.Errorf("line over 119 columns: %q", line)
		}
	}
	if b, _ := os.ReadFile(calls); strings.Count(string(b), "--model vesta/judge") != 1 {
		t.Errorf("the judge was asked %q: once, for the judge-graded Exercise only", b)
	}
}

func TestExamGradeJSON(t *testing.T) {
	attempts, _ := gradeCLIFixture(t, `{"verdict":"accept","reason":"Yes."}`)
	var out bytes.Buffer
	jsonOut = true
	t.Cleanup(func() { jsonOut = false })
	if err := runExam([]string{"grade", "--attempts", attempts, "--judge", "vesta/judge", "--seed", "3"}, &out); err != nil {
		t.Fatal(err)
	}
	var r examGradeReply
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Exam != "main" || r.Judge != "vesta/judge" || r.Seed != 3 || len(r.Grades) != 2 || len(r.Review) != 1 || r.Spent != 0.5 {
		t.Fatalf("%+v", r)
	}
}

func TestExamGradeNeedsAJudgeForAJudgeGradedExercise(t *testing.T) {
	attempts, calls := gradeCLIFixture(t, `{"verdict":"accept","reason":"Yes."}`)
	err := runExam([]string{"grade", "--attempts", attempts}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "--judge is required") {
		t.Fatalf("err %v", err)
	}
	if _, serr := os.Stat(calls); serr == nil {
		t.Fatal("omp ran")
	}
}

func TestExamGradeRefusesAJudgeOfTheCandidatesFamily(t *testing.T) {
	attempts, calls := gradeCLIFixture(t, `{"verdict":"accept","reason":"Yes."}`)
	err := runExam([]string{"grade", "--attempts", attempts, "--judge", "vesta/qwen3-coder"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "family or Provider of the candidate") {
		t.Fatalf("err %v", err)
	}
	if _, serr := os.Stat(calls); serr == nil {
		t.Fatal("omp ran")
	}
}

func TestExamGradeSpendsAPlansQuotaOnlyWhenConfirmed(t *testing.T) {
	attempts, calls := gradeCLIFixture(t, `{"verdict":"accept","reason":"Yes."}`)
	err := runExam([]string{"grade", "--attempts", attempts, "--judge", "anthropic/claude-sonnet-5-5"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "Plan max") || !strings.Contains(err.Error(), "--confirm-quota") {
		t.Fatalf("err %v", err)
	}
	if _, serr := os.Stat(calls); serr == nil {
		t.Fatal("omp ran without the confirmation")
	}
	var out bytes.Buffer
	if err := runExam([]string{"grade", "--attempts", attempts, "--judge", "anthropic/claude-sonnet-5-5", "--confirm-quota"}, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if b, _ := os.ReadFile(calls); !strings.Contains(string(b), "--model anthropic/claude-sonnet-5-5") {
		t.Fatalf("omp calls %q", b)
	}
}
