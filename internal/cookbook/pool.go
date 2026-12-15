package cookbook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/strictjson"
)

// Pool is one entry of vesta/pools.json: its members in order, strongest first, and whether it may spend the quota a
// Plan keeps for the main session (ADR 0013). A plain list of members is a Pool without the reserve.
type Pool struct {
	Members []PoolMember `json:"members"`
	Reserve bool         `json:"reserve,omitempty"`
}

// PoolMember is an Alias, served by any Host of the Fleet, or a Provider's model through one Plan. In pools.json an
// Alias is a string and a Provider member an object: {"plan": "max", "model": "claude-opus-5-5", "surplus": true}.
type PoolMember struct {
	Alias   string `json:"-"`
	Plan    string `json:"plan,omitempty"`
	Model   string `json:"model,omitempty"`
	Surplus bool   `json:"surplus,omitempty"` // kept only while its Plan has a Surplus
}

// Aliases returns the Pool's Alias members in order: the members the endpoint serves.
func (p Pool) Aliases() []string {
	var out []string
	for _, m := range p.Members {
		if m.Alias != "" {
			out = append(out, m.Alias)
		}
	}
	return out
}

// String names a member: its Alias, or plan:model.
func (m PoolMember) String() string {
	if m.Alias != "" {
		return m.Alias
	}
	return m.Plan + ":" + m.Model
}

// UnmarshalJSON reads a Pool from a list of members, or from an object with members and reserve.
func (p *Pool) UnmarshalJSON(b []byte) error {
	*p = Pool{}
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, &p.Members)
	}
	type plain Pool
	return strictjson.Decode(b, (*plain)(p))
}

// MarshalJSON writes a Pool without the reserve as its list of members.
func (p Pool) MarshalJSON() ([]byte, error) {
	if !p.Reserve {
		return json.Marshal(p.Members)
	}
	type plain Pool
	return json.Marshal(plain(p))
}

// UnmarshalJSON reads a member from an Alias string or a Provider member's object.
func (m *PoolMember) UnmarshalJSON(b []byte) error {
	*m = PoolMember{}
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, &m.Alias)
	}
	type plain PoolMember
	return strictjson.Decode(b, (*plain)(m))
}

// MarshalJSON writes an Alias member as its string.
func (m PoolMember) MarshalJSON() ([]byte, error) {
	if m.Alias != "" {
		return json.Marshal(m.Alias)
	}
	type plain PoolMember
	return json.Marshal(plain(m))
}

// The Capabilities a launch or engine profile may declare. A launch that declares none serves chat when its Dialect
// honours an effort level and is otherwise left unclassified (embeddings, rerank, classification).
const (
	CapabilityImage      = "image"      // POST /v1/images/generations
	CapabilityTranscribe = "transcribe" // POST /v1/audio/transcriptions
)

// Chats reports whether o is a chat model: its Dialect honours an effort level, and its launch does not declare
// another Capability.
func (o Offer) Chats() bool { return o.Launch.Capability == "" && len(o.Dialect.Levels()) > 0 }

// Capability is what o serves: its launch's declared Capability, else "chat" for a chat model, else "" for the
// models the Catalog cannot tell apart.
func (o Offer) Capability() string {
	switch {
	case o.Launch.Capability != "":
		return o.Launch.Capability
	case o.Chats():
		return "chat"
	}
	return ""
}

// checkCapability says what is wrong with a launch's or profile's declared Capability, "" for nothing.
func checkCapability(id, capability string) string {
	switch capability {
	case "", CapabilityImage, CapabilityTranscribe:
		return ""
	}
	return fmt.Sprintf("launch %s: capability %q is not %q or %q", id, capability, CapabilityImage, CapabilityTranscribe)
}

// checkPools reports, per Pool in pools.json: a name that is also an Alias or names a recipe, no members, a member
// listed twice, an Alias member that is not an Alias, Alias members that mix Capabilities (chat, image, transcribe, other), and a Provider
// member without a plan and a model, whose Plan plans.json does not declare or does not pay for its model, or whose
// Plan has a key (Vesta serves no keyed Plan yet). byID holds every recipe; a member whose alias points at no recipe,
// or at one it cannot offer, is the alias check's to report.
func (c *Catalog) checkPools(byID map[string]Recipe) []error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.Pools)) {
		bad := func(format string, a ...any) {
			errs = append(errs, fmt.Errorf("pool %q (vesta/pools.json) "+format, append([]any{name}, a...)...))
		}
		if _, ok := c.Aliases[name]; ok {
			bad("is also an alias")
		}
		if i := slices.IndexFunc(c.Recipes, func(r Recipe) bool { return r.ID == name || r.Short() == name }); i >= 0 {
			bad("is also the name of recipe %s", c.Recipes[i].ID)
		}
		if len(c.Pools[name].Members) == 0 {
			bad("has no members")
		}
		byCap := map[string][]string{} // Capability -> the Alias members that serve it
		seen := map[string]bool{}
		for _, m := range c.Pools[name].Members {
			if seen[m.String()] {
				bad("lists %q twice", m.String())
				continue
			}
			seen[m.String()] = true
			if m.Alias == "" {
				if msg := c.checkProviderMember(m); msg != "" {
					bad("member %q %s", m.String(), msg)
				}
				continue
			}
			id, ok := c.Aliases[m.Alias]
			if !ok {
				bad("member %q is not an alias", m.Alias)
				continue
			}
			r, ok := byID[id]
			if !ok {
				continue
			}
			o, err := c.offer(m.Alias, r)
			if err != nil {
				continue
			}
			byCap[o.Capability()] = append(byCap[o.Capability()], m.Alias)
		}
		if len(byCap) > 1 {
			var kinds []string
			for _, k := range []string{"chat", CapabilityImage, CapabilityTranscribe, ""} {
				if len(byCap[k]) == 0 {
					continue
				}
				name := k
				if name == "" {
					name = "other"
				}
				kinds = append(kinds, fmt.Sprintf("%s models (%s)", name, strings.Join(byCap[k], ", ")))
			}
			bad("mixes %s", strings.Join(kinds, " with "))
		}
	}
	return errs
}

// checkProviderMember says what is wrong with a Provider member, "" for nothing.
func (c *Catalog) checkProviderMember(m PoolMember) string {
	if m.Plan == "" || m.Model == "" {
		return "needs a plan and a model"
	}
	p, ok := c.Plans[m.Plan]
	switch {
	case !ok:
		return fmt.Sprintf("names plan %q, which vesta/plans.json does not declare", m.Plan)
	case !slices.Contains(p.Models, m.Model):
		return fmt.Sprintf("names model %q, which plan %q does not pay for", m.Model, m.Plan)
	case p.Kind != PlanSubscription:
		return fmt.Sprintf("names plan %q, a %s: Vesta serves no keyed Plan yet", m.Plan, p.Kind)
	}
	return ""
}
