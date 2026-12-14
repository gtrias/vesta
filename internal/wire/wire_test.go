package wire

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/telemetry"
)

// adapters returns the required adapters over empty fixtures: a Host with one card, an empty Catalog, a Manager with
// no executor, a telemetry Store and client Keys, all under t.TempDir.
func adapters(t *testing.T) Adapters {
	t.Helper()
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	keys, err := clients.OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "test", Cards: []string{"card"}}
	live := cookbook.NewLive(&cookbook.Catalog{})
	return Adapters{
		Host:    h,
		Catalog: live,
		Manager: deploy.New(h, live, nil, st),
		Store:   st,
		Keys:    keys,
	}
}

func TestBuildRequiresAdapters(t *testing.T) {
	drops := map[string]func(a *Adapters){
		"Catalog": func(a *Adapters) { a.Catalog = nil },
		"Manager": func(a *Adapters) { a.Manager = nil },
		"Store":   func(a *Adapters) { a.Store = nil },
		"Keys":    func(a *Adapters) { a.Keys = nil },
	}
	for name, drop := range drops {
		t.Run(name, func(t *testing.T) {
			a := adapters(t)
			drop(&a)
			if _, err := Build(a); err == nil {
				t.Fatalf("Build accepted a missing %s", name)
			}
		})
	}
}

func TestBuildAssemblesTheGraph(t *testing.T) {
	h, err := Build(adapters(t))
	if err != nil {
		t.Fatal(err)
	}
	if h.Mux == nil || h.Models == nil || h.Control.Catalog == nil {
		t.Fatalf("Handlers = %+v", h)
	}
	// The mux carries the UI and the endpoint: the UI answers, and the endpoint asks for a key.
	srv := httptest.NewServer(h.Mux)
	defer srv.Close()
	if res, err := http.Get(srv.URL + "/ui/"); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/ = %v, %v; want 200", res.StatusCode, err)
	}
	if res, err := http.Get(srv.URL + "/v1/models"); err != nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /v1/models = %v, %v; want 401", res.StatusCode, err)
	}
}
