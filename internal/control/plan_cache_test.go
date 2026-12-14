package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/quota"
)

// cachePeer is a peer whose GET /plans answers reading, or blocks until release is closed when hang is set.
type cachePeer struct {
	reading atomic.Pointer[quota.Reading]
	hang    atomic.Bool
	release chan struct{}
}

func newCachePeer(t *testing.T, d *Deps, r quota.Reading) *cachePeer {
	t.Helper()
	p := &cachePeer{release: make(chan struct{})}
	p.reading.Store(&r)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if p.hang.Load() {
			select {
			case <-p.release:
			case <-req.Context().Done():
			}
			return
		}
		httpjson.Write(w, http.StatusOK, PlansReply{Readings: []quota.Reading{*p.reading.Load()}})
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(p.release) }) // runs before srv.Close
	fl, err := fleet.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := fl.Put(fleet.Peer{Name: "vicuna", URL: srv.URL, Cards: []string{"rtx-3090-24gb"}}); err != nil {
		t.Fatal(err)
	}
	if err := fl.SetToken("vicuna", "tok"); err != nil {
		t.Fatal(err)
	}
	d.Fleet, d.Peers = fl, peerapi.New()
	return p
}

// firstHost is the Host whose reading max's state came from.
func firstHost(t *testing.T, ps []quota.PlanState) string {
	t.Helper()
	if len(ps) != 1 || ps[0].Quota == nil || ps[0].Quota.Reading == nil {
		t.Fatalf("plans = %+v, want max with a reading", ps)
	}
	return ps[0].Quota.Reading.Host
}

func waitCache(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// choose must answer within the Harness extension's 300 ms while a peer hangs, and use the peer's last reading, with
// its RecordedAt, so Pace's staleness still applies to it.
func TestPlanCacheAnswersWithoutWaitingOnAHangingPeer(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) {
		return []quota.Reading{week("test", 0.95, 5*time.Minute)}, nil
	})
	peer := newCachePeer(t, &d, week("vicuna", 0.58, time.Minute))
	c := newPlanCache(d, 20*time.Millisecond)

	waitCache(t, "the first refresh", func() bool { return firstHost(t, c.States(context.Background())) == "vicuna" })

	peer.hang.Store(true)
	time.Sleep(30 * time.Millisecond) // the cache is old enough to refresh, and that refresh hangs
	for range 3 {
		start := time.Now()
		ps := c.States(context.Background())
		if took := time.Since(start); took > 300*time.Millisecond {
			t.Fatalf("States took %s with a hanging peer, want under 300 ms", took)
		}
		if got := firstHost(t, ps); got != "vicuna" {
			t.Fatalf("plan read from %s, want the cached reading of vicuna", got)
		}
		if got := ps[0].Quota.Reading.RecordedAt; time.Since(got) < 50*time.Second {
			t.Fatalf("cached reading RecordedAt = %s, want the peer's own (a minute old)", got)
		}
	}
}

// A peer reading that changed reaches States after the next refresh, and a reading Pace calls stale is not trusted.
func TestPlanCacheTakesAFreshPeerReadingAfterRefresh(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) { return nil, nil })
	peer := newCachePeer(t, &d, week("vicuna", 0.95, time.Minute))
	c := newPlanCache(d, 20*time.Millisecond)
	used := func() float64 {
		ps := c.States(context.Background())
		if len(ps) != 1 || ps[0].Quota == nil || ps[0].Quota.Reading == nil {
			return -1
		}
		return ps[0].Quota.Reading.Used
	}
	waitCache(t, "the first reading", func() bool { return used() == 0.95 })

	r := week("vicuna", 0.30, time.Second)
	peer.reading.Store(&r)
	waitCache(t, "the refreshed reading", func() bool { return used() == 0.30 })
}

// Without Fleet there is nothing to refresh: States is this Host's readings alone.
func TestPlanCacheWithoutAFleetReadsThisHost(t *testing.T) {
	d := plansDeps(t, func(context.Context) ([]quota.Reading, error) {
		return []quota.Reading{week("test", 0.58, time.Minute)}, nil
	})
	c := NewPlanCache(d)
	if got := firstHost(t, c.States(context.Background())); got != "test" {
		t.Fatalf("plan read from %s, want test", got)
	}
}
