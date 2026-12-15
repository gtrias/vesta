package cookbook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Profile is a template engine profile: a launch with ${setting} placeholders and the defaults a recipe's set may
// change. Container profiles are the Registry's (engines/); a native engine profile (kind "host") is Vesta's own
// extension of that format.
type Profile struct {
	ID         string            `json:"id"`
	Kind       string            `json:"kind"`   // "host" or "" (container)
	Engine     string            `json:"engine"` // "vllm", "basalt", ...
	Backend    string            `json:"backend"`
	Capability string            `json:"capability"` // Vesta's own, see Launch.Capability
	About      string            `json:"about"`
	Image      string            `json:"image"` // container
	Entrypoint OneOrMany         `json:"entrypoint"`
	Args       []string          `json:"args"`    // container
	Command    []string          `json:"command"` // host
	Install    string            `json:"install"` // host
	Archive    *ArchiveInstall   `json:"archive"` // host: Vesta's own, see Launch.Archive
	Python     *PythonInstall    `json:"python"`  // host: Vesta's own, see Launch.Python
	Ready      *ReadyProbe       `json:"ready"`   // host: Vesta's own, see Launch.Ready
	Env        map[string]string `json:"env"`
	Port       int               `json:"port"`
	Shm        string            `json:"shm"`
	Cache      string            `json:"cache"`      // container; Vesta's own field, as on frozen launches
	WeightsAt  string            `json:"weights_at"` // container: where the recipe's weights are mounted
	// WeightsFiles, Vesta's own, are the files of the recipe's weights the container reads, as fnmatch patterns with
	// ${setting} expanded (one that expands to "" is dropped): vesta install fetches only them. None is the whole
	// revision.
	WeightsFiles []string `json:"weights_files"`
	AdapterAt    string   `json:"adapter_at"` // container: where a recipe's LoRA adapter weights are mounted
	// AdapterArgs are appended to a container's arguments when its recipe has an adapter; ${adapter} is the adapter's
	// path under AdapterAt. A profile without them takes no adapter.
	AdapterArgs []string       `json:"adapter_args"`
	APIKey      *APIKey        `json:"api_key"` // Vesta's own: how the engine is told to require a key; nil starts it open
	Weights     []Weights      `json:"weights"` // host: the profile's own weights, verbatim
	Config      []string       `json:"config"`  // container: config file lines
	ConfigAt    string         `json:"config_at"`
	Defaults    map[string]any `json:"-"` // every setting a recipe may change, numbers as json.Number
	Raw         map[string]any `json:"-"` // the file as decoded with UseNumber, for Pin and needs
}

// parseProfile decodes a template profile into the struct, and into Raw with numbers kept as json.Number.
func parseProfile(b []byte) (Profile, error) {
	var p Profile
	if err := json.Unmarshal(b, &p); err != nil {
		return Profile{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&p.Raw); err != nil {
		return Profile{}, err
	}
	p.Defaults, _ = p.Raw["defaults"].(map[string]any)
	return p, nil
}

// Settings returns the value of every setting for r: the profile's defaults overlaid with r's set.
func (p Profile) Settings(r Recipe) map[string]any {
	s := make(map[string]any, len(p.Defaults)+len(r.Set))
	maps.Copy(s, p.Defaults)
	maps.Copy(s, r.Set)
	return s
}

// Pin returns the profile's full pin, as lab.py pin() computes it: the image digest for a container, the sha256 of
// the launch fields for a host program (its command pinned with the ${setting} placeholders unexpanded).
func (p Profile) Pin() (string, error) { return pinRaw(p.ID, p.Raw) }

// Render returns the launch r runs on this profile, as lab.py render() builds it, plus r's LoRA adapter when it has
// one: adapter_args after the arguments and the adapter's weights after the recipe's. card is r's card; only its
// unified-memory flag matters.
func (p Profile) Render(r Recipe, card Card) (Launch, error) {
	fail := func(err error) (Launch, error) { return Launch{}, fmt.Errorf("profile %s: %w", p.ID, err) }
	if r.Adapter != nil && !p.TakesAdapter() {
		return fail(errors.New(noAdapter))
	}
	s := p.Settings(r)
	values, err := templateValues(s, r.Weights)
	if err != nil {
		return fail(err)
	}
	if p.Kind == "host" && (p.Archive != nil || p.Python != nil) {
		values["engine"] = "${engine}" // vesta fills it in at start, with the directory the archive or environment is in
	}
	if err := p.APIKey.Check(p.Kind); err != nil {
		return fail(err)
	}
	l := Launch{ID: p.ID, Kind: p.Kind, Engine: p.Engine, Backend: p.Backend, Capability: p.Capability, Port: p.Port, Vision: truthy(s["vision"]),
		APIKey: p.APIKey}
	if l.Ctx, err = settingInt(s["ctx"]); err != nil {
		return fail(fmt.Errorf("setting ctx: %w", err))
	}
	if l.Seqs, err = settingInt(s["seqs"]); err != nil {
		return fail(fmt.Errorf("setting seqs: %w", err))
	}
	if l.Env, err = substituteEach(p.Env, values); err != nil {
		return fail(fmt.Errorf("env %w", err))
	}
	needs, err := renderNeeds(p.Raw["needs"], values)
	if err != nil {
		return fail(err)
	}
	if needs != nil {
		l.Raw = map[string]any{"needs": needs}
	}
	if p.Kind == "host" {
		if len(p.Config) > 0 {
			return fail(errors.New("config is for container profiles; a native engine profile takes none"))
		}
		if p.Archive != nil && p.Python != nil {
			return fail(errors.New("a native engine profile is an archive or a Python environment, not both"))
		}
		if l.Command, err = expandArgs(p.Command, values); err != nil {
			return fail(fmt.Errorf("command: %w", err))
		}
		l.Install, l.Archive, l.Python, l.Ready, l.Weights = p.Install, p.Archive, p.Python, p.Ready, p.Weights
		return l, nil
	}
	if l.Args, err = expandArgs(p.Args, values); err != nil {
		return fail(fmt.Errorf("args: %w", err))
	}
	var adapter []Weights
	if r.Adapter != nil {
		w, args, err := p.adapter(*r.Adapter, values)
		if err != nil {
			return fail(err)
		}
		l.Args, adapter = append(l.Args, args...), []Weights{w}
	}
	if p.Engine == "vllm" && p.Backend == "nvidia" && card.Match.UnifiedMemory &&
		!hasFlag(l.Args, "--safetensors-load-strategy") {
		l.Args = append(l.Args, "--safetensors-load-strategy", "eager")
	}
	l.Image, l.Entrypoint, l.Shm, l.Cache = p.Image, p.Entrypoint, p.Shm, p.Cache
	at, err := substitute(p.WeightsAt, values)
	if err != nil {
		return fail(fmt.Errorf("weights_at: %w", err))
	}
	var files OneOrMany
	for _, f := range p.WeightsFiles {
		v, err := substitute(f, values)
		if err != nil {
			return fail(fmt.Errorf("weights_files: %w", err))
		}
		if v != "" {
			files = append(files, v)
		}
	}
	if len(p.WeightsFiles) > 0 && len(files) == 0 {
		return fail(errors.New("weights_files all expand to nothing, which would take the whole revision"))
	}
	repo, rev, _ := strings.Cut(r.Weights, "@") // templateValues checked the form
	l.Weights = append([]Weights{{Repo: repo, Revision: rev, At: at, Layout: "dir", Files: files}}, adapter...)
	if len(p.Config) > 0 {
		lines := make([]string, len(p.Config))
		for i, line := range p.Config {
			if lines[i], err = substitute(line, values); err != nil {
				return fail(fmt.Errorf("config: %w", err))
			}
		}
		l.Config = &LaunchConfig{At: p.ConfigAt, Text: strings.Join(lines, "\n") + "\n"}
	}
	return l, nil
}

// TakesAdapter reports whether a recipe on p may apply a LoRA adapter: p is a container template with adapter_args.
func (p Profile) TakesAdapter() bool { return p.Kind != "host" && len(p.AdapterArgs) > 0 }

// adapter returns the weights entry that mounts a at the profile's adapter_at, and adapter_args with ${adapter} set to
// a's path there.
func (p Profile) adapter(a Adapter, values map[string]string) (Weights, []string, error) {
	if err := a.check(); err != nil {
		return Weights{}, nil, err
	}
	if !path.IsAbs(p.AdapterAt) {
		return Weights{}, nil, fmt.Errorf("adapter_at %q: want an absolute path inside the container", p.AdapterAt)
	}
	with := maps.Clone(values)
	with["adapter"] = path.Join(p.AdapterAt, a.Path)
	args, err := expandArgs(p.AdapterArgs, with)
	if err != nil {
		return Weights{}, nil, fmt.Errorf("adapter_args: %w", err)
	}
	repo, rev, _ := strings.Cut(a.Weights, "@") // check checked the form
	return Weights{Repo: repo, Revision: rev, At: p.AdapterAt, Layout: "dir", Files: OneOrMany{a.Path}}, args, nil
}

// renderNeeds is lab.py's needs for an offload profile: every string need but fast_storage substituted and read as a
// number of GiB. It is nil when the profile states none.
func renderNeeds(raw any, values map[string]string) (map[string]any, error) {
	needs, _ := raw.(map[string]any)
	if needs == nil {
		return nil, nil
	}
	out := make(map[string]any, len(needs))
	for k, v := range needs {
		str, ok := v.(string)
		if !ok || k == "fast_storage" {
			out[k] = v
			continue
		}
		t, err := substitute(str, values)
		if err != nil {
			return nil, fmt.Errorf("needs.%s: %w", k, err)
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return nil, fmt.Errorf("needs.%s = %q: %w", k, t, err)
		}
		out[k] = json.Number(strconv.FormatFloat(f, 'f', -1, 64))
	}
	return out, nil
}

// hasFlag reports whether args holds flag, alone or as "flag=value".
func hasFlag(args []string, flag string) bool {
	return slices.ContainsFunc(args, func(a string) bool { return a == flag || strings.HasPrefix(a, flag+"=") })
}
