package control

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/discover"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/telemetry"
)

// ModelsSource holds what GET /models reads besides the Catalog, the Store and the Manager: the peers' measured
// speeds and room, the Registry clone's download counts, and this Host's room.
type ModelsSource struct {
	peers        *discover.PeerSpeeds
	registryDirs []string
	room         func() fit.Report

	mu        sync.Mutex
	downloads map[string]int // nil until first read, and after ReloadDownloads
}

// NewModelsSource reads download counts from the clones holding registryDirs (none reads none; the first Registry that
// counts a model wins), and this Host's room
// verdicts from room (see fit.Rooms; nil judges none).
func NewModelsSource(registryDirs []string, room func() fit.Report) *ModelsSource {
	return &ModelsSource{peers: discover.NewPeerSpeeds(), registryDirs: registryDirs, room: room}
}

// ReloadDownloads drops the download counts, so the next GET /models reads them again. Call it when the Catalog is
// swapped.
func (m *ModelsSource) ReloadDownloads() {
	m.mu.Lock()
	m.downloads = nil
	m.mu.Unlock()
}

func (m *ModelsSource) downloadCounts() map[string]int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.downloads == nil {
		m.downloads = map[string]int{}
		for _, dir := range m.registryDirs {
			for k, n := range discover.LoadDownloads(dir) {
				if _, ok := m.downloads[k]; !ok {
					m.downloads[k] = n
				}
			}
		}
	}
	return m.downloads
}

// ModelsReply is the GET /models body.
type ModelsReply struct {
	Sort   string           `json:"sort"`
	Hosts  []discover.Host  `json:"hosts"`
	Models []discover.Model `json:"models"`
	// NoRecipes explains an empty Models list: set only when no recipe of the Catalog runs on this Host's cards.
	NoRecipes *NoRecipes `json:"no_recipes,omitempty"`
}

// NoRecipes says which cards this Host has, and the cards of the Catalog that do have recipes, nearest in memory first
// (at most three), so an empty Models view names the closest ones to look at.
type NoRecipes struct {
	Cards   []string `json:"cards"`
	Closest []string `json:"closest"`
}

// noRecipes is the NoRecipes of cat for a Host with cards; nil when some recipe runs on one of them.
func noRecipes(cat *cookbook.Catalog, cards []string) *NoRecipes {
	if cat == nil {
		return nil
	}
	proven := map[string]int{} // card id -> recipes
	for _, r := range cat.Recipes {
		if slices.Contains(cards, r.Card) {
			return nil
		}
		proven[r.Card]++
	}
	var vram int
	for _, id := range cards {
		vram = max(vram, cat.Cards[id].VRAMGB)
	}
	closest := slices.Collect(maps.Keys(proven))
	slices.SortFunc(closest, func(a, b string) int {
		return cmp.Or(cmp.Compare(abs(cat.Cards[a].VRAMGB-vram), abs(cat.Cards[b].VRAMGB-vram)),
			-cmp.Compare(proven[a], proven[b]), cmp.Compare(a, b))
	})
	return &NoRecipes{Cards: nonNil(slices.Clone(cards)), Closest: nonNil(closest[:min(3, len(closest))])}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// modelsRoutes registers GET /models?sort=smartest|fastest|used: the Fleet's runnable models for the Models view.
func modelsRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /models", func(w http.ResponseWriter, r *http.Request) {
		if d.Models == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not serve the Models view"))
			return
		}
		reply, err := Models(r.Context(), d, r.URL.Query().Get("sort"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		httpjson.Write(w, http.StatusOK, reply)
	})
}

// Models builds the Models view: this Host first, then each peer; this Host's speeds from its Store, the peers' from
// their /v1/vesta/measured.
func Models(ctx context.Context, d Deps, sort string) (ModelsReply, error) {
	switch sort {
	case "smartest", "fastest", "used":
	default:
		sort = "smartest"
	}
	in := discover.Inputs{
		Catalog:   d.Catalog.Current(),
		Hosts:     []discover.Host{{Name: d.Host.Name, Cards: d.Host.Cards, Local: true, Status: "ok"}},
		Speeds:    map[string]map[string]telemetry.Speed{},
		States:    map[string]string{},
		Downloads: d.Models.downloadCounts(),
		Room:      map[string]map[string]string{},
		Installed: map[string]map[string]bool{},
	}
	if d.Models.room != nil {
		rep := d.Models.room()
		in.Room[d.Host.Name], in.Installed[d.Host.Name] = rep.Why, rep.Installed
	}
	if d.Store != nil {
		local, err := d.Store.RecipeSpeeds(d.Host.Name, time.Now().Add(-peerapi.MeasuredWindow))
		if err != nil {
			return ModelsReply{}, err
		}
		in.Speeds[d.Host.Name] = local
	}
	for recipe, st := range latestRuns(d.Manager.List()) {
		in.States[recipe] = string(st.State)
	}
	if d.Fleet != nil {
		peers := d.Fleet.Peers()
		speeds, room, installed, status := d.Models.peers.Get(ctx, peers, d.Fleet.Token)
		for _, p := range peers {
			in.Hosts = append(in.Hosts, discover.Host{Name: p.Name, Cards: p.Cards, UI: p.URL + "/ui/", Status: status[p.Name]})
			in.Speeds[p.Name], in.Room[p.Name], in.Installed[p.Name] = speeds[p.Name], room[p.Name], installed[p.Name]
		}
	}
	reply := ModelsReply{Sort: sort, Hosts: in.Hosts, Models: discover.Models(in, sort)}
	if len(reply.Models) == 0 {
		reply.NoRecipes = noRecipes(in.Catalog, d.Host.Cards)
	}
	return reply, nil
}
