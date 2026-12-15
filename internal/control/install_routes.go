package control

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/install"
)

// installRoutes registers vesta install's routes: POST /install starts one, GET /install answers its status and, with
// log=1, its log from offset, DELETE /install cancels it.
func installRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /install", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
			Force bool   `json:"force"` // install again, even if installed
			// Source fetches the weights from that source alone (a config.Source* name), not the Host's sources.
			Source string `json:"source"`
		}
		if !decode(w, r, &req) || !installReady(w, d, req.Model) {
			return
		}
		st, err := d.Installer.StartFrom(req.Model, req.Force, req.Source)
		reply(w, st, err)
	})
	mux.HandleFunc("GET /install", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		model := q.Get("model")
		if !installReady(w, d, model) {
			return
		}
		st, err := d.Installer.Status(model)
		if err != nil {
			writeError(w, installStatus(err), err)
			return
		}
		out := installReply{Status: st}
		if q.Get("log") == "1" {
			offset, _ := strconv.ParseInt(q.Get("offset"), 10, 64)
			out.Log, out.Offset, err = d.Installer.Log(model, offset)
			if err != nil {
				writeError(w, installStatus(err), err)
				return
			}
		}
		httpjson.Write(w, http.StatusOK, out)
	})
	mux.HandleFunc("DELETE /install", func(w http.ResponseWriter, r *http.Request) {
		model := r.URL.Query().Get("model")
		if !installReady(w, d, model) {
			return
		}
		st, err := d.Installer.Cancel(model)
		reply(w, st, err)
	})
}

// installReply is GET /install's answer: the install's status and, when asked, its log from the offset asked for, with
// the offset to ask for next.
type installReply struct {
	install.Status
	Log    string `json:"log,omitempty"`
	Offset int64  `json:"offset"`
}

func installReady(w http.ResponseWriter, d Deps, model string) bool {
	if d.Installer == nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("this daemon does not install"))
		return false
	}
	if model == "" {
		writeError(w, http.StatusBadRequest, errors.New("model is required"))
		return false
	}
	return true
}

func reply(w http.ResponseWriter, st install.Status, err error) {
	if err != nil {
		writeError(w, installStatus(err), err)
		return
	}
	httpjson.Write(w, http.StatusOK, st)
}

// installStatus maps Installer errors to HTTP status codes.
func installStatus(err error) int {
	switch {
	case errors.Is(err, cookbook.ErrNoRecipe):
		return http.StatusNotFound
	case errors.Is(err, cookbook.ErrAmbiguous), errors.Is(err, install.ErrNothing), errors.Is(err, install.ErrNotInstallable), errors.Is(err, install.ErrUnknownSource):
		return http.StatusBadRequest
	case errors.Is(err, install.ErrBusy), errors.Is(err, install.ErrNoNix), errors.Is(err, install.ErrNoDocker), errors.Is(err, install.ErrNotPinned),
		errors.Is(err, install.ErrShortfall):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
