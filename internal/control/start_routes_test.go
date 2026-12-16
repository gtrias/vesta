package control

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/telemetry"
)

// GET /start is the daemon's own Served on top of what Deps.Start reads: false until the Store holds a request, and
// its lists are arrays whatever Start leaves nil. A daemon without Start answers 503, and the web UI may call it.
func TestStartRoute(t *testing.T) {
	d := newDeps(t)
	if rec := do(Handler(d), http.MethodGet, "/start", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without Start: %d", rec.Code)
	}
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	d.Store, d.Host = st, config.Host{Name: "test"}
	d.Start = func(context.Context) (StartReply, error) { return StartReply{Alias: "inkling"}, nil }
	read := func() map[string]any {
		t.Helper()
		rec := do(Handler(d), http.MethodGet, "/start", "")
		var got map[string]any
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatalf("GET /start: %d %s", rec.Code, rec.Body)
		}
		return got
	}
	got := read()
	doctor := got["doctor"].(map[string]any)
	if got["served"] != false || got["alias"] != "inkling" || doctor["blocking"] == nil || doctor["to_fix"] == nil || got["tools"] == nil {
		t.Fatalf("a Host that served nothing: %v", got)
	}
	if err := st.AddRequest(telemetry.Request{At: time.Now(), Host: "test", Deployment: "m", Client: "c", Status: 200}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got["served"] != true {
		t.Fatalf("after a request: %v", got)
	}
	if !UIRoute(http.MethodGet, "/start") || !UIRoute(http.MethodPost, "/install") || !UIRoute(http.MethodGet, "/install") {
		t.Fatal("the web UI may not read /start or install")
	}
}

// An empty Models list names this Host's cards and the cards that do have recipes, nearest in memory first; a Host with
// a recipe says nothing.
func TestNoRecipes(t *testing.T) {
	cat := &cookbook.Catalog{
		Cards: map[string]cookbook.Card{
			"small-8gb": {VRAMGB: 8}, "mid-16gb": {VRAMGB: 16}, "mid2-24gb": {VRAMGB: 24}, "big-80gb": {VRAMGB: 80}, "mine-12gb": {VRAMGB: 12},
		},
		Recipes: []cookbook.Recipe{{Card: "small-8gb"}, {Card: "mid-16gb"}, {Card: "mid-16gb"}, {Card: "mid2-24gb"}, {Card: "big-80gb"}},
	}
	got := noRecipes(cat, []string{"mine-12gb"})
	if got == nil || !slices.Equal(got.Cards, []string{"mine-12gb"}) || !slices.Equal(got.Closest, []string{"mid-16gb", "small-8gb", "mid2-24gb"}) {
		t.Fatalf("a card with no recipe: %+v", got)
	}
	if got := noRecipes(cat, nil); got == nil || got.Cards == nil || !slices.Equal(got.Closest, []string{"small-8gb", "mid-16gb", "mid2-24gb"}) {
		t.Fatalf("a Host with no card: %+v", got)
	}
	if got := noRecipes(cat, []string{"mine-12gb", "big-80gb"}); got != nil {
		t.Fatalf("a card with recipes: %+v", got)
	}
}
