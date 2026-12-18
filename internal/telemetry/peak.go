package telemetry

import (
	"fmt"
	"slices"
	"time"
)

// PeakFor summarises recipe across every Deployment that ran it. A Deployment belongs to the recipe when an Event
// names both. ok is false when no Event names the recipe.
func (s *Store) PeakFor(recipe string) (Peak, bool, error) {
	var p Peak
	var events int
	if err := s.read.QueryRow(`SELECT COUNT(*), COALESCE(MAX(vram), 0) FROM events WHERE recipe = ?`, recipe).Scan(&events, &p.VRAM); err != nil {
		return Peak{}, false, fmt.Errorf("telemetry: peak %s: %w", recipe, err)
	}
	if events == 0 {
		return Peak{}, false, nil
	}
	var sampleVRAM uint64
	err := s.read.QueryRow(`SELECT COALESCE(MAX(deployment_vram), 0), COALESCE(MAX(ram_used), 0) FROM samples
		WHERE deployment <> '' AND holders <= 1 AND deployment IN (SELECT deployment FROM events WHERE recipe = ?)`, recipe).Scan(&sampleVRAM, &p.RAM)
	if err != nil {
		return Peak{}, false, fmt.Errorf("telemetry: peak samples %s: %w", recipe, err)
	}
	p.VRAM = max(p.VRAM, sampleVRAM)

	rows, err := s.read.Query(`SELECT load_ms, at FROM events WHERE recipe = ? AND kind = ? ORDER BY at, id`, recipe, KindReady)
	if err != nil {
		return Peak{}, false, fmt.Errorf("telemetry: peak ready %s: %w", recipe, err)
	}
	defer rows.Close()
	var loads []int64
	var lastMS int64
	for rows.Next() {
		var load int64
		if err := rows.Scan(&load, &lastMS); err != nil {
			return Peak{}, false, fmt.Errorf("telemetry: peak ready %s: %w", recipe, err)
		}
		loads = append(loads, load)
	}
	if err := rows.Err(); err != nil {
		return Peak{}, false, fmt.Errorf("telemetry: peak ready %s: %w", recipe, err)
	}
	p.LoadMS = median(loads)
	p.Runs = len(loads)
	if p.Runs > 0 {
		p.Last = time.UnixMilli(lastMS)
	}
	return p, true, nil
}

// DeploymentPeakVRAM is the most card memory deployment held on host in the samples taken from from to to: what a
// prove run measured past load. It is 0 when no sample of the deployment falls in the window.
func (s *Store) DeploymentPeakVRAM(host, deployment string, from, to time.Time) (uint64, error) {
	var v uint64
	err := s.read.QueryRow(`SELECT COALESCE(MAX(deployment_vram), 0) FROM samples
		WHERE host = ? AND deployment = ? AND at >= ? AND at <= ?`, host, deployment, from.UnixMilli(), to.UnixMilli()).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("telemetry: peak of %s: %w", deployment, err)
	}
	return v, nil
}

// median returns the median of xs: the middle value, or the mean of the two middle values for an even count. It
// returns 0 for no values and leaves xs unchanged.
func median(xs []int64) int64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m]
	}
	return (s[m-1] + s[m]) / 2
}
