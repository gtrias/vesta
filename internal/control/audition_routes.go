package control

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/telemetry"
)

// AuditionsReply is the GET /auditions body: every Audition, how many answered pairs wait for a Verdict and the tie-or-win
// share (whole percent) below which saving an Audition is not worth it (audition.SaveMinPct).
type AuditionsReply struct {
	Auditions []audition.Summary `json:"auditions"`
	Pending   int                `json:"pending"`
	SaveMin   int                `json:"save_min"`
}

// verdictRequest is the POST /auditions/verdicts body.
type verdictRequest struct {
	Sample    string `json:"sample"`
	Candidate string `json:"candidate"`
	Pick      string `json:"pick"` // "A", "B" or "tie"
	Note      string `json:"note"`
}

// auditionRef names an Audition in the POST /auditions/save body.
type auditionRef struct {
	Role      string `json:"role"`
	Candidate string `json:"candidate"`
}

// saveAuditionReply is the POST /auditions/save body in reply.
type saveAuditionReply struct {
	Commit    string `json:"commit"`     // "" when the Cookbook already held this summary
	PushError string `json:"push_error"` // "" when the push worked
}

// auditionRoutes registers the Roles view's Audition routes: the summaries, the next blind pair, a Verdict, saving a
// summary into the Cookbook and importing the prototype's data. They answer 503 on a Host with no Auditions store.
func auditionRoutes(mux *http.ServeMux, d Deps) {
	ready := func(w http.ResponseWriter) bool {
		if d.Auditions == nil || d.Store == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host keeps no Auditions"))
			return false
		}
		return true
	}
	mux.HandleFunc("GET /auditions", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		sums, err := auditionSummaries(d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		reply := AuditionsReply{Auditions: sums, SaveMin: audition.SaveMinPct}
		for _, s := range sums {
			reply.Pending += s.Left
		}
		httpjson.Write(w, http.StatusOK, reply)
	})
	mux.HandleFunc("GET /auditions/next", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		verdicts, err := d.Store.Verdicts()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		next, err := d.Auditions.Next(verdicts, r.URL.Query().Get("role"), r.URL.Query().Get("candidate"))
		switch {
		case err != nil:
			writeError(w, http.StatusInternalServerError, err)
		case next == nil:
			w.WriteHeader(http.StatusNoContent)
		default:
			httpjson.Write(w, http.StatusOK, next)
		}
	})
	mux.HandleFunc("POST /auditions/verdicts", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		var req verdictRequest
		if !decode(w, r, &req) {
			return
		}
		verdict, err := audition.Judge(req.Sample, req.Candidate, req.Pick)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		if _, ok, err := d.Auditions.Sample(req.Sample); err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		} else if !ok || !d.Auditions.HasAnswer(req.Sample, req.Candidate) {
			writeError(w, http.StatusNotFound, fmt.Errorf("no answer of %s to sample %s", req.Candidate, req.Sample))
			return
		}
		err = d.Store.AddVerdict(telemetry.Verdict{At: time.Now(), Sample: req.Sample, Model: req.Candidate,
			Pick: req.Pick, Verdict: verdict, Note: req.Note})
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /auditions/save", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		if d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
			return
		}
		var req auditionRef
		if !decode(w, r, &req) {
			return
		}
		sums, err := auditionSummaries(d)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		for _, s := range sums {
			if s.Role != req.Role || s.Candidate != req.Candidate {
				continue
			}
			file, err := s.File()
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			msg := fmt.Sprintf("Audition %s %s: %d judged, %d win, %d tie, %d loss", s.Role, s.Candidate, s.N, s.Win, s.Tie, s.Loss)
			commit, pushErr, err := d.Drafts.Commit(r.Context(), s.Path(), file, msg)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			httpjson.Write(w, http.StatusOK, saveAuditionReply{Commit: commit, PushError: errText(pushErr)})
			return
		}
		writeError(w, http.StatusNotFound, fmt.Errorf("no Audition of %s for Role %s", req.Candidate, req.Role))
	})
	mux.HandleFunc("POST /auditions/import", func(w http.ResponseWriter, r *http.Request) {
		if !ready(w) {
			return
		}
		var req struct {
			Dir string `json:"dir"`
		}
		if !decode(w, r, &req) {
			return
		}
		if fi, err := os.Stat(req.Dir); req.Dir == "" || err != nil || !fi.IsDir() {
			writeError(w, http.StatusBadRequest, fmt.Errorf("dir %q is not a directory", req.Dir))
			return
		}
		rep, err := d.Auditions.ImportPrototype(req.Dir, d.Store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, rep)
	})
}

// auditionSummaries computes every Audition from the Host's Samples, answers and Verdicts, marking which the
// Cookbook already holds as is.
func auditionSummaries(d Deps) ([]audition.Summary, error) {
	samples, err := d.Auditions.Index()
	if err != nil {
		return nil, err
	}
	answers, err := d.Auditions.Answers()
	if err != nil {
		return nil, err
	}
	verdicts, err := d.Store.Verdicts()
	if err != nil {
		return nil, err
	}
	prices, err := d.Auditions.Prices()
	if err != nil {
		return nil, err
	}
	sums := audition.Summarize(samples, answers, verdicts, prices, referenceInUse(d))
	for i, s := range sums {
		want, err := s.File()
		if err != nil {
			return nil, err
		}
		have, err := os.ReadFile(filepath.Join(d.Host.Cookbook, filepath.FromSlash(s.Path())))
		sums[i].Saved = err == nil && string(have) == string(want)
	}
	if sums == nil {
		sums = []audition.Summary{}
	}
	return sums, nil
}

// referenceInUse says whether a model is still one a Harness's Role of that name uses, for every Harness whose Roles
// Vesta reads: the model the Harness's config gives the Role, or a member of the Pool the Cookbook gives it (as
// provider/model for a Provider member, vesta/alias for an Alias).
func referenceInUse(d Deps) func(role, model string) bool {
	var current map[string]map[string]string
	if d.HarnessRoles != nil {
		current, _ = d.HarnessRoles()
	}
	cat := d.Catalog.Current()
	return func(role, model string) bool {
		for h := range cookbook.RoleHarnesses {
			if current[h][role] == model {
				return true
			}
			if cat == nil {
				continue
			}
			for _, m := range cat.Pools[cat.Roles[h][role]].Members {
				if m.Alias != "" && "vesta/"+m.Alias == model || m.Alias == "" && cat.Plans[m.Plan].Provider+"/"+m.Model == model {
					return true
				}
			}
		}
		return false
	}
}
