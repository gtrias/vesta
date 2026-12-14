package control

import (
	"fmt"
	"net/http"

	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
)

// forwardRoutes registers /forward/{host}/{route}: the CLI's `--host NAME`. It runs the control route on Host NAME
// through Forward, with this Host's key for NAME, so the CLI never reads keys. Only the routes a peer may run
// (PeerRoute) go through, and a peer's endpoint does not serve /forward, so a call is never forwarded twice. A name
// that is this Host serves locally.
func forwardRoutes(mux *http.ServeMux, d Deps) {
	serve := func(w http.ResponseWriter, r *http.Request) {
		name, route := r.PathValue("host"), "/"+r.PathValue("route")
		if !PeerRoute(r.Method, route) {
			writeError(w, http.StatusNotFound, fmt.Errorf("no such route %s %s", r.Method, route))
			return
		}
		if name == d.Host.Name {
			local := r.Clone(r.Context())
			local.URL.Path, local.URL.RawPath = route, ""
			mux.ServeHTTP(w, local)
			return
		}
		var peer fleet.Peer
		found := false
		if d.Fleet != nil {
			for _, p := range d.Fleet.Peers() {
				if p.Name == name {
					peer, found = p, true
				}
			}
		}
		if !found {
			writeError(w, http.StatusNotFound, fmt.Errorf("no host %s in the Fleet (vesta host ls lists them)", name))
			return
		}
		token, ok := d.Fleet.Token(name)
		if !ok {
			WritePeerFailure(w, &peerapi.Error{Host: name, Kind: peerapi.KindNoKey})
			return
		}
		Forward{Peer: peer, Token: token, Route: route, Transport: d.Peers.HTTP().Transport}.ServeHTTP(w, r)
	}
	for _, method := range []string{"GET", "POST", "DELETE"} {
		mux.HandleFunc(method+" /forward/{host}/{route...}", serve)
	}
}
