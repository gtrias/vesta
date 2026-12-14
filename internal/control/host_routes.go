package control

import (
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
)

// peerClient is the client name a peer's requests authenticate as.
func peerClient(name string) string { return "peer-" + name }

// DefaultJoinWindow is how long a join may take before the Host puts back what it had: a host add that was killed
// halfway leaves nothing half-rotated.
const DefaultJoinWindow = 2 * time.Minute

// joinSnap is what this Host had for one peer before a join changed it.
type joinSnap struct {
	peer      *fleet.Peer // the entry; nil when there was none
	token     string      // the token for calling the peer, "" for none
	clientKey string      // the key the peer used to call this Host, "" for none
	timer     *time.Timer
}

// joins are the joins POST /hosts started and nothing has committed or rolled back yet, by peer name.
type joins struct {
	d       Deps
	window  time.Duration
	mu      sync.Mutex
	pending map[string]*joinSnap
}

func newJoins(d Deps) *joins {
	w := d.JoinWindow
	if w <= 0 {
		w = DefaultJoinWindow
	}
	return &joins{d: d, window: w, pending: map[string]*joinSnap{}}
}

// snapshot reads what this Host has for peer name.
func (j *joins) snapshot(name string) *joinSnap {
	s := &joinSnap{}
	for _, p := range j.d.Fleet.Peers() {
		if p.Name == name {
			s.peer = &p
		}
	}
	if s.peer == nil {
		return s
	}
	s.token, _ = j.d.Fleet.Token(name)
	if key, err := fleet.ReadKey(j.d.Keys.KeyPath(peerClient(name))); err == nil {
		s.clientKey = key
	}
	return s
}

// arm remembers s as what a rollback of name restores, and rolls back by itself after the window.
func (j *joins) arm(name string, s *joinSnap) {
	j.mu.Lock()
	defer j.mu.Unlock()
	s.timer = time.AfterFunc(j.window, func() {
		if state, _ := j.rollback(name, s); state != "unchanged" {
			j.d.fleetChanged()
		}
	})
	j.pending[name] = s
}

// take removes and returns the pending join of name; only when it is s, if s is not nil.
func (j *joins) take(name string, s *joinSnap) *joinSnap {
	j.mu.Lock()
	defer j.mu.Unlock()
	cur := j.pending[name]
	if cur == nil || (s != nil && cur != s) {
		return nil
	}
	delete(j.pending, name)
	cur.timer.Stop()
	return cur
}

// rollback puts name back as it was before the pending join (only s's, when s is not nil) and says what it did:
// "restored" (the earlier entry), "removed" (there was none) or "unchanged" (no join is pending).
func (j *joins) rollback(name string, s *joinSnap) (string, error) {
	cur := j.take(name, s)
	if cur == nil {
		return "unchanged", nil
	}
	return j.restore(name, cur)
}

// restore sets name's entry, token and client key to snap's.
func (j *joins) restore(name string, snap *joinSnap) (string, error) {
	state := "restored"
	if snap.peer == nil {
		state = "removed"
	}
	err := j.d.Fleet.Restore(name, snap.peer, snap.token)
	if kerr := j.d.Keys.Remove(peerClient(name)); kerr != nil && !errors.Is(kerr, clients.ErrNotFound) && err == nil {
		err = kerr
	}
	if snap.clientKey != "" {
		if kerr := j.d.Keys.Import(peerClient(name), "peer", snap.clientKey); kerr != nil && err == nil {
			err = kerr
		}
	}
	return state, err
}

// hostRoutes registers the fleet routes. vesta host add, rm and ls and vesta peer join and leave call them; the running
// serve owns the fleet and the client keys, so nothing else changes them (spec decision 9).
//
// POST /hosts rotates the key the peer uses to call this Host and drops this Host's token for it, so the caller must
// finish the exchange with POST /hosts/{name}/commit. POST /hosts/{name}/rollback, or DefaultJoinWindow without a
// commit, puts the entry, the token and the key back as they were.
func hostRoutes(mux *http.ServeMux, d Deps) {
	j := newJoins(d)
	mux.HandleFunc("GET /hosts", func(w http.ResponseWriter, r *http.Request) {
		self := fleet.Self{Name: d.Host.Name, Cards: d.Host.Cards}
		self.URL, _ = fleet.SelfURL(d.Host.Listen) // "" tells the caller this Host cannot join a fleet
		httpjson.Write(w, http.StatusOK, map[string]any{"self": self, "hosts": d.Fleet.Peers(), "version": d.Version})
	})
	mux.HandleFunc("POST /hosts", func(w http.ResponseWriter, r *http.Request) {
		var p fleet.Peer
		if !decode(w, r, &p) {
			return
		}
		if _, err := j.rollback(p.Name, nil); err != nil { // an earlier join of this peer that never finished
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		snap := j.snapshot(p.Name)
		if err := d.Fleet.Put(p); err != nil {
			writeError(w, fleetStatus(err), err)
			return
		}
		name := peerClient(p.Name)
		var err error
		if err = d.Keys.Remove(name); err != nil && !errors.Is(err, clients.ErrNotFound) {
			_, _ = j.restore(p.Name, snap)
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if _, err = d.Keys.Add(name, "peer"); err != nil {
			_, _ = j.restore(p.Name, snap)
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		j.arm(p.Name, snap)
		d.fleetChanged()
		// The token is never returned; the caller reads it from the key file on this Host.
		httpjson.Write(w, http.StatusOK, map[string]string{"client": name, "key_path": d.Keys.KeyPath(name)})
	})
	mux.HandleFunc("PUT /hosts/{name}/token", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Token string `json:"token"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := d.Fleet.SetToken(r.PathValue("name"), req.Token); err != nil {
			writeError(w, fleetStatus(err), err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PUT /hosts/{name}/cards", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Cards []string `json:"cards"`
		}
		if !decode(w, r, &req) {
			return
		}
		if err := d.Fleet.SetCards(r.PathValue("name"), req.Cards); err != nil {
			writeError(w, fleetStatus(err), err)
			return
		}
		d.fleetChanged()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /hosts/{name}/commit", func(w http.ResponseWriter, r *http.Request) {
		if j.take(r.PathValue("name"), nil) == nil {
			writeError(w, http.StatusConflict, fmt.Errorf("no join of %s is pending: it was rolled back or already committed", r.PathValue("name")))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /hosts/{name}/rollback", func(w http.ResponseWriter, r *http.Request) {
		state, err := j.rollback(r.PathValue("name"), nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if state != "unchanged" {
			d.fleetChanged()
		}
		httpjson.Write(w, http.StatusOK, map[string]string{"state": state})
	})
	mux.HandleFunc("DELETE /hosts/{name}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		j.take(name, nil)
		ferr := d.Fleet.Remove(name)
		kerr := d.Keys.Remove(peerClient(name))
		switch {
		case errors.Is(ferr, fleet.ErrNotFound) && errors.Is(kerr, clients.ErrNotFound):
			writeError(w, http.StatusNotFound, ferr)
		case ferr != nil && !errors.Is(ferr, fleet.ErrNotFound):
			writeError(w, http.StatusInternalServerError, ferr)
		case kerr != nil && !errors.Is(kerr, clients.ErrNotFound):
			writeError(w, http.StatusInternalServerError, kerr)
		default:
			d.fleetChanged()
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

// fleetStatus maps fleet errors to HTTP status codes.
func fleetStatus(err error) int {
	switch {
	case errors.Is(err, fleet.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, fleet.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, fleet.ErrConflict):
		return http.StatusConflict
	}
	return http.StatusInternalServerError
}

// fleetChanged runs the FleetChanged hook, if any.
func (d Deps) fleetChanged() {
	if d.FleetChanged != nil {
		d.FleetChanged()
	}
}
