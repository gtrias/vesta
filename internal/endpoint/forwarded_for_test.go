package endpoint

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// engineForwardedFor returns the X-Forwarded-For values and the Forwarded/X-Real-Ip headers the engine saw.
func engineForwardedFor(t *testing.T, key string, set func(*http.Request)) (xff []string, other string) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		xff = r.Header.Values("X-Forwarded-For")
		other = r.Header.Get("Forwarded") + r.Header.Get("X-Real-Ip")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(oaiReply))
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"inkling","messages":[]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	req.RemoteAddr = "100.64.0.7:51234"
	set(req)
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	return xff, other
}

func TestEngineSeesTheClientAddressAndNoSpoofedOne(t *testing.T) {
	xff, other := engineForwardedFor(t, "key-omp", func(r *http.Request) {
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("Forwarded", "for=127.0.0.1")
		r.Header.Set("X-Real-Ip", "127.0.0.1")
	})
	if len(xff) != 1 || xff[0] != "100.64.0.7" || other != "" {
		t.Fatalf("engine saw X-Forwarded-For %q and %q, want the one value 100.64.0.7", xff, other)
	}
}

func TestEngineSeesThePeersForwardedClientOnlyFromAPeer(t *testing.T) {
	xff, _ := engineForwardedFor(t, "key-peer", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "100.64.0.99") })
	if len(xff) != 1 || xff[0] != "100.64.0.99" {
		t.Fatalf("peer's forwarded client: engine saw %q, want 100.64.0.99", xff)
	}
	xff, _ = engineForwardedFor(t, "key-peer", func(r *http.Request) {})
	if len(xff) != 1 || xff[0] != "100.64.0.7" {
		t.Fatalf("peer without a forwarded client: engine saw %q, want the peer's 100.64.0.7", xff)
	}
	xff, _ = engineForwardedFor(t, "key-peer", func(r *http.Request) { r.Header.Set("X-Forwarded-For", "not-an-ip, 10.0.0.1") })
	if len(xff) != 1 || xff[0] != "100.64.0.7" {
		t.Fatalf("peer with a malformed header: engine saw %q, want the peer's 100.64.0.7", xff)
	}
}

func TestPeerRelayReplacesTheCallersForwardedFor(t *testing.T) {
	ts, got := peerEndpoint(t, func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[]}`))
	})
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"elsewhere","messages":[]}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set("X-Forwarded-For", "127.0.0.1")
	req.RemoteAddr = "100.64.0.7:51234"
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code %d body %s", rr.Code, rr.Body)
	}
	if p := <-got; p.forwardedFor != "100.64.0.7" {
		t.Fatalf("peer saw X-Forwarded-For %q, want 100.64.0.7", p.forwardedFor)
	}
}
