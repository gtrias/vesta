package quota

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// ompModelsDB writes omp's model_cache table, as many rows as ids lists, each named by its provider_id.
func ompModelsDB(t *testing.T, rows map[string]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "models.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE model_cache (provider_id TEXT NOT NULL, materialization_policy TEXT NOT NULL DEFAULT '',
		models TEXT NOT NULL, PRIMARY KEY (provider_id, materialization_policy))`); err != nil {
		t.Fatal(err)
	}
	n := 0
	for id, models := range rows {
		n++
		if _, err := db.Exec(`INSERT INTO model_cache (provider_id, materialization_policy, models) VALUES (?, ?, ?)`,
			id, string(rune('a'+n)), models); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestReadOmpModelsUnionsTheProvidersRows(t *testing.T) {
	path := ompModelsDB(t, map[string]string{
		"anthropic":                      `[{"id":"claude-opus-5-5"},{"id":"claude-sonnet-5-5"}]`,
		"openai-codex:models-v2:0.174.0": `[{"id":"gpt-6.2-sol"}]`,
		"openai-codex:0.172.0":           `[{"id":"gpt-5.6-luna"}]`,
		"openai-codex-extra":             `[{"id":"not-codex"}]`, // another Provider whose name starts the same
		"zai":                            `[{"id":"glm"}]`,
	})
	got, err := ReadOmpModels(context.Background(), path, []string{"anthropic", "openai-codex", "mistral", "anthropic"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		provider, model string
		want            bool
	}{
		{"anthropic", "claude-opus-5-5", true},
		{"anthropic", "claude-haiku-5-5", false},
		{"openai-codex", "gpt-6.2-sol", true},
		{"openai-codex", "gpt-5.6-luna", true},
		{"openai-codex", "not-codex", false},
		{"mistral", "x", false},
		{"zai", "glm", false}, // not asked for
	} {
		if got.Has(c.provider, c.model) != c.want {
			t.Errorf("Has(%s, %s) = %v, want %v", c.provider, c.model, !c.want, c.want)
		}
	}
	if _, ok := got["mistral"]; ok {
		t.Error("a Provider with no cache has a key")
	}
}

func TestReadOmpModelsNoFile(t *testing.T) {
	got, err := ReadOmpModels(context.Background(), filepath.Join(t.TempDir(), "models.db"), []string{"anthropic"})
	if err != nil || got != nil {
		t.Fatalf("got %v, %v; want none and no error", got, err)
	}
}
