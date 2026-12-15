package control

import (
	"errors"
	"net/http"
	"os"
	"strconv"

	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/httpjson"
)

// ExamRunsReply is the GET /exams/runs body: the Runs this Host holds, newest first. A Run is forgotten after a restart
// and when more than a few newer ones exist.
type ExamRunsReply struct {
	Runs []exam.RunView `json:"runs"`
}

// ExamReportsReply is the GET /exams/reports body: every saved Exam report of the Cookbook with why it is stale.
type ExamReportsReply struct {
	Reports []exam.SavedReport `json:"reports"`
}

// saveRunRequest is the POST /exams/runs/save body.
type saveRunRequest struct {
	ID string `json:"id"`
}

// examRunRoutes registers the Exam runs the Roles view starts and watches: POST /exams/runs starts one (Probe, Attempts
// graded as they finish, the report), GET /exams/runs polls them, DELETE /exams/runs?id= cancels one, GET
// /exams/runs/review?id=&n= is an item of its human-check list, POST /exams/runs/save commits a finished Run's report,
// and GET /exams/reports lists the saved reports. They answer 503 on a Host that cannot run Exams.
func examRunRoutes(mux *http.ServeMux, d Deps) {
	ready := func(w http.ResponseWriter) bool {
		if d.ExamRuns == nil || d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not run Exams"))
			return false
		}
		return true
	}
	fail := func(w http.ResponseWriter, err error) {
		var bad *exam.BadRequestError
		switch {
		case errors.As(err, &bad):
			writeError(w, http.StatusBadRequest, err)
		case errors.Is(err, exam.ErrBusy):
			writeError(w, http.StatusConflict, err)
		case errors.Is(err, exam.ErrNoRun), errors.Is(err, os.ErrNotExist):
			writeError(w, http.StatusNotFound, err)
		case errors.Is(err, exam.ErrNoReport):
			writeError(w, http.StatusConflict, err)
		default:
			writeError(w, http.StatusInternalServerError, err)
		}
	}
	mux.HandleFunc("GET /exams/runs", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		httpjson.Write(w, http.StatusOK, ExamRunsReply{Runs: d.ExamRuns.Runs()})
	})
	mux.HandleFunc("POST /exams/runs", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		var req exam.RunRequest
		if !decode(w, r, &req) {
			return
		}
		run, err := d.ExamRuns.Start(req)
		if err != nil {
			fail(w, err)
			return
		}
		httpjson.Write(w, http.StatusAccepted, run)
	})
	mux.HandleFunc("DELETE /exams/runs", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		run, err := d.ExamRuns.Cancel(r.URL.Query().Get("id"))
		if err != nil {
			fail(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, run)
	})
	mux.HandleFunc("GET /exams/runs/review", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		n, err := strconv.Atoi(r.URL.Query().Get("n"))
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("n is the place of an item in the human-check list, from 0"))
			return
		}
		item, err := d.ExamRuns.Review(r.URL.Query().Get("id"), n)
		if err != nil {
			fail(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, item)
	})
	mux.HandleFunc("POST /exams/runs/save", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		var req saveRunRequest
		if !decode(w, r, &req) {
			return
		}
		rep, err := d.ExamRuns.SavedReport(req.ID)
		if err != nil {
			fail(w, err)
			return
		}
		reply, status, err := saveReport(r.Context(), d, rep)
		if err != nil {
			writeError(w, status, err)
			return
		}
		d.ExamRuns.MarkSaved(req.ID)
		httpjson.Write(w, http.StatusOK, reply)
	})
	mux.HandleFunc("GET /exams/reports", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		reps, err := d.ExamRuns.Saved()
		if err != nil {
			fail(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, ExamReportsReply{Reports: reps})
	})
}
