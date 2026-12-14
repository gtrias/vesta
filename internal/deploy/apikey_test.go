package deploy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
)

// keyedEngine serves GET /v1/models only to a request that carries key as a Bearer token, like an engine started with
// an API key.
func keyedEngine(t *testing.T, key string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "served"}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The readiness probe sends the Deployment's key, so an engine that requires one becomes Ready, and the key stays out
// of the status JSON the control API serves.
func TestProbeSendsTheEnginesKey(t *testing.T) {
	const key = "engine-key-for-the-probe"
	eng := keyedEngine(t, key)
	m, _ := newTestManager(t, newFakeExec(), eng.URL)
	m.render = func(_ config.Host, _ *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
		return executor.Spec{Name: r.Short(), Argv: []string{"engine"}, APIKey: key}, eng.URL, nil
	}

	st, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if err != nil {
		t.Fatal(err)
	}
	if st.Key != key {
		t.Fatalf("Status.Key = %q, want the key the endpoint must send", st.Key)
	}
	raw, err := json.Marshal(st)
	if err != nil || strings.Contains(string(raw), key) {
		t.Fatalf("status JSON %s (err %v) holds the key", raw, err)
	}
}

// Without a key the probe sends no Authorization header, and an engine that wants one never becomes Ready.
func TestProbeWithoutKeyIsRefusedByAKeyedEngine(t *testing.T) {
	eng := keyedEngine(t, "0123456789abcdef")
	m, _ := newTestManager(t, newFakeExec(), eng.URL)
	setReadiness(m, 5*time.Millisecond, 50*time.Millisecond)

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want the readiness timeout of an engine that answers 401")
	}
}
