package exam

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// addRepo has three commits: the import (base), a change of src.txt from "broken" to "fixed" (fix) and one that adds
// a test file and changes other.txt (feature).
func addRepo(t *testing.T) (dir, base, fix, feature string) {
	t.Helper()
	GHBinary = ""
	dir = t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "src.txt", "broken\n")
	write(t, dir, "other.txt", "a\n")
	commit(t, dir, "initial import of everything that exists in this fixture repository")
	base = git(t, dir, "rev-parse", "HEAD")
	write(t, dir, "src.txt", "fixed\n")
	commit(t, dir, "Fix the greeting so that it says hello to the whole team, not only the first user")
	fix = git(t, dir, "rev-parse", "HEAD")
	write(t, dir, "other.txt", "b\n")
	write(t, dir, "x_test.go", "package x\n")
	commit(t, dir, "Add the letter b to other.txt so that the second user is greeted by it too")
	feature = git(t, dir, "rev-parse", "HEAD")
	return dir, base, fix, feature
}

func addExercise(t *testing.T, r Request) (Outcome, error) {
	t.Helper()
	c, err := r.Candidate(context.Background())
	if err != nil {
		return Outcome{}, err
	}
	return Add(context.Background(), c, r.Commands(), time.Minute)
}

func TestAddFromCommitWithACheckIsTestGradedOnlyWhenItFailsThenPasses(t *testing.T) {
	dir, _, fix, _ := addRepo(t)
	repo := Repo{Name: "fx", Path: dir}

	out, err := addExercise(t, Request{Repo: repo, Commit: fix, Check: "grep -q fixed src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	x := out.Exercise
	if x.Graded != GradedTests || x.Check == nil || x.Check.Command != "grep -q fixed src.txt" || x.Source != SourceCommit {
		t.Fatalf("a check that fails at the parent and passes at the commit grades by tests: %+v", x)
	}
	if x.ID != fix[:12] || !strings.HasPrefix(x.Instructions, "Fix the greeting") || !strings.Contains(x.Reference, "+fixed") {
		t.Errorf("exercise %+v", x)
	}
	if v := out.Verified(); len(v) != 1 || !strings.Contains(v[0], "fails at the base and passes at the reference") {
		t.Errorf("verified %v", v)
	}

	// A check that already passes at the parent says nothing about the task: judge-graded, and why.
	out, err = addExercise(t, Request{Repo: repo, Commit: fix, Check: "grep -q ''  src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Exercise.Graded != GradedJudge || out.Note != "check passes at the parent" || out.Exercise.Check != nil {
		t.Errorf("a check that passes at the parent: %+v note %q", out.Exercise, out.Note)
	}

	// A check that does not pass at the commit either.
	out, err = addExercise(t, Request{Repo: repo, Commit: fix, Check: "grep -q nothing-like-this src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Exercise.Graded != GradedJudge || out.Note != "check fails at the merge" {
		t.Errorf("a check that fails at the commit: %+v note %q", out.Exercise.Graded, out.Note)
	}

	// No check and no tests in the commit: judge-graded.
	out, err = addExercise(t, Request{Repo: repo, Commit: fix})
	if err != nil || out.Exercise.Graded != GradedJudge || out.Note != "no test to run" {
		t.Errorf("no check: %v %+v", err, out)
	}
}

func TestAddFromCommitTakesTheCommitsTestsAndTheTaskOverride(t *testing.T) {
	dir, _, _, feature := addRepo(t)
	out, err := addExercise(t, Request{Repo: Repo{Name: "fx", Path: dir}, Commit: feature, Task: "  Put b in other.txt.  ", Check: "grep -q b other.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Exercise.Instructions != "Put b in other.txt." || out.Exercise.Check == nil || out.Exercise.Check.Files[0] != "x_test.go" {
		t.Errorf("%+v", out.Exercise)
	}
	if strings.Contains(out.Exercise.Reference, "x_test.go") {
		t.Errorf("reference holds the test file:\n%s", out.Exercise.Reference)
	}
}

func TestAddFromScratch(t *testing.T) {
	dir, base, fix, _ := addRepo(t)
	repo := Repo{Name: "fx", Path: dir}

	out, err := addExercise(t, Request{Repo: repo, Base: base, Task: "Make src.txt say fixed.", Reference: fix, Check: "grep -q fixed src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	x := out.Exercise
	if x.Graded != GradedTests || x.Source != SourceScratch || x.Parent != base || x.Merge != fix || x.Kind != KindDocs { // .txt files are docs to kindOf
		t.Errorf("%+v", x)
	}
	if len(x.ID) != 12 || x.Check.Files == nil {
		t.Errorf("id %q check %+v", x.ID, x.Check)
	}

	// Without a reference there is nothing to run the check against.
	if _, err := addExercise(t, Request{Repo: repo, Base: base, Task: "x", Check: "true"}); err == nil || !strings.Contains(err.Error(), "--reference") {
		t.Errorf("check without a reference: %v", err)
	}
	// Without a check or a reference: judge-graded, no reference diff, id from the base and the task.
	a, err := addExercise(t, Request{Repo: repo, Base: base, Task: "Write a poem about it.", Kind: KindDocs})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := addExercise(t, Request{Repo: repo, Base: base, Task: "Write a   poem about it."})
	if a.Exercise.Graded != GradedJudge || a.Exercise.Merge != "" || a.Exercise.Reference != "" || a.Exercise.Kind != KindDocs {
		t.Errorf("%+v", a.Exercise)
	}
	if a.Exercise.ID != b.Exercise.ID {
		t.Errorf("the same task at the same base has one id: %s, %s", a.Exercise.ID, b.Exercise.ID)
	}
	for _, bad := range []Request{
		{Repo: repo, Base: base},
		{Repo: repo, Base: base, Task: "x", Kind: "weird"},
		{Repo: repo, Base: "nonsense", Task: "x"},
		{Repo: repo, Base: base, Task: "x", Reference: base},
		{Repo: repo, Task: "x"},
		{Repo: repo, Commit: fix, Base: base},
	} {
		if _, err := bad.Candidate(context.Background()); err == nil {
			t.Errorf("%+v: no error", bad)
		}
	}
}

func TestAddDropsWhatDoesNotBuildAtTheBase(t *testing.T) {
	dir, base, fix, _ := addRepo(t)
	if _, err := addExercise(t, Request{Repo: Repo{Name: "fx", Path: dir}, Base: base, Task: "x", Reference: fix, Build: "false"}); err == nil ||
		!strings.Contains(err.Error(), "does not build at the parent") {
		t.Errorf("a build that fails: %v", err)
	}
}

func TestAddCopiesACommitOnNoBranch(t *testing.T) {
	dir, _, _, _ := addRepo(t)
	git(t, dir, "checkout", "-q", "-b", "side")
	write(t, dir, "src.txt", "side\n")
	commit(t, dir, "Work on a side branch that is never merged, only copied by its commit id")
	side := git(t, dir, "rev-parse", "HEAD")
	git(t, dir, "checkout", "-q", "main")
	git(t, dir, "branch", "-q", "-D", "side")
	out, err := addExercise(t, Request{Repo: Repo{Name: "fx", Path: dir}, Commit: side, Check: "grep -q side src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if out.Exercise.Graded != GradedTests {
		t.Errorf("%+v %q", out.Exercise.Graded, out.Note)
	}
}

func TestAddFromPR(t *testing.T) {
	dir, _, fix, _ := addRepo(t)
	gh := filepath.Join(t.TempDir(), "gh")
	script := func(body string) {
		write(t, filepath.Dir(gh), "gh", "#!/bin/sh\ncat <<'EOF'\n"+body+"\nEOF\n")
		if err := os.Chmod(gh, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	GHBinary = gh
	t.Cleanup(func() { GHBinary = "" })
	repo := Repo{Name: "fx", Path: dir}

	script(`{"state":"MERGED","mergeCommit":{"oid":"` + fix + `"},"title":"Greet the whole team (#7)","body":"Everyone is greeted, not the first user only. See https://github.com/o/r/pull/7"}`)
	out, err := addExercise(t, Request{Repo: repo, PR: 7, Check: "grep -q fixed src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if x := out.Exercise; x.Source != SourcePR || x.Merge != fix || !strings.HasPrefix(x.Instructions, "Greet the whole team\n") || strings.Contains(x.Instructions, "pull/7") {
		t.Errorf("%+v", x)
	}
	script(`{"state":"OPEN","mergeCommit":null,"title":"t","body":"b"}`)
	if _, err := addExercise(t, Request{Repo: repo, PR: 8}); err == nil || !strings.Contains(err.Error(), "not merged") {
		t.Errorf("open PR: %v", err)
	}
	script(`{"state":"MERGED","mergeCommit":{"oid":"` + strings.Repeat("a", 40) + `"},"title":"t","body":"b"}`)
	if _, err := addExercise(t, Request{Repo: repo, PR: 9}); err == nil || !strings.Contains(err.Error(), "not in") {
		t.Errorf("a merge commit the repo lacks: %v", err)
	}
}

func TestAppendBumpsTheVersionAndTheHash(t *testing.T) {
	dir, base, fix, feature := addRepo(t)
	repo := Repo{Name: "fx", Path: dir}
	exDir := Path(t.TempDir(), "mine")
	now := time.Now()

	add := func(r Request) (Exam, bool, Outcome) {
		t.Helper()
		out, err := addExercise(t, r)
		if err != nil {
			t.Fatal(err)
		}
		e, changed, err := Append(exDir, "mine", out.Exercise, now)
		if err != nil {
			t.Fatal(err)
		}
		return e, changed, out
	}
	e1, changed, first := add(Request{Repo: repo, Commit: fix, Check: "grep -q fixed src.txt"})
	if !changed || e1.Version != 1 || len(e1.Exercises) != 1 {
		t.Fatalf("a new Exam: %+v", e1)
	}
	e2, changed, _ := add(Request{Repo: repo, Base: base, Task: "Write the poem."})
	if !changed || e2.Version != 2 || len(e2.Exercises) != 2 || e2.Hash == e1.Hash {
		t.Fatalf("a second Exercise is a new version with a new hash: %+v", e2)
	}
	if again, changed, _ := add(Request{Repo: repo, Commit: fix, Check: "grep -q fixed src.txt"}); changed || again.Version != 2 || again.Hash != e2.Hash {
		t.Errorf("the same Exercise again changes nothing: %+v changed=%v", again, changed)
	}
	// Another Exercise under the id of the first is refused: remove it first.
	clash := first.Exercise
	clash.Instructions = "different"
	if _, _, err := Append(exDir, "mine", clash, now); !errors.Is(err, ErrExists) {
		t.Errorf("same id, other content: %v", err)
	}
	e3, _, _ := add(Request{Repo: repo, Commit: feature})
	if e3.Version != 3 || e3.Exercises[0].Heldout == e3.Exercises[1].Heldout && e3.Exercises[1].Heldout == e3.Exercises[2].Heldout {
		t.Errorf("version 3, halves mixed: %+v", e3.Exercises)
	}
	loaded, err := Load(exDir)
	if err != nil || loaded.Hash != e3.Hash {
		t.Fatalf("the written Exam hashes as announced: %v %+v", err, loaded)
	}

	// Remove: a version too; the last Exercise stays.
	e4, err := Remove(exDir, []string{first.Exercise.ID}, now)
	if err != nil || e4.Version != 4 || len(e4.Exercises) != 2 {
		t.Fatalf("remove: %v %+v", err, e4)
	}
	if _, err := os.Stat(filepath.Join(exDir, "exercises", first.Exercise.ID+".json")); !os.IsNotExist(err) {
		t.Errorf("the file stays: %v", err)
	}
	if _, err := Load(exDir); err != nil {
		t.Errorf("after remove: %v", err)
	}
	if _, err := Remove(exDir, []string{"nope"}, now); err == nil {
		t.Error("an unknown id")
	}
	ids := []string{e4.Exercises[0].ID, e4.Exercises[1].ID}
	if _, err := Remove(exDir, ids, now); !errors.Is(err, ErrLast) {
		t.Errorf("remove all: %v", err)
	}
	if l, err := Load(exDir); err != nil || l.Version != 4 {
		t.Errorf("a refused remove leaves the Exam: %v %+v", err, l)
	}
}

func TestAppendDoesNotTouchABuiltExamsOtherExercises(t *testing.T) {
	dir := fixtureRepo(t)
	cands, _, err := Mine(context.Background(), Repo{Name: "fx", Path: dir}, time.Time{})
	if err != nil || len(cands) == 0 {
		t.Fatal(err, cands)
	}
	exDir := Path(t.TempDir(), "main")
	var xs []Exercise
	for _, c := range cands[:2] {
		xs = append(xs, Exercise{ID: c.Merge[:12], Repo: c.Repo, Parent: c.Parent, Merge: c.Merge, Kind: c.Kind, Instructions: c.Instructions,
			Reference: c.Reference, Graded: GradedJudge})
	}
	built, _, err := Save(exDir, "main", xs, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(exDir, "exercises", xs[0].ID+".json"))
	out, err := addExercise(t, Request{Repo: Repo{Name: "fx", Path: dir}, Base: cands[0].Parent, Task: "Do something else entirely."})
	if err != nil {
		t.Fatal(err)
	}
	e, changed, err := Append(exDir, "main", out.Exercise, time.Now())
	if err != nil || !changed || e.Version != built.Version+1 || len(e.Exercises) != 3 {
		t.Fatalf("%v %+v", err, e)
	}
	after, _ := os.ReadFile(filepath.Join(exDir, "exercises", xs[0].ID+".json"))
	if string(before) != string(after) {
		t.Error("an Exercise already in the Exam was rewritten")
	}
}

func TestSessionRoundTrip(t *testing.T) {
	dir, _, _, _ := addRepo(t)
	day := func(h int) string { return time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC).Format(time.RFC3339) }
	sessions := t.TempDir()
	proj := filepath.Join(sessions, "--proj--")
	write(t, proj, "2026-12-01T09-00-00-000Z_0192abcd-1111-2222-3333-444455556666.jsonl",
		`{"type":"title","title":"t"}`+"\n"+
			`{"type":"session","version":3,"id":"0192abcd-1111-2222-3333-444455556666","timestamp":"`+day(9)+`","cwd":"`+dir+`"}`+"\n"+
			`{"type":"model_change","id":"a","timestamp":"`+day(9)+`","model":"x/y"}`+"\n"+
			`not json`+"\n"+
			`{"type":"message","id":"b","timestamp":"`+day(10)+`","message":{"role":"user","content":[{"type":"text","text":"Make the greeting say fixed."}]}}`+"\n"+
			`{"type":"message","id":"c","timestamp":"`+day(11)+`","message":{"role":"user","content":"later words"}}`+"\n")
	path, err := FindSession(sessions, "0192abcd")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ReadSession(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "0192abcd-1111-2222-3333-444455556666" || s.Cwd != dir || s.Task != "Make the greeting say fixed." ||
		s.Start.Hour() != 9 || s.End.Hour() != 11 {
		t.Errorf("%+v", s)
	}
	if p2, err := FindSession(sessions, path); err != nil || p2 != path {
		t.Errorf("a path names itself: %v %s", err, p2)
	}
	if _, err := FindSession(sessions, "ffff"); err == nil {
		t.Error("an unknown session")
	}
}

// Commits are dated from the test's clock so a session's start and end pick the base and the fix.
func TestAddFromSessionUsesCommitsMadeWhileItRan(t *testing.T) {
	GHBinary = ""
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	dated := func(at time.Time, msg string) string {
		t.Helper()
		git(t, dir, "add", "-A")
		cmd := exec.Command("git", "-C", dir, "-c", "user.name=D", "-c", "user.email=d@e.f", "commit", "-q", "-m", msg)
		d := at.Format(time.RFC3339)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+d, "GIT_COMMITTER_DATE="+d)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return git(t, dir, "rev-parse", "HEAD")
	}
	t0 := time.Now().Add(-48 * time.Hour).UTC().Truncate(time.Second)
	write(t, dir, "src.txt", "broken\n")
	base := dated(t0, "initial import of everything that exists in this fixture repository")
	write(t, dir, "src.txt", "mid\n")
	dated(t0.Add(30*time.Minute), "A first step of the user's own fix, a long enough message to be fine")
	write(t, dir, "src.txt", "fixed\n")
	fix := dated(t0.Add(50*time.Minute), "Make the greeting say fixed, which finishes the user's own fix")
	write(t, dir, "src.txt", "later\n")
	dated(t0.Add(5*time.Hour), "Something done much later, after the session had already ended long ago")

	s := Session{ID: "sid", Cwd: dir, Start: t0.Add(10 * time.Minute), End: t0.Add(time.Hour), Task: "Make the greeting say fixed."}
	repo := Repo{Name: "fx", Path: dir}
	out, err := addExercise(t, Request{Repo: repo, Session: &s, Check: "grep -q fixed src.txt"})
	if err != nil {
		t.Fatal(err)
	}
	x := out.Exercise
	if x.Source != SourceSession || x.Parent != base || x.Merge != fix || x.Graded != GradedTests || x.Instructions != s.Task {
		t.Errorf("%+v", x)
	}
	// A session in which nothing was committed has no fix to take.
	quiet := Session{ID: "q", Cwd: dir, Start: t0.Add(2 * time.Hour), End: t0.Add(3 * time.Hour), Task: "x"}
	if _, err := addExercise(t, Request{Repo: repo, Session: &quiet}); err == nil || !strings.Contains(err.Error(), "--reference") {
		t.Errorf("a session without a commit: %v", err)
	}
	// An explicit task and base replace the session's.
	out, err = addExercise(t, Request{Repo: repo, Session: &s, Task: "Other words.", Base: base, Reference: fix})
	if err != nil || out.Exercise.Instructions != "Other words." {
		t.Errorf("%v %+v", err, out.Exercise)
	}
}
