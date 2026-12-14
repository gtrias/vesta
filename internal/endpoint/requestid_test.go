package endpoint

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/fleet"
)

var requestIDShape = regexp.MustCompile(`^req_[0-9a-f]{12}$`)

// replyID returns the request id of rr's reply, failing unless both spellings carry the same one.
func replyID(t *testing.T, h http.Header) string {
	t.Helper()
	id := h.Get("X-Request-Id")
	if !requestIDShape.MatchString(id) || h.Get("Request-Id") != id {
		t.Fatalf("X-Request-Id %q, Request-Id %q, want the same req_ id in both", id, h.Get("Request-Id"))
	}
	return id
}

func TestEveryReplyCarriesTheRequestIDAndTelemetryKeepsIt(t *testing.T) {
	var seen map[string]any
	engine := upstreamEngine(t, oaiReply, &seen)
	h := newHarness(engine.URL)

	ok := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","messages":[]}`)
	if ok.Code != http.StatusOK {
		t.Fatalf("code %d body %s", ok.Code, ok.Body)
	}
	okID := replyID(t, ok.Header())
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].RequestID != okID {
		t.Fatalf("telemetry %+v, want one row with request id %s", h.rec.reqs, okID)
	}

	unknown := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"nope"}`)
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown model: code %d", unknown.Code)
	}
	if replyID(t, unknown.Header()) == okID {
		t.Fatal("two requests share an id")
	}

	if rr := h.do("GET", "/v1/models", "Bearer nope", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("code %d", rr.Code)
	} else {
		replyID(t, rr.Header())
	}
	if rr := h.do("GET", "/v1/nowhere", "Bearer key-omp", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("code %d", rr.Code)
	} else {
		replyID(t, rr.Header())
	}

	h.mgr.err = io.ErrUnexpectedEOF
	failed := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	if failed.Code != http.StatusServiceUnavailable {
		t.Fatalf("code %d", failed.Code)
	}
	failedID := replyID(t, failed.Header())
	if n := len(h.rec.reqs); n != 2 || h.rec.reqs[n-1].RequestID != failedID || h.rec.reqs[n-1].Status != 503 {
		t.Fatalf("telemetry %+v, want the 503 row to carry %s", h.rec.reqs, failedID)
	}
}

func TestAnthropicErrorBodyNamesTheRequestID(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("POST", "/v1/messages", "Bearer key-omp", `{"model":"nope"}`)
	var body struct {
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.RequestID == "" || body.RequestID != rr.Header().Get("Request-Id") {
		t.Fatalf("body %s, header %q: want request_id equal to the header", rr.Body, rr.Header().Get("Request-Id"))
	}
}

func TestEngineSeesOurIDAndKeepsItsOwnInAnotherHeader(t *testing.T) {
	var sent string
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = r.Header.Get("X-Request-Id") + "|" + r.Header.Get("Request-Id")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "engine-42")
		_, _ = io.WriteString(w, oaiReply)
	}))
	t.Cleanup(engine.Close)
	h := newHarness(engine.URL)
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set("X-Request-Id", "from-the-client")
	req.Header.Set("Request-Id", "also-from-the-client")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)

	id := replyID(t, rr.Header())
	if rr.Header().Get("X-Engine-Request-Id") != "engine-42" {
		t.Fatalf("X-Engine-Request-Id %q, want the engine's engine-42", rr.Header().Get("X-Engine-Request-Id"))
	}
	if sent != id+"|" {
		t.Fatalf("engine saw %q, want our %s and no Request-Id", sent, id)
	}
	if h.rec.reqs[0].RequestID != id {
		t.Fatalf("telemetry id %q, want %s", h.rec.reqs[0].RequestID, id)
	}
}

func TestAnEngineThatEchoesOurIDAddsNoEngineHeader(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", r.Header.Get("X-Request-Id"))
		_, _ = io.WriteString(w, oaiReply)
	}))
	t.Cleanup(engine.Close)
	rr := newHarness(engine.URL).do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","messages":[]}`)
	replyID(t, rr.Header())
	if v := rr.Header().Get("X-Engine-Request-Id"); v != "" {
		t.Fatalf("X-Engine-Request-Id %q, want none", v)
	}
}

func TestClientsOwnRequestIDIsNotAdopted(t *testing.T) {
	h := newHarness("http://unused")
	req := httptest.NewRequest("GET", "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set("X-Request-Id", "reused-by-a-harness")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if id := replyID(t, rr.Header()); id == "reused-by-a-harness" {
		t.Fatal("a Harness's id was adopted")
	}
}

func TestPeerForwardedRequestKeepsOneIDOnBothHosts(t *testing.T) {
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("X-Request-Id", "engine-7")
		_, _ = io.WriteString(w, oaiReply)
	}))
	t.Cleanup(engine.Close)

	// vicuna serves "elsewhere" itself, on other-card.
	cube := newHarness(engine.URL)
	cube.srv.deps.Host = config.Host{Name: "vicuna", Cards: []string{"other-card"}}
	cube.mgr.status.Recipe = idOther
	cubeRec := &lockedRecorder{} // vicuna's handler runs on a goroutine of its own
	cube.srv.deps.Store = cubeRec
	cubeTS := httptest.NewServer(cube.srv.Handler())
	t.Cleanup(cubeTS.Close)

	// gpu-a does not: it forwards to vicuna under vicuna's "key-peer".
	a := newHarnessWith("http://unused", fakeFleet{
		peers:  []fleet.Peer{{Name: "vicuna", URL: cubeTS.URL, Cards: []string{"other-card"}}},
		tokens: map[string]string{"vicuna": "key-peer"},
	})
	rr := a.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"elsewhere","messages":[]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	id := replyID(t, rr.Header())
	if rows := cubeRec.waitFor(t, 1); len(rows) != 1 || rows[0].RequestID != id {
		t.Fatalf("vicuna recorded %+v, want one row with the caller's request id %s", rows, id)
	}
	if got := rr.Header().Get("X-Engine-Request-Id"); got != "engine-7" {
		t.Fatalf("X-Engine-Request-Id %q, want vicuna's engine's engine-7 relayed", got)
	}
	if len(a.rec.reqs) != 0 {
		t.Fatalf("the forwarding Host recorded %+v, want nothing", a.rec.reqs)
	}
}

func TestPeerRequestIDMustBeValid(t *testing.T) {
	for id, adopted := range map[string]bool{"req_0123456789ab": true, "a.b-c_D9": true, "": false, "has space": false,
		"new\nline": false, strings.Repeat("x", 65): false} {
		if got := validRequestID(id); got != adopted {
			t.Errorf("validRequestID(%q) = %v, want %v", id, got, adopted)
		}
	}
}

func TestAbortedStreamKeepsItsRequestID(t *testing.T) {
	engine := cutStream(t)
	ts, rec := serve(t, newHarness(engine.URL))
	res := post(t, ts.URL, `{"model":"inkling","stream":true,"messages":[]}`)
	id := replyID(t, res.Header)
	_, _ = io.ReadAll(res.Body)
	if got := rec.all(); len(got) != 1 || got[0].RequestID != id {
		t.Fatalf("telemetry %+v, want one row with request id %s", got, id)
	}
}
