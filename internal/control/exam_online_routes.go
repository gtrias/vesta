package control

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/httpjson"
)

// defaultOnlineWindow is the window the online loop looks back over when ?since= is not given.
const defaultOnlineWindow = "7d"

// CalibrationReply is the GET /exams/calibration body: each saved Exam report of the Exam set beside what the owner
// did with its candidate online over the window.
type CalibrationReply struct {
	Exam   string             `json:"exam"`
	Window string             `json:"window"`
	Rule   exam.Rule          `json:"rule"`
	Rows   []exam.Calibration `json:"rows"`
}

// ProposalsReply is the GET /exams/proposals body: the omp sessions that struggled inside a repo of the Exam over the
// window, the ones that could become Exercises.
type ProposalsReply struct {
	Exam      string          `json:"exam"`
	Window    string          `json:"window"`
	Proposals []exam.Proposal `json:"proposals"`
}

// examOnlineRoutes registers GET /exams/calibration and GET /exams/proposals, the online loop of Exams (ADR 0017): how
// the Steps the Harnesses reported say whether an Exam report held (?exam= names the Exam, default main; ?since= the
// window, ParseWindow, default 7d; the pass rule's numbers may be set with ?pass=, ?min_steps= and ?kept=), and which
// failed sessions of the Exam's repos could be added as Exercises.
func examOnlineRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /exams/calibration", func(w http.ResponseWriter, r *http.Request) {
		e, window, span, ok := onlineQuery(w, r, d)
		if !ok {
			return
		}
		rule, err := ruleFrom(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		subjects, err := exam.Subjects(d.Drafts.Dir, e, func(candidate string) string {
			digest, _, err := exam.LaunchDigest(d.Catalog.Current(), candidate)
			if err != nil {
				return "" // the candidate's launch is gone from this Host: only the Exam's hash can say
			}
			return digest
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		kept, err := d.Store.MemberKept(d.Host.Name, time.Now().Add(-span))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		usage := make([]exam.Usage, 0, len(kept))
		for k, v := range kept {
			usage = append(usage, exam.Usage{Role: k.Role, Member: k.Member, Steps: v.Steps, Kept: v.Kept})
		}
		httpjson.Write(w, http.StatusOK, CalibrationReply{Exam: e.Name, Window: window, Rule: rule, Rows: exam.Calibrate(rule, subjects, usage)})
	})
	mux.HandleFunc("GET /exams/proposals", func(w http.ResponseWriter, r *http.Request) {
		e, window, span, ok := onlineQuery(w, r, d)
		if !ok {
			return
		}
		repos, err := exam.Repos(exam.Path(d.Drafts.Dir, e.Name), e)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		stuck, err := d.Store.Struggles(d.Host.Name, time.Now().Add(-span))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		in := make([]exam.Struggle, len(stuck))
		for i, s := range stuck {
			in[i] = exam.Struggle{At: s.At, Session: s.Session, Cwd: s.Cwd, Model: s.Model, Signals: s.Signals}
		}
		proposals := exam.Propose(e.Name, repos, in)
		if proposals == nil {
			proposals = []exam.Proposal{}
		}
		httpjson.Write(w, http.StatusOK, ProposalsReply{Exam: e.Name, Window: window, Proposals: proposals})
	})
}

// onlineQuery reads ?exam= and ?since= and loads the Exam; it has answered when ok is false.
func onlineQuery(w http.ResponseWriter, r *http.Request, d Deps) (e exam.Exam, window string, span time.Duration, ok bool) {
	if d.Drafts == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
		return
	}
	name := cmp.Or(r.URL.Query().Get("exam"), "main")
	if !exam.ValidName(name) {
		writeError(w, http.StatusBadRequest, errors.New("exam: use lowercase letters, digits, - _ and . for an Exam's name"))
		return
	}
	window = cmp.Or(r.URL.Query().Get("since"), defaultOnlineWindow)
	span, err := ParseWindow(window)
	if err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	e, err = exam.Load(exam.Path(d.Drafts.Dir, name))
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusNotFound, errors.New("no Exam "+name+" in the Cookbook"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	return e, window, span, true
}

// ruleFrom is exam.DefaultRule with the numbers ?pass= (a completion rate), ?min_steps= and ?kept= (a share) replace.
func ruleFrom(r *http.Request) (exam.Rule, error) {
	rule := exam.DefaultRule
	q := r.URL.Query()
	share := func(key string, into *float64) error {
		if v := q.Get(key); v != "" {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil || f < 0 || f > 1 {
				return fmt.Errorf("%s: a share between 0 and 1", key)
			}
			*into = f
		}
		return nil
	}
	if err := share("pass", &rule.PassCompletion); err != nil {
		return rule, err
	}
	if err := share("kept", &rule.KeptFloor); err != nil {
		return rule, err
	}
	if v := q.Get("min_steps"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return rule, errors.New("min_steps: a positive number")
		}
		rule.MinSteps = n
	}
	return rule, nil
}
