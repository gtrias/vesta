// Package config reads a machine's host.json and resolves Vesta's XDG directories.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gtrias/vesta/internal/duration"
	"github.com/gtrias/vesta/internal/strictjson"
)

// What an unset timing or container port of host.json is.
const (
	DefaultReadyTimeout  = 15 * time.Minute // how long a Deployment may take to report a loaded model
	DefaultSwitchWait    = 10 * time.Minute // how long a switch waits for the requests using the Deployment it stops
	DefaultBodyTimeout   = 60 * time.Second // how long the endpoint waits for a request's body
	DefaultContainerPort = 18200            // the host port container launches publish
)

// Timings are the waits host.json may change; an unset one keeps its Default constant.
type Timings struct {
	ReadyTimeout *duration.Duration `json:"ready_timeout,omitempty"`
	SwitchWait   *duration.Duration `json:"switch_wait,omitempty"`
	BodyTimeout  *duration.Duration `json:"body_timeout,omitempty"`
}

// BerthConfig locates the Berth binary and socket.
type BerthConfig struct {
	Bin    string `json:"bin"`    // berth binary; "" = "berth" on PATH
	Socket string `json:"socket"` // "" = $BERTH_SOCKET, else $XDG_RUNTIME_DIR/berth.sock
}

// Host is one machine's configuration, read from host.json.
type Host struct {
	Name     string            `json:"name"`
	Cards    []string          `json:"cards"`
	Cookbook string            `json:"cookbook"`
	Registry string            `json:"registry"`
	Store    string            `json:"store"`
	Adopted  map[string]string `json:"adopted"` // "org/repo@<40 hex>" -> directory holding its files
	Listen   []string          `json:"listen"`
	Berth    BerthConfig       `json:"berth"`

	Timings       Timings `json:"timings"`
	ContainerPort int     `json:"container_port,omitempty"` // 0 = DefaultContainerPort

	// Sources is the order weights are fetched from; unset is Hugging Face alone. Each is one of the Source* names.
	Sources []string `json:"sources,omitempty"`
	// Torrent configures the "torrent" source.
	Torrent TorrentConfig `json:"torrent,omitzero"`
	// ServeWeights lets the Fleet's peers fetch this Host's verified weights from its endpoint (their "peers" source).
	ServeWeights bool `json:"serve_weights,omitempty"`

	// Yield lists the systemd user units that give up the card to a Deployment: a start whose card is contested
	// stops each of them that is active, then judges the card again. Nothing starts them again.
	Yield []string `json:"yield,omitempty"`

	// Images is what container images a Registry recipe may start.
	Images Images `json:"images,omitzero"`
}

// DefaultImageAllow is the repository prefixes images.allow means when host.json sets none: where the images of the
// Registry's attested recipes come from.
var DefaultImageAllow = []string{"ghcr.io/sybil-solutions", "ghcr.io/0xsero", "vllm/vllm-openai", "lmsysorg/sglang", "ghcr.io/ggml-org"}

// Images is the image allowlist: a Registry recipe is catalogued by someone else, so the image it starts on this Host's
// cards must come from a repository the Host trusts. The Cookbook's own recipes are the owner's and are never checked.
type Images struct {
	// Allow lists repository prefixes ("ghcr.io/sybil-solutions", "vllm/vllm-openai"); an image matches one when its
	// repository is that prefix or inside it. Unset is DefaultImageAllow; a list replaces it, an empty one allows none.
	Allow []string `json:"allow,omitempty"`
}

// ImageAllow is the repository prefixes a Registry recipe's image must match.
func (h Host) ImageAllow() []string {
	if h.Images.Allow == nil {
		return DefaultImageAllow
	}
	return h.Images.Allow
}

// ImageAllowed reports whether image ("repo:tag@sha256:...", "repo@sha256:...") is in a repository one of prefixes names:
// the repository, without tag and digest, equals a prefix or lies under it ("ghcr.io/org" allows "ghcr.io/org/x" and not
// "ghcr.io/org-evil/x"). An image that starts a container is never allowed by an empty list.
func ImageAllowed(image string, prefixes []string) bool {
	repo, _, _ := strings.Cut(image, "@")
	if i := strings.LastIndex(repo, ":"); i >= 0 && !strings.Contains(repo[i:], "/") {
		repo = repo[:i]
	}
	for _, p := range prefixes {
		p = strings.TrimSuffix(p, "/")
		if p != "" && (repo == p || strings.HasPrefix(repo, p+"/")) {
			return true
		}
	}
	return false
}

// The names a weights source goes by in host.json's sources and `vesta install --source`.
const (
	SourceHF      = "hf"      // the Hugging Face hub (HF_ENDPOINT), or a mirror of it
	SourceHTTP    = "http"    // the http URL templates the weights lock lists
	SourcePeers   = "peers"   // the Fleet's other Hosts that serve their weights
	SourceTorrent = "torrent" // the magnets the weights lock lists, downloaded with aria2c
)

// KnownSource reports whether name is one of the Source* names.
func KnownSource(name string) bool {
	return name == SourceHF || name == SourceHTTP || name == SourcePeers || name == SourceTorrent
}

// TorrentConfig is how the torrent source runs aria2c. Vesta only downloads: it never seeds (aria2c runs with
// --seed-time=0), though BitTorrent uploads pieces while a download runs, limited to MaxUpload.
type TorrentConfig struct {
	Aria2c    string `json:"aria2c,omitempty"`     // the aria2c binary; "" = "aria2c" on PATH
	MaxUpload string `json:"max_upload,omitempty"` // aria2c's --max-upload-limit, "256K" when unset; "0" = unlimited
}

// Aria2 is the aria2c command to run.
func (t TorrentConfig) Aria2() string {
	if t.Aria2c == "" {
		return "aria2c"
	}
	return t.Aria2c
}

// Upload is the upload limit aria2c runs with.
func (t TorrentConfig) Upload() string {
	if t.MaxUpload == "" {
		return "256K"
	}
	return t.MaxUpload
}

// FetchSources is the order weights are fetched from: Sources, else the Hugging Face hub alone.
func (h Host) FetchSources() []string {
	if len(h.Sources) == 0 {
		return []string{SourceHF}
	}
	return h.Sources
}

var uploadLimit = regexp.MustCompile(`^[0-9]+[KM]?$`)

// ReadyTimeout is how long a Deployment may take to report a loaded model.
func (h Host) ReadyTimeout() time.Duration { return h.Timings.ReadyTimeout.Or(DefaultReadyTimeout) }

// SwitchWait is how long a switch waits for the requests using the Deployment it stops.
func (h Host) SwitchWait() time.Duration { return h.Timings.SwitchWait.Or(DefaultSwitchWait) }

// BodyTimeout is how long the endpoint waits for the body of a request.
func (h Host) BodyTimeout() time.Duration { return h.Timings.BodyTimeout.Or(DefaultBodyTimeout) }

// HostPort is the host port container launches publish; two container Deployments would collide on it.
func (h Host) HostPort() int {
	if h.ContainerPort == 0 {
		return DefaultContainerPort
	}
	return h.ContainerPort
}

// yieldUnit is a systemd service unit name; it cannot start with "-", which systemctl would read as an option.
var yieldUnit = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.@-]*\.service$`)

// validate reports the first timing that is not positive, container port outside 1 to 65535 or yield entry that is not
// the name of a service unit other than vesta's own.
func (h Host) validate() error {
	for _, t := range []struct {
		name string
		d    *duration.Duration
	}{{"ready_timeout", h.Timings.ReadyTimeout}, {"switch_wait", h.Timings.SwitchWait}, {"body_timeout", h.Timings.BodyTimeout}} {
		if t.d != nil && t.d.D() <= 0 {
			return fmt.Errorf("timings.%s is %s; it must be longer than 0", t.name, t.d.D())
		}
	}
	if h.ContainerPort != 0 && (h.ContainerPort < 1 || h.ContainerPort > 65535) {
		return fmt.Errorf("container_port is %d; it must be a port from 1 to 65535", h.ContainerPort)
	}
	for _, u := range h.Yield {
		if !yieldUnit.MatchString(u) || u == "vesta.service" {
			return fmt.Errorf("yield has %q; each entry must be the name of a systemd user service, such as \"idol-demo.service\", other than vesta.service", u)
		}
	}
	for _, p := range h.Images.Allow {
		if strings.TrimSuffix(strings.TrimSpace(p), "/") == "" || strings.ContainsAny(p, " @") {
			return fmt.Errorf("images.allow has %q; each entry must be a repository prefix such as \"ghcr.io/sybil-solutions\"", p)
		}
	}
	seen := map[string]bool{}
	for _, name := range h.Sources {
		switch {
		case !KnownSource(name):
			return fmt.Errorf("sources has %q; each entry must be %q, %q, %q or %q", name, SourceHF, SourceHTTP, SourcePeers, SourceTorrent)
		case seen[name]:
			return fmt.Errorf("sources lists %q twice", name)
		}
		seen[name] = true
	}
	if h.Torrent.MaxUpload != "" && !uploadLimit.MatchString(h.Torrent.MaxUpload) {
		return fmt.Errorf("torrent.max_upload is %q; it must be bytes per second, optionally with K or M (\"256K\")", h.Torrent.MaxUpload)
	}
	return nil
}

// minimalHost is the smallest valid host.json, shown when the file is missing.
const minimalHost = `{
  "name": "myhost",
  "cards": ["rtx-5090-32gb"],
  "cookbook": "/home/me/src/vesta-cookbook",
  "listen": ["127.0.0.1:7700"]
}`

// Load reads and validates host.json at path.
func Load(path string) (Host, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Host{}, fmt.Errorf("%s does not exist; create it with at least:\n%s", path, minimalHost)
	}
	if err != nil {
		return Host{}, err
	}
	var h Host
	// A key Host does not have is an error: a misspelt "registy" would otherwise fall back to the default and
	// change what the Host serves without a word.
	if err := strictjson.Decode(b, &h); err != nil {
		return Host{}, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case h.Name == "":
		return Host{}, fmt.Errorf("%s: name is required", path)
	case len(h.Cards) == 0:
		return Host{}, fmt.Errorf("%s: cards is required", path)
	case h.Cookbook == "":
		return Host{}, fmt.Errorf("%s: cookbook is required", path)
	case len(h.Listen) == 0:
		return Host{}, fmt.Errorf("%s: listen is required", path)
	}
	if err := h.validate(); err != nil {
		return Host{}, fmt.Errorf("%s: %w", path, err)
	}
	if h.Store == "" {
		h.Store = filepath.Join(DataDir(), "store")
	}
	if h.Registry == "" {
		h.Registry = filepath.Join(DataDir(), "registry")
	}
	return h, nil
}

// DefaultPath is ConfigDir()/host.json.
func DefaultPath() string { return filepath.Join(ConfigDir(), "host.json") }

// ConfigDir is $XDG_CONFIG_HOME/vesta, or ~/.config/vesta.
func ConfigDir() string { return xdg("XDG_CONFIG_HOME", ".config") }

// StateDir is $XDG_STATE_HOME/vesta, or ~/.local/state/vesta.
func StateDir() string { return xdg("XDG_STATE_HOME", ".local/state") }

// DataDir is $XDG_DATA_HOME/vesta, or ~/.local/share/vesta.
func DataDir() string { return xdg("XDG_DATA_HOME", ".local/share") }

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return filepath.Join(v, "vesta")
	}
	home, _ := os.UserHomeDir() // an empty HOME yields a relative path; the later file access fails loudly
	return filepath.Join(home, fallback, "vesta")
}
