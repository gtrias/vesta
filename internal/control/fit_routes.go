package control

import (
	"errors"
	"net/http"

	"github.com/gtrias/vesta/internal/cookbook"
	"github.com/gtrias/vesta/internal/fit"
	"github.com/gtrias/vesta/internal/httpjson"
)

// fitRoutes registers GET /fit, which answers whether a model fits this Host's card.
func fitRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /fit", fitRoute(d))
}

func fitRoute(d Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		model := r.URL.Query().Get("model")
		if model == "" {
			writeError(w, http.StatusBadRequest, errors.New("model is required"))
			return
		}
		a, err := fit.Fit(d.Host, fit.Real, d.Catalog.Current(), d.Store, model)
		if err != nil {
			writeError(w, fitStatus(err), err)
			return
		}
		httpjson.Write(w, http.StatusOK, a)
	}
}

// fitStatus maps Fit errors to HTTP status codes: an unknown model is 404, an ambiguous name is 400,
// anything else is 500.
func fitStatus(err error) int {
	switch {
	case errors.Is(err, cookbook.ErrNoRecipe):
		return http.StatusNotFound
	case errors.Is(err, cookbook.ErrAmbiguous):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}
