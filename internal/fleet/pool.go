package fleet

import (
	"errors"
	"fmt"

	"github.com/vestahq/vesta/internal/cookbook"
)

// PoolMembers returns the Alias members of the Pool name in the Pool's order, each a Target on the Host that serves it as
// Route picks: this Host's cards first, then each peer's in order (ADR 0012). A member no Host serves is left out, and
// so is a Provider's model, which only a Harness that holds its Plan calls (ADR 0013). ok is false when name is not a
// Pool; any other error resolving a member is returned.
func PoolMembers(cat *cookbook.Catalog, localCards []string, peers []Peer, name string) ([]Target, bool, error) {
	pool, ok := cat.Pools[name]
	if !ok {
		return nil, false, nil
	}
	var members []Target
	for _, a := range pool.Aliases() {
		tgt, err := Route(cat, localCards, peers, a)
		switch {
		case err == nil:
			members = append(members, tgt)
		case errors.Is(err, cookbook.ErrNoRecipe):
			// A member no Host serves is left out.
		default:
			return nil, true, fmt.Errorf("pool %s: member %s: %w", name, a, err)
		}
	}
	return members, true, nil
}
