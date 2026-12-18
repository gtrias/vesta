package telemetry

import (
	"fmt"
	"time"
)

// rollupAge is how old a 1 s sample must be before Rollup turns it into a 1 m row. The UI reads 1 s rows only for
// windows of an hour, and a 24 h window is bucketed by the minute, so a day of 1 s rows is the most it needs.
const rollupAge = 24 * time.Hour

// minuteKeep is how long a 1 m sample is kept. No UI window reads past 7 days (Series), so 90 days is slack; at about
// 1,440 rows per Host per day an unpruned table grows for good. Events and requests are tiny, feed the speeds and
// PeakFor, and stay for good. It is fixed, not a setting.
const minuteKeep = 90 * 24 * time.Hour

// minuteMS is one minute in milliseconds; rollupSQL uses the same value as the literal 60000.
const minuteMS = 60_000

// rollupSQL folds the 1 s samples of each (minute, host, deployment, gpu) into one 1 m row. The peak columns
// (deployment_vram, ram_used) keep the maximum, so rolled-up history still has true peaks; the others are averages.
// All rows of a minute share one at, so what tells which Deployment was newest in it is the insertion order (the row
// id): the rows go in by the time of their group's last 1 s sample, and bucketDeployments reads the highest id.
const rollupSQL = `
INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total, deployment_vram,
	util_pct, power_w, temp_c, ram_used, ram_total, holders)
SELECT minute, '1m', host, deployment, gpu,
	CAST(ROUND(AVG(vram_used)) AS INTEGER), CAST(ROUND(AVG(vram_total)) AS INTEGER), MAX(deployment_vram),
	AVG(util_pct), AVG(power_w), AVG(temp_c), MAX(ram_used), CAST(ROUND(AVG(ram_total)) AS INTEGER), MAX(holders)
FROM (
	SELECT (at / 60000) * 60000 AS minute, at, host, deployment, gpu, vram_used, vram_total, deployment_vram,
		util_pct, power_w, temp_c, ram_used, ram_total, holders
	FROM samples
	WHERE resolution = '1s' AND at < ?
)
GROUP BY minute, host, deployment, gpu
ORDER BY minute, MAX(at), deployment`

// pruneSQL deletes the 1 m rows older than ?, except, for each Deployment name, the row with the highest ram_used and
// the one with the highest deployment_vram: PeakFor reads both maxima across all time, and an Event carries no RAM, so
// a recipe last run months ago keeps its peaks. A second pass finds the same two rows, so they stay.
const pruneSQL = `
DELETE FROM samples WHERE resolution = '1m' AND at < ? AND id NOT IN (
	SELECT id FROM (
		SELECT id,
			ROW_NUMBER() OVER (PARTITION BY deployment ORDER BY ram_used DESC, id) AS by_ram,
			ROW_NUMBER() OVER (PARTITION BY deployment ORDER BY deployment_vram DESC, id) AS by_vram
		FROM samples WHERE resolution = '1m' AND at < ? AND deployment <> '' AND holders <= 1
	) WHERE by_ram = 1 OR by_vram = 1
)`

// Rollup turns the 1 s samples older than olderThan into 1 m rows and deletes the 1 s rows it folded, then prunes
// the 1 m rows older than minuteKeep (keeping each Deployment's peaks), in one transaction, and releases the pages
// that freed.
func (s *Store) Rollup(olderThan time.Duration) error {
	now := time.Now()
	return s.rollupBefore(now.Add(-olderThan), now.Add(-minuteKeep))
}

// rollupBefore does Rollup with explicit cutoffs: 1 s rows before cutoff are folded, 1 m rows before keepFrom are
// pruned. cutoff is floored to a whole minute, so a minute is either folded entirely or left alone.
func (s *Store) rollupBefore(cutoff, keepFrom time.Time) error {
	ms := cutoff.UnixMilli()
	ms -= ms % minuteMS
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("telemetry: rollup: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(rollupSQL, ms); err != nil {
		return fmt.Errorf("telemetry: rollup: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM samples WHERE resolution = '1s' AND at < ?`, ms); err != nil {
		return fmt.Errorf("telemetry: rollup: %w", err)
	}
	if _, err := tx.Exec(`DELETE FROM holdings WHERE at < ?`, ms); err != nil {
		return fmt.Errorf("telemetry: rollup: holdings: %w", err)
	}
	if _, err := tx.Exec(pruneSQL, keepFrom.UnixMilli(), keepFrom.UnixMilli()); err != nil {
		return fmt.Errorf("telemetry: rollup: prune: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("telemetry: rollup: %w", err)
	}
	if err := s.releaseFreePages(); err != nil {
		return fmt.Errorf("telemetry: rollup: release pages: %w", err)
	}
	return nil
}
