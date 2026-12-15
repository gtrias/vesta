package clients

import (
	"fmt"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
)

// ModelEntry is one model a harness is told about.
type ModelEntry struct {
	ID            string
	Name          string
	Reasoning     bool
	Efforts       []string // levels other than "none"; off is Reasoning with requiresEffort:false
	DefaultEffort string
	Vision        bool
	ContextWindow int // = Launch.Ctx
	MaxTokens     int
	Pool          bool // a Pool's entry (ADR 0011): never Primary
}

// Section is what one host offers a client: the endpoint, the key path, and its models.
type Section struct {
	Host    string // provider becomes "vesta-<Host>"
	BaseURL string // "http://<listen addr>/v1"; keeps /v1, the Claude Code harness strips it
	KeyPath string
	Models  []ModelEntry
	Default string // the Cookbook's default alias when it is one of Models, else ""
	// Served holds every id GET /v1/models lists to a Harness: aliases and Pools of the Fleet (fleet.ModelOwners),
	// including those Models leaves out because they do not chat. A model of a Plan, which Vesta does not serve, is
	// not in it.
	Served map[string]bool
	// ClaudeCodeRoles is the Cookbook's roles.json entry for claude-code: opus, sonnet or haiku to the Pool it points at.
	ClaudeCodeRoles map[string]string
	// Empty says, when Models is empty, what to do about it ("no alias yet: ..."); "" otherwise. A Section with no
	// models is still written, so a Harness that is already configured keeps its provider; one that cannot be
	// configured without a model says Empty instead.
	Empty string
}

// Primary is the model a client asks for by default: Default, else the first model that is not a Pool. s must have
// one.
func (s Section) Primary() ModelEntry {
	for _, m := range s.Models {
		if m.ID == s.Default {
			return m
		}
	}
	for _, m := range s.Models {
		if !m.Pool {
			return m
		}
	}
	return s.Models[0]
}

// The levels of a Finding.
const (
	LevelOK    = "ok"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Finding is one result of a sync or check. Level is LevelOK, LevelWarn or LevelError. Client names the Client whose Harness
// config the finding is about; it is empty for a finding about no one Client. Host names the Host whose endpoint or
// Cookbook the finding is about; it is empty for a finding about a Harness's files.
type Finding struct {
	Level   string `json:"level"`
	Harness string `json:"harness"`
	Message string `json:"message"`
	Client  string `json:"client,omitempty"`
	Host    string `json:"host,omitempty"`
}

// Harness is one client's configuration target. Sync writes the host's section into the harness's own files;
// Check reports whether those files still match the section.
type Harness interface {
	Name() string
	Sync(s Section) (changed bool, err error)
	Check(s Section) ([]Finding, error)
}

// maxTokensCap bounds the reply budget advertised to harnesses.
const maxTokensCap = 32768

// BuildSection describes, for client, every model the Fleet serves through this Host's endpoint: one model per Offer on
// this Host's cards followed by every peer's, sorted by alias, then one per Pool with a chat member on a Host of the
// Fleet, sorted by name. The model ID is the alias or Pool, the name the endpoint serves; an alias's display name ends
// with the Host that runs it. Default is the Cookbook's default alias when it is one of those models.
func BuildSection(h config.Host, cat *cookbook.Catalog, peers []fleet.Peer, client Client, keys *Keys) (Section, error) {
	if len(h.Listen) == 0 {
		return Section{}, fmt.Errorf("host %q has no listen address", h.Name)
	}
	keyPath := keys.KeyPath(client.Name)
	// omp runs apiKey "!cat <path>" through a shell-like parser; refuse paths it would split, expand or glob.
	if strings.ContainsAny(keyPath, " \t\r\n\"'`$\\;&|<>()*?[]{}~#!") {
		return Section{}, fmt.Errorf("key path %q has characters omp's !cat command cannot carry", keyPath)
	}
	cards := slices.Clone(h.Cards)
	for _, p := range peers {
		cards = append(cards, p.Cards...)
	}
	offers, err := cat.Offers(cards)
	if err != nil {
		return Section{}, err
	}
	owners, err := fleet.ModelOwners(cat, h.Name, h.Cards, peers)
	if err != nil {
		return Section{}, err
	}
	s := Section{
		Host:            h.Name,
		BaseURL:         EndpointBase(h.Listen),
		KeyPath:         keyPath,
		Models:          make([]ModelEntry, 0, len(offers)+len(cat.Pools)),
		Served:          make(map[string]bool, len(owners)),
		ClaudeCodeRoles: cat.Roles["claude-code"],
	}
	for id := range owners {
		s.Served[id] = true
	}
	for _, o := range offers {
		// A Harness chats: an offer whose dialect honors no effort level (a classifier) is not a model for it.
		if !o.Chats() {
			continue
		}
		m, err := modelEntry(o, hostFor(cat, o.Alias, h, peers))
		if err != nil {
			return Section{}, err
		}
		s.Models = append(s.Models, m)
		if o.Alias == cat.Default {
			s.Default = o.Alias
		}
	}
	for _, name := range slices.Sorted(maps.Keys(cat.Pools)) {
		members, _, err := fleet.PoolMembers(cat, h.Cards, peers, name)
		if err != nil {
			return Section{}, err
		}
		members = slices.DeleteFunc(members, func(m fleet.Target) bool { return !m.Offer.Chats() })
		if len(members) > 0 {
			s.Models = append(s.Models, poolEntry(name, members))
		}
	}
	if len(s.Models) == 0 {
		s.Empty = emptyReason(cat, cards)
	}
	return s, nil
}

// emptyReason says why no model is on offer and what to do: there is no alias at all, or none serves a chat on cards.
func emptyReason(cat *cookbook.Catalog, cards []string) string {
	if len(cat.Aliases) == 0 {
		return "no alias yet: vesta try, or vesta alias add NAME RECIPE"
	}
	return fmt.Sprintf("no alias serves chat on the Fleet's cards %v: vesta alias add NAME RECIPE with a recipe for one of them", cards)
}

// poolEntry describes a Pool by what its members on the Fleet take together, since the endpoint sends a request only
// to a member that takes it (ADR 0011, 0012): vision when any member has it, the largest context, every effort level
// of any member, reasoning when any member reasons.
func poolEntry(name string, members []fleet.Target) ModelEntry {
	m := ModelEntry{ID: name, Pool: true}
	aliases := make([]string, len(members))
	for i, mem := range members {
		o := mem.Offer
		aliases[i] = o.Alias
		m.Reasoning = m.Reasoning || o.Reasoning
		m.Vision = m.Vision || o.Launch.Vision
		m.ContextWindow = max(m.ContextWindow, o.Launch.Ctx)
		for _, lv := range o.Dialect.Levels() {
			if lv != "none" && !slices.Contains(m.Efforts, lv) {
				m.Efforts = append(m.Efforts, lv)
			}
		}
	}
	slices.SortStableFunc(m.Efforts, func(a, b string) int { return effortRank(a) - effortRank(b) })
	m.Name = fmt.Sprintf("%s · pool: %s", name, strings.Join(aliases, ", "))
	m.DefaultEffort = defaultEffort(m.Efforts)
	m.MaxTokens = min(maxTokensCap, m.ContextWindow/2)
	return m
}

// effortOrder ranks the effort levels the Dialects know, least first; a level it lacks sorts after them.
var effortOrder = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

func effortRank(level string) int {
	if i := slices.Index(effortOrder, level); i >= 0 {
		return i
	}
	return len(effortOrder)
}

// hostFor names the Host that serves the model, as fleet.Route picks: this Host when its cards serve it, else the
// first peer that serves it.
func hostFor(cat *cookbook.Catalog, alias string, h config.Host, peers []fleet.Peer) string {
	tgt, err := fleet.Route(cat, h.Cards, peers, alias)
	if err != nil || tgt.Peer == nil {
		return h.Name
	}
	return tgt.Peer.Name
}

func modelEntry(o cookbook.Offer, host string) (ModelEntry, error) {
	// omp's efforts are thinking levels; "none" means thinking off, which requiresEffort:false expresses.
	var efforts []string
	for _, lv := range o.Dialect.Levels() {
		if lv != "none" {
			efforts = append(efforts, lv)
		}
	}
	if len(efforts) == 0 {
		return ModelEntry{}, fmt.Errorf("alias %s: dialect %s has no effort levels", o.Alias, o.Dialect.Name())
	}
	l := o.Launch
	return ModelEntry{
		ID:            o.Alias,
		Name:          fmt.Sprintf("%s · %s · %dk · %s", o.Recipe.Model, l.Engine, l.Ctx/1024, host),
		Reasoning:     o.Reasoning,
		Efforts:       efforts,
		DefaultEffort: defaultEffort(efforts),
		Vision:        l.Vision,
		ContextWindow: l.Ctx,
		MaxTokens:     min(maxTokensCap, l.Ctx/2),
	}, nil
}

// defaultEffort is "medium" when the dialect has it, else the middle level.
func defaultEffort(levels []string) string {
	if slices.Contains(levels, "medium") {
		return "medium"
	}
	return levels[len(levels)/2]
}

// EndpointBase is the base URL (".../v1") at which this Host's own Harnesses reach its endpoint, given its listen
// addresses, which must not be empty.
func EndpointBase(listen []string) string { return "http://" + listenAddr(listen) + "/v1" }

// listenAddr picks the address this Host's own Harnesses reach its endpoint at: a loopback address as listed; else
// 127.0.0.1 on the port of a wildcard address (0.0.0.0, ::, empty host), which listens on loopback too; else the first
// concrete address. Loopback keeps the Harnesses working when the tailnet is down.
func listenAddr(listen []string) string {
	wildPort, first := "", ""
	for _, a := range listen {
		host, port, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		ip := net.ParseIP(host)
		switch {
		case host == "localhost" || (ip != nil && ip.IsLoopback()):
			return a
		case host == "" || (ip != nil && ip.IsUnspecified()):
			if wildPort == "" {
				wildPort = port
			}
		default:
			if first == "" {
				first = a
			}
		}
	}
	if wildPort != "" {
		return net.JoinHostPort("127.0.0.1", wildPort)
	}
	if first != "" {
		return first
	}
	return listen[0]
}

// probeClient never reads a proxy from the environment: the bearer key must not reach HTTP_PROXY.
var probeClient = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}

// probe GETs the endpoint's /models with the client's key and returns the HTTP status.
func probe(s Section) (int, error) {
	token, err := fleet.ReadKey(s.KeyPath)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodGet, s.BaseURL+"/models", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := probeClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

// reachFinding is the endpoint check shared by every harness.
func reachFinding(harness string, s Section) Finding {
	status, err := probe(s)
	switch {
	case err != nil:
		return Finding{Level: LevelError, Harness: harness, Host: s.Host, Message: "endpoint unreachable: " + err.Error()}
	case status != http.StatusOK:
		return Finding{Level: LevelError, Harness: harness, Host: s.Host, Message: fmt.Sprintf("%s/models answered %d", s.BaseURL, status)}
	}
	return Finding{Level: LevelOK, Harness: harness, Host: s.Host, Message: "endpoint answers at " + s.BaseURL}
}

// defaultFinding warns when the Cookbook's default alias, which Claude Code and Codex ask for, is not one of the models
// GET /v1/models lists. ok is false when there is no default alias.
func defaultFinding(cat *cookbook.Catalog, s Section) (Finding, bool) {
	switch {
	case cat.Default == "":
		return Finding{}, false
	case !s.Served[cat.Default]:
		return Finding{Level: LevelWarn, Harness: "clients", Host: s.Host,
			Message: fmt.Sprintf("default alias %s (vesta/default.json) is not served; Claude Code and Codex get a 404 for it", cat.Default)}, true
	}
	return Finding{Level: LevelOK, Harness: "clients", Host: s.Host, Message: "default alias " + cat.Default + " is served"}, true
}
