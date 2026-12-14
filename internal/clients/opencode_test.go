package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const openCodeInput = `{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "vesta-vicuna": {
      "npm": "@ai-sdk/openai-compatible",
      "options": { "baseURL": "http://127.0.0.1:7700/v1" }
    },
    "ninfer": {
      "options": { "baseURL": "http://127.0.0.1:11434/v1" }
    }
  },
  "model": "vesta-vicuna/qwen",
  "mcp": { "x": { "type": "local", "command": ["x"] } }
}
`

// readOpenCodeProviders decodes opencode.json's provider map.
func readOpenCodeProviders(t *testing.T, path string) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Provider map[string]json.RawMessage `json:"provider"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("opencode.json is not JSON: %v\n%s", err, raw)
	}
	return f.Provider
}

func TestOpenCodeSyncReplacesVestaAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(path, []byte(openCodeInput), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // explicit: the umask may have narrowed WriteFile's mode
		t.Fatal(err)
	}
	s := testSection("http://127.0.0.1:7700/v1", "/k/opencode.key")
	changed, err := OpenCode(dir).Sync(s)
	if err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	provs := readOpenCodeProviders(t, path)
	if len(provs) != 2 || provs["ninfer"] == nil || provs["vesta"] == nil {
		t.Fatalf("providers = %v, want vesta and ninfer", reflect.ValueOf(provs).MapKeys())
	}
	if !sameJSON(provs["vesta"], openCodeProviderFor(s)) {
		t.Fatalf("vesta = %s", provs["vesta"])
	}
	raw, _ := os.ReadFile(path)
	for _, kept := range []string{
		"\"ninfer\": {\n      \"options\": { \"baseURL\": \"http://127.0.0.1:11434/v1\" }\n    }",
		"\"model\": \"vesta-vicuna/qwen\",\n  \"mcp\": { \"x\": { \"type\": \"local\", \"command\": [\"x\"] } }\n}\n",
	} {
		if !strings.Contains(string(raw), kept) {
			t.Fatalf("lost bytes %q:\n%s", kept, raw)
		}
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, want the file's 0644 kept", fi.Mode().Perm())
	}
	if baks, _ := filepath.Glob(filepath.Join(dir, "opencode.json.*.bak")); len(baks) != 1 {
		t.Fatalf("backups = %v, want one", baks)
	}
	if changed, err := OpenCode(dir).Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
}

func TestOpenCodeSyncCreatesFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "opencode")
	s := testSection("http://127.0.0.1:7700/v1", "/k/opencode.key")
	if changed, err := OpenCode(dir).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	path := filepath.Join(dir, "opencode.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "{\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"provider\": {\n    \"vesta\": {") {
		t.Fatalf("new file:\n%s", raw)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestOpenCodeProviderEntries(t *testing.T) {
	p := openCodeProviderFor(testSection("http://h:7700/v1", "/k/opencode.key"))
	if p.NPM != "@ai-sdk/openai-compatible" || p.Options.BaseURL != "http://h:7700/v1" ||
		p.Options.APIKey != "{file:/k/opencode.key}" {
		t.Fatalf("provider = %+v", p)
	}
	ink := p.Models["inkling"]
	if !ink.Reasoning || ink.Options == nil || ink.Options.ReasoningEffort != "medium" || ink.Attachment ||
		ink.Limit != (ocLimit{Context: 262144, Output: 32768}) || !reflect.DeepEqual(ink.Modalities.Input, []string{"text"}) {
		t.Fatalf("inkling = %+v", ink)
	}
	want := map[string]ocEffort{}
	for _, e := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max"} {
		want[e] = ocEffort{ReasoningEffort: e}
	}
	if !reflect.DeepEqual(ink.Variants, want) {
		t.Fatalf("inkling variants = %v", ink.Variants)
	}
	coder := p.Models["coder-3d"]
	if coder.Reasoning || coder.Options != nil || coder.Variants != nil || !coder.Attachment ||
		!reflect.DeepEqual(coder.Modalities.Input, []string{"text", "image"}) {
		t.Fatalf("coder-3d = %+v", coder)
	}
}

// A commented opencode.json (OpenCode reads JSONC) is edited in place: its comments and trailing commas stay, and the
// result still reads as JSONC with vesta set and the stale provider gone.
func TestOpenCodeSyncKeepsCommentsAndTrailingCommas(t *testing.T) {
	s := testSection("http://127.0.0.1:7700/v1", "/k/opencode.key")
	input := `{
  // mine
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    /* the old one */
    "vesta-vicuna": { "npm": "x" }, // gone soon
    "ninfer": { "options": { "baseURL": "http://127.0.0.1:11434/v1" } }, // keep
  },
  "model": "ninfer/x", // default
}
`
	for _, name := range []string{"opencode.json", "opencode.jsonc"} {
		dir := t.TempDir()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
			t.Fatal(err)
		}
		changed, err := OpenCode(dir).Sync(s)
		if err != nil || !changed {
			t.Fatalf("%s: Sync = %v, %v", name, changed, err)
		}
		raw, _ := os.ReadFile(path)
		for _, keep := range []string{"// mine", "/* the old one */", "// keep", `"model": "ninfer/x", // default`} {
			if !strings.Contains(string(raw), keep) {
				t.Errorf("%s lost %q:\n%s", name, keep, raw)
			}
		}
		if strings.Contains(string(raw), "vesta-vicuna") {
			t.Errorf("%s keeps the stale provider:\n%s", name, raw)
		}
		view, err := strictView(raw)
		if err != nil {
			t.Fatalf("%s is not JSONC after Sync: %v\n%s", name, err, raw)
		}
		var f struct {
			Provider map[string]json.RawMessage `json:"provider"`
		}
		if err := json.Unmarshal(view, &f); err != nil || f.Provider["vesta"] == nil || f.Provider["ninfer"] == nil {
			t.Fatalf("%s providers = %v, %v\n%s", name, f.Provider, err, raw)
		}
		if _, err := os.Stat(filepath.Join(dir, "opencode.json")); name == "opencode.jsonc" && err == nil {
			t.Fatal("opencode.json written beside opencode.jsonc")
		}
		if again, err := OpenCode(dir).Sync(s); err != nil || again {
			t.Fatalf("%s: second Sync = %v, %v; want unchanged", name, again, err)
		}
		fs, err := OpenCode(dir).Check(s)
		if err != nil || !hasFinding(fs, "ok", "vesta matches the host config") {
			t.Fatalf("%s: Check = %+v, %v", name, fs, err)
		}
	}
}

func TestOpenCodeSyncRefusesInvalidJSONC(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.jsonc")
	broken := "{\n  // mine\n  \"model\": \n}\n"
	if err := os.WriteFile(path, []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := OpenCode(dir).Sync(testSection("http://127.0.0.1:7700/v1", "/k/opencode.key"))
	if err == nil || !strings.Contains(err.Error(), "opencode.jsonc") || !strings.Contains(err.Error(), "not valid JSON or JSONC") {
		t.Fatalf("err = %v, want a refusal naming opencode.jsonc", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != broken {
		t.Fatalf("file changed:\n%s", raw)
	}
}

func TestOpenCodeCheck(t *testing.T) {
	baseURL, keyPath := ompTestServer(t)
	s := testSection(baseURL, keyPath)
	dir := t.TempDir()
	h := OpenCode(dir)

	fs, err := h.Check(s)
	if err != nil || !hasFinding(fs, "error", "vesta missing from opencode.json") {
		t.Fatalf("absent file: %+v, %v", fs, err)
	}

	path := filepath.Join(dir, "opencode.json")
	if err := os.WriteFile(path, []byte(openCodeInput), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "warn", "leftover provider vesta-vicuna") ||
		!hasFinding(fs, "warn", "opencode.json model uses vesta-vicuna/qwen, a leftover provider; use vesta/qwen") {
		t.Fatalf("before sync: %+v, %v", fs, err)
	}

	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	fixed := strings.Replace(string(raw), `"model": "vesta-vicuna/qwen"`, `"model": "vesta/nope",
  "small_model": "vesta/inkling"`, 1)
	if err := os.WriteFile(path, []byte(fixed), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "ok", "vesta matches the host config") ||
		!hasFinding(fs, "warn", "opencode.json model uses vesta/nope, which vesta does not serve") ||
		hasFinding(fs, "warn", "small_model") || hasFinding(fs, "warn", "leftover") ||
		!hasFinding(fs, "ok", "endpoint answers") {
		t.Fatalf("after sync: %+v, %v", fs, err)
	}
}
