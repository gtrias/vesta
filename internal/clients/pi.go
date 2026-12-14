package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// pi writes providers.vesta in Pi's models.json. It never touches settings.json, where Pi keeps its default model.
type pi struct{ dir string }

// Pi is the Pi harness; dir is Pi's agent directory (Homes.Pi).
func Pi(dir string) Harness { return pi{dir: dir} }

func (pi) Name() string { return "pi" }

func (p pi) path() string { return filepath.Join(p.dir, "models.json") }

// piSkeleton is the file Sync starts from when models.json is absent.
const piSkeleton = "{}\n"

type piProvider struct {
	BaseURL string    `json:"baseUrl"`
	API     string    `json:"api"`
	APIKey  string    `json:"apiKey"`
	Models  []piModel `json:"models"`
}

type piModel struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Reasoning     bool     `json:"reasoning"`
	Input         []string `json:"input"`
	ContextWindow int      `json:"contextWindow"`
	MaxTokens     int      `json:"maxTokens"`
	Compat        piCompat `json:"compat"`
}

type piCompat struct {
	SupportsDeveloperRole   bool   `json:"supportsDeveloperRole"`
	MaxTokensField          string `json:"maxTokensField"`
	SupportsReasoningEffort bool   `json:"supportsReasoningEffort,omitempty"`
}

// piProviderFor is the provider block the section asks for. Pi sends its thinking level (minimal … xhigh) as
// reasoning_effort, all on the endpoint's canonical scale, and the model's Dialect applies the nearest level its engine
// honors, so no reasoningEffortMap is needed: minimal turns thinking off on a Dialect without minimal.
func piProviderFor(s Section) piProvider {
	p := piProvider{BaseURL: s.BaseURL, API: "openai-completions", APIKey: "!cat " + s.KeyPath}
	for _, m := range s.Models {
		pm := piModel{
			ID:            m.ID,
			Name:          m.Name,
			Reasoning:     m.Reasoning,
			Input:         []string{"text"},
			ContextWindow: m.ContextWindow,
			MaxTokens:     m.MaxTokens,
			Compat:        piCompat{SupportsDeveloperRole: true, MaxTokensField: "max_tokens", SupportsReasoningEffort: m.Reasoning},
		}
		if m.Vision {
			pm.Input = []string{"text", "image"}
		}
		p.Models = append(p.Models, pm)
	}
	return p
}

// Sync sets providers.vesta in models.json and removes every other vesta-* provider (see syncJSONProvider).
func (p pi) Sync(s Section) (bool, error) {
	return syncJSONProvider(p.path(), "providers", piSkeleton, piProviderFor(s))
}

// Check reports on providers.vesta, leftover vesta-* providers, settings.json's default model and the endpoint.
func (p pi) Check(s Section) ([]Finding, error) {
	out, _, err := checkJSONProvider(p.Name(), p.path(), "providers", piProviderFor(s))
	if err != nil {
		return nil, err
	}
	if f, ok := p.defaultModelFinding(s); ok {
		out = append(out, f)
	}
	return append(out, reachFinding(p.Name(), s)), nil
}

// defaultModelFinding checks settings.json's defaultProvider and defaultModel. A settings.json that is absent,
// unreadable or names no default is not a finding: the file belongs to Pi.
func (p pi) defaultModelFinding(s Section) (Finding, bool) {
	data, err := os.ReadFile(filepath.Join(p.dir, "settings.json"))
	if err != nil {
		return Finding{}, false
	}
	var st struct {
		Provider string `json:"defaultProvider"`
		Model    string `json:"defaultModel"`
	}
	if json.Unmarshal(data, &st) != nil || st.Provider == "" || st.Model == "" {
		return Finding{}, false
	}
	return modelRefFinding(p.Name(), "settings.json default", st.Provider+"/"+st.Model, s)
}
