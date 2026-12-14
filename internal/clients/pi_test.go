package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const piInput = `{
  "providers": {
    "llama-server": {
      "baseUrl": "http://127.0.0.1:11434/v1",
      "api": "openai-completions",
      "models": [{ "id": "qwen38-27b" }]
    },
    "vesta-alpaca": {
      "baseUrl": "http://127.0.0.1:7700/v1",
      "models": []
    }
  }
}
`

func TestPiSyncReplacesVestaAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.json")
	if err := os.WriteFile(path, []byte(piInput), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://127.0.0.1:7700/v1", "/k/pi.key")
	if changed, err := Pi(dir).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	raw, _ := os.ReadFile(path)
	var f struct {
		Providers map[string]json.RawMessage `json:"providers"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("models.json is not JSON: %v\n%s", err, raw)
	}
	if len(f.Providers) != 2 || f.Providers["llama-server"] == nil || !sameJSON(f.Providers["vesta"], piProviderFor(s)) {
		t.Fatalf("providers:\n%s", raw)
	}
	kept := "\"llama-server\": {\n      \"baseUrl\": \"http://127.0.0.1:11434/v1\",\n      \"api\": \"openai-completions\",\n      \"models\": [{ \"id\": \"qwen38-27b\" }]\n    }"
	if !strings.Contains(string(raw), kept) {
		t.Fatalf("foreign provider bytes changed:\n%s", raw)
	}
	if changed, err := Pi(dir).Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
}

func TestPiSyncCreatesFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agent")
	s := testSection("http://127.0.0.1:7700/v1", "/k/pi.key")
	if changed, err := Pi(dir).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "{\n  \"providers\": {\n    \"vesta\": {\n      \"baseUrl\": ") {
		t.Fatalf("new file:\n%s", raw)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "models.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestPiProviderEntries(t *testing.T) {
	p := piProviderFor(testSection("http://h:7700/v1", "/k/pi.key"))
	if p.BaseURL != "http://h:7700/v1" || p.API != "openai-completions" || p.APIKey != "!cat /k/pi.key" || len(p.Models) != 2 {
		t.Fatalf("provider = %+v", p)
	}
	ink, coder := p.Models[0], p.Models[1]
	if ink.ID != "inkling" || !ink.Reasoning || !reflect.DeepEqual(ink.Input, []string{"text"}) ||
		ink.ContextWindow != 262144 || ink.MaxTokens != 32768 ||
		ink.Compat != (piCompat{SupportsDeveloperRole: true, MaxTokensField: "max_tokens", SupportsReasoningEffort: true}) {
		t.Fatalf("inkling = %+v", ink)
	}
	if coder.ID != "coder-3d" || coder.Reasoning || !reflect.DeepEqual(coder.Input, []string{"text", "image"}) ||
		coder.Compat != (piCompat{SupportsDeveloperRole: true, MaxTokensField: "max_tokens"}) {
		t.Fatalf("coder-3d = %+v", coder)
	}
}

func TestPiCheck(t *testing.T) {
	baseURL, keyPath := ompTestServer(t)
	s := testSection(baseURL, keyPath)
	dir := t.TempDir()
	h := Pi(dir)
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(piInput), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err := h.Check(s)
	if err != nil || !hasFinding(fs, "error", "vesta missing from models.json") ||
		!hasFinding(fs, "warn", "leftover provider vesta-alpaca") {
		t.Fatalf("before sync: %+v, %v", fs, err)
	}

	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(settings, []byte(`{"defaultProvider": "vesta", "defaultModel": "gone"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "ok", "vesta matches the host config") ||
		!hasFinding(fs, "warn", "settings.json default uses vesta/gone, which vesta does not serve") ||
		!hasFinding(fs, "ok", "endpoint answers") {
		t.Fatalf("after sync: %+v, %v", fs, err)
	}

	if err := os.WriteFile(settings, []byte(`{"defaultProvider": "zai", "defaultModel": "glm-5.1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if fs, err = h.Check(s); err != nil || hasFinding(fs, "warn", "") {
		t.Fatalf("foreign default: %+v, %v; want no warning", fs, err)
	}
}
