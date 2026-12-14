package endpoint

import (
	"errors"
	"io/fs"
	"net/http"
	"strings"

	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/weights"
)

// shareWeights serves a peer one verified file of this Host's weights store, the route behind another Host's "peers"
// weights source: GET peerapi.Weights/<org>/<repo>@<revision>/<path>, with Range. Only a Host that sets serve_weights
// answers, and only to a peer's key; what it serves is what weights.OpenShared allows. A peer takes a 404 for "not
// here", an older vesta and a Host that does not share alike. The bytes are checked by the asker against its lock.
func (s *Server) shareWeights(w http.ResponseWriter, r *http.Request) {
	if clientFrom(r.Context()).Harness != "peer" {
		writeError(w, r, http.StatusForbidden, "only peer Hosts may fetch weights")
		return
	}
	if !s.deps.Host.ServeWeights {
		writeError(w, r, http.StatusNotFound, "this Host does not share its weights (serve_weights in host.json)")
		return
	}
	org, rest, ok1 := strings.Cut(r.PathValue("rest"), "/")
	repoRev, path, ok2 := strings.Cut(rest, "/")
	repo, rev, ok3 := strings.Cut(repoRev, "@")
	if !ok1 || !ok2 || !ok3 {
		writeError(w, r, http.StatusNotFound, "want "+peerapi.Weights+"/<org>/<repo>@<revision>/<path>")
		return
	}
	f, fi, err := weights.OpenShared(s.deps.Host, org+"/"+repo, rev, path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			writeError(w, r, http.StatusNotFound, "this Host has no such verified file")
			return
		}
		writeError(w, r, http.StatusInternalServerError, "weights: "+err.Error())
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, "", fi.ModTime(), f)
}
