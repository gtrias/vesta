package quota

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// ompSchema is omp's usage_history table as its agent.db holds it.
const ompSchema = `CREATE TABLE usage_history (id INTEGER PRIMARY KEY AUTOINCREMENT, recorded_at INTEGER NOT NULL,
	provider TEXT NOT NULL, account_key TEXT NOT NULL, email TEXT, account_id TEXT, limit_id TEXT NOT NULL,
	label TEXT NOT NULL, window_label TEXT, used_fraction REAL, status TEXT, resets_at INTEGER)`

func ompDB(t *testing.T, rows [][]any) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ompSchema); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO usage_history (recorded_at, provider, account_key, limit_id, label,
			used_fraction, status, resets_at) VALUES (?, ?, 'acct', ?, 'label', ?, ?, ?)`, r...); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestReadOmpNewestPerLimit(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 2, 0, 0, 0, time.UTC)
	ms := func(d time.Duration) int64 { return t0.Add(d).UnixMilli() }
	path := ompDB(t, [][]any{
		{ms(-time.Hour), "anthropic", "anthropic:7d", 0.50, "ok", ms(30 * time.Hour)},
		{ms(0), "anthropic", "anthropic:7d", 0.58, "ok", ms(32 * time.Hour)},
		{ms(-time.Minute), "openai-codex", "openai-codex:primary", 1.0, "exhausted", ms(3 * time.Hour)},
		{ms(-time.Hour), "zai", "zai:tokens", 0.4, "ok", nil},
		{ms(0), "zai", "zai:tokens", nil, "ok", nil}, // newest has no used share: the limit has no reading
	})
	got, err := ReadOmp(context.Background(), path, "alpaca")
	if err != nil {
		t.Fatal(err)
	}
	want := []Reading{
		{Host: "alpaca", Provider: "anthropic", Limit: "anthropic:7d", Used: 0.58, Status: "ok",
			ResetsAt: t0.Add(32 * time.Hour), RecordedAt: t0},
		{Host: "alpaca", Provider: "openai-codex", Limit: "openai-codex:primary", Used: 1, Status: "exhausted",
			ResetsAt: t0.Add(3 * time.Hour), RecordedAt: t0.Add(-time.Minute)},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Host != w.Host || g.Provider != w.Provider || g.Limit != w.Limit || g.Used != w.Used ||
			g.Status != w.Status || !g.ResetsAt.Equal(w.ResetsAt) || !g.RecordedAt.Equal(w.RecordedAt) {
			t.Errorf("reading %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestReadOmpNoFile(t *testing.T) {
	got, err := ReadOmp(context.Background(), filepath.Join(t.TempDir(), "agent.db"), "h")
	if err != nil || got != nil {
		t.Fatalf("got %v, %v; want none and no error", got, err)
	}
}

func TestReadOmpOtherSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE other (x INTEGER)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := ReadOmp(context.Background(), path, "h"); err == nil {
		t.Fatal("no error for a database without usage_history")
	}
}
