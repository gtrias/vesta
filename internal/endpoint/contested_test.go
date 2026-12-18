package endpoint

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
)

const contestedWhy = "gpu-a contested: other processes hold 16.2 GiB; basalt needs 28.3 GiB free"

// sameModelHarness is a Host whose recipe for "inkling" and vicuna's "elsewhere" are the same model, with this Host's
// card contested.
func sameModelHarness(t *testing.T, p *fakePeer) *harness {
	t.Helper()
	cat := testCatalog()
	for i := range cat.Recipes {
		if cat.Recipes[i].ID == idBasalt || cat.Recipes[i].ID == idOther {
			cat.Recipes[i].Model = "inkling"
		}
	}
	h := newHarnessWith("http://127.0.0.1:1", cubeFleet(p.srv.URL, true))
	h.srv.deps.Catalog = cookbook.NewLive(cat)
	h.mgr.err = deploy.NewCardContested(idBasalt, contestedWhy)
	return h
}

const inklingChat = `{"model":"inkling","messages":[{"role":"user","content":"hi"}]}`

// A model asked for by name, on a card other applications hold, is answered by the Host of the Fleet that runs the same
// model, and that Host records why it got the request.
func TestContestedCardFallsBackToAPeerThatServesTheSameModel(t *testing.T) {
	p := newFakePeer(t, "")
	h := sameModelHarness(t, p)
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", inklingChat)
	if rr.Code != http.StatusOK {
		t.Fatalf("code %d %s, want the peer's 200", rr.Code, rr.Body)
	}
	req, body := p.forwarded(t)
	if body["model"] != "elsewhere" {
		t.Fatalf("peer got model %v, want elsewhere", body["model"])
	}
	if got := req.Header.Get(poolReasonHeader); got != poolFallback {
		t.Fatalf("reason %q, want %q", got, poolFallback)
	}
	if got := req.Header.Get(poolWhyHeader); !strings.Contains(got, "other processes hold 16.2 GiB") || strings.ContainsAny(got, "\r\n") {
		t.Fatalf("why %q, want the refusal on one line", got)
	}
}

// The peer records what its caller says: the fallback and its cause, from a peer client only.
func TestPeerRecordsTheFallbackItWasSentFor(t *testing.T) {
	for _, c := range []struct{ key, wantReason, wantWhy string }{
		{"Bearer key-peer", poolFallback, "gpu-a had no room"},
		{"Bearer key-omp", "", ""},
	} {
		h := newHarness("http://127.0.0.1:1")
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
		req.Header.Set("Authorization", c.key)
		req.Header.Set(poolReasonHeader, poolFallback)
		req.Header.Set(poolWhyHeader, "gpu-a had no room")
		h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
		q := h.rec.reqs[len(h.rec.reqs)-1]
		if q.PoolReason != c.wantReason || q.PoolWhy != c.wantWhy {
			t.Errorf("%s: recorded %q / %q, want %q / %q", c.key, q.PoolReason, q.PoolWhy, c.wantReason, c.wantWhy)
		}
	}
}

// With no Host able to take it, the request keeps its 409 and the message of this Host's own refusal.
func TestContestedCardKeepsThe409WhenNoPeerTakesTheRequest(t *testing.T) {
	p := newFakePeer(t, "")
	p.refuse = http.StatusConflict
	h := sameModelHarness(t, p)
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", inklingChat)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "other processes hold 16.2 GiB") {
		t.Fatalf("code %d %s, want this Host's 409", rr.Code, rr.Body)
	}
}

// Only a contested card sends a request elsewhere; a Host short of RAM or disk answers its own 409.
func TestOtherRefusalsDoNotFallBack(t *testing.T) {
	p := newFakePeer(t, "")
	h := sameModelHarness(t, p)
	h.mgr.err = deploy.ErrNoRoom
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", inklingChat)
	if rr.Code != http.StatusConflict || len(p.reqs) != 0 {
		t.Fatalf("code %d, %d requests to the peer; want 409 and none", rr.Code, len(p.reqs))
	}
}

// A card that stays contested costs one failed start, not one per request, until what the others hold drops.
func TestContestedCardIsNotStartedAgainOnEveryRequest(t *testing.T) {
	h := newHarness("http://127.0.0.1:1")
	h.mgr.err = deploy.NewCardContested(idBasalt, contestedWhy)
	held := uint64(16 << 30)
	h.srv.deps.OtherHolds = func() (uint64, bool) { return held, true }
	for i := range 5 {
		rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", inklingChat)
		if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), "other processes hold 16.2 GiB") {
			t.Fatalf("request %d: code %d %s, want the remembered 409", i, rr.Code, rr.Body)
		}
	}
	if len(h.mgr.calls) != 1 {
		t.Fatalf("%d start attempts for 5 requests, want 1", len(h.mgr.calls))
	}
	held = 10 << 30 // a desktop shell restarted
	h.mgr.err = nil
	if rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", inklingChat); rr.Code == http.StatusConflict || len(h.mgr.calls) != 2 {
		t.Fatalf("code %d after %d attempts, want a new start once the others hold less", rr.Code, len(h.mgr.calls))
	}
}
