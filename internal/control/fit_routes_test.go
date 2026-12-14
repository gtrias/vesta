package control

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
)

func TestFitRouteUnknownModelIs404(t *testing.T) {
	mux := http.NewServeMux()
	fitRoutes(mux, Deps{Catalog: cookbook.NewLive(&cookbook.Catalog{})})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fit?model=no-such-model", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body %s", rec.Code, rec.Body.String())
	}
}

func TestWithUnusableTurnsTheVerdictToNoAndSaysWhy(t *testing.T) {
	a := fit.Answer{Fits: "yes", Source: "measured", Detail: "3 runs"}
	if got := withUnusable(a, ""); got != a {
		t.Fatalf("withUnusable with working cards = %+v, want it unchanged", got)
	}
	got := withUnusable(a, "NVML does not start: reboot, or reload the nvidia module")
	if got.Fits != "no" || got.Detail != "gpu-unusable: NVML does not start: reboot, or reload the nvidia module; 3 runs" {
		t.Fatalf("withUnusable = %+v", got)
	}
}
