package roles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/clients"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCurrent(t *testing.T) {
	dir := t.TempDir()
	h := Homes{Homes: clients.Homes{Omp: filepath.Join(dir, "omp"), Codex: filepath.Join(dir, "codex")}, Claude: filepath.Join(dir, "claude")}
	write(t, filepath.Join(h.Omp, "config.yml"), `modelRoles:
  default: anthropic/claude-sonnet-5-5
  plan: anthropic/claude-opus-5-5:auto
  memory: vesta/qwen:auto
modelTags:
  local: vesta/auto
`)
	write(t, filepath.Join(h.Claude, "settings.json"),
		`{"model": "opus", "env": {"ANTHROPIC_DEFAULT_HAIKU_MODEL": "claude-haiku-5-5", "OTHER": "x"}}`)
	write(t, filepath.Join(h.Codex, "config.toml"), `# top
model = "gpt-6.1-sol"
approval_policy = "never"

[profiles.fast]
model = "gpt-5.1-codex-mini"
`)
	got, errs := Current(h)
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	want := map[string]map[string]string{
		"omp": {"default": "anthropic/claude-sonnet-5-5", "plan": "anthropic/claude-opus-5-5",
			"memory": "vesta/qwen"},
		"claude-code": {"haiku": "claude-haiku-5-5"},
		"codex":       {"model": "gpt-6.1-sol"},
	}
	for h, roles := range want {
		if len(got[h]) != len(roles) {
			t.Errorf("%s = %v, want %v", h, got[h], roles)
		}
		for role, m := range roles {
			if got[h][role] != m {
				t.Errorf("%s %s = %q, want %q", h, role, got[h][role], m)
			}
		}
	}
}

func TestCurrentMissingAndBroken(t *testing.T) {
	dir := t.TempDir()
	h := Homes{Homes: clients.Homes{Omp: filepath.Join(dir, "omp"), Codex: filepath.Join(dir, "codex")}, Claude: filepath.Join(dir, "claude")}
	write(t, filepath.Join(h.Claude, "settings.json"), `{"env": `)
	got, errs := Current(h)
	if len(got) != 0 || len(errs) != 1 {
		t.Fatalf("got %v, errors %v; want none read and one error, for Claude Code's", got, errs)
	}
}
