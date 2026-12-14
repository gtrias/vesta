package fleet

import (
	"maps"
	"slices"

	"github.com/vestahq/vesta/internal/cookbook"
)

// ModelOwners maps every alias some Host of the Fleet serves and every Pool with a member on a Host of the Fleet to
// the Host that owns it: local's offers on localCards first, then each peer's in Fleet order, as Route picks them. It
// does not ask the peers, so the answer is the same whether they are up or not. GET /v1/models lists exactly its keys,
// so a check that a Harness's model is served asks here instead of sending a request.
func ModelOwners(cat *cookbook.Catalog, local string, localCards []string, peers []Peer) (map[string]string, error) {
	offers, err := cat.Offers(localCards)
	if err != nil {
		return nil, err
	}
	owner := make(map[string]string, len(offers))
	for _, o := range offers {
		owner[o.Alias] = local
	}
	for _, p := range peers {
		for alias := range cat.Aliases {
			if _, taken := owner[alias]; taken {
				continue
			}
			if _, err := cat.Resolve(alias, p.Cards); err == nil {
				owner[alias] = p.Name
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cat.Pools)) {
		if members, _, err := PoolMembers(cat, localCards, peers, name); err == nil && len(members) > 0 {
			owner[name] = local
		}
	}
	return owner, nil
}
