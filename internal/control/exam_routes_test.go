package control

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/exam"
)

func examGitRepo(t *testing.T) (dir, base, fix string) {
	t.Helper()
	exam.GHBinary = ""
	dir = t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=D", "-c", "user.email=d@e.f"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "-b", "main")
	write := func(body, msg string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "src.txt"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", "-A")
		run("commit", "-q", "-m", msg)
	}
	write("broken\n", "initial import of everything that exists in this fixture repository")
	base = run("rev-parse", "HEAD")
	write("fixed\n", "Fix the greeting so that it says hello to the whole team, not only the first user")
	return dir, base, run("rev-parse", "HEAD")
}

func TestExamRoutesAddAnExerciseAndListIt(t *testing.T) {
	d, f := draftDeps(t)
	h := Handler(d)
	repo, base, fix := examGitRepo(t)

	var empty ExamsReply
	if rec := send(t, h, http.MethodGet, "/exams", ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &empty) != nil || len(empty.Exams) != 0 {
		t.Fatalf("before: %d %s", rec.Code, rec.Body)
	}
	post := func(body string) (exam.Added, int, string) {
		rec := send(t, h, http.MethodPost, "/exams/exercises", body)
		var a exam.Added
		_ = json.Unmarshal(rec.Body.Bytes(), &a)
		return a, rec.Code, rec.Body.String()
	}
	a, code, body := post(`{"exam":"mine","repo":"` + repo + `","commit":"` + fix + `","check":"grep -q fixed src.txt"}`)
	if code != http.StatusOK || a.Version != 1 || a.Graded != exam.GradedTests || a.Source != exam.SourceCommit || len(a.Verified) != 1 || a.Commit == "" {
		t.Fatalf("commit entry: %d %s", code, body)
	}
	a, code, body = post(`{"exam":"mine","repo":"` + repo + `","base":"` + base + `","task":"Make src.txt say fixed.","reference":"` + fix + `"}`)
	if code != http.StatusOK || a.Version != 2 || a.Exercises != 2 || a.Graded != exam.GradedJudge || a.Note == "" || a.Source != exam.SourceScratch {
		t.Fatalf("scratch entry: %d %s", code, body)
	}
	var got ExamsReply
	if rec := send(t, h, http.MethodGet, "/exams", ""); json.Unmarshal(rec.Body.Bytes(), &got) != nil || len(got.Exams) != 1 {
		t.Fatalf("after: %s", rec.Body)
	}
	if e := got.Exams[0]; e.Name != "mine" || e.Version != 2 || len(e.Exercises) != 2 || len(got.Errors) != 0 {
		t.Fatalf("%+v", got)
	} else if x := e.Exercises[0]; x.Title == "" || x.Repo == "" || x.Kind == "" {
		t.Errorf("%+v", x)
	}
	out, err := exec.Command("git", "-C", f.Dir, "log", "--format=%s", "-2").Output()
	if err != nil || !strings.Contains(string(out), "Exam mine v2") {
		t.Errorf("the Cookbook's log: %v %s", err, out)
	}

	for name, tc := range map[string]struct {
		body string
		code int
	}{
		"relative repo":      {`{"exam":"mine","repo":"here","commit":"HEAD"}`, http.StatusBadRequest},
		"not a repo":         {`{"exam":"mine","repo":"` + t.TempDir() + `","commit":"HEAD"}`, http.StatusBadRequest},
		"bad exam name":      {`{"exam":"My Exam","repo":"` + repo + `","commit":"HEAD"}`, http.StatusBadRequest},
		"no entry point":     {`{"exam":"mine","repo":"` + repo + `"}`, http.StatusBadRequest},
		"check, no ref":      {`{"exam":"mine","repo":"` + repo + `","base":"` + base + `","task":"x","check":"true"}`, http.StatusBadRequest},
		"build fails":        {`{"exam":"mine","repo":"` + repo + `","commit":"` + fix + `","build":"false"}`, http.StatusUnprocessableEntity},
		"unknown field":      {`{"exam":"mine","repo":"` + repo + `","commit":"` + fix + `","nope":1}`, http.StatusBadRequest},
		"same id, new check": {`{"exam":"mine","repo":"` + repo + `","commit":"` + fix + `","task":"Other words"}`, http.StatusConflict},
	} {
		if _, code, body := post(tc.body); code != tc.code {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	// The same request again changes nothing: no new version.
	a, code, _ = post(`{"exam":"mine","repo":"` + repo + `","commit":"` + fix + `","check":"grep -q fixed src.txt"}`)
	if code != http.StatusOK || !a.Unchanged || a.Version != 2 {
		t.Errorf("again: %d %+v", code, a)
	}
}

func TestExamRoutesNeedACookbookTheHostWrites(t *testing.T) {
	d, _ := draftDeps(t)
	d.Drafts = nil
	h := Handler(d)
	for _, rec := range []int{send(t, h, http.MethodGet, "/exams", "").Code, send(t, h, http.MethodPost, "/exams/exercises", `{}`).Code} {
		if rec != http.StatusServiceUnavailable {
			t.Errorf("status %d", rec)
		}
	}
}
