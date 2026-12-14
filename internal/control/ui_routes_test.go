package control

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/telemetry"
)

const (
	uiCard     = "rtx-5090-32gb"
	uiIDBasalt = uiCard + "/inkling-2-mini.basalt.256k"
	uiIDCoder  = uiCard + "/inkling-2-mini-3d-coder.llama.cpp.64k"
)

func uiTestCatalog() *cookbook.Catalog {
	return &cookbook.Catalog{
		Recipes: []cookbook.Recipe{
			{ID: uiIDBasalt, Card: uiCard, Engine: "basalt@abc123def456"},
			{ID: uiIDCoder, Card: uiCard, Engine: "llama.cpp@abc123def456"},
		},
		Launches: map[string]cookbook.Launch{
			"basalt":    {ID: "basalt", Engine: "basalt", Ctx: 262144, Vision: true},
			"llama.cpp": {ID: "llama.cpp", Engine: "llama.cpp", Ctx: 65536},
		},
		Aliases:  map[string]string{"inkling": uiIDBasalt, "coder-3d": uiIDCoder},
		Dialects: map[string]string{"basalt": "basalt", "llama.cpp": "llamacpp-inkling"},
	}
}

// uiOffers is what uiTestCatalog offers on uiCard.
func uiOffers(t *testing.T) []cookbook.Offer {
	t.Helper()
	offers, err := uiTestCatalog().Offers([]string{uiCard})
	if err != nil {
		t.Fatal(err)
	}
	return offers
}

// newUIDeps returns Deps with a real telemetry store, a catalog, and a host on one card.
func newUIDeps(t *testing.T) Deps {
	t.Helper()
	return newUIDepsWith(t, nopExec{})
}

// newUIDepsWith is newUIDeps over the given executor.
func newUIDepsWith(t *testing.T, ex executor.Executor) Deps {
	t.Helper()
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := config.Host{Name: "test", Cards: []string{uiCard}}
	cat := uiTestCatalog()
	live := cookbook.NewLive(cat)
	return Deps{Host: h, Catalog: live, Manager: deploy.New(h, live, ex, st), Store: st}
}

// eventExec feeds Watch from a channel the test controls.
type eventExec struct {
	nopExec
	events chan executor.Event
}

func (e eventExec) Events(context.Context) (<-chan executor.Event, error) {
	return e.events, nil
}

// waitFor polls cond until it holds or two seconds pass.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 2s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestModelViewsReportLiveRunAndVRAM(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	statuses := []deploy.Status{{
		Name:   "inkling-2-mini.basalt.256k",
		Recipe: uiIDBasalt,
		State:  deploy.Ready,
		Since:  since,
	}}
	sample := &telemetry.Sample{
		Deployment:     "inkling-2-mini.basalt.256k",
		DeploymentVRAM: 21 << 30,
	}
	got := modelViews(uiOffers(t), statuses, sample)
	if len(got) != 2 || got[0].Alias != "coder-3d" || got[1].Alias != "inkling" {
		t.Fatalf("models = %+v, want coder-3d then inkling", got)
	}
	if m := got[0]; m.State != "stopped" || m.VRAM != 0 || m.Ctx != 65536 || m.Vision {
		t.Fatalf("never-run alias = %+v", m)
	}
	m := got[1]
	if m.Name != "inkling-2-mini.basalt.256k" || m.Recipe != uiIDBasalt || m.Engine != "basalt" {
		t.Fatalf("inkling identity = %+v", m)
	}
	if m.Ctx != 262144 || !m.Vision || m.State != "ready" || !m.Since.Equal(since) || m.VRAM != 21<<30 {
		t.Fatalf("inkling = %+v, want ready, 21 GiB, 256k, vision", m)
	}
}

func TestModelViewVRAMNeedsLiveMatchingRun(t *testing.T) {
	const name = "inkling-2-mini.basalt.256k"
	run := func(st deploy.State) []deploy.Status {
		return []deploy.Status{{Name: name, Recipe: uiIDBasalt, State: st}}
	}
	mine := &telemetry.Sample{Deployment: name, DeploymentVRAM: 21 << 30}
	cases := []struct {
		name     string
		statuses []deploy.Status
		sample   *telemetry.Sample
		want     uint64
	}{
		{"starting run, its sample", run(deploy.Starting), mine, 21 << 30},
		{"ready run, its sample", run(deploy.Ready), mine, 21 << 30},
		{"ready run, another run's sample", run(deploy.Ready), &telemetry.Sample{Deployment: "coder", DeploymentVRAM: 9 << 30}, 0},
		{"stopped run, its sample", run(deploy.Stopped), mine, 0},
		{"ready run, no sample", run(deploy.Ready), nil, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := modelViews(uiOffers(t), c.statuses, c.sample)
			if v := got[1].VRAM; v != c.want {
				t.Fatalf("VRAM = %d, want %d", v, c.want)
			}
		})
	}
}

func TestStatusRouteEmptyStore(t *testing.T) {
	rr := do(Handler(newUIDeps(t)), http.MethodGet, "/status", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	var s StatusReply
	if err := json.Unmarshal(rr.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.Host != "test" || len(s.Models) != 2 || s.Models[0].State != "stopped" || !slices.Equal(s.Aliases, []string{"coder-3d", "inkling"}) {
		t.Fatalf("status = %+v", s)
	}
	if s.Held || s.Sample != nil {
		t.Fatalf("held = %v, sample = %v; want false and nil on an empty store", s.Held, s.Sample)
	}
	if !strings.Contains(rr.Body.String(), `"claims":[]`) {
		t.Fatalf("claims must encode as [], body %s", rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"gpu_lost":[]`) {
		t.Fatalf("gpu_lost must encode as [] with no Sampler, body %s", rr.Body.String())
	}
}

func TestStatusRouteReportsClaimsHeldAndSample(t *testing.T) {
	ex := eventExec{events: make(chan executor.Event)}
	d := newUIDepsWith(t, ex)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = d.Manager.Watch(ctx) }()
	ex.events <- executor.Event{Kind: executor.EvClaimStarted, Name: "gaming"}
	waitFor(t, func() bool { return len(d.Manager.Claims()) == 1 })
	if _, _, err := d.Manager.Free(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Store.AddSample(telemetry.Sample{
		At: time.Now(), Host: "test", Deployment: "inkling-2-mini.basalt.256k", DeploymentVRAM: 21 << 30,
	}); err != nil {
		t.Fatal(err)
	}
	rr := do(Handler(d), http.MethodGet, "/status", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	var s StatusReply
	if err := json.Unmarshal(rr.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if len(s.Claims) != 1 || s.Claims[0] != "gaming" {
		t.Fatalf("claims = %v, want [gaming]", s.Claims)
	}
	if !s.Held {
		t.Fatal("held = false after Free, want true")
	}
	if s.Sample == nil || s.Sample.DeploymentVRAM != 21<<30 {
		t.Fatalf("sample = %+v, want the stored sample", s.Sample)
	}
	for _, m := range s.Models {
		if m.VRAM != 0 {
			t.Fatalf("%s VRAM = %d with no live run, want 0", m.Alias, m.VRAM)
		}
	}
}

func TestSeriesRouteWindows(t *testing.T) {
	h := Handler(newUIDeps(t))
	for _, c := range []struct {
		window string
		step   string
	}{{"1h", "1"}, {"24h", "60"}, {"7d", "300"}} {
		rr := do(h, http.MethodGet, "/series?window="+c.window, "")
		if rr.Code != http.StatusOK {
			t.Fatalf("/series?window=%s = %d; body %s", c.window, rr.Code, rr.Body.String())
		}
		body := rr.Body.String()
		if !strings.Contains(body, `"window":"`+c.window+`"`) || !strings.Contains(body, `"step":`+c.step+`,`) {
			t.Fatalf("/series?window=%s body %s, want window %q and step %s", c.window, body, c.window, c.step)
		}
	}
}

func TestSeriesRouteRejectsBadWindow(t *testing.T) {
	h := Handler(newUIDeps(t))
	for _, q := range []string{"", "?window=2h"} {
		if rr := do(h, http.MethodGet, "/series"+q, ""); rr.Code != http.StatusBadRequest {
			t.Fatalf("/series%s = %d, want 400", q, rr.Code)
		}
	}
}

func TestEventsRouteAliasesRecipes(t *testing.T) {
	d := newUIDeps(t)
	if err := d.Store.AddEvent(telemetry.Event{
		At: time.Now(), Host: "test", Deployment: "inkling-2-mini.basalt.256k",
		Recipe: uiIDBasalt, Kind: telemetry.KindReady,
	}); err != nil {
		t.Fatal(err)
	}
	h := Handler(d)
	rr := do(h, http.MethodGet, "/events?window=1h", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d; body %s", rr.Code, rr.Body.String())
	}
	var evs []EventView
	if err := json.Unmarshal(rr.Body.Bytes(), &evs); err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Alias != "inkling" || evs[0].Kind != telemetry.KindReady || evs[0].ID == 0 {
		t.Fatalf("events = %+v", evs)
	}
	if rr := do(h, http.MethodGet, "/events?window=bogus", ""); rr.Code != http.StatusBadRequest {
		t.Fatalf("bad window = %d, want 400", rr.Code)
	}
}

func TestRequestsRouteBoundsAndEmptyList(t *testing.T) {
	d := newUIDeps(t)
	h := Handler(d)
	for _, q := range []string{"?limit=0", "?limit=201", "?before=-1", "?limit=x", "?window=2h", "?window=1h&limit=5",
		"?window=1h&before=3"} {
		if rr := do(h, http.MethodGet, "/requests"+q, ""); rr.Code != http.StatusBadRequest {
			t.Fatalf("/requests%s = %d, want 400", q, rr.Code)
		}
	}
	rr := do(h, http.MethodGet, "/requests?limit=5", "")
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != "[]" {
		t.Fatalf("empty /requests = %d %q, want 200 []", rr.Code, rr.Body.String())
	}
	if err := d.Store.AddRequest(telemetry.Request{
		At: time.Now(), Host: "test", Deployment: "inkling-2-mini.basalt.256k",
		Recipe: uiIDBasalt, Client: "deck", API: "chat", Status: 200, Outcome: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	rr = do(h, http.MethodGet, "/requests?limit=5", "")
	var rs []telemetry.StoredRequest
	if err := json.Unmarshal(rr.Body.Bytes(), &rs); err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].Client != "deck" {
		t.Fatalf("requests = %+v", rs)
	}
}

func TestRequestsRouteWindow(t *testing.T) {
	d := newUIDeps(t)
	h := Handler(d)
	for _, at := range []time.Time{time.Now().Add(-2 * time.Hour), time.Now().Add(-time.Minute)} {
		if err := d.Store.AddRequest(telemetry.Request{At: at, Host: "test", Deployment: "inkling-2-mini.basalt.256k",
			Recipe: uiIDBasalt, Client: "deck", API: "chat", Status: 200, Outcome: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string]int{"?window=1h": 1, "?window=24h": 2} {
		rr := do(h, http.MethodGet, "/requests"+q, "")
		var rs []telemetry.StoredRequest
		if err := json.Unmarshal(rr.Body.Bytes(), &rs); err != nil || rr.Code != http.StatusOK || len(rs) != want {
			t.Fatalf("/requests%s = %d, %d rows, want %d", q, rr.Code, len(rs), want)
		}
	}
}
