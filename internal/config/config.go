// Package config reads a machine's host.json and resolves Vesta's XDG directories.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/strictjson"
	"github.com/vestahq/vesta/internal/units"
)

// What an unset timing or container port of host.json is.
const (
	DefaultReadyTimeout  = 15 * time.Minute // how long a Deployment may take to report a loaded model
	DefaultSwitchWait    = 10 * time.Minute // how long a switch waits for the requests using the Deployment it stops
	DefaultBodyTimeout   = 60 * time.Second // how long the endpoint waits for a request's body
	DefaultCardWait      = 3 * time.Minute  // how long a start waits for the card, with nothing ahead of it, before ps says so
	DefaultContainerPort = 18200            // the host port container launches publish
)

// Timings are the waits host.json may change; an unset one keeps its Default constant.
type Timings struct {
	ReadyTimeout *duration.Duration `json:"ready_timeout,omitempty"`
	SwitchWait   *duration.Duration `json:"switch_wait,omitempty"`
	BodyTimeout  *duration.Duration `json:"body_timeout,omitempty"`
	CardWait     *duration.Duration `json:"card_wait,omitempty"`
}

// BerthConfig locates the Berth binary and socket.
type BerthConfig struct {
	Bin    string `json:"bin"`    // berth binary; "" = "berth" on PATH
	Socket string `json:"socket"` // "" = $BERTH_SOCKET, else $XDG_RUNTIME_DIR/berth.sock
}

// The values of host.json's executor.
const (
	ExecutorBerth = "berth"
	ExecutorLocal = "local"
)

// ExecutorKind is the executor h uses on the operating system goos (a runtime.GOOS value): its executor, else Berth on
// Linux and the local one anywhere else, where Berth does not run.
func (h Host) ExecutorKind(goos string) string {
	if h.Executor != "" {
		return h.Executor
	}
	if goos == "linux" {
		return ExecutorBerth
	}
	return ExecutorLocal
}

// Host is one machine's configuration, read from host.json.
type Host struct {
	Name     string            `json:"name"`
	Cards    []string          `json:"cards"`
	Cookbook string            `json:"cookbook"`
	Registry Registries        `json:"registry"` // a directory, or a list of {name, path, role}; see Registries
	Store    string            `json:"store"`
	Adopted  map[string]string `json:"adopted"` // "org/repo@<40 hex>" -> directory holding its files
	Listen   []string          `json:"listen"`
	Berth    BerthConfig       `json:"berth"`
	// Executor is what starts the engines: ExecutorBerth or ExecutorLocal. Unset means Berth on Linux and local
	// elsewhere (see ExecutorKind); the Berth settings are ignored by the local one.
	Executor string `json:"executor,omitempty"`

	Timings       Timings `json:"timings"`
	ContainerPort int     `json:"container_port,omitempty"` // 0 = DefaultContainerPort

	// Sources is the order weights are fetched from; unset is Hugging Face alone. Each is one of the Source* names.
	Sources []string `json:"sources,omitempty"`
	// Torrent configures the "torrent" source.
	Torrent TorrentConfig `json:"torrent,omitzero"`
	// ServeWeights lets the Fleet's peers fetch this Host's verified weights from its endpoint (their "peers" source).
	ServeWeights bool `json:"serve_weights,omitempty"`

	// PullCookbook makes vesta serve run `git pull --ff-only` in the Cookbook about every minute, so a Draft saved on
	// another Host arrives. Off by default: the daemon then never changes its checkout.
	PullCookbook bool `json:"pull_cookbook,omitempty"`

	// Yield lists the jobs that give up the card to a Deployment: systemd user units on Linux, launchd labels on
	// macOS. A start whose card is contested stops each of them that is active, then judges the card again. Nothing
	// starts them again.
	Yield []string `json:"yield,omitempty"`

	// Images is what container images a Registry recipe may start.
	Images Images `json:"images,omitzero"`

	// GPU tunes how a Host whose card shares its memory with the CPU (a Mac) counts that memory.
	GPU GPU `json:"gpu,omitzero"`
}

// GPU is host.json's "gpu": the unified-memory settings. Both are sizes ("48GiB"); unset takes the rule of
// internal/gpumem.
type GPU struct {
	// MemoryLimit is the GPU memory limit, for a Mac whose limit the sysctl and the rule get wrong.
	MemoryLimit string `json:"memory_limit,omitempty"`
	// Reserve is the memory kept for macOS and the user's apps: a Deployment's GPU and host-RAM needs together must
	// fit in RAM less it.
	Reserve string `json:"reserve,omitempty"`
}

// What a Registry may be to this Host.
const (
	// RoleUpstream is someone else's read-only catalogue (Sybil's, by default): its recipes are third-party, so the image
	// allowlist applies to them, and `vesta publish` sends proofs to it by fork and pull request.
	RoleUpstream = "upstream"
	// RoleOwn is the owner's own Registry, one they publish to: its recipes are theirs, so the allowlist skips them as it
	// skips the Cookbook's, and `vesta publish` pushes a branch to it without a fork.
	RoleOwn = "own"
	// DefaultRegistryName is what a Registry given as a bare directory is called, and what its recipes' Source says.
	DefaultRegistryName = "registry"
	// CookbookSource is the Source of the Cookbook's recipes; no Registry may take the name.
	CookbookSource = "cookbook"
)

// Registry is one read-only catalogue of host.json's registry: a directory in the Registry's layout, under a name that
// the Source of its recipes carries.
type Registry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Role string `json:"role,omitempty"` // RoleUpstream (unset) or RoleOwn
}

// Own reports whether r is the owner's own Registry.
func (r Registry) Own() bool { return r.Role == RoleOwn }

// Registries is host.json's registry, in the order the catalogues are merged: the Cookbook first, then each of these,
// an earlier one winning an id a later one also has. host.json writes it as one directory (a string, named
// DefaultRegistryName with the RoleUpstream role) or as a list of Registry objects.
type Registries []Registry

// UnmarshalJSON reads either form, refusing a member a Registry does not have.
func (rs *Registries) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case bytes.Equal(b, []byte("null")):
		*rs = nil
	case len(b) > 0 && b[0] == '"':
		var dir string
		if err := json.Unmarshal(b, &dir); err != nil {
			return err
		}
		*rs = nil
		if dir != "" {
			*rs = Registries{{Name: DefaultRegistryName, Path: dir, Role: RoleUpstream}}
		}
	case len(b) > 0 && b[0] == '[':
		var list []Registry
		if err := strictjson.Decode(b, &list); err != nil {
			return fmt.Errorf("registry: %w", err)
		}
		for i := range list {
			if list[i].Role == "" {
				list[i].Role = RoleUpstream
			}
		}
		*rs = list
	default:
		return errors.New(`registry must be a directory ("/path/to/registry") or a list of {"name", "path", "role"}`)
	}
	return nil
}

// Dirs is the directory of each Registry, in order.
func (rs Registries) Dirs() []string {
	dirs := make([]string, len(rs))
	for i, r := range rs {
		dirs[i] = r.Path
	}
	return dirs
}

// RegistryNamed returns the Registry called name.
func (h Host) RegistryNamed(name string) (Registry, bool) {
	for _, r := range h.Registry {
		if r.Name == name {
			return r, true
		}
	}
	return Registry{}, false
}

// LabDir is the directory of the Registry whose clone holds the lab `vesta prove` runs: the first Registry with a
// lab/lab.py beside its registry/ directory, else the first Registry, whose clone lacks one ("" when there is none).
func (h Host) LabDir() string {
	for _, r := range h.Registry {
		dir, err := filepath.EvalSymlinks(r.Path)
		if err != nil {
			dir = r.Path
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "lab", "lab.py")); err == nil {
			return r.Path
		}
	}
	if len(h.Registry) == 0 {
		return ""
	}
	return h.Registry[0].Path
}

// Foreign reports whether a recipe whose Source is source was catalogued by someone else: it came from a Registry that
// is not the owner's own. The Cookbook's recipes, and those of a Registry with the RoleOwn role, are the owner's.
func (h Host) Foreign(source string) bool {
	if source == CookbookSource {
		return false
	}
	r, ok := h.RegistryNamed(source)
	return !ok || !r.Own()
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

// CardWait is how long a start may wait for the card, with no other Deployment, claim or hold ahead of it, before
// vesta ps says so.
func (h Host) CardWait() time.Duration { return h.Timings.CardWait.Or(DefaultCardWait) }

// HostPort is the host port container launches publish; two container Deployments would collide on it.
func (h Host) HostPort() int {
	if h.ContainerPort == 0 {
		return DefaultContainerPort
	}
	return h.ContainerPort
}

// LaunchdLabel is the label of the LaunchAgent that runs `vesta serve` on a Mac (deploy/app.getvesta.vesta.plist.in).
const LaunchdLabel = "app.getvesta.vesta"

// yieldUnit is a systemd service unit name; it cannot start with "-", which systemctl would read as an option.
var yieldUnit = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.@-]*\.service$`)

// yieldLabel is a launchd label; it cannot start with "-", which launchctl would read as an option.
var yieldLabel = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]*$`)

// validate checks h for the operating system it runs on.
func (h Host) validate() error { return h.validateOn(runtime.GOOS) }

// validateOn reports the first timing that is not positive, container port outside 1 to 65535 or yield entry that is
// not the name of a job of the service manager of goos (a runtime.GOOS value) other than vesta's own.
func (h Host) validateOn(goos string) error {
	if h.Executor != "" && h.Executor != ExecutorBerth && h.Executor != ExecutorLocal {
		return fmt.Errorf("executor is %q; it must be %q or %q", h.Executor, ExecutorBerth, ExecutorLocal)
	}
	for _, t := range []struct {
		name string
		d    *duration.Duration
	}{{"ready_timeout", h.Timings.ReadyTimeout}, {"switch_wait", h.Timings.SwitchWait}, {"body_timeout", h.Timings.BodyTimeout}, {"card_wait", h.Timings.CardWait}} {
		if t.d != nil && t.d.D() <= 0 {
			return fmt.Errorf("timings.%s is %s; it must be longer than 0", t.name, t.d.D())
		}
	}
	if h.ContainerPort != 0 && (h.ContainerPort < 1 || h.ContainerPort > 65535) {
		return fmt.Errorf("container_port is %d; it must be a port from 1 to 65535", h.ContainerPort)
	}
	for _, u := range h.Yield {
		switch {
		case goos == "darwin" && (!yieldLabel.MatchString(u) || u == LaunchdLabel):
			return fmt.Errorf("yield has %q; each entry must be the label of a launchd job, such as \"com.example.idol-demo\", other than %s", u, LaunchdLabel)
		case goos != "darwin" && (!yieldUnit.MatchString(u) || u == "vesta.service"):
			return fmt.Errorf("yield has %q; each entry must be the name of a systemd user service, such as \"idol-demo.service\", other than vesta.service", u)
		}
	}
	for _, p := range h.Images.Allow {
		if strings.TrimSuffix(strings.TrimSpace(p), "/") == "" || strings.ContainsAny(p, " @") {
			return fmt.Errorf("images.allow has %q; each entry must be a repository prefix such as \"ghcr.io/sybil-solutions\"", p)
		}
	}
	for _, f := range []struct{ name, v string }{{"gpu.memory_limit", h.GPU.MemoryLimit}, {"gpu.reserve", h.GPU.Reserve}} {
		if f.v == "" {
			continue
		}
		if _, err := units.ParseSize(f.v); err != nil {
			return fmt.Errorf("%s: %w", f.name, err)
		}
	}
	if err := h.Registry.validate(); err != nil {
		return err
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

var registryName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// validate reports the first Registry without a path, whose name is not lower-case letters, digits, ".", "_" and "-",
// is the Cookbook's, or is another's, or whose role is not RoleUpstream or RoleOwn.
func (rs Registries) validate() error {
	seen := map[string]bool{}
	for i, r := range rs {
		switch {
		case r.Path == "":
			return fmt.Errorf("registry[%d] has no path", i)
		case !registryName.MatchString(r.Name):
			return fmt.Errorf("registry[%d] is named %q; a name is lower-case letters, digits, \".\", \"_\" and \"-\", such as \"sybil\"", i, r.Name)
		case r.Name == CookbookSource:
			return fmt.Errorf("registry[%d] is named %q, which is the Cookbook's", i, r.Name)
		case seen[r.Name]:
			return fmt.Errorf("registry names %q twice", r.Name)
		case r.Role != RoleUpstream && r.Role != RoleOwn:
			return fmt.Errorf("registry %q has role %q; it must be %q or %q", r.Name, r.Role, RoleUpstream, RoleOwn)
		}
		seen[r.Name] = true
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
	if len(h.Registry) == 0 {
		h.Registry = Registries{{Name: DefaultRegistryName, Path: filepath.Join(DataDir(), "registry"), Role: RoleUpstream}}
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
