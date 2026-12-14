package control

import (
	"errors"
	"net/http"

	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/prove"
)

// proveRoutes registers POST /prove (vesta prove). The request runs the whole proof (the lab's gates take minutes) and
// answers with its Result; the web UI does not call it.
func proveRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /prove", func(w http.ResponseWriter, r *http.Request) {
		if d.Prover == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not prove recipes"))
			return
		}
		var req prove.Request
		if !decode(w, r, &req) {
			return
		}
		if req.Model == "" {
			writeError(w, http.StatusBadRequest, errors.New("model is required"))
			return
		}
		res, err := d.Prover.Run(r.Context(), req)
		if err != nil {
			writeManagerError(w, err)
			return
		}
		httpjson.Write(w, http.StatusOK, res)
	})
}
