package endpoint

import (
	"net/http"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
)

// A Registry recipe an alias points at answers through the endpoint with no dialects.json at all: its launch has
// no entry and no built-in default (llama.cpp serves many chat templates), so the request reaches the engine as the
// client sent it, apart from the model name.
func TestRegistryRecipeAnswersWithNoDialectsFile(t *testing.T) {
	const id = "x86-64-avx2-cpu/lfm3-1.7b.llama.cpp.32k"
	cat := &cookbook.Catalog{
		Recipes:  []cookbook.Recipe{{ID: id, Model: "lfm3-1.7b", Card: "x86-64-avx2-cpu", Engine: "llama.cpp-lfm3@abc", Source: "registry"}},
		Launches: map[string]cookbook.Launch{"llama.cpp-lfm3": {ID: "llama.cpp-lfm3", Engine: "llama.cpp"}},
		Aliases:  map[string]string{"lfm3-1.7b": id},
	}
	if errs := cat.Check(); len(errs) != 0 {
		t.Fatalf("check: %v", errs)
	}
	var got map[string]any
	ts := upstreamEngine(t, oaiReply, &got)
	mgr := &fakeManager{status: deploy.Status{Name: "lfm3", Recipe: id, State: deploy.Ready, URL: ts.URL, Served: "lfm3-1.7b"}}
	srv := New(Deps{
		Host:     config.Host{Name: "cpu-a", Cards: []string{"x86-64-avx2-cpu"}},
		Catalog:  cookbook.NewLive(cat),
		Manager:  mgr,
		Keys:     fakeKeys{"key-omp": {Name: "omp"}},
		Store:    &fakeRecorder{},
		Stopping: make(chan struct{}),
	})
	h := &harness{srv: srv, mgr: mgr}

	for _, effort := range []string{"", `"reasoning_effort":"high",`} {
		got = nil
		rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"lfm3-1.7b",`+effort+`"messages":[]}`)
		if rr.Code != http.StatusOK {
			t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
		}
		if got["model"] != "lfm3-1.7b" {
			t.Fatalf("engine saw model %v", got["model"])
		}
		if effort != "" && got["reasoning_effort"] != "high" {
			t.Fatalf("reasoning_effort = %v, want it passed as sent", got["reasoning_effort"])
		}
	}
}
