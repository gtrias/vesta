package exam

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func subject(role, cand string, completion float64, probe bool, stale string, ex ...ExerciseResult) Subject {
	return Subject{Stale: stale, Report: Report{Exam: "main", Role: role, Candidate: cand, Probe: &ProbeSummary{Pass: probe},
		Modes: []ModeReport{{Mode: ModeStrict, CompletionRate: completion / 2}, {Mode: ModeForgiving, CompletionRate: completion, Exercises: ex}}}}
}

func TestCalibrateContestsAPassedReportThatDoesPoorlyOnline(t *testing.T) {
	ex := []ExerciseResult{{Exercise: "a", Attempts: 3, Solved: 3}, {Exercise: "b", Attempts: 3, Solved: 1}, {Exercise: "c", Attempts: 3, Solved: 2}}
	subs := []Subject{
		subject("task", "inkling", 0.8, true, "", ex...),
		subject("task", "anthropic/claude-x", 0.8, true, ""),
		subject("task", "few", 0.8, true, ""),
		subject("task", "broken", 0.9, false, ""), // the Probe failed
		subject("task", "weak", 0.3, true, ""),
		subject("task", "old", 0.8, true, StaleLaunch),
		subject("default", "inkling", 0.8, true, ""), // another Role: the Steps below are the task Role's
	}
	usage := []Usage{
		{"task", "inkling", 30, 12},
		{"task", "anthropic:claude-x", 40, 38},
		{"task", "few", 5, 0},
		{"task", "broken", 100, 5}, {"task", "weak", 100, 5}, {"task", "old", 100, 5},
	}
	got := Calibrate(DefaultRule, subs, usage)
	var statuses []string
	for _, c := range got {
		statuses = append(statuses, c.Status)
	}
	want := []string{StatusContested, StatusConfirmed, StatusUnconfirmed, StatusFailed, StatusFailed, StatusStale, StatusUnconfirmed}
	if !reflect.DeepEqual(statuses, want) {
		t.Fatalf("statuses = %v, want %v", statuses, want)
	}
	if !reflect.DeepEqual(got[0].Look, []string{"b", "c"}) {
		t.Errorf("look = %v, want the Exercises not solved every time, worst first", got[0].Look)
	}
	if got[0].Share != 0.4 || got[0].Next == "" {
		t.Errorf("contested = %+v", got[0])
	}
	if got[1].Look != nil || got[1].Next != "" {
		t.Errorf("only a contested report points at Exercises: %+v", got[1])
	}
}

func TestProposeGroupsStrugglesBySessionInsideAnExamRepo(t *testing.T) {
	t0 := time.Now()
	repo := Repo{Name: "vesta", Path: "/src/vesta"}
	got := Propose("main", []Repo{repo, {Name: "x", Path: "/src/x"}}, []Struggle{
		{At: t0, Session: "s1", Cwd: "/src/vesta", Model: "m1", Signals: []string{"error"}},
		{At: t0.Add(time.Minute), Session: "s1", Cwd: "/src/vesta", Model: "m2", Signals: []string{"override", "retried"}},
		{At: t0.Add(2 * time.Minute), Session: "s2", Cwd: "/src/vesta/.worktrees/a", Model: "m1", Signals: []string{"cancelled"}},
		{At: t0, Session: "s3", Cwd: "/src/vesta-other", Model: "m1", Signals: []string{"error"}}, // not inside the repo
		{At: t0, Session: "s4", Cwd: "/elsewhere", Model: "m1", Signals: []string{"error"}},
	})
	if len(got) != 2 || got[0].Session != "s2" || got[1].Session != "s1" {
		t.Fatalf("got %+v, want s2 then s1", got)
	}
	if want := map[string]int{"error": 1, "override": 1, "retried": 1}; !reflect.DeepEqual(got[1].Signals, want) || !reflect.DeepEqual(got[1].Models, []string{"m1", "m2"}) {
		t.Errorf("s1 = %+v", got[1])
	}
	if !got[1].Last.Equal(t0.Add(time.Minute)) || got[0].Repo != repo {
		t.Errorf("last or repo wrong: %+v", got)
	}
}

func TestProposeMatchesASessionDirectoryThroughASymlink(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir()) // as git prints a repo's path: no symlinks
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	got := Propose("main", []Repo{{Name: "r", Path: real}}, []Struggle{{At: time.Now(), Session: "s", Cwd: link, Signals: []string{"error"}}})
	if len(got) != 1 {
		t.Fatalf("got %+v, want the session found through the link", got)
	}
}

func TestCalibrateJudgesByTheRolesBarWhenItsReferenceIsSaved(t *testing.T) {
	strict := func(c float64) Report {
		return Report{Exam: "main", Role: "task", Probe: &ProbeSummary{Pass: true}, Modes: []ModeReport{{Mode: ModeStrict, CompletionRate: c}}}
	}
	cand, ref := strict(0.5), strict(0.8)
	cand.Candidate, ref.Candidate = "inkling", "claude"
	share := 0.9 // the bar: 90 % of the reference's completion
	usage := []Usage{{"task", "inkling", 30, 30}}
	if got := Calibrate(DefaultRule, []Subject{{Report: cand, Bar: &Bar{Completion: &share}, Reference: &ref}}, usage); got[0].Status != StatusFailed {
		t.Errorf("50 %% against a reference at 80 %% misses a bar of 90 %%: %+v", got[0])
	}
	if got := Calibrate(DefaultRule, []Subject{{Report: cand, Bar: &Bar{Completion: &share}}}, usage); got[0].Status != StatusConfirmed {
		t.Errorf("with no reference saved the Rule decides, and 50 %% passes it: %+v", got[0])
	}
}
