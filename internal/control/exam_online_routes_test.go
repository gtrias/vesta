package control

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/telemetry"
)

func TestExamOnlineRoutesContestAPassedReportAndProposeFailedSessions(t *testing.T) {
	d, f := draftDeps(t)
	h := Handler(d)
	repo, _, fix := examGitRepo(t)
	if rec := send(t, h, http.MethodPost, "/exams/exercises", `{"exam":"main","repo":"`+repo+`","commit":"`+fix+`","check":"grep -q fixed src.txt"}`); rec.Code != http.StatusOK {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	e, err := exam.Load(exam.Path(f.Dir, "main"))
	if err != nil {
		t.Fatal(err)
	}
	rep := exam.Report{Exam: "main", Version: e.Version, Hash: e.Hash, Role: "default", Candidate: "inkling", LaunchDigest: "model:inkling",
		Probe: &exam.ProbeSummary{Pass: true}, Modes: []exam.ModeReport{{Mode: exam.ModeStrict, CompletionRate: 0.9,
			Exercises: []exam.ExerciseResult{{Exercise: e.Exercises[0].ID, Attempts: 3, Solved: 2}}}}}
	file, err := rep.File()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.Dir, rep.Path())
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, file, 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now().Add(-time.Hour)
	for i := 0; i < 25; i++ {
		x := telemetry.Step{At: now.Add(time.Duration(i) * 10 * time.Minute), Host: "test", Client: "omp", Harness: "omp", Role: "default",
			Pool: "auto", Member: "inkling", Model: "vesta/inkling", Outcome: "ok", DurationMS: 1000}
		if i%2 == 0 { // the owner put another model in its place: not kept
			x.Override, x.Model, x.Session, x.Cwd = telemetry.OverridePicked, "anthropic/claude-opus-5-5", "s-1", repo
		}
		if err := d.Store.AddStep(x); err != nil {
			t.Fatal(err)
		}
	}

	var cal CalibrationReply
	rec := send(t, h, http.MethodGet, "/exams/calibration", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &cal) != nil || len(cal.Rows) != 1 {
		t.Fatalf("calibration: %d %s", rec.Code, rec.Body)
	}
	if r := cal.Rows[0]; r.Status != exam.StatusContested || r.Steps != 25 || r.Kept != 12 || len(r.Look) != 1 {
		t.Errorf("row = %+v, want contested with 12 of 25 Steps kept", r)
	}
	if rec := send(t, h, http.MethodGet, "/exams/calibration?kept=0.4", ""); json.Unmarshal(rec.Body.Bytes(), &cal) != nil || cal.Rows[0].Status != exam.StatusConfirmed {
		t.Errorf("with a floor of 40 %%: %s", rec.Body)
	}

	var prop ProposalsReply
	rec = send(t, h, http.MethodGet, "/exams/proposals", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &prop) != nil || len(prop.Proposals) != 1 {
		t.Fatalf("proposals: %d %s", rec.Code, rec.Body)
	}
	if q := prop.Proposals[0]; q.Session != "s-1" || q.Signals["override"] != 13 || q.Repo.Path == "" {
		t.Errorf("proposal = %+v", q)
	}

	for target, want := range map[string]int{"/exams/calibration?exam=nope": 404, "/exams/calibration?since=x": 400, "/exams/proposals?exam=A/B": 400, "/exams/calibration?kept=2": 400} {
		if rec := send(t, h, http.MethodGet, target, ""); rec.Code != want {
			t.Errorf("%s: %d, want %d", target, rec.Code, want)
		}
	}
}
