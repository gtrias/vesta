package control

import (
	"context"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/quota"
)

// planCacheMaxAge is how old the peers' last readings may get before a read starts refreshing them. A Plan's quota
// moves over minutes, and Pace judges a reading by its own RecordedAt, so a few seconds of delay change no verdict.
const planCacheMaxAge = 15 * time.Second

// PlanCache answers every Plan's state for /v1/vesta/choose without waiting on a peer: this Host's readings, read
// now, plus the last readings each peer answered, kept with their RecordedAt so Pace's staleness rules judge them.
// A read older than planCacheMaxAge starts one refresh in the background; a peer that is down or hangs keeps its
// last readings, which age out by Pace's own StaleAfter. GET /plans?fleet=1 and /roles do not use it: they wait for
// the peers, with their timeout, and say which did not answer.
type PlanCache struct {
	d      Deps
	maxAge time.Duration

	mu      sync.Mutex
	peers   map[string][]quota.Reading // peer name -> readings of its last answer
	at      time.Time                  // when the last refresh started
	running bool
}

// NewPlanCache is a PlanCache over d's Fleet, with the Fleet's readings already being fetched.
func NewPlanCache(d Deps) *PlanCache { return newPlanCache(d, planCacheMaxAge) }

func newPlanCache(d Deps, maxAge time.Duration) *PlanCache {
	c := &PlanCache{d: d, maxAge: maxAge, peers: map[string][]quota.Reading{}}
	c.kick()
	return c
}

// States is every Plan's state from this Host's readings and the peers' last readings. It never waits on a peer.
func (c *PlanCache) States(ctx context.Context) []quota.PlanState {
	reply, declared := localPlans(ctx, c.d)
	if c.d.Fleet != nil {
		c.mu.Lock()
		for _, p := range c.d.Fleet.Peers() {
			reply.Readings = append(reply.Readings, ofPlans(c.peers[p.Name], declared)...)
		}
		c.mu.Unlock()
		c.kick()
	}
	return planStates(c.d, declared, reply.Readings)
}

// kick starts a refresh unless one is running or the last started lately.
func (c *PlanCache) kick() {
	if c.d.Fleet == nil {
		return
	}
	c.mu.Lock()
	if c.running || time.Since(c.at) < c.maxAge {
		c.mu.Unlock()
		return
	}
	c.running, c.at = true, time.Now()
	c.mu.Unlock()
	go c.refresh()
}

// refresh asks every peer for its plans, bounded by peerPlansTimeout, and keeps the answers. A peer that fails keeps
// its previous readings; a peer that left the Fleet loses them.
func (c *PlanCache) refresh() {
	defer func() {
		c.mu.Lock()
		c.running = false
		c.mu.Unlock()
	}()
	peers := c.d.Fleet.Peers()
	got := make([]*PlansReply, len(peers))
	var wg sync.WaitGroup
	for i, p := range peers {
		wg.Go(func() {
			if pr, err := peerPlans(context.Background(), c.d, p); err == nil {
				got[i] = &pr
			}
		})
	}
	wg.Wait()
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := make(map[string][]quota.Reading, len(peers))
	for i, p := range peers {
		kept[p.Name] = c.peers[p.Name]
		if got[i] != nil {
			kept[p.Name] = got[i].Readings
		}
	}
	c.peers = kept
}
