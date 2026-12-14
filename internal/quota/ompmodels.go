package quota

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // the "sqlite" database/sql driver
)

// OmpModelsDB is where omp keeps the models its Providers offered last: ~/.omp/agent/models.db.
func OmpModelsDB() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".omp", "agent", "models.db"), nil
}

// Models holds the model ids omp's model cache lists, per Provider as omp names it. A Provider omp has no cache for
// is not a key.
type Models map[string]map[string]bool

// Has reports whether omp's cache lists model for provider.
func (m Models) Has(provider, model string) bool { return m[provider][model] }

// ReadOmpModels returns the model ids of each of providers in the model_cache table of omp's models.db at path: the
// union over the cache's rows for the Provider (omp keeps a row per app version and models policy, named
// "<provider>" or "<provider>:<variant>"). It returns nil when there is no file there (no omp on this Host). It opens
// the database read-only, like ReadOmp, and with it is the code in Vesta that knows omp's schema.
func ReadOmpModels(ctx context.Context, path string, providers []string) (Models, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(1000)")
	if err != nil {
		return nil, fmt.Errorf("omp models: %w", err)
	}
	defer db.Close()
	out := Models{}
	for _, p := range providers {
		if _, done := out[p]; done {
			continue
		}
		rows, err := db.QueryContext(ctx, `SELECT DISTINCT json_extract(j.value, '$.id')
			FROM model_cache c, json_each(c.models) j
			WHERE c.provider_id = ?1 OR substr(c.provider_id, 1, length(?1) + 1) = ?1 || ':'`, p)
		if err != nil {
			return nil, fmt.Errorf("omp models: %w", err)
		}
		for rows.Next() {
			var id sql.NullString
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, fmt.Errorf("omp models: %w", err)
			}
			if id.Valid {
				if out[p] == nil {
					out[p] = map[string]bool{}
				}
				out[p][id.String] = true
			}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, fmt.Errorf("omp models: %w", err)
		}
	}
	return out, nil
}
