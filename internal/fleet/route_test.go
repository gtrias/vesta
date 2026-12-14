package fleet

import (
	"errors"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

// routeCatalog's recipes all have a launch and a Dialect, as an Offer needs, wherever they run. broken.x has no
// launch: a model no Host can render routes nowhere.
func routeCatalog() *cookbook.Catalog {
	return &cookbook.Catalog{
		Recipes: []cookbook.Recipe{
			{ID: "rtx-5090-32gb/inkling.basalt", Card: "rtx-5090-32gb", Engine: "basalt@0123456789ab"},
			{ID: "rtx-3090-24gb/qwen.vllm", Card: "rtx-3090-24gb", Engine: "vllm-qwen@0123456789ab"},
			{ID: "shared-card/both.x", Card: "shared-card", Engine: "basalt@0123456789ab"},
			{ID: "card-a/broken.x", Card: "card-a", Engine: "gone@0123456789ab"},
			{ID: "card-a/dup.x", Card: "card-a"},
			{ID: "card-b/dup.x", Card: "card-b"},
		},
		Launches: map[string]cookbook.Launch{
			"basalt":    {ID: "basalt", Engine: "basalt"},
			"vllm-qwen": {ID: "vllm-qwen", Engine: "vllm-qwen"},
		},
		Dialects: map[string]string{"basalt": "basalt", "vllm-qwen": "vllm-qwen3"},
		Aliases: map[string]string{
			"inkling": "rtx-5090-32gb/inkling.basalt",
			"qwen":    "rtx-3090-24gb/qwen.vllm",
			"both":    "shared-card/both.x",
		},
	}
}

var (
	localCards = []string{"rtx-5090-32gb", "shared-card"}
	peers      = []Peer{
		{Name: "vicuna", URL: "http://c:7700", Cards: []string{"rtx-3090-24gb", "shared-card"}},
		{Name: "second", URL: "http://s:7700", Cards: []string{"rtx-3090-24gb", "card-a", "card-b"}},
	}
)

func TestRouteLocalModelStaysLocal(t *testing.T) {
	got, err := Route(routeCatalog(), localCards, peers, "inkling")
	if err != nil || got.Peer != nil || got.Offer.Recipe.ID != "rtx-5090-32gb/inkling.basalt" || got.Offer.Alias != "inkling" ||
		got.Offer.Dialect == nil {
		t.Fatalf("Route = %+v, %v", got, err)
	}
}

func TestRouteSharedCardPrefersLocal(t *testing.T) {
	got, err := Route(routeCatalog(), localCards, peers, "both")
	if err != nil || got.Peer != nil {
		t.Fatalf("Route = %+v, %v; want this Host", got, err)
	}
}

func TestRoutePeerModelGoesToFirstPeerThatHasTheCard(t *testing.T) {
	got, err := Route(routeCatalog(), localCards, peers, "qwen")
	if err != nil || got.Peer == nil || got.Peer.Name != "vicuna" {
		t.Fatalf("Route = %+v, %v; want vicuna", got, err)
	}
	// The peer's Offer is kept: its launch says what the member takes wherever it runs (ADR 0012).
	if got.Offer.Recipe.ID != "rtx-3090-24gb/qwen.vllm" || got.Offer.Dialect == nil {
		t.Fatalf("Route peer offer = %+v; want qwen.vllm with a Dialect", got.Offer)
	}
}

func TestRouteUnrenderableModelRoutesNowhere(t *testing.T) {
	// broken.x's card is on a peer, but its launch does not exist: the error is the render error, not ErrNoRecipe.
	_, err := Route(routeCatalog(), localCards, peers, "broken.x")
	if err == nil || errors.Is(err, cookbook.ErrNoRecipe) || errors.Is(err, cookbook.ErrAmbiguous) {
		t.Fatalf("err = %v; want the render error", err)
	}
}

func TestRouteUnknownModelWrapsErrNoRecipe(t *testing.T) {
	_, err := Route(routeCatalog(), localCards, peers, "nothing")
	if !errors.Is(err, cookbook.ErrNoRecipe) {
		t.Fatalf("err = %v, want ErrNoRecipe", err)
	}
}

func TestRouteAmbiguousOnAPeerIsAmbiguous(t *testing.T) {
	_, err := Route(routeCatalog(), localCards, peers, "dup.x")
	if !errors.Is(err, cookbook.ErrAmbiguous) {
		t.Fatalf("err = %v, want ErrAmbiguous", err)
	}
}
