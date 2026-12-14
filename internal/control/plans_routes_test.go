package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/quota"
)

// plansDeps is newUIDeps with a Cookbook that declares one Plan, max, and this Host's readings from usage.
func plansDeps(t *testing.T, usage func(context.Context) ([]quota.Reading, error)) Deps {
	t.Helper()
	d := newUIDeps(t)
	cat := uiTestCatalog()
	cat.Plans = map[string]cookbook.Plan{"max": {Provider: "anthropic", Kind: cookbook.PlanSubscription,
		Models: []string{"claude-opus-5-5"}, Quota: &cookbook.Quota{Limit: "anthropic:7d", Days: 7}}}
	d.Catalog = cookbook.NewLive(cat)
	d.Usage = usage
	return d
}

func week(host string, used float64, age time.Duration) quota.Reading {
	now := time.Now()
	return quota.Reading{Host: host, Provider: "anthropic", Limit: "anthropic:7d", Used: used, Status: "ok",
		ResetsAt: now.Add(32 * time.Hour), RecordedAt: now.Add(-age)}
}

func TestPlansTakeTheFreshestReadingInTheFleet(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) {
		return []quota.Reading{week("test", 0.95, 5*time.Minute),
			{Host: "test", Provider: "zai", Limit: "zai:tokens", Used: 0.5}}, nil // no Plan reads zai
	})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != peerapi.ControlPrefix+"/plans" || r.URL.Query().Get("fleet") != "" {
			http.NotFound(w, r)
			return
		}
		httpjson.Write(w, http.StatusOK, PlansReply{Readings: []quota.Reading{week("vicuna", 0.58, time.Minute)}})
	}))
	defer peer.Close()
	fl, err := fleet.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []fleet.Peer{
		{Name: "vicuna", URL: peer.URL, Cards: []string{"rtx-3090-24gb"}},
		{Name: "guanaco", URL: "http://127.0.0.1:1", Cards: []string{"rtx-4060-laptop-8gb"}},
	} {
		if err := fl.Put(p); err != nil {
			t.Fatal(err)
		}
		if err := fl.SetToken(p.Name, "tok"); err != nil {
			t.Fatal(err)
		}
	}
	d.Fleet = fl

	rec := send(t, Handler(d), http.MethodGet, "/plans?fleet=1", "")
	var got PlansReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(got.Plans) != 1 || got.Plans[0].Effect != quota.EffectFirst || got.Plans[0].Quota.Reading.Host != "vicuna" {
		t.Fatalf("plans = %+v, want max behind Pace from vicuna's reading", got.Plans)
	}
	if len(got.Readings) != 2 || len(got.Unreachable) != 1 || got.Unreachable[0].Name != "guanaco" || got.Unreachable[0].Reason != "refused" {
		t.Fatalf("readings %+v unreachable %v", got.Readings, got.Unreachable)
	}

	var m MetricsReply
	rec = send(t, Handler(d), http.MethodGet, "/metrics", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil || len(m.Plans) != 1 || m.Plans[0].Effect != quota.EffectFirst {
		t.Fatalf("metrics plans = %+v (%v)", m.Plans, err)
	}
}

func TestFleetReadsDoNotAskAPeerThatIsDown(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) { return nil, nil })
	var hits atomic.Int32
	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "boom", http.StatusServiceUnavailable)
	}))
	defer sick.Close()
	fl, err := fleet.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := fl.Put(fleet.Peer{Name: "guanaco", URL: sick.URL, Cards: []string{"rtx-4060-laptop-8gb"}}); err != nil {
		t.Fatal(err)
	}
	if err := fl.SetToken("guanaco", "tok"); err != nil {
		t.Fatal(err)
	}
	d.Fleet, d.Peers = fl, peerapi.New()

	// plans, roles' Plan states and pools share the memory: a peer marked down is skipped by all of them.
	d.Peers.MarkDown("guanaco")
	for _, path := range []string{"/plans?fleet=1", "/plans?fleet=1", "/pools?fleet=1", "/roles"} {
		rec := send(t, Handler(d), http.MethodGet, path, "")
		if rec.Code != http.StatusOK && path != "/roles" {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("the peer marked down was asked %d times, want none", hits.Load())
	}
}

func TestPlansReportAnUnreadableHost(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) { return nil, errors.New("omp usage: no such table") })
	rec := send(t, Handler(d), http.MethodGet, "/plans", "")
	var got PlansReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(got.Errors) != 1 || got.Errors[0] != "test: omp usage: no such table" ||
		len(got.Plans) != 1 || got.Plans[0].Effect != quota.EffectNone {
		t.Fatalf("errors %v plans %+v", got.Errors, got.Plans)
	}
}

// A Cookbook's pace.json moves the verdict of a Plan 23 points behind Pace.
func TestPlansFollowThePaceOfTheCookbook(t *testing.T) {
	usage := func(context.Context) ([]quota.Reading, error) {
		return []quota.Reading{week("test", 0.58, time.Minute)}, nil
	}
	effect := func(d Deps) string {
		rec := send(t, Handler(d), http.MethodGet, "/plans", "")
		var got PlansReply
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Plans) != 1 {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return got.Plans[0].Effect
	}
	d := plansDeps(t, usage)
	if got := effect(d); got != quota.EffectFirst {
		t.Fatalf("default margin: %s, want first", got)
	}
	cat := *d.Catalog.Current()
	margin := 30.0
	cat.Pace = cookbook.Pace{Margin: &margin}
	d.Catalog = cookbook.NewLive(&cat)
	if got := effect(d); got != quota.EffectNone {
		t.Fatalf("pace.json margin 30: %s, want none", got)
	}
}

// A Fleet report says why each peer did not answer, so a peer on an older vesta is told from a Host that is down.
func TestFleetReportsNameWhyAPeerDidNotAnswer(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) { return nil, nil })
	old := httptest.NewServer(http.NotFoundHandler()) // a vesta without the control routes answers 404
	defer old.Close()
	fl, err := fleet.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []fleet.Peer{
		{Name: "dev-old", URL: old.URL, Cards: []string{"rtx-3090-24gb"}},
		{Name: "guanaco", URL: "http://127.0.0.1:1", Cards: []string{"rtx-4060-laptop-8gb"}},
	} {
		if err := fl.Put(p); err != nil {
			t.Fatal(err)
		}
		if err := fl.SetToken(p.Name, "tok"); err != nil {
			t.Fatal(err)
		}
	}
	d.Fleet = fl

	for path, decode := range map[string]func([]byte) ([]Unreached, error){
		"/plans?fleet=1": func(b []byte) ([]Unreached, error) {
			var r PlansReply
			err := json.Unmarshal(b, &r)
			return r.Unreachable, err
		},
		"/pools?fleet=1": func(b []byte) ([]Unreached, error) {
			var r PoolsReply
			err := json.Unmarshal(b, &r)
			return r.Unreachable, err
		},
		"/roles": func(b []byte) ([]Unreached, error) {
			var r RolesReply
			err := json.Unmarshal(b, &r)
			return r.Unreachable, err
		},
	} {
		rec := send(t, Handler(d), http.MethodGet, path, "")
		got, err := decode(rec.Body.Bytes())
		if err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s (%v)", path, rec.Code, rec.Body, err)
		}
		if line := JoinUnreached(got); line != "dev-old (older vesta), guanaco (refused)" {
			t.Errorf("%s: unreachable = %q", path, line)
		}
	}
}

// GET /roles carries the warnings the Host's cross-check gives, as a list even when there are none.
func TestRolesCarryTheWarnings(t *testing.T) {
	read := func(d Deps) RolesReply {
		rec := send(t, Handler(d), http.MethodGet, "/roles", "")
		var got RolesReply
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		return got
	}
	d := plansDeps(t, nil)
	if got := read(d); got.Warnings == nil || len(got.Warnings) != 0 {
		t.Fatalf("no cross-check: warnings = %#v, want an empty list", got.Warnings)
	}
	var seen *cookbook.Catalog
	d.Warnings = func(_ context.Context, cat *cookbook.Catalog, _ map[string]map[string]string) []string {
		seen = cat
		return []string{"plan \"max\": model anthropic/x is not in omp's model cache"}
	}
	got := read(d)
	if len(got.Warnings) != 1 || seen != d.Catalog.Current() {
		t.Fatalf("warnings %q, catalog checked %v", got.Warnings, seen)
	}
}
