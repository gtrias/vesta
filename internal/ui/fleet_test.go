package ui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
)

type testFleet struct {
	peers  []fleet.Peer
	tokens map[string]string
}

func (f testFleet) Peers() []fleet.Peer { return f.peers }
func (f testFleet) Token(name string) (string, bool) {
	t, ok := f.tokens[name]
	return t, ok
}

// fakePeer stands in for a peer's endpoint running this vesta: hello, and control routes that echo what they got.
// The stream route sends one event, which says the ?after= and Last-Event-ID it was called with, and stays open until
// the caller leaves.
func fakePeer(t *testing.T, hellos *atomic.Int32) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/vesta/hello", func(w http.ResponseWriter, r *http.Request) {
		hellos.Add(1)
		if r.Header.Get("Authorization") != "Bearer tok-cube" {
			http.Error(w, "unknown API key", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"host":"vicuna","version":"v2","control":true}`)
	})
	mux.HandleFunc("/v1/vesta/control/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(control.ReplyHeader, "1")
		if r.Header.Get("Cookie") != "" || r.Header.Get(csrfHeader) != "" || r.Header.Get("Authorization") != "Bearer tok-cube" {
			http.Error(w, "leaked or missing headers", http.StatusTeapot)
			return
		}
		if r.URL.Path == "/v1/vesta/control/stream" {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprintf(w, "event: state\ndata: {\"after\":%q,\"last\":%q}\n\n", r.URL.Query().Get("after"), r.Header.Get("Last-Event-ID"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/v1/vesta/control/down" {
			http.Error(w, `{"error":"no such model"}`, http.StatusNotFound) // a route's own 404
			return
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.NewEncoder(w).Encode(map[string]string{"method": r.Method, "path": r.URL.Path, "query": r.URL.RawQuery,
			"body": string(b)})
	})
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

// fleetUI is a UI for alpaca with peers: vicuna (this vesta), old (no hello, no control routes), gone (nothing
// listens) and nokey (no key).
func fleetUI(t *testing.T) (*testUI, *atomic.Int32, *http.Cookie) {
	t.Helper()
	u := newTestUI(t)
	hellos := &atomic.Int32{}
	cube := fakePeer(t, hellos)
	old := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(old.Close)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	fl := testFleet{
		peers: []fleet.Peer{
			{Name: "vicuna", URL: cube.URL, Cards: []string{"rtx-3090-24gb"}},
			{Name: "old", URL: old.URL, Cards: []string{"rtx-3090-24gb"}},
			{Name: "gone", URL: gone.URL, Cards: []string{"rtx-3090-24gb"}},
			{Name: "nokey", URL: cube.URL, Cards: []string{"rtx-3090-24gb"}},
		},
		tokens: map[string]string{"vicuna": "tok-cube", "old": "tok-old", "gone": "tok-gone"},
	}
	u.h = Handler(Deps{Control: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.lastCtl = r
		_ = json.NewEncoder(w).Encode(map[string]string{"path": r.URL.Path})
	}), Keys: u.keys, Pairing: u.codes, Host: config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}},
		Fleet: fl, Version: "v2"})
	return u, hellos, u.webCookie(t, "deck")
}

func TestHostsListsTheFleetWithStatuses(t *testing.T) {
	u, hellos, c := fleetUI(t)
	mustStatus(t, u.do(http.MethodGet, "/ui/api/hosts", "", nil), http.StatusUnauthorized)
	rec := u.do(http.MethodGet, "/ui/api/hosts", "", nil, c)
	mustStatus(t, rec, http.StatusOK)
	var got []HostView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"alpaca": "ok", "vicuna": "ok", "old": "outdated", "gone": "unreachable", "nokey": "refused"}
	if len(got) != 5 || !got[0].Self || got[0].Name != "alpaca" || got[1].Name != "vicuna" {
		t.Fatalf("hosts = %+v", got)
	}
	for _, h := range got {
		if h.Status != want[h.Name] {
			t.Errorf("%s: status %q, want %q", h.Name, h.Status, want[h.Name])
		}
	}
	if got[1].LastSeen == nil || got[1].Version != "v2" || !strings.HasSuffix(got[1].UI, "/ui/") || got[2].LastSeen != nil {
		t.Fatalf("vicuna %+v, old %+v", got[1], got[2])
	}
	before := hellos.Load()
	u.do(http.MethodGet, "/ui/api/hosts", "", nil, c)
	if hellos.Load() != before {
		t.Fatal("a second call within 10 s asked the peers again")
	}
}

func TestHostAPIForwardsToThePeer(t *testing.T) {
	u, _, c := fleetUI(t)
	csrf := map[string]string{csrfHeader: "1"}
	rec := u.do(http.MethodPost, "/ui/api/hosts/vicuna/up?x=1", `{"model":"qwen"}`, csrf, c)
	mustStatus(t, rec, http.StatusOK)
	var got map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["method"] != "POST" || got["path"] != "/v1/vesta/control/up" || got["query"] != "x=1" || got["body"] != `{"model":"qwen"}` {
		t.Fatalf("peer got %v", got)
	}
	// A route's own 404 passes through; checks run before anything is forwarded.
	mustStatus(t, u.do(http.MethodPost, "/ui/api/hosts/vicuna/down", "{}", csrf, c), http.StatusNotFound)
	mustStatus(t, u.do(http.MethodPost, "/ui/api/hosts/vicuna/up", "{}", nil, c), http.StatusForbidden)
	mustStatus(t, u.do(http.MethodGet, "/ui/api/hosts/vicuna/status", "", nil), http.StatusUnauthorized)
	mustStatus(t, u.do(http.MethodPost, "/ui/api/hosts/vicuna/hosts", "{}", csrf, c), http.StatusNotFound)
	mustStatus(t, u.do(http.MethodPost, "/ui/api/hosts/vicuna/auditions/import", "{}", csrf, c), http.StatusNotFound)
	mustStatus(t, u.do(http.MethodPost, "/ui/api/hosts/vicuna/install", "{}", csrf, c), http.StatusNotFound)
	mustStatus(t, u.do(http.MethodGet, "/ui/api/hosts/nobody/status", "", nil, c), http.StatusNotFound)
	// This Host's own name serves locally.
	rec = u.do(http.MethodGet, "/ui/api/hosts/alpaca/status", "", nil, c)
	mustStatus(t, rec, http.StatusOK)
	if u.lastCtl == nil || u.lastCtl.URL.Path != "/status" {
		t.Fatalf("local call reached control as %v", u.lastCtl)
	}
}

func TestHostAPIErrorsAreNever401(t *testing.T) {
	u, _, c := fleetUI(t)
	for name, code := range map[string]string{"old": "outdated", "gone": "unreachable", "nokey": "refused"} {
		rec := u.do(http.MethodGet, "/ui/api/hosts/"+name+"/status", "", nil, c)
		var got map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if rec.Code != http.StatusBadGateway || got["code"] != code {
			t.Errorf("%s: %d %v, want 502 %s", name, rec.Code, got, code)
		}
	}
}

func TestHostAPIStreamsAndEndsWhenTheCookieGoes(t *testing.T) {
	prev := sessionRecheck
	sessionRecheck = 20 * time.Millisecond
	t.Cleanup(func() { sessionRecheck = prev })
	u, _, c := fleetUI(t)
	srv := httptest.NewServer(u.h)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/ui/api/hosts/vicuna/stream", nil)
	req.AddCookie(c)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil || line != "event: state\n" {
		t.Fatalf("first line %q, %v: the event must arrive before the stream ends", line, err)
	}
	if err := u.keys.Remove("deck"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := io.Copy(io.Discard, res.Body); done <- err }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream outlived the cookie")
	}
}

// A stream resumed on a peer keeps its cursor: the page's ?after= and the browser's own Last-Event-ID both reach the
// peer, so the peer's stream can continue where the last message left off.
func TestHostAPIStreamPassesTheCursorToThePeer(t *testing.T) {
	u, _, c := fleetUI(t)
	srv := httptest.NewServer(u.h)
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/ui/api/hosts/vicuna/stream?after=4.7", nil)
	req.AddCookie(c)
	req.Header.Set("Last-Event-ID", "5.9")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	br := bufio.NewReader(res.Body)
	_, _ = br.ReadString('\n')
	data, err := br.ReadString('\n')
	if err != nil || data != "data: {\"after\":\"4.7\",\"last\":\"5.9\"}\n" {
		t.Fatalf("peer saw %q, %v", data, err)
	}
}

// A reload that cancels the page's /hosts call mid-probe must not leave the peer marked unreachable for helloTTL.
func TestACancelledProbeIsNotRemembered(t *testing.T) {
	var asked atomic.Int32
	first := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			close(first)
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, `{"host":"vicuna","version":"v2","control":true}`)
	}))
	defer peer.Close()
	ps := newPeers()
	p := fleet.Peer{Name: "vicuna", URL: peer.URL}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-first; cancel() }()
	ps.status(ctx, p, "tok", true)
	if got := ps.status(context.Background(), p, "tok", true); got.status != statusOK {
		t.Fatalf("the next probe after a cancelled one says %q (peer asked %d times), want ok", got.status, asked.Load())
	}
}
