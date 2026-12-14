// Package quota reads how much of each Plan's quota is used and computes the Plan's Pace (ADR 0013). Vesta never calls a subscription Provider: it reads
// what omp already polls.
package quota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver
)

// Reading is the newest reading of one Provider's quota window that one Host's omp recorded.
type Reading struct {
	Host       string    `json:"host"`               // the Host whose omp recorded it
	Provider   string    `json:"provider"`           // as omp names it: anthropic, openai-codex
	Limit      string    `json:"limit"`              // omp's limit id: anthropic:7d
	Used       float64   `json:"used"`               // share of the window's quota used, 0 to 1
	Status     string    `json:"status"`             // omp's word for it: ok, warning, exhausted
	ResetsAt   time.Time `json:"resets_at,omitzero"` // zero when omp recorded none; then JSON leaves it out
	RecordedAt time.Time `json:"recorded_at"`
}

// OmpDB is where omp keeps its usage readings: ~/.omp/agent/agent.db.
func OmpDB() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".omp", "agent", "agent.db"), nil
}

// ReadOmp returns the newest reading of every Provider's limit in omp's usage_history table at path, each stamped
// with host; none when there is no file there (no omp on this Host), and none for a limit whose newest reading has no
// used share. It opens the database read-only, needs no token, and is the only code in Vesta that knows omp's schema.
func ReadOmp(ctx context.Context, path, host string) ([]Reading, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		return nil, fmt.Errorf("omp usage: %w", err)
	}
	defer db.Close()
	// SQLite returns the other columns of the row that holds max(recorded_at).
	rows, err := db.QueryContext(ctx, `SELECT provider, limit_id, used_fraction, status, resets_at, max(recorded_at)
		FROM usage_history GROUP BY provider, limit_id ORDER BY provider, limit_id`)
	if err != nil {
		return nil, fmt.Errorf("omp usage: %w", err)
	}
	defer rows.Close()
	var out []Reading
	for rows.Next() {
		var (
			r        Reading
			used     sql.NullFloat64
			status   sql.NullString
			resets   sql.NullInt64
			recorded int64
		)
		if err := rows.Scan(&r.Provider, &r.Limit, &used, &status, &resets, &recorded); err != nil {
			return nil, fmt.Errorf("omp usage: %w", err)
		}
		if !used.Valid {
			continue
		}
		r.Host, r.Used, r.Status = host, used.Float64, status.String
		r.RecordedAt = time.UnixMilli(recorded)
		if resets.Valid {
			r.ResetsAt = time.UnixMilli(resets.Int64)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("omp usage: %w", err)
	}
	return out, nil
}
