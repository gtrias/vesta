package control

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/quota"
)

// peerPlansTimeout bounds one peer's GET /plans, as a Pool's question to a peer's /ps is bounded.
const peerPlansTimeout = time.Second

// PlansReply is the GET /plans body: every Plan of the Cookbook and its state, the readings it was computed from,
// the Hosts whose readings could not be read and the peers that did not answer.
type PlansReply struct {
	Plans       []quota.PlanState `json:"plans"`
	Readings    []quota.Reading   `json:"readings"`    // every Host's readings of a Plan's window
	Errors      []string          `json:"errors"`      // "host: why" for each Host whose readings could not be read
	Unreachable []Unreached       `json:"unreachable"` // peers that did not answer, and why
}

// plansRoutes registers GET /plans, the report behind vesta plans: each Plan's state from this Host's readings, or with
// ?fleet=1 from the freshest reading of each window across the Fleet, asking each peer's GET /plans.
func plansRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /plans", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Write(w, http.StatusOK, plans(r.Context(), d, r.URL.Query().Get("fleet") == "1"))
	})
}

// plans reads this Host's readings and, with fleet, every peer's, and computes each Plan's state from the freshest. A
// Host whose readings cannot be read is reported, not fatal: omp's schema is its own and may change.
func plans(ctx context.Context, d Deps, fleetWide bool) PlansReply {
	reply, declared := localPlans(ctx, d)
	if fleetWide && d.Fleet != nil {
		peers := d.Fleet.Peers()
		replies := make([]*PlansReply, len(peers))
		failures := make([]error, len(peers))
		var wg sync.WaitGroup
		for i, p := range peers {
			wg.Go(func() {
				if pr, err := peerPlans(ctx, d, p); err == nil {
					replies[i] = &pr
				} else {
					failures[i] = err
				}
			})
		}
		wg.Wait()
		for i, p := range peers {
			if replies[i] == nil {
				reply.Unreachable = append(reply.Unreachable, unreached(p.Name, failures[i]))
				continue
			}
			reply.Readings = append(reply.Readings, ofPlans(replies[i].Readings, declared)...)
			reply.Errors = append(reply.Errors, replies[i].Errors...)
		}
	}
	reply.Plans = planStates(d, declared, reply.Readings)
	return reply
}

// localPlans is a PlansReply holding only this Host's readings, and the Plans the Cookbook declares.
func localPlans(ctx context.Context, d Deps) (PlansReply, map[string]cookbook.Plan) {
	reply := PlansReply{Plans: []quota.PlanState{}, Readings: []quota.Reading{}, Errors: []string{}, Unreachable: []Unreached{}}
	var declared map[string]cookbook.Plan
	if cat := d.Catalog.Current(); cat != nil {
		declared = cat.Plans
	}
	if d.Usage != nil {
		rs, err := d.Usage(ctx)
		if err != nil {
			reply.Errors = append(reply.Errors, d.Host.Name+": "+err.Error())
		}
		reply.Readings = append(reply.Readings, ofPlans(rs, declared)...)
	}
	return reply, declared
}

// planStates is each declared Plan's state from readings, at the Cookbook's Pace.
func planStates(d Deps, declared map[string]cookbook.Plan, readings []quota.Reading) []quota.PlanState {
	settings := quota.Default()
	if cat := d.Catalog.Current(); cat != nil {
		settings = quota.SettingsOf(cat.Pace)
	}
	return quota.States(settings, declared, readings, time.Now())
}

// ofPlans keeps the readings of a window some Plan declares.
func ofPlans(rs []quota.Reading, plans map[string]cookbook.Plan) []quota.Reading {
	var out []quota.Reading
	for _, r := range rs {
		for _, p := range plans {
			if p.Provider == r.Provider &&
				(p.Quota != nil && p.Quota.Limit == r.Limit || p.Ceiling != nil && p.Ceiling.Limit == r.Limit) {
				out = append(out, r)
				break
			}
		}
	}
	return out
}

// peerPlans reads peer p's own plans through its control routes, skipping a peer that did not answer lately.
func peerPlans(ctx context.Context, d Deps, p fleet.Peer) (PlansReply, error) {
	var pr PlansReply
	err := d.Peers.GetUnlessDown(ctx, p, d.Fleet.Token, peerapi.ControlPrefix+"/plans", peerPlansTimeout, &pr)
	return pr, err
}
