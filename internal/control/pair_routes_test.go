package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/pairing"
)

// pairMux serves only the pairing route, with the given listen addresses and an empty client store. issued counts the
// codes the route has created: Codes reads its clock once per Create and nowhere before a Consume.
func pairMux(t *testing.T, listen ...string) (mux *http.ServeMux, d Deps, issued func() int) {
	t.Helper()
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var creates int
	d = Deps{
		Host:    config.Host{Name: "alpaca", Listen: listen},
		Keys:    keys,
		Pairing: pairing.New(func() time.Time { creates++; return time.Now() }),
	}
	mux = http.NewServeMux()
	pairRoutes(mux, d)
	return mux, d, func() int { return creates }
}

func postPair(t *testing.T, mux http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/ui/pair", strings.NewReader(body))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// codeOf returns the code in a pairing URL's fragment.
func codeOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	code, ok := strings.CutPrefix(u.Fragment, "code=")
	if !ok {
		t.Fatalf("fragment %q has no code=", u.Fragment)
	}
	return code
}

func TestPairRouteReturnsURLsNonLoopbackFirst(t *testing.T) {
	mux, d, _ := pairMux(t, "127.0.0.1:7700", "100.64.0.1:7700", ":7701")
	rec := postPair(t, mux, `{"name":"deck"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var reply PairReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Name != "deck" || len(reply.URLs) != 2 {
		t.Fatalf("reply = %+v; want name deck and two URLs", reply)
	}
	code := codeOf(t, reply.URLs[0])
	want := []string{
		"http://100.64.0.1:7700/ui/pair#code=" + code,
		"http://127.0.0.1:7700/ui/pair#code=" + code,
	}
	for i := range want {
		if reply.URLs[i] != want[i] {
			t.Fatalf("URLs[%d] = %q, want %q", i, reply.URLs[i], want[i])
		}
	}
	if name, ok := d.Pairing.Consume(code); !ok || name != "deck" {
		t.Fatalf("issued code consumes to %q, %v; want deck, true", name, ok)
	}
	if left := time.Until(reply.Expires); left <= 0 || left > pairing.TTL {
		t.Fatalf("expires %v is not within the TTL", reply.Expires)
	}
}

func TestPairRouteWithOnlyWildcardsIs500AndIssuesNoCode(t *testing.T) {
	mux, _, issued := pairMux(t, "0.0.0.0:7700", "[::]:7700")
	rec := postPair(t, mux, `{"name":"deck"}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "no listen address") {
		t.Fatalf("body %q lacks the reason", rec.Body)
	}
	if n := issued(); n != 0 {
		t.Fatalf("%d codes issued, want 0", n)
	}
}

func TestPairRouteRejectsBadNameAndBody(t *testing.T) {
	mux, _, _ := pairMux(t, "127.0.0.1:7700")
	if rec := postPair(t, mux, `{"name":"Deck!"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad name: status %d, want 400", rec.Code)
	}
	if rec := postPair(t, mux, `not json`); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad body: status %d, want 400", rec.Code)
	}
}

func TestPairRouteRejectsNameOwnedByOtherHarness(t *testing.T) {
	mux, d, issued := pairMux(t, "127.0.0.1:7700")
	if _, err := d.Keys.Add("deck", "omp"); err != nil {
		t.Fatal(err)
	}
	if rec := postPair(t, mux, `{"name":"deck"}`); rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409; body %q", rec.Code, rec.Body)
	}
	if n := issued(); n != 0 {
		t.Fatalf("%d codes issued for a refused name, want 0", n)
	}
	if _, err := d.Keys.Add("phone", "web"); err != nil {
		t.Fatal(err)
	}
	if rec := postPair(t, mux, `{"name":"phone"}`); rec.Code != http.StatusOK {
		t.Fatalf("web client re-pair: status %d, want 200", rec.Code)
	}
}

// A Host that listens on loopback only says so; one with a tailnet or LAN address does not.
func TestPairRouteSaysWhenLoopbackOnly(t *testing.T) {
	for _, c := range []struct {
		listen   []string
		loopback bool
	}{
		{[]string{"127.0.0.1:7700"}, true},
		{[]string{"127.0.0.1:7700", "0.0.0.0:7701"}, true},
		{[]string{"127.0.0.1:7700", "100.64.0.1:7700"}, false},
	} {
		mux, _, _ := pairMux(t, c.listen...)
		rec := postPair(t, mux, `{"name":"deck"}`)
		var reply PairReply
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%v: %d %s", c.listen, rec.Code, rec.Body)
		}
		if reply.LoopbackOnly != c.loopback {
			t.Errorf("%v: loopback_only = %v, want %v", c.listen, reply.LoopbackOnly, c.loopback)
		}
	}
}
