package control

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/httpjson"
)

// clientRoutes registers the client endpoints. Errors use writeError; replies use writeJSON.
func clientRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /clients", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name    string `json:"name"`
			Harness string `json:"harness"`
		}
		if !decode(w, r, &req) {
			return
		}
		if _, err := d.Keys.Add(req.Name, req.Harness); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, clients.ErrInvalid) {
				status = http.StatusBadRequest
			}
			writeError(w, status, err)
			return
		}
		// The token is never returned; it is read from the key file on the host.
		httpjson.Write(w, http.StatusOK, map[string]string{"name": req.Name, "key_path": d.Keys.KeyPath(req.Name)})
	})
	mux.HandleFunc("POST /clients/sync", func(w http.ResponseWriter, r *http.Request) {
		if d.Harnesses == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("harness sync is not configured"))
			return
		}
		httpjson.Write(w, http.StatusOK, d.Harnesses.Sync())
	})
	mux.HandleFunc("GET /clients/check", func(w http.ResponseWriter, r *http.Request) {
		if d.Harnesses == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("harness sync is not configured"))
			return
		}
		httpjson.Write(w, http.StatusOK, d.Harnesses.Check())
	})
	// The reply lists the Harness files that still name the removed Client's key (named_in): removing a Client does
	// not rewrite them.
	mux.HandleFunc("DELETE /clients/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		named := []string{}
		if d.Harnesses != nil {
			named = append(named, d.Harnesses.Naming(name)...) // before the key file goes
		}
		err := d.Keys.Remove(name)
		switch {
		case errors.Is(err, clients.ErrNotFound):
			writeError(w, http.StatusNotFound, err)
		case err != nil:
			writeError(w, http.StatusInternalServerError, err)
		default:
			httpjson.Write(w, http.StatusOK, map[string]any{"removed": name, "named_in": named})
		}
	})
}
