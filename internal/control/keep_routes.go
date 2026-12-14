package control

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/httpjson"
)

// KeepReply is what GET and POST /keep return: the units of host.json's yield with their state and Keep, and, for a
// release, whether there was a Keep to end.
type KeepReply struct {
	Units    []deploy.UnitView `json:"units"`
	Released bool              `json:"released"`
}

// keepRoutes registers GET /keep (the units) and POST /keep (keep the card for a unit, or release it). Keeping lasts
// for the `for` duration, or until it is released when there is none.
func keepRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /keep", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Write(w, http.StatusOK, KeepReply{Units: d.Manager.Units()})
	})
	mux.HandleFunc("POST /keep", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Unit    string `json:"unit"`
			For     string `json:"for"`
			Note    string `json:"note"`
			Release bool   `json:"release"`
		}
		if !decode(w, r, &req) {
			return
		}
		if req.Unit == "" {
			writeError(w, http.StatusBadRequest, errors.New("unit is required"))
			return
		}
		reply := KeepReply{}
		if req.Release {
			released, err := d.Manager.Unkeep(req.Unit)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			reply.Released = released
		} else {
			var dur time.Duration
			if req.For != "" {
				var err error
				if dur, err = time.ParseDuration(req.For); err != nil || dur <= 0 {
					writeError(w, http.StatusBadRequest, fmt.Errorf("for %q: use a positive duration such as 4h or 90m", req.For))
					return
				}
			}
			if _, err := d.Manager.Keep(req.Unit, dur, req.Note); err != nil {
				status := http.StatusBadRequest
				if errors.Is(err, deploy.ErrUnknownUnit) {
					status = http.StatusNotFound
				}
				writeError(w, status, err)
				return
			}
		}
		reply.Units = d.Manager.Units()
		httpjson.Write(w, http.StatusOK, reply)
	})
}
