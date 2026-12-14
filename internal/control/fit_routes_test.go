package control

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gtrias/vesta/internal/cookbook"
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
