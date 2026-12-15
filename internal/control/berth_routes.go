package control

import (
	"context"
	"errors"
	"net/http"

	"github.com/vestahq/vesta/internal/httpjson"
)

// berthDown is why berthd cannot be reached, "" while it answers or when the executor has no daemon.
func berthDown(ctx context.Context, d Deps) string {
	if d.Daemon == nil {
		return ""
	}
	return d.Daemon.Down(ctx)
}

// berthRoutes registers POST /berth/start, which starts berthd (the web UI's Start button on the "Berth is stopped"
// banner). It answers {"berth_down": ""} once berthd answers.
func berthRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /berth/start", func(w http.ResponseWriter, r *http.Request) {
		if d.Daemon == nil {
			writeError(w, http.StatusNotFound, errors.New("this Host's executor has no berthd"))
			return
		}
		if err := d.Daemon.StartDaemon(r.Context()); err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		httpjson.Write(w, http.StatusOK, map[string]string{"berth_down": berthDown(r.Context(), d)})
	})
}
