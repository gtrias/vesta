package clients

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// openCode writes provider.vesta in OpenCode's opencode.jsonc (or opencode.json). It never touches the default models (model,
// small_model) or any other key.
type openCode struct{ dir string }

// OpenCode is the OpenCode harness; dir is OpenCode's config directory (Homes.OpenCode).
func OpenCode(dir string) Harness { return openCode{dir: dir} }

func (openCode) Name() string { return "opencode" }

// openCodeFiles are the global config files OpenCode merges, lowest precedence first: config.json, then
// opencode.json, then opencode.jsonc, whose keys win (opencode v1.19.3, packages/opencode/src/config/config.ts, the
// three loadFile calls on Global.Path.config; globalConfigFile there also lists opencode.jsonc first).
var openCodeFiles = []string{"config.json", "opencode.json", "opencode.jsonc"}

// path is the config file Sync edits: the one OpenCode lets win, opencode.jsonc when it exists (a dangling link
// counts), else opencode.json when that exists, else opencode.json, which Sync creates. A vesta block written to
// opencode.json would lose to a stale one in opencode.jsonc. OpenCode reads both as JSONC, so Vesta edits either in
// place.
func (o openCode) path() string {
	commented := filepath.Join(o.dir, "opencode.jsonc")
	if _, err := os.Lstat(commented); err == nil {
		return commented
	}
	return filepath.Join(o.dir, "opencode.json")
}

// shadowedFindings warns about a provider vesta or vesta-* in a config file other than path: OpenCode merges it
// under (or, for a stale name, beside) the file Sync writes, so its models and fields would still reach the picker.
// Files that are absent or not valid JSONC are skipped: they are not Vesta's to report on.
func (o openCode) shadowedFindings() []Finding {
	var out []Finding
	for _, name := range openCodeFiles {
		path := filepath.Join(o.dir, name)
		if name == filepath.Base(o.path()) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		view, err := strictView(data)
		if err != nil {
			continue
		}
		var top struct {
			Provider map[string]json.RawMessage `json:"provider"`
		}
		if json.Unmarshal(view, &top) != nil {
			continue
		}
		for _, p := range slices.Sorted(maps.Keys(top.Provider)) {
			if p == providerKey || isStale(p) {
				out = append(out, Finding{Level: LevelWarn, Harness: o.Name(), Message: fmt.Sprintf(
					"provider %s also in %s, which OpenCode merges with %s (opencode.jsonc wins); remove it there",
					p, name, filepath.Base(o.path()))})
			}
		}
	}
	return out
}

// openCodeSkeleton is the file Sync starts from when opencode.json is absent.
const openCodeSkeleton = "{\n  \"$schema\": \"https://opencode.ai/config.json\"\n}\n"

type ocProvider struct {
	NPM     string             `json:"npm"`
	Name    string             `json:"name"`
	Options ocOptions          `json:"options"`
	Models  map[string]ocModel `json:"models"`
}

type ocOptions struct {
	BaseURL string `json:"baseURL"`
	APIKey  string `json:"apiKey"`
}

type ocModel struct {
	Name       string              `json:"name"`
	Reasoning  bool                `json:"reasoning"`
	ToolCall   bool                `json:"tool_call"`
	Attachment bool                `json:"attachment"`
	Modalities ocModalities        `json:"modalities"`
	Limit      ocLimit             `json:"limit"`
	Options    *ocEffort           `json:"options,omitempty"`
	Variants   map[string]ocEffort `json:"variants,omitempty"`
}

type ocModalities struct {
	Input  []string `json:"input"`
	Output []string `json:"output"`
}

type ocLimit struct {
	Context int `json:"context"`
	Output  int `json:"output"`
}

// ocEffort is a model's request options: the reasoning effort @ai-sdk/openai-compatible sends as reasoning_effort.
type ocEffort struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

// openCodeProviderFor is the provider block the section asks for. A reasoning model sends its default effort and has
// one variant per effort level, "none" (thinking off) included, which `--variant` and the model picker select.
func openCodeProviderFor(s Section) ocProvider {
	p := ocProvider{
		NPM:     "@ai-sdk/openai-compatible",
		Name:    "Vesta",
		Options: ocOptions{BaseURL: s.BaseURL, APIKey: "{file:" + s.KeyPath + "}"},
		Models:  make(map[string]ocModel, len(s.Models)),
	}
	for _, m := range s.Models {
		om := ocModel{
			Name:       m.Name,
			Reasoning:  m.Reasoning,
			ToolCall:   true,
			Attachment: m.Vision,
			Modalities: ocModalities{Input: []string{"text"}, Output: []string{"text"}},
			Limit:      ocLimit{Context: m.ContextWindow, Output: m.MaxTokens},
		}
		if m.Vision {
			om.Modalities.Input = []string{"text", "image"}
		}
		if m.Reasoning {
			om.Options = &ocEffort{ReasoningEffort: m.DefaultEffort}
			om.Variants = map[string]ocEffort{"none": {ReasoningEffort: "none"}}
			for _, e := range m.Efforts {
				om.Variants[e] = ocEffort{ReasoningEffort: e}
			}
		}
		p.Models[m.ID] = om
	}
	return p
}

// Sync sets provider.vesta in the config file (see path) and removes every other vesta-* provider (see
// syncJSONProvider). Comments and trailing commas in opencode.json or opencode.jsonc stay where they are.
func (o openCode) Sync(s Section) (bool, error) {
	return syncJSONProvider(o.path(), "provider", openCodeSkeleton, openCodeProviderFor(s))
}

// Check reports on provider.vesta, leftover vesta-* providers, the default models (model, small_model) and the
// endpoint.
func (o openCode) Check(s Section) ([]Finding, error) {
	out, top, err := checkJSONProvider(o.Name(), o.path(), "provider", openCodeProviderFor(s))
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"model", "small_model"} {
		var ref string
		if raw, ok := top[key]; ok && json.Unmarshal(raw, &ref) == nil {
			if f, ok := modelRefFinding(o.Name(), filepath.Base(o.path())+" "+key, ref, s); ok {
				out = append(out, f)
			}
		}
	}
	out = append(out, o.shadowedFindings()...)
	return append(out, reachFinding(o.Name(), s)), nil
}
