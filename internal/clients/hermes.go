package clients

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// hermes writes providers.vesta in Hermes Agent's config.yaml and removes any providers.vesta-* (see
// syncYAMLProvider). The default model (model.default, model.provider), model_aliases and fallback_model stay the
// user's.
type hermes struct{ home string }

// Hermes is the Hermes Agent harness; home is Hermes's home directory (Homes.Hermes).
func Hermes(home string) Harness { return hermes{home: home} }

func (hermes) Name() string { return "hermes" }

func (h hermes) path() string { return filepath.Join(h.home, "config.yaml") }

// hermesProvider is a Hermes named custom provider. key_cmd runs through a shell; BuildSection refuses key paths with
// characters a shell would read. discover_models is off: the section lists exactly what the endpoint serves, with the
// context each model runs at.
type hermesProvider struct {
	API            string                 `yaml:"api"`
	Transport      string                 `yaml:"transport"`
	KeyCmd         string                 `yaml:"key_cmd"`
	DefaultModel   string                 `yaml:"default_model"`
	DiscoverModels bool                   `yaml:"discover_models"`
	Models         map[string]hermesModel `yaml:"models"`
}

// hermesModel carries what Hermes cannot learn from the endpoint. Hermes sends its reasoning_effort level unchanged to
// a custom endpoint and the model's Dialect applies the nearest level its engine honors, so no effort list is needed.
// supports_vision false makes Hermes describe an image with its vision tool instead of sending it.
type hermesModel struct {
	ContextLength  int  `yaml:"context_length"`
	SupportsVision bool `yaml:"supports_vision"`
}

// hermesProviderFor is the provider block the section asks for.
func hermesProviderFor(s Section) hermesProvider {
	p := hermesProvider{
		API:       s.BaseURL,
		Transport: "chat_completions",
		KeyCmd:    "cat " + s.KeyPath,
		Models:    make(map[string]hermesModel, len(s.Models)),
	}
	if len(s.Models) > 0 {
		p.DefaultModel = s.Primary().ID
	}
	for _, m := range s.Models {
		p.Models[m.ID] = hermesModel{ContextLength: m.ContextWindow, SupportsVision: m.Vision}
	}
	return p
}

// Sync replaces providers.vesta in config.yaml (adding it if absent) and removes every other vesta-* provider. It
// returns false when the file would not change.
func (h hermes) Sync(s Section) (bool, error) {
	return syncYAMLProvider(h.path(), hermesProviderFor(s))
}

// Check reports on providers.vesta, leftover vesta-* providers, the model settings that name a vesta model it does
// not serve, and the endpoint.
func (h hermes) Check(s Section) ([]Finding, error) {
	providers, err := readProviders(h.path())
	if err != nil {
		return nil, err
	}
	got, ok := providers[providerKey]
	out := providerFindings("hermes", "config.yaml", ok, ok && sameYAML(got, hermesProviderFor(s)), maps.Keys(providers))
	refs, err := hermesModelRefs(h.path())
	if err != nil {
		return nil, err
	}
	for _, r := range refs {
		if f, ok := modelRefFinding("hermes", r.setting, r.ref, s); ok {
			out = append(out, f)
		}
	}
	return append(out, reachFinding("hermes", s)), nil
}

// hermesRef is one model setting in config.yaml: where it is, and the "provider/model" it names.
type hermesRef struct{ setting, ref string }

// hermesSetting is a config.yaml mapping that names a model by provider and id.
type hermesSetting struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
	Default  string `yaml:"default"` // model.default
}

// hermesModelRefs returns the provider/model pairs config.yaml's model, model_aliases and fallback_model name. A
// named custom provider may be written "custom:<name>". A setting of another shape (an older Hermes's bare model
// string), or without both a provider and a model, is skipped: the file belongs to Hermes.
func hermesModelRefs(path string) ([]hermesRef, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		Model         yaml.Node `yaml:"model"`
		ModelAliases  yaml.Node `yaml:"model_aliases"`
		FallbackModel yaml.Node `yaml:"fallback_model"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("config.yaml: %w", err)
	}
	var refs []hermesRef
	add := func(setting string, n *yaml.Node) {
		var st hermesSetting
		if n.Kind != yaml.MappingNode || n.Decode(&st) != nil {
			return
		}
		provider, model := strings.TrimPrefix(st.Provider, "custom:"), cmp.Or(st.Model, st.Default)
		if provider != "" && model != "" {
			refs = append(refs, hermesRef{setting: "config.yaml " + setting, ref: provider + "/" + model})
		}
	}
	add("model", &cfg.Model)
	if cfg.ModelAliases.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(cfg.ModelAliases.Content); i += 2 {
			add("model_aliases."+cfg.ModelAliases.Content[i].Value, cfg.ModelAliases.Content[i+1])
		}
	}
	add("fallback_model", &cfg.FallbackModel)
	return refs, nil
}
