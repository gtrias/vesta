package clients

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
)

// OmpHome is omp's agent directory: $PI_CODING_AGENT_DIR when set (omp's own override), else ~/.omp/agent.
func OmpHome() (string, error) {
	if dir := os.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".omp", "agent"), nil
}

// Homes are the directories of the Harnesses whose config Vesta writes outside its own config directory.
type Homes struct {
	Omp      string // omp's agent directory: OmpHome()
	OpenCode string // OpenCode's config directory: $XDG_CONFIG_HOME/opencode, else ~/.config/opencode
	Pi       string // Pi's agent directory: ~/.pi/agent. PI_CODING_AGENT_DIR is omp's override too, so it is not read.
	Codex    string // Codex's home: $CODEX_HOME, else ~/.codex
	Hermes   string // Hermes Agent's home: $HERMES_HOME, else ~/.hermes
}

// ResolveHomes returns this user's Harness directories.
func ResolveHomes() (Homes, error) {
	omp, err := OmpHome()
	if err != nil {
		return Homes{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Homes{}, err
	}
	openCode := filepath.Join(home, ".config", "opencode")
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		openCode = filepath.Join(x, "opencode")
	}
	codex := filepath.Join(home, ".codex")
	if x := os.Getenv("CODEX_HOME"); x != "" {
		codex = x
	}
	hermes := filepath.Join(home, ".hermes")
	if x := os.Getenv("HERMES_HOME"); x != "" {
		hermes = x
	}
	return Homes{Omp: omp, OpenCode: openCode, Pi: filepath.Join(home, ".pi", "agent"), Codex: codex, Hermes: hermes}, nil
}

// harnessFor maps a client to its harness; "other" clients have no file to write.
func harnessFor(c Client, homes Homes, configDir string) (Harness, bool) {
	for _, h := range harnessTable {
		if h.name == c.Harness {
			return h.build(homes, configDir), true
		}
	}
	return nil, false
}

// eachClient runs fn for every client that has a harness. A failure becomes an error Finding for that client.
func eachClient(h config.Host, cat *cookbook.Catalog, peers []fleet.Peer, keys *Keys, homes Homes, configDir string,
	fn func(Harness, Section) ([]Finding, error)) []Finding {
	out := []Finding{}
	for _, c := range keys.List() {
		hr, ok := harnessFor(c, homes, configDir)
		if !ok {
			continue
		}
		s, err := BuildSection(h, cat, peers, c, keys)
		if err != nil {
			out = append(out, Finding{Level: LevelError, Harness: hr.Name(), Client: c.Name, Message: err.Error()})
			continue
		}
		if s.Empty != "" {
			out = append(out, Finding{Level: LevelWarn, Harness: hr.Name(), Client: c.Name, Message: s.Empty})
		}
		fs, err := fn(hr, s)
		if err != nil {
			out = append(out, Finding{Level: LevelError, Harness: hr.Name(), Client: c.Name, Message: err.Error()})
			continue
		}
		for i := range fs {
			fs[i].Client = c.Name
		}
		out = append(out, fs...)
	}
	if len(out) == 0 {
		out = append(out, Finding{Level: LevelWarn, Harness: "clients",
			Message: "no " + HarnessList() + " clients; add one with vesta clients add NAME --harness " + harnessTable[0].name})
	}
	return out
}

// SyncAll writes the config of every client of a Harness in Harnesses. It reports "updated" or "up to
// date" per harness.
func SyncAll(h config.Host, cat *cookbook.Catalog, peers []fleet.Peer, keys *Keys, homes Homes, configDir string) []Finding {
	return eachClient(h, cat, peers, keys, homes, configDir, func(hr Harness, s Section) ([]Finding, error) {
		changed, err := hr.Sync(s)
		if err != nil {
			return nil, err
		}
		msg := "up to date"
		if changed {
			msg = "updated"
		}
		return []Finding{{Level: LevelOK, Harness: hr.Name(), Message: msg}}, nil
	})
}

// CheckAll runs every harness's Check for every client of a Harness in Harnesses, and adds one
// finding about the Cookbook's default alias (see defaultFinding), which no one Client owns. It warns about a Harness
// whose files still name a removed Client's key (see orphanFindings).
func CheckAll(h config.Host, cat *cookbook.Catalog, peers []fleet.Peer, keys *Keys, homes Homes, configDir string) []Finding {
	var def Finding
	var haveDef, seen bool
	out := eachClient(h, cat, peers, keys, homes, configDir, func(hr Harness, s Section) ([]Finding, error) {
		if !seen {
			seen = true
			def, haveDef = defaultFinding(cat, s)
		}
		return hr.Check(s)
	})
	if haveDef {
		out = append(out, def)
	}
	return append(out, orphanFindings(keys, homes, configDir)...)
}

// Syncer writes and checks this Host's Harness configs with the Catalog and Fleet of the moment, one run at a time, so
// serve's automatic syncs and vesta clients sync never write a Harness file at once.
type Syncer struct {
	Host      config.Host
	Catalog   *cookbook.Live
	Peers     func() []fleet.Peer
	Keys      *Keys
	Homes     Homes // each Harness's directory (ResolveHomes)
	ConfigDir string

	mu sync.Mutex
}

// Sync runs SyncAll.
func (s *Syncer) Sync() []Finding {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SyncAll(s.Host, s.Catalog.Current(), s.Peers(), s.Keys, s.Homes, s.ConfigDir)
}

// Check runs CheckAll.
func (s *Syncer) Check() []Finding {
	s.mu.Lock()
	defer s.mu.Unlock()
	return CheckAll(s.Host, s.Catalog.Current(), s.Peers(), s.Keys, s.Homes, s.ConfigDir)
}
