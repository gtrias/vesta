package control

import (
	"net/http"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/prove"
)

func TestProveRoute(t *testing.T) {
	if rr := do(Handler(newDeps(t)), "POST", "/prove", `{"model":"m"}`); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("no Prover: %d %s", rr.Code, rr.Body)
	}
	d := newDeps(t)
	// A model the Catalog does not know is refused before the Prover touches the lab, the card or the Cookbook.
	d.Prover = &prove.Prover{Host: config.Host{Cards: []string{"rtx-5090-32gb"}},
		Catalog: func() *cookbook.Catalog { return &cookbook.Catalog{} }}
	mux := Handler(d)
	if rr := do(mux, "POST", "/prove", `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("no model: %d %s", rr.Code, rr.Body)
	}
	if rr := do(mux, "POST", "/prove", `{"model":"nope"}`); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown model: %d %s", rr.Code, rr.Body)
	}
}
