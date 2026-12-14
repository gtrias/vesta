package telemetry

import (
	"fmt"
	"time"
)

// Verdict is a judge's call on one Audition pair: which of the two blind answers to Sample's step was better.
type Verdict struct {
	At      time.Time `json:"at"`
	Sample  string    `json:"sample"`
	Model   string    `json:"model"`   // the candidate, provider/model
	Pick    string    `json:"pick"`    // "A", "B" or "tie": the side the judge saw
	Verdict string    `json:"verdict"` // "candidate", "reference" or "tie": what the pick meant
	Note    string    `json:"note"`
}

// VerdictKey names an Audition pair: a Sample and the candidate that answered it.
type VerdictKey struct{ Sample, Model string }

// AddVerdict records one Verdict. The last one on a pair is the one that counts.
func (s *Store) AddVerdict(v Verdict) error {
	return s.insert("verdict", `INSERT INTO verdicts (at, sample, model, pick, verdict, note) VALUES (?, ?, ?, ?, ?, ?)`,
		v.At.UnixMilli(), v.Sample, v.Model, v.Pick, v.Verdict, v.Note)
}

// ImportVerdicts records the Verdicts the store does not already hold, one that matches a stored row on pair, time
// and pick being a repeat of an earlier import, and returns how many it added.
func (s *Store) ImportVerdicts(vs []Verdict) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, fmt.Errorf("telemetry: import verdicts: %w", err)
	}
	defer tx.Rollback()
	added := 0
	for _, v := range vs {
		res, err := tx.Exec(`INSERT INTO verdicts (at, sample, model, pick, verdict, note)
			SELECT ?, ?, ?, ?, ?, ? WHERE NOT EXISTS
			(SELECT 1 FROM verdicts WHERE sample = ? AND model = ? AND at = ? AND pick = ?)`,
			v.At.UnixMilli(), v.Sample, v.Model, v.Pick, v.Verdict, v.Note,
			v.Sample, v.Model, v.At.UnixMilli(), v.Pick)
		if err != nil {
			return 0, fmt.Errorf("telemetry: import verdicts: %w", err)
		}
		n, _ := res.RowsAffected()
		added += int(n)
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("telemetry: import verdicts: %w", err)
	}
	return added, nil
}

// Verdicts returns the last Verdict of every pair judged.
func (s *Store) Verdicts() (map[VerdictKey]Verdict, error) {
	rows, err := s.read.Query(`SELECT at, sample, model, pick, verdict, note FROM verdicts
		WHERE id IN (SELECT max(id) FROM verdicts GROUP BY sample, model)`)
	if err != nil {
		return nil, fmt.Errorf("telemetry: read verdicts: %w", err)
	}
	defer rows.Close()
	out := map[VerdictKey]Verdict{}
	for rows.Next() {
		var v Verdict
		var at int64
		if err := rows.Scan(&at, &v.Sample, &v.Model, &v.Pick, &v.Verdict, &v.Note); err != nil {
			return nil, fmt.Errorf("telemetry: read verdicts: %w", err)
		}
		v.At = time.UnixMilli(at)
		out[VerdictKey{v.Sample, v.Model}] = v
	}
	return out, rows.Err()
}
