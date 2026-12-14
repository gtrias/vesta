package clients

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const wantInklingProfile = `# Written by Vesta (vesta clients sync); edits are overwritten.
model_provider = "vesta"
model = "inkling"
model_context_window = 262144
model_reasoning_effort = "medium"

[model_providers.vesta]
name = "Vesta"
base_url = "http://127.0.0.1:7700/v1"
wire_api = "responses"

[model_providers.vesta.auth]
command = "cat"
args = ["/k/codex.key"]

[features]
apps = false
`

func TestCodexProfiles(t *testing.T) {
	got, err := codexProfiles(testSection("http://127.0.0.1:7700/v1", "/k/codex.key"))
	if err != nil {
		t.Fatal(err)
	}
	names := slices.Sorted(maps.Keys(got))
	if want := []string{"vesta-coder-3d.config.toml", "vesta-inkling.config.toml", "vesta.config.toml"}; !slices.Equal(names, want) {
		t.Fatalf("profiles = %v, want %v", names, want)
	}
	if got["vesta-inkling.config.toml"] != wantInklingProfile || got["vesta.config.toml"] != wantInklingProfile {
		t.Fatalf("inkling profile:\n%s", got["vesta-inkling.config.toml"])
	}
	coder := got["vesta-coder-3d.config.toml"]
	if want := "model = \"coder-3d\"\nmodel_context_window = 65536\n\n[model_providers.vesta]"; !strings.Contains(coder, want) {
		t.Fatalf("coder-3d profile has a reasoning effort or wrong fields:\n%s", coder)
	}
}

func TestCodexProfilesRejectAliasesThatAreNotFileNames(t *testing.T) {
	s := testSection("http://h/v1", "/k")
	s.Models[1].ID = "a/b"
	if _, err := codexProfiles(s); err == nil {
		t.Fatal("alias with a slash accepted")
	}
}

func TestTomlString(t *testing.T) {
	for in, want := range map[string]string{
		`plain`:            `"plain"`,
		`q"uote\back`:      `"q\"uote\\back"`,
		"line\nbreak\ttab": `"line\u000Abreak\u0009tab"`,
		"qwen · 146k":      `"qwen · 146k"`,
	} {
		if got := tomlString(in); got != want {
			t.Errorf("tomlString(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestCodexSyncWritesProfilesAndRemovesStaleOnes(t *testing.T) {
	dir := t.TempDir()
	keep := map[string]string{
		"config.toml":          "model = \"gpt-6.1-sol\"\n",
		"work.config.toml":     "model = \"x\"\n",
		"vesta-notes.txt":      "mine\n",
		"vestaish.config.toml": "mine\n",
	}
	for name, content := range keep {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stale := filepath.Join(dir, "vesta-gone.config.toml")
	if err := os.WriteFile(stale, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://127.0.0.1:7700/v1", "/k/codex.key")
	if changed, err := Codex(dir).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale profile still there: %v", err)
	}
	baks, _ := filepath.Glob(stale + ".*.bak")
	if len(baks) != 1 {
		t.Fatalf("backups of the deleted profile = %v, want one", baks)
	}
	if raw, _ := os.ReadFile(baks[0]); string(raw) != "old\n" {
		t.Fatalf("backup = %q, want the deleted profile's content", raw)
	}
	if fi, _ := os.Stat(baks[0]); fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %v, want the profile's 0600", fi.Mode().Perm())
	}
	for name, content := range keep {
		if raw, _ := os.ReadFile(filepath.Join(dir, name)); string(raw) != content {
			t.Fatalf("%s changed to %q", name, raw)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "vesta-inkling.config.toml"))
	if err != nil || string(raw) != wantInklingProfile {
		t.Fatalf("vesta-inkling.config.toml = %q, %v", raw, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "vesta.config.toml")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", fi.Mode().Perm())
	}
	if changed, err := Codex(dir).Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
}

func TestCodexSyncCreatesHome(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "codex")
	if _, err := Codex(dir).Sync(testSection("http://h/v1", "/k")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("home = %v, %v; want a 0700 directory", fi, err)
	}
}

func TestCodexCheck(t *testing.T) {
	baseURL, keyPath := ompTestServer(t)
	s := testSection(baseURL, keyPath)
	dir := t.TempDir()
	h := Codex(dir)

	fs, err := h.Check(s)
	if err != nil || !hasFinding(fs, "error", "profile vesta.config.toml missing") {
		t.Fatalf("before sync: %+v, %v", fs, err)
	}
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "ok", "3 profiles match the host config") || !hasFinding(fs, "ok", "endpoint answers") ||
		hasFinding(fs, "warn", "") || hasFinding(fs, "error", "") {
		t.Fatalf("after sync: %+v, %v", fs, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vesta-qwen.config.toml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "vesta.config.toml"), []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "warn", "leftover profile vesta-qwen.config.toml") ||
		!hasFinding(fs, "error", "profile vesta.config.toml differs from the host config") {
		t.Fatalf("after edits: %+v, %v", fs, err)
	}
}
