package endpoint

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
)

func TestWriteResolveErrorStatuses(t *testing.T) {
	s := &Server{}
	s.deps.Host.Name = "alpaca"
	peer := clients.Client{Harness: "peer", Name: "peer-vicuna"}
	cases := []struct {
		name   string
		err    error
		client clients.Client
		status int
		body   string
	}{
		{"ambiguous", fmt.Errorf("x: %w", cookbook.ErrAmbiguous), clients.Client{}, http.StatusBadRequest, "ambiguous"},
		{"no vision", errNoVision, clients.Client{}, http.StatusBadRequest, ""},
		{"unknown", cookbook.ErrNoRecipe, clients.Client{}, http.StatusNotFound, `unknown model \"m\"`},
		{"unknown for a peer", cookbook.ErrNoRecipe, peer, http.StatusNotFound, "not served by alpaca (its Cookbook may be behind vicuna's)"},
		{"gpu lost", fmt.Errorf("x: %w", deploy.ErrGPULost), clients.Client{}, http.StatusServiceUnavailable, "x"},
		{"gpu unusable", fmt.Errorf("x: %w", deploy.ErrGPUUnusable), clients.Client{}, http.StatusServiceUnavailable, "x"},
		{"other", errors.New("boom"), clients.Client{}, http.StatusInternalServerError, "boom"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			s.writeResolveError(rr, httptest.NewRequest("POST", "/v1/chat/completions", nil), c.err, c.client, "m")
			if rr.Code != c.status {
				t.Fatalf("status = %d, want %d (%s)", rr.Code, c.status, rr.Body)
			}
			if !strings.Contains(rr.Body.String(), c.body) {
				t.Fatalf("body %q lacks %q", rr.Body, c.body)
			}
		})
	}
}
