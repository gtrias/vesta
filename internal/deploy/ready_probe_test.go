package deploy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/executor"
)

// mlxLike is an engine that behaves as mlx_lm.server does while it loads: it listens at once, answers GET /health 200
// and GET /v1/models with the Hugging Face cache's first model, and queues a completion until its model is loaded.
type mlxLike struct {
	*httptest.Server
	loaded     atomic.Bool
	health     atomic.Int32 // the status /health answers
	completion atomic.Int32 // completions answered
	asked      atomic.Value // the last completion's body
}

func newMLXLike(t *testing.T) *mlxLike {
	t.Helper()
	e := &mlxLike{}
	e.health.Store(http.StatusOK)
	e.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(int(e.health.Load()))
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]any{{"id": "someone/a-cached-model"}}})
		case "/v1/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			e.asked.Store(body)
			for !e.loaded.Load() {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(5 * time.Millisecond):
				}
			}
			e.completion.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"text": "x"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(e.Close)
	return e
}

func withReady(m *Manager, url string, ready *executor.Ready) {
	m.render = func(_ config.Host, _ *cookbook.Catalog, r cookbook.Recipe) (executor.Spec, string, error) {
		return executor.Spec{Name: r.Short(), Argv: []string{"engine"}, Ready: ready}, url, nil
	}
}

// An engine with a ready probe is Ready once its model is loaded, not once it listens, and serves the model name the
// probe names, not the first one GET /v1/models lists.
func TestReadyProbeWaitsForTheModelAndNamesIt(t *testing.T) {
	eng := newMLXLike(t)
	m, _ := newTestManager(t, newFakeExec(), eng.URL)
	withReady(m, eng.URL, &executor.Ready{Health: "/health", Model: "default_model", Warm: true})

	done := make(chan Status, 1)
	go func() {
		st, err := m.Ensure(context.Background(), "coder-3d", "cli")
		if err != nil {
			t.Error(err)
		}
		done <- st
	}()
	waitFor(t, "the warm completion", func() bool { return eng.asked.Load() != nil })
	time.Sleep(100 * time.Millisecond)
	select {
	case st := <-done:
		t.Fatalf("Ready before the model loaded: %+v", st)
	default:
	}
	if got := listed(m, coderName); got.State != Starting {
		t.Fatalf("state %s while the model loads", got.State)
	}

	eng.loaded.Store(true)
	st := <-done
	if st.State != Ready || st.Served != "default_model" {
		t.Fatalf("status %+v: want Ready serving default_model", st)
	}
	if body := eng.asked.Load().(map[string]any); body["model"] != "default_model" || body["max_tokens"] != float64(1) {
		t.Errorf("the warm completion is %v", body)
	}
	if n := eng.completion.Load(); n != 1 {
		t.Errorf("%d completions answered; the probe sends one and waits for it", n)
	}
}

// An engine whose health says it failed (mlx_lm.server keeps running after its model fails to load, and answers 503
// there) never becomes Ready, however /v1/models answers.
func TestReadyProbeRefusesAnEngineThatIsNotHealthy(t *testing.T) {
	eng := newMLXLike(t)
	eng.health.Store(http.StatusServiceUnavailable)
	eng.loaded.Store(true)
	m, _ := newTestManager(t, newFakeExec(), eng.URL)
	setReadiness(m, 5*time.Millisecond, 100*time.Millisecond)
	withReady(m, eng.URL, &executor.Ready{Health: "/health", Model: "default_model", Warm: true})

	if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err == nil {
		t.Fatal("Ensure err = nil, want the readiness timeout")
	}
	if n := eng.completion.Load(); n != 0 {
		t.Errorf("%d completions sent to an engine that is not healthy", n)
	}
}

// Without Warm the health path alone says ready.
func TestReadyProbeWithoutWarmIsTheHealthPath(t *testing.T) {
	eng := newMLXLike(t)
	m, _ := newTestManager(t, newFakeExec(), eng.URL)
	withReady(m, eng.URL, &executor.Ready{Health: "/health", Model: "the-model"})
	st, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if err != nil || st.Served != "the-model" || eng.asked.Load() != nil {
		t.Fatalf("status %+v err %v, completion asked: %v", st, err, eng.asked.Load())
	}
}
