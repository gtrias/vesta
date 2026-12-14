package endpoint

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/control"
)

// controlSeen is what the stand-in control handler received.
type controlSeen struct {
	method, path, query, body string
	authorized                bool
}

func withControl(h *harness) *controlSeen {
	seen := &controlSeen{}
	h.srv.deps.Version = "abc1234"
	h.srv.deps.Control = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		*seen = controlSeen{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, body: string(b),
			authorized: control.Authorized(r)}
		_, _ = io.WriteString(w, `{"ok":true}`)
	})
	return seen
}

func TestHelloSaysWhoAndWhether(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do(http.MethodGet, "/v1/vesta/hello", "Bearer key-omp", "")
	var got map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || got["control"] != false || got["host"] != testHost().Name {
		t.Fatalf("without control: %d %s", rr.Code, rr.Body)
	}
	withControl(h)
	rr = h.do(http.MethodGet, "/v1/vesta/hello", "Bearer key-peer", "")
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || got["control"] != true || got["version"] != "abc1234" {
		t.Fatalf("with control: %d %s", rr.Code, rr.Body)
	}
	cards, _ := got["cards"].([]any)
	if len(cards) != len(testHost().Cards) || len(cards) == 0 || cards[0] != testHost().Cards[0] {
		t.Fatalf("hello cards = %v, want the Host's %v", got["cards"], testHost().Cards)
	}
}

func TestControlRoutesAreForPeersOnly(t *testing.T) {
	h := newHarness("http://unused")
	if rr := h.do(http.MethodGet, "/v1/vesta/control/status", "Bearer key-peer", ""); rr.Code != http.StatusNotFound ||
		rr.Header().Get(control.ReplyHeader) != "" {
		t.Fatalf("without a control handler: %d, header %q", rr.Code, rr.Header().Get(control.ReplyHeader))
	}
	seen := withControl(h)
	if rr := h.do(http.MethodGet, "/v1/vesta/control/status", "Bearer key-omp", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("an omp client: %d, want 403", rr.Code)
	}
	if rr := h.do(http.MethodGet, "/v1/vesta/control/status", "", ""); rr.Code != http.StatusUnauthorized {
		t.Fatalf("no key: %d, want 401", rr.Code)
	}
	rr := h.do(http.MethodPost, "/v1/vesta/control/hosts", "Bearer key-peer", "{}")
	if rr.Code != http.StatusNotFound || rr.Header().Get(control.ReplyHeader) != "" || seen.path != "" {
		t.Fatalf("a route outside the list (no header: the caller takes it for an older vesta): %d, header %q, reached %q", rr.Code, rr.Header().Get(control.ReplyHeader), seen.path)
	}

	// What the CLI runs on a peer (vesta --host) is still a peer route although no browser may call it.
	if rr := h.do(http.MethodPost, "/v1/vesta/control/install", "Bearer key-peer", `{"model":"m"}`); rr.Code != http.StatusOK ||
		seen.path != "/install" {
		t.Fatalf("POST /install: %d, reached %q", rr.Code, seen.path)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/vesta/control/up?x=1", strings.NewReader(`{"model":"inkling"}`))
	req.Header.Set("Authorization", "Bearer key-peer")
	rr = httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Header().Get(control.ReplyHeader) != "1" || rr.Body.String() != `{"ok":true}` {
		t.Fatalf("POST /up: %d %q %s", rr.Code, rr.Header().Get(control.ReplyHeader), rr.Body)
	}
	if *seen != (controlSeen{method: "POST", path: "/up", query: "x=1", body: `{"model":"inkling"}`, authorized: true}) {
		t.Fatalf("control saw %+v", *seen)
	}
}
