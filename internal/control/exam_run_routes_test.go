package control

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/exam"
)

type routeEnv struct{ pass bool }

func (e routeEnv) Probe(_ context.Context, c string, _ func(exam.ProbeResult)) (exam.ProbeReport, error) {
	return exam.ProbeReport{Model: c, Total: 1, Ran: 1, Passed: 1, Accuracy: 1, Pass: e.pass}, nil
}
func (routeEnv) Attempt(_ context.Context, x exam.Exercise, n int, c, mode string) (exam.Attempt, error) {
	return exam.Attempt{Exercise: x.ID, Number: n, Model: c, Mode: mode, Stop: exam.StopDone, Harness: "omp 1"}, nil
}
func (routeEnv) Judge(string, string, bool) (exam.Judge, error) { return nil, nil }
func (routeEnv) Launch(string) (string, bool, error)            { return "digest", true, nil }
func (routeEnv) Plan(string) string                             { return "" }
func (routeEnv) OutputPrice(string) *float64                    { return nil }

func TestExamRunRoutesStartPollSaveAndList(t *testing.T) {
	d, _ := draftDeps(t)
	d.ExamRuns = exam.NewRunner(context.Background(), d.Drafts.Dir, routeEnv{pass: false})
	h := Handler(d)

	if rec := send(t, h, http.MethodGet, "/exams/runs/review?id=x&n=0", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("review of an unknown run: %d %s", rec.Code, rec.Body)
	}
	if rec := send(t, h, http.MethodPost, "/exams/runs", `{"exam":"main","role":"task","candidate":"m"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("no such Exam is a bad request: %d %s", rec.Code, rec.Body)
	}
	repo, base, fix := examGitRepo(t)
	if rec := send(t, h, http.MethodPost, "/exams/exercises", `{"exam":"main","repo":"`+repo+`","commit":"`+fix+`","check":"grep -q fixed src.txt"}`); rec.Code != http.StatusOK {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	_ = base
	rec := send(t, h, http.MethodPost, "/exams/runs", `{"exam":"main","role":"task","candidate":"m"}`)
	var run exam.RunView
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &run) != nil || run.ID == "" {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 300; i++ {
		var list ExamRunsReply
		_ = json.Unmarshal(send(t, h, http.MethodGet, "/exams/runs", "").Body.Bytes(), &list)
		if len(list.Runs) == 1 && list.Runs[0].Status != exam.RunRunning {
			run = list.Runs[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if run.Status != exam.RunDone || run.Report == nil || run.Report.Probe.Pass {
		t.Fatalf("run = %+v", run)
	}
	if rec := send(t, h, http.MethodPost, "/exams/runs/save", `{"id":"`+run.ID+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	var reps ExamReportsReply
	if rec := send(t, h, http.MethodGet, "/exams/reports", ""); rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reps) != nil ||
		len(reps.Reports) != 1 || reps.Reports[0].Candidate != "m" || reps.Reports[0].Stale != "" || reps.Reports[0].Probe.Pass {
		t.Fatalf("reports: %d %s", rec.Code, rec.Body)
	}
	if rec := send(t, h, http.MethodDelete, "/exams/runs?id=nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("cancel of an unknown run: %d", rec.Code)
	}
	d.ExamRuns = nil
	if rec := send(t, Handler(d), http.MethodGet, "/exams/runs", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("a Host with no runner: %d", rec.Code)
	}
}
