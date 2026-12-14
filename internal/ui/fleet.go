package ui

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
)

// Fleet lists the peers and their keys. *fleet.Fleet satisfies it.
type Fleet interface {
	Peers() []fleet.Peer
	Token(name string) (string, bool)
}

// Host statuses in GET /ui/api/hosts, and the codes of a forwarded call's 502.
const (
	statusOK          = "ok"
	statusUnreachable = string(peerapi.BucketUnreachable)
	statusOutdated    = string(peerapi.BucketOutdated)
	statusRefused     = string(peerapi.BucketRefused)
)

const (
	helloTimeout = 2 * time.Second
	helloTTL     = 10 * time.Second
)

// sessionRecheck is how often a forwarded stream checks that the browser's cookie is still valid. A var so a test
// can shorten it.
var sessionRecheck = 2 * time.Second

// HostView is one Host in GET /ui/api/hosts.
type HostView struct {
	Name     string     `json:"name"`
	Self     bool       `json:"self"`              // the Host serving this page
	URL      string     `json:"url,omitempty"`     // a peer's endpoint
	UI       string     `json:"ui,omitempty"`      // a peer's own web UI
	Cards    []string   `json:"cards"`             // a card id repeated means several of that kind
	Status   string     `json:"status"`            // ok, unreachable, outdated or refused
	LastSeen *time.Time `json:"last_seen"`         // a peer's last good answer since vesta started; null when none
	Version  string     `json:"version,omitempty"` // vesta's version, when known
}

// peers asks the peers who they are and forwards the UI's calls to them (Host switcher spec).
type peers struct {
	client *peerapi.Client
	proxy  http.RoundTripper // no response timeout: a stream stays open, a start may wait minutes
	now    func() time.Time

	mu       sync.Mutex
	probes   map[string]probe // by peer name
	lastSeen map[string]time.Time
}

type probe struct {
	at      time.Time
	status  string
	version string
}

func newPeers() *peers {
	c := peerapi.New()
	return &peers{client: c, proxy: c.HTTP().Transport, now: time.Now,
		probes: map[string]probe{}, lastSeen: map[string]time.Time{}}
}

// status probes p with GET /v1/vesta/hello, reusing a probe younger than helloTTL.
func (ps *peers) status(ctx context.Context, p fleet.Peer, token string, ok bool) probe {
	ps.mu.Lock()
	pr, cached := ps.probes[p.Name]
	ps.mu.Unlock()
	if cached && ps.now().Sub(pr.at) < helloTTL {
		return pr
	}
	pr = probe{at: ps.now(), status: statusRefused}
	if ok {
		pr.status, pr.version = ps.ask(ctx, p, token)
		if ctx.Err() != nil {
			return pr // the caller left mid-probe: the peer was not heard from, so remember nothing
		}
	}
	ps.mu.Lock()
	ps.probes[p.Name] = pr
	if pr.status == statusOK {
		ps.lastSeen[p.Name] = pr.at
	}
	ps.mu.Unlock()
	return pr
}

func (ps *peers) ask(ctx context.Context, p fleet.Peer, token string) (status, version string) {
	var hello peerapi.HelloReply
	err := ps.client.Get(ctx, p, func(string) (string, bool) { return token, true }, peerapi.Hello, helloTimeout, &hello)
	if err != nil {
		bucket, _ := peerapi.Classify(err)
		return string(bucket), ""
	}
	if !hello.Control {
		return statusOutdated, hello.Version
	}
	return statusOK, hello.Version
}

// hosts answers GET /ui/api/hosts: this Host, then each peer in Fleet order, probed in parallel.
func (h *handler) hosts(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.session(r); !ok {
		httpjson.Error(w, http.StatusUnauthorized, "not paired")
		return
	}
	if r.Method != http.MethodGet {
		httpjson.Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	list := fleet.PeersOf(h.d.Fleet)
	out := make([]HostView, 1+len(list))
	out[0] = HostView{Name: h.d.Host.Name, Self: true, Cards: h.d.Host.Cards, Status: statusOK, Version: h.d.Version}
	var wg sync.WaitGroup
	for i, p := range list {
		wg.Go(func() {
			token, ok := h.d.Fleet.Token(p.Name)
			pr := h.peers.status(r.Context(), p, token, ok)
			v := HostView{Name: p.Name, URL: p.URL, UI: strings.TrimSuffix(p.URL, "/") + "/ui/", Cards: p.Cards,
				Status: pr.status, Version: pr.version}
			h.peers.mu.Lock()
			if t, seen := h.peers.lastSeen[p.Name]; seen {
				v.LastSeen = &t
			}
			h.peers.mu.Unlock()
			out[i+1] = v
		})
	}
	wg.Wait()
	httpjson.Write(w, http.StatusOK, out)
}

// hostAPI serves /ui/api/hosts/{name}/{route}: the UI's call for the Host on screen. Cookie, CSRF header and allowlist
// are checked here; a peer's call is then forwarded to its endpoint with this Host's key for it, streaming.
func (h *handler) hostAPI(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.session(r); !ok {
		httpjson.Error(w, http.StatusUnauthorized, "not paired")
		return
	}
	if !csrfOK(w, r) {
		return
	}
	name, route, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/ui/api/hosts/"), "/")
	route = "/" + route
	if !control.UIRoute(r.Method, route) {
		httpjson.Error(w, http.StatusNotFound, "no such route")
		return
	}
	if name == h.d.Host.Name {
		local := r.Clone(r.Context())
		local.URL.Path = "/ui/api" + route
		local.URL.RawPath = ""
		h.api(w, local)
		return
	}
	var peer fleet.Peer
	found := false
	for _, p := range fleet.PeersOf(h.d.Fleet) {
		if p.Name == name {
			peer, found = p, true
		}
	}
	if !found {
		httpjson.Error(w, http.StatusNotFound, "no host "+name+" in the Fleet")
		return
	}
	token, ok := h.d.Fleet.Token(name)
	if !ok {
		control.WritePeerFailure(w, &peerapi.Error{Host: name, Kind: peerapi.KindNoKey})
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go h.watch(ctx, cancel, r, sessionRecheck)
	control.Forward{Peer: peer, Token: token, Route: route, Transport: h.peers.proxy,
		Scrub: func(hd http.Header) {
			hd.Del("Cookie")
			hd.Del(csrfHeader)
		}}.ServeHTTP(w, r.WithContext(ctx))
}

// watch ends a forwarded call when shutdown begins or the browser's cookie is removed, as the local stream's
// authorizer does.
func (h *handler) watch(ctx context.Context, cancel context.CancelFunc, r *http.Request, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.d.Stopping:
			cancel()
			return
		case <-t.C:
			if _, ok := h.session(r); !ok {
				cancel()
				return
			}
		}
	}
}
