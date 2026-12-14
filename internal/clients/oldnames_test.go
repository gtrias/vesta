package clients

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A Host that ran llamOS has its provider, its Codex profiles and its omp extension under the old name.
const oldModelsYML = `providers:
  llamos:
    baseUrl: http://127.0.0.1:7700/v1
    models:
      - id: inkling
  llamos-vicuna:
    baseUrl: http://127.0.0.1:7700/v1
    models:
      - id: qwen
  llama-server:
    baseUrl: http://127.0.0.1:11434/v1
    models:
      - id: x
`

func TestOmpSyncRemovesTheOldProviderAndExtension(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.yml"), []byte(oldModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(home, "extensions", "llamos.ts")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("// llamOS\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	s := testSection("http://127.0.0.1:1/v1", "/tmp/x/omp.key")
	fs, err := h.Check(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"leftover provider llamos ", "leftover provider llamos-vicuna", "extensions/llamos.ts is left"} {
		if !slices.ContainsFunc(fs, func(f Finding) bool { return strings.Contains(f.Message, want) }) {
			t.Errorf("Check before sync says nothing about %q: %+v", want, fs)
		}
	}
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(home, "models.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "llamos") || !strings.Contains(string(raw), "llama-server:") {
		t.Errorf("models.yml after sync:\n%s", raw)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("extensions/llamos.ts survived the sync: %v", err)
	}
	if changed, err := h.Sync(s); err != nil || changed {
		t.Errorf("a second Sync = %v, %v; want nothing to change", changed, err)
	}
}

func TestOmpCheckSendsRolesNamingTheOldProviderToRenameRoles(t *testing.T) {
	home := t.TempDir()
	config := "modelRoles:\n  smol: llamos/auto\n  default: anthropic/claude\n"
	if err := os.WriteFile(filepath.Join(home, "config.yml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err := Omp(home).Check(testSection("http://127.0.0.1:1/v1", "/tmp/x/omp.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(fs, "warn", "config.yml uses llamos/auto, the provider's old name; run vesta clients rename-roles") {
		t.Errorf("no warning for the old role: %+v", fs)
	}
}

func TestRenameRolesRewritesOnlyTheOldProvider(t *testing.T) {
	home := t.TempDir()
	shared := filepath.Join(t.TempDir(), "omp-shared", "config.yml")
	config := `modelRoles:
  smol: llamos/auto
  tiny: "llamos/qwen"
  memory: llamos/qwen:auto
  peer: llamos-vicuna/inkling
  default: anthropic/claude-sonnet-5-5
  mine: myllamos/x
modelTags:
  fast:
    - llamos/auto
    - openai-codex/gpt
  flow: [llamos/auto, anthropic/x]
# llamos/auto is what I use
`
	if err := os.MkdirAll(filepath.Dir(shared), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(shared, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "config.yml")
	if err := os.Symlink(shared, link); err != nil {
		t.Fatal(err)
	}
	n, err := RenameRoles(home)
	if err != nil {
		t.Fatal(err)
	}
	want := `modelRoles:
  smol: vesta/auto
  tiny: "vesta/qwen"
  memory: vesta/qwen:auto
  peer: vesta-vicuna/inkling
  default: anthropic/claude-sonnet-5-5
  mine: myllamos/x
modelTags:
  fast:
    - vesta/auto
    - openai-codex/gpt
  flow: [vesta/auto, anthropic/x]
# llamos/auto is what I use
`
	got, err := os.ReadFile(shared)
	if err != nil {
		t.Fatal(err)
	}
	if n != 6 || string(got) != want {
		t.Fatalf("RenameRoles = %d, file:\n%s\nwant 6 and:\n%s", n, got, want)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("config.yml is no longer a symlink: %v", err)
	}
	backups, _ := filepath.Glob(shared + ".*.bak")
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want one", backups)
	}
	if b, _ := os.ReadFile(backups[0]); string(b) != config {
		t.Errorf("the backup is not the old file:\n%s", b)
	}
	if n, err := RenameRoles(home); err != nil || n != 0 {
		t.Errorf("a second RenameRoles = %d, %v; want 0", n, err)
	}
}

func TestCodexSyncRemovesTheOldProfiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"llamos.config.toml", "llamos-inkling.config.toml", "llamosish.config.toml"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := codex{dir: dir}
	if _, err := h.Sync(testSection("http://127.0.0.1:7700/v1", "/tmp/x/codex.key")); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if slices.Contains(names, "llamos.config.toml") || slices.Contains(names, "llamos-inkling.config.toml") ||
		!slices.Contains(names, "llamosish.config.toml") || !slices.Contains(names, "vesta.config.toml") {
		t.Errorf("$CODEX_HOME after sync = %v", names)
	}
}
