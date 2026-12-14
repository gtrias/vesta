package fleet

import (
	"errors"
	"fmt"

	"github.com/vestahq/vesta/internal/cookbook"
)

// Target is the Host that serves a model, and what a Pool member resolves to. Peer is nil when this Host serves it. Offer is the model as the serving
// Host's cards resolve it, wherever it runs: its launch says what the model takes (vision, context). A forwarding
// Host sends the request as it is; the peer applies the Dialect and records the telemetry with its own Cookbook.
type Target struct {
	Offer cookbook.Offer
	Peer  *Peer
}

// Route resolves model on this Host's cards, then on each peer's cards in order, and returns the first match (spec
// decision 7). It is the Fleet's one rule for which Host serves a model: Pool members, a Harness's model list and
// the endpoint all go through it. An ambiguous name is returned as cookbook.ErrAmbiguous wherever it is found; no
// match anywhere wraps cookbook.ErrNoRecipe. A recipe without a launch or a known Dialect is an error wrapping
// neither, as from cookbook.Catalog.Offer, so a model no Host can render routes nowhere. Passing no peers resolves
// on this Host alone, which is how a peer's request avoids being forwarded again (spec decision 6).
func Route(cat *cookbook.Catalog, localCards []string, peers []Peer, model string) (Target, error) {
	o, err := cat.Offer(model, localCards)
	if err == nil {
		return Target{Offer: o}, nil
	}
	if !errors.Is(err, cookbook.ErrNoRecipe) {
		return Target{}, err
	}
	for i := range peers {
		o, err := cat.Offer(model, peers[i].Cards)
		if err == nil {
			p := peers[i]
			return Target{Offer: o, Peer: &p}, nil
		}
		if !errors.Is(err, cookbook.ErrNoRecipe) {
			return Target{}, err
		}
	}
	return Target{}, fmt.Errorf("%w %q", cookbook.ErrNoRecipe, model)
}
