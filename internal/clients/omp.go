package clients

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// omp edits only providers.vesta in <home>/models.yml, and removes any other providers.vesta-* that an older Vesta
// or a hand left there (see syncYAMLProvider). It also owns <home>/extensions/vesta.ts, which asks Vesta for the
// model of each Role the Cookbook claims and reports omp's Provider calls (ADR 0013).
type omp struct{ home string }

// Omp is the omp harness; home is omp's agent directory (OmpHome()).
func Omp(home string) Harness { return omp{home: home} }

func (omp) Name() string { return "omp" }

func (o omp) modelsPath() string { return filepath.Join(o.home, "models.yml") }
func (o omp) configPath() string { return filepath.Join(o.home, "config.yml") }
func (o omp) extensionPath() string {
	return filepath.Join(o.home, "extensions", "vesta.ts")
}

//go:embed omp_extension.ts
var ompExtension []byte

// extensionFor is the extension the host config asks for: the embedded source with the endpoint's base URL and the
// Client's key file filled in.
func extensionFor(s Section) []byte {
	q := func(v string) []byte { b, _ := json.Marshal(v); return b }
	out := bytes.Replace(ompExtension, []byte("__VESTA_BASE_URL__"), q(s.BaseURL), 1)
	return bytes.Replace(out, []byte("__VESTA_KEY_FILE__"), q(s.KeyPath), 1)
}

// providerKey is the one provider Vesta writes in models.yml; stalePrefix marks providers Vesta owns and removes.
const (
	providerKey = "vesta"
	stalePrefix = "vesta-"
)

type ompProvider struct {
	BaseURL string     `yaml:"baseUrl"`
	API     string     `yaml:"api"`
	APIKey  string     `yaml:"apiKey"`
	Models  []ompModel `yaml:"models"`
}

type ompModel struct {
	ID            string       `yaml:"id"`
	Name          string       `yaml:"name"`
	Reasoning     bool         `yaml:"reasoning"`
	Thinking      *ompThinking `yaml:"thinking,omitempty"`
	Input         []string     `yaml:"input"`
	ContextWindow int          `yaml:"contextWindow"`
	MaxTokens     int          `yaml:"maxTokens"`
	Compat        ompCompat    `yaml:"compat"`
}

type ompThinking struct {
	Mode           string   `yaml:"mode"`
	Efforts        []string `yaml:"efforts"`
	DefaultLevel   string   `yaml:"defaultLevel"`
	RequiresEffort bool     `yaml:"requiresEffort"`
}

type ompCompat struct {
	SupportsDeveloperRole   bool              `yaml:"supportsDeveloperRole"`
	SupportsReasoningEffort bool              `yaml:"supportsReasoningEffort,omitempty"`
	ThinkingFormat          string            `yaml:"thinkingFormat,omitempty"`
	MaxTokensField          string            `yaml:"maxTokensField"`
	ReasoningEffortMap      map[string]string `yaml:"reasoningEffortMap,omitempty"`
}

// providerFor is the provider block the host config asks for.
func providerFor(s Section) ompProvider {
	p := ompProvider{
		BaseURL: s.BaseURL,
		API:     "openai-completions",
		APIKey:  "!cat " + s.KeyPath,
	}
	for _, m := range s.Models {
		om := ompModel{
			ID:            m.ID,
			Name:          m.Name,
			Reasoning:     m.Reasoning,
			Input:         []string{"text"},
			ContextWindow: m.ContextWindow,
			MaxTokens:     m.MaxTokens,
			Compat:        ompCompat{SupportsDeveloperRole: true, MaxTokensField: "max_tokens"},
		}
		if m.Vision {
			om.Input = []string{"text", "image"}
		}
		if m.Reasoning {
			// Thinking off is the "minimal" level, which the engine sees as reasoning_effort "none". The section's own
			// "minimal" is therefore dropped from the list, and requiresEffort false lets off be chosen.
			efforts := []string{"minimal"}
			for _, e := range m.Efforts {
				if e != "minimal" {
					efforts = append(efforts, e)
				}
			}
			om.Thinking = &ompThinking{Mode: "effort", Efforts: efforts, DefaultLevel: m.DefaultEffort, RequiresEffort: false}
			om.Compat.SupportsReasoningEffort = true
			om.Compat.ThinkingFormat = "openai"
			om.Compat.ReasoningEffortMap = map[string]string{"minimal": "none"}
		}
		p.Models = append(p.Models, om)
	}
	return p
}

// Sync replaces providers.vesta in models.yml (adding it if absent), removes every other vesta-* provider and those
// written under the old name, writes extensions/vesta.ts and deletes the old extensions/llamos.ts. It returns false
// when no file would change. Before a change to models.yml, the current file is copied to models.yml.<stamp>.bak
// beside it, and the oldest backups of that form are pruned. The file keeps its mode (0600 for a new file).
func (o omp) Sync(s Section) (bool, error) {
	changed, err := syncYAMLProvider(o.modelsPath(), providerFor(s))
	if err != nil {
		return false, err
	}
	removed, err := o.removeOldExtension()
	if err != nil {
		return changed, err
	}
	changed = changed || removed
	want := extensionFor(s)
	if have, err := os.ReadFile(o.extensionPath()); err == nil && bytes.Equal(have, want) {
		return changed, nil
	}
	if err := os.MkdirAll(filepath.Dir(o.extensionPath()), 0o755); err != nil {
		return changed, err
	}
	target, err := configTarget(o.extensionPath()) // a symlinked extension stays a link; its target is rewritten
	if err != nil {
		return changed, err
	}
	return true, atomicfile.Write(target, want, 0o644)
}

// Check reports whether models.yml and extensions/vesta.ts match the section, whether the endpoint answers, and
// whether config.yml names a model that is missing from a provider models.yml defines (or from a vesta-* provider).
// Built-in providers such as anthropic are not checked, and providers this package does not write are not parsed
// beyond their model ids.
func (o omp) Check(s Section) ([]Finding, error) {
	providers, err := readProviders(o.modelsPath())
	if err != nil {
		return nil, err
	}
	vesta, ok := providers[providerKey]
	out := providerFindings("omp", "models.yml", ok, ok && sameYAML(vesta, providerFor(s)), maps.Keys(providers))
	switch have, err := os.ReadFile(o.extensionPath()); {
	case errors.Is(err, os.ErrNotExist):
		out = append(out, Finding{Level: LevelError, Harness: "omp", Message: "extensions/vesta.ts missing; run vesta clients sync"})
	case err != nil:
		return nil, err
	case !bytes.Equal(have, extensionFor(s)):
		out = append(out, Finding{Level: LevelError, Harness: "omp", Message: "extensions/vesta.ts differs from this vesta; run vesta clients sync"})
	default:
		out = append(out, Finding{Level: LevelOK, Harness: "omp", Message: "extensions/vesta.ts matches this vesta"})
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(o.extensionPath()), oldExtension)); err == nil {
		out = append(out, Finding{Level: LevelError, Harness: "omp", Message: "extensions/" + oldExtension + " is left from the old name; run vesta clients sync"})
	}
	refs, err := configRefs(o.configPath())
	if err != nil {
		return nil, err
	}
	for _, r := range refs {
		prov, model, _ := strings.Cut(r, "/")
		pn, defined := providers[prov]
		if isOldProvider(prov) {
			out = append(out, Finding{Level: LevelWarn, Harness: "omp",
				Message: fmt.Sprintf("config.yml uses %s, the provider's old name; run vesta clients rename-roles", r)})
			continue
		}
		if !defined && prov != providerKey && !isStale(prov) {
			continue
		}
		if prov == providerKey && !s.Served[model] {
			out = append(out, Finding{Level: LevelWarn, Harness: "omp",
				Message: fmt.Sprintf("config.yml uses %s, which %s does not serve", r, providerKey)})
			continue
		}
		missing := true
		if defined {
			ids, ok := providerModels(pn)
			missing = ok && !ids[model]
		}
		if missing {
			out = append(out, Finding{Level: LevelWarn, Harness: "omp", Message: fmt.Sprintf("config.yml uses %s, which is not in models.yml", r)})
		}
	}
	out = append(out, reachFinding("omp", s))
	return out, nil
}

// providerModels returns the model ids a provider in models.yml defines. ok is false when its model list cannot
// be read; the caller then does not report on it.
func providerModels(n yaml.Node) (ids map[string]bool, ok bool) {
	var p struct {
		Models []struct {
			ID string `yaml:"id"`
		} `yaml:"models"`
	}
	if err := n.Decode(&p); err != nil {
		return nil, false
	}
	ids = make(map[string]bool, len(p.Models))
	for _, m := range p.Models {
		ids[m.ID] = true
	}
	return ids, true
}

// configRefs returns the "provider/model" strings in config.yml's modelRoles and modelTags, without any ":selector"
// suffix, sorted and without duplicates.
func configRefs(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg struct {
		ModelRoles map[string]any `yaml:"modelRoles"`
		ModelTags  map[string]any `yaml:"modelTags"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("config.yml: %w", err)
	}
	var refs []string
	collectRefs(cfg.ModelRoles, &refs)
	collectRefs(cfg.ModelTags, &refs)
	slices.Sort(refs)
	return slices.Compact(refs), nil
}

func collectRefs(v any, refs *[]string) {
	switch x := v.(type) {
	case string:
		prov, model, ok := strings.Cut(x, "/")
		if !ok {
			return
		}
		model, _, _ = strings.Cut(model, ":") // "provider/model:selector", e.g. :auto or :high
		*refs = append(*refs, prov+"/"+model)
	case []any:
		for _, e := range x {
			collectRefs(e, refs)
		}
	case map[string]any:
		for _, e := range x {
			collectRefs(e, refs)
		}
	}
}
