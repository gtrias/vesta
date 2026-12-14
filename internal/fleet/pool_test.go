package fleet

import (
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

// poolCatalog has aliases a (card x), b (card y) and c (card z, which no Host has), all with a launch and a Dialect.
func poolCatalog() *cookbook.Catalog {
	return &cookbook.Catalog{
		Recipes: []cookbook.Recipe{
			{ID: "x/a.chat", Card: "x", Engine: "chat@0123456789ab"},
			{ID: "y/b.chat", Card: "y", Engine: "chat@0123456789ab"},
			{ID: "z/c.chat", Card: "z", Engine: "chat@0123456789ab"},
		},
		Launches: map[string]cookbook.Launch{"chat": {ID: "chat"}},
		Dialects: map[string]string{"chat": "basalt"},
		Aliases:  map[string]string{"a": "x/a.chat", "b": "y/b.chat", "c": "z/c.chat"},
		Pools:    cookbooktest.Pools(map[string][]string{"auto": {"b", "c", "a"}}),
	}
}

func TestPoolMembersKeepOrderAndNameTheHostThatServesEach(t *testing.T) {
	peers := []Peer{{Name: "p1", Cards: []string{"w"}}, {Name: "p2", Cards: []string{"y", "x"}}}
	got, ok, err := PoolMembers(poolCatalog(), []string{"x"}, peers, "auto")
	if err != nil || !ok {
		t.Fatalf("PoolMembers = %v %v", ok, err)
	}
	// b runs on p2 only; c on no Host; a on this Host and on p2, and this Host comes first.
	if len(got) != 2 || got[0].Offer.Alias != "b" || got[0].Peer == nil || got[0].Peer.Name != "p2" ||
		got[1].Offer.Alias != "a" || got[1].Peer != nil {
		t.Fatalf("members = %+v; want b on p2, then a here", got)
	}
	if _, ok, _ := PoolMembers(poolCatalog(), []string{"x"}, peers, "a"); ok {
		t.Fatal("an alias is not a Pool")
	}
}

func TestPoolMembersLeaveProviderModelsToTheHarness(t *testing.T) {
	cat := poolCatalog()
	cat.Pools["mixed"] = cookbook.Pool{Members: []cookbook.PoolMember{{Plan: "max", Model: "opus"}, {Alias: "a"}}}
	cat.Pools["cloud"] = cookbook.Pool{Members: []cookbook.PoolMember{{Plan: "max", Model: "opus"}}}
	got, ok, err := PoolMembers(cat, []string{"x"}, nil, "mixed")
	if err != nil || !ok || len(got) != 1 || got[0].Offer.Alias != "a" {
		t.Fatalf("mixed = %+v %v %v; want a alone", got, ok, err)
	}
	if got, ok, err := PoolMembers(cat, []string{"x"}, nil, "cloud"); err != nil || !ok || len(got) != 0 {
		t.Fatalf("cloud = %+v %v %v; want a Pool with no member the endpoint serves", got, ok, err)
	}
}
