package discover

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/telemetry"
)

// peerTimeout bounds one peer's reply; peerTTL is how long a reply, or a failure, is reused.
const (
	peerTimeout = 2 * time.Second
	peerTTL     = 60 * time.Second
)

// PeerSpeeds reads the peers' measured speeds from their /v1/vesta/measured and keeps each reply for a minute, so
// the Models view does not wait on the Fleet every time it loads.
type PeerSpeeds struct {
	client *peerapi.Client // nil: the shared transport
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]peerReply // by peer name
}

type peerReply struct {
	at     time.Time
	speeds map[string]telemetry.Speed // nil when the peer could not be read
	room   map[string]string          // nil when the peer sends none (an older vesta)
	// installed is whether each recipe is installed there; nil when the peer sends none (an older vesta).
	installed map[string]bool
}

// NewPeerSpeeds returns an empty PeerSpeeds.
func NewPeerSpeeds() *PeerSpeeds {
	return &PeerSpeeds{now: time.Now, cache: map[string]peerReply{}}
}

// Get returns each peer's speeds by recipe id, its room verdicts and install states by recipe id (nil when it sends
// none; see fit.Rooms), and its status: "ok", or "unreachable" when it has no token, did not answer, or answered with an error.
// Peers are asked in parallel.
func (p *PeerSpeeds) Get(ctx context.Context, peers []fleet.Peer, token func(name string) (string, bool)) (
	map[string]map[string]telemetry.Speed, map[string]map[string]string, map[string]map[string]bool, map[string]string) {
	replies := make([]peerReply, len(peers))
	var wg sync.WaitGroup
	for i, peer := range peers {
		p.mu.Lock()
		r, ok := p.cache[peer.Name]
		p.mu.Unlock()
		if ok && p.now().Sub(r.at) < peerTTL {
			replies[i] = r
			continue
		}
		wg.Go(func() {
			r, err := p.fetch(ctx, peer, token)
			if err != nil {
				slog.Debug("discover: peer speeds unavailable", "host", peer.Name, "err", err)
				r = peerReply{}
			}
			r.at = p.now()
			p.mu.Lock()
			p.cache[peer.Name] = r
			p.mu.Unlock()
			replies[i] = r
		})
	}
	wg.Wait()
	speeds := make(map[string]map[string]telemetry.Speed, len(peers))
	room := make(map[string]map[string]string, len(peers))
	installed := make(map[string]map[string]bool, len(peers))
	status := make(map[string]string, len(peers))
	for i, peer := range peers {
		if replies[i].speeds == nil {
			status[peer.Name] = "unreachable"
			continue
		}
		speeds[peer.Name], room[peer.Name], status[peer.Name] = replies[i].speeds, replies[i].room, "ok"
		installed[peer.Name] = replies[i].installed
	}
	return speeds, room, installed, status
}

func (p *PeerSpeeds) fetch(ctx context.Context, peer fleet.Peer, token func(string) (string, bool)) (peerReply, error) {
	var body struct {
		Recipes   map[string]telemetry.Speed `json:"recipes"`
		Room      map[string]string          `json:"room"`
		Installed map[string]bool            `json:"installed"`
	}
	if err := p.client.Get(ctx, peer, token, peerapi.Measured, peerTimeout, &body); err != nil {
		return peerReply{}, err
	}
	if body.Recipes == nil {
		body.Recipes = map[string]telemetry.Speed{}
	}
	return peerReply{speeds: body.Recipes, room: body.Room, installed: body.Installed}, nil
}
