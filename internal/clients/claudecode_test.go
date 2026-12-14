package clients

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeSyncWritesEnvAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", keyPath)
	h := ClaudeCode(dir)
	changed, err := h.Sync(s)
	if err != nil || !changed {
		t.Fatalf("first Sync = %v, %v", changed, err)
	}
	changed, err = h.Sync(s)
	if err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
	path := filepath.Join(dir, "claude-code.settings.json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("settings mode %o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got claudeSettings
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	// Root URL, no /v1: Claude Code appends /v1/messages itself.
	want := map[string]string{
		"ANTHROPIC_BASE_URL":             "http://100.64.0.1:7700",
		"ANTHROPIC_AUTH_TOKEN":           "vesta_test",
		"ANTHROPIC_MODEL":                "inkling",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":  "inkling",
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "inkling",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":   "inkling",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "262144",

		"CLAUDE_CODE_ALWAYS_ENABLE_EFFORT": "1",
	}
	for k, v := range want {
		if got.Env[k] != v {
			t.Errorf("%s = %q, want %q", k, got.Env[k], v)
		}
	}
}

// Gateway discovery drops every id without "claude" or "anthropic" in it, so /model lists the aliases and Pools from
// modelPicker, which replaces the built-in lineup; the discovery variable would add nothing.
func TestClaudeModelPickerListsEveryModel(t *testing.T) {
	s := testSection("http://127.0.0.1:7700/v1", "")
	s.Models = append(s.Models, ModelEntry{ID: "default", Name: "default · pool: inkling", Pool: true})
	got := claudeSettingsFor(t, s)
	if !got.ModelPicker.ReplaceBuiltInOptions {
		t.Error("replaceBuiltInOptions = false, want true")
	}
	if len(got.ModelPicker.Options) != len(s.Models) {
		t.Fatalf("options = %+v, want one per model of %d", got.ModelPicker.Options, len(s.Models))
	}
	for i, m := range s.Models {
		row := got.ModelPicker.Options[i]
		if row.Model != m.ID || row.Label != m.ID || row.Description != m.Name {
			t.Errorf("row %d = %+v, want model and label %q, description %q", i, row, m.ID, m.Name)
		}
	}
	if _, ok := got.Env["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"]; ok {
		t.Error("the discovery variable is set; no Vesta id passes its filter")
	}
}

func TestClaudeContextWindowFollowsPrimaryModel(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", keyPath)
	s.Models = s.Models[1:] // no inkling: the primary is coder-3d
	h := ClaudeCode(dir)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "claude-code.settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got claudeSettings
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Env["ANTHROPIC_MODEL"] != "coder-3d" || got.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] != "65536" {
		t.Fatalf("env = %v; want coder-3d with 65536 context tokens", got.Env)
	}
}

func claudeEnv(t *testing.T, s Section) map[string]string {
	t.Helper()
	return claudeSettingsFor(t, s).Env
}

func claudeSettingsFor(t *testing.T, s Section) claudeSettings {
	t.Helper()
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.KeyPath = keyPath
	if _, err := ClaudeCode(dir).Sync(s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "claude-code.settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got claudeSettings
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// The Cookbook's roles.json maps opus, sonnet and haiku to Pools; a Pool the endpoint serves is what the alias asks
// for, one it does not serve (a Pool of Plan members only) leaves the alias on the Primary. The window is the smallest
// of the models the settings name.
func TestClaudeAliasesFollowRolesAndWindowIsTheSmallest(t *testing.T) {
	s := testSection("http://127.0.0.1:7700/v1", "")
	s.Models = append(s.Models,
		ModelEntry{ID: "default", Name: "default · pool: coder-3d", Pool: true, ContextWindow: 131072},
		ModelEntry{ID: "task", Name: "task · pool: coder-3d", Pool: true, ContextWindow: 65536})
	s.ClaudeCodeRoles = map[string]string{"opus": "plan", "sonnet": "default", "haiku": "task"}
	env := claudeEnv(t, s)
	for k, want := range map[string]string{
		"ANTHROPIC_MODEL":                "inkling",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":   "inkling", // "plan" is not served: no Fleet member
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "default",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":  "task",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "65536",
	} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
}

func TestClaudeNoRolesLeavesEveryAliasOnThePrimary(t *testing.T) {
	env := claudeEnv(t, testSection("http://127.0.0.1:7700/v1", ""))
	for _, k := range []string{"ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL"} {
		if env[k] != "inkling" {
			t.Errorf("%s = %q, want inkling", k, env[k])
		}
	}
}

func TestClaudeCheckDetectsDrift(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection(srv.URL+"/v1", keyPath)
	h := ClaudeCode(dir)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	findings, err := h.Check(s)
	if err != nil {
		t.Fatal(err)
	}
	if hasFinding(findings, "error", "") {
		t.Fatalf("clean check has errors: %+v", findings)
	}
	s.Models = s.Models[1:] // the primary model is now coder-3d, not inkling
	findings, err = h.Check(s)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(findings, "error", "differs from the host config") {
		t.Fatalf("drift not reported: %+v", findings)
	}
}

func TestClaudeSyncFixesLooseMode(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", keyPath)
	h := ClaudeCode(dir)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "claude-code.settings.json")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := h.Sync(s)
	if err != nil || !changed {
		t.Fatalf("Sync with loose mode = %v, %v; want changed", changed, err)
	}
	if mode := ompMode(t, path); mode != 0o600 {
		t.Fatalf("settings mode %o, want 600", mode)
	}
}

// A settings file that differs (a hand edit) is backed up before Sync replaces it, and its first form is kept as .orig.
func TestClaudeSyncBacksUpWhatItReplaces(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "claude-code.settings.json")
	if err := os.WriteFile(path, []byte("{\"env\":{\"MINE\":\"1\"}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := ClaudeCode(dir)
	s := testSection("http://100.64.0.1:7700/v1", keyPath)
	if changed, err := h.Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	baks, _ := filepath.Glob(path + ".*.bak")
	orig, err := os.ReadFile(path + ".orig")
	if len(baks) != 1 || err != nil || string(orig) != "{\"env\":{\"MINE\":\"1\"}}\n" {
		t.Fatalf("backups = %v, orig = %q, %v; want one .bak and the hand-written file as .orig", baks, orig, err)
	}
	if fi, _ := os.Stat(baks[0]); fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode %o, want 600: it holds the token", fi.Mode().Perm())
	}
	// Unchanged: no new backup.
	if changed, err := h.Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v", changed, err)
	}
	if baks, _ := filepath.Glob(path + ".*.bak"); len(baks) != 1 {
		t.Fatalf("backups after an unchanged Sync = %v", baks)
	}
}
