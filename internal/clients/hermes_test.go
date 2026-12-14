package clients

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// hermesInput is shaped like the user's ~/.hermes/config.yaml: model settings before providers, a foreign provider, a
// stale vesta-* provider with its comment, and Hermes's own sections and comments after providers.
const hermesInput = `model:
  default: anthropic/claude-opus-4.6
  provider: auto
  base_url: https://openrouter.ai/api/v1
providers:
  llama-server-docker:
    base_url: http://127.0.0.1:11434/v1
    key_env: ""
  # written by an older Vesta
  vesta-alpaca:
    api: http://127.0.0.1:7700/v1
model_aliases:
  swift:
    model: swift-qwen38-27b
    provider: llama-server-docker
database:
  journal_mode: wal

# ── Fallback Model ──
# fallback_model:
#   provider: openrouter
`

func TestHermesSyncReplacesVestaAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(hermesInput), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://127.0.0.1:7700/v1", "/k/hermes.key")
	if changed, err := Hermes(dir).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	raw, _ := os.ReadFile(path)
	var cfg struct {
		Providers map[string]yaml.Node `yaml:"providers"`
	}
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("config.yaml is not YAML: %v\n%s", err, raw)
	}
	if len(cfg.Providers) != 2 || !sameYAML(cfg.Providers["vesta"], hermesProviderFor(s)) {
		t.Fatalf("providers:\n%s", raw)
	}
	// Everything but the stale provider and its comment is kept byte for byte.
	before, after, ok := strings.Cut(hermesInput, "  # written by an older Vesta\n  vesta-alpaca:\n    api: http://127.0.0.1:7700/v1\n")
	if !ok || !strings.HasPrefix(string(raw), before+"  vesta:\n") || !strings.HasSuffix(string(raw), after) {
		t.Fatalf("foreign bytes changed:\n%s", raw)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
	if changed, err := Hermes(dir).Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
}

// What Hermes reads: its normalizer takes api, transport, key_cmd and default_model, and per model context_length and
// supports_vision. The key stays in its file.
func TestHermesProviderEntries(t *testing.T) {
	p := hermesProviderFor(testSection("http://h:7700/v1", "/k/hermes.key"))
	if p.API != "http://h:7700/v1" || p.Transport != "chat_completions" || p.KeyCmd != "cat /k/hermes.key" ||
		p.DefaultModel != "inkling" || p.DiscoverModels || len(p.Models) != 2 {
		t.Fatalf("provider = %+v", p)
	}
	if p.Models["inkling"] != (hermesModel{ContextLength: 262144}) ||
		p.Models["coder-3d"] != (hermesModel{ContextLength: 65536, SupportsVision: true}) {
		t.Fatalf("models = %+v", p.Models)
	}
}

func TestHermesCheck(t *testing.T) {
	baseURL, keyPath := ompTestServer(t)
	s := testSection(baseURL, keyPath)
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	h := Hermes(dir)
	if err := os.WriteFile(path, []byte(hermesInput), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err := h.Check(s)
	if err != nil || !hasFinding(fs, "error", "vesta missing from config.yaml") ||
		!hasFinding(fs, "warn", "leftover provider vesta-alpaca") {
		t.Fatalf("before sync: %+v, %v", fs, err)
	}

	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "ok", "vesta matches the host config") || hasFinding(fs, "warn", "") ||
		!hasFinding(fs, "ok", "endpoint answers") {
		t.Fatalf("after sync: %+v, %v", fs, err)
	}

	raw, _ := os.ReadFile(path)
	cfg := strings.Replace(string(raw), "  default: anthropic/claude-opus-4.6\n  provider: auto\n",
		"  default: gone\n  provider: custom:vesta\n", 1)
	cfg = strings.Replace(cfg, "    provider: llama-server-docker\n", "    provider: vesta-alpaca\n", 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "warn", "config.yaml model uses vesta/gone, which vesta does not serve") ||
		!hasFinding(fs, "warn", "config.yaml model_aliases.swift uses vesta-alpaca/swift-qwen38-27b, a leftover provider") {
		t.Fatalf("stale model settings: %+v, %v", fs, err)
	}

	// An older Hermes's bare model string is not a setting Vesta reads.
	cfg = strings.Replace(cfg, "model:\n  default: gone\n  provider: custom:vesta\n  base_url: https://openrouter.ai/api/v1\n",
		"model: anthropic/claude-opus-4.6\n", 1)
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if fs, err = h.Check(s); err != nil || hasFinding(fs, "warn", "config.yaml model uses") {
		t.Fatalf("bare model string: %+v, %v", fs, err)
	}
}
