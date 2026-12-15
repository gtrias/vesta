package telemetry

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// RetryWithin is how soon after a cancelled or failed Step the Client's next Step of the same Role must start for the
// first to count as retried.
const RetryWithin = time.Minute

// Signals are what the Steps made on one Pool member say of whether Vesta's choice was right.
type Signals struct {
	Steps     int `json:"steps"`     // calls the member answered
	Overrides int `json:"overrides"` // Steps where the owner put another model in its place
	Cancels   int `json:"cancels"`   // of Steps, the ones the owner cancelled
	Retries   int `json:"retries"`   // of Steps, the ones that were cancelled or failed and then tried again within RetryWithin
	Errors    int `json:"errors"`    // of Steps, the ones that failed
}

// Add sums s and o.
func (s Signals) Add(o Signals) Signals {
	return Signals{s.Steps + o.Steps, s.Overrides + o.Overrides, s.Cancels + o.Cancels, s.Retries + o.Retries, s.Errors + o.Errors}
}

// MemberKey names a Pool member: the Pool and its member as alias or plan:model.
type MemberKey struct{ Pool, Member string }

// RoleKept is how many of a Role's Steps Vesta chose and the owner kept.
type RoleKept struct {
	Harness string `json:"harness"`
	Role    string `json:"role"`
	Steps   int    `json:"steps"`
	Kept    int    `json:"kept"` // chosen by a Pool, not overridden, not cancelled and not retried
}

// Share is Kept over Steps, 0 when there are none.
func (k RoleKept) Share() float64 {
	if k.Steps == 0 {
		return 0
	}
	return float64(k.Kept) / float64(k.Steps)
}

// step is a Step read back, with whether the owner retried it.
type step struct {
	Step
	retried bool
}

// loadSteps reads host's Steps since since ordered per Client and Role in time, and marks the retried ones: a Step that
// was cancelled or failed and whose Client's next Step of the Role started, at most RetryWithin after it ended. A next
// Step that started before it ended is a parallel one (subagents of a Role), not a retry.
func (s *Store) loadSteps(host string, since time.Time) ([]step, error) {
	rows, err := s.read.Query(`SELECT at, client, harness, role, pool, member, model, override, outcome, duration_ms, session, cwd FROM steps
		WHERE host = ? AND at >= ? ORDER BY client, harness, role, at, id`, host, since.UnixMilli())
	if err != nil {
		return nil, fmt.Errorf("telemetry: steps: %w", err)
	}
	defer rows.Close()
	var out []step
	for rows.Next() {
		var x step
		var at int64
		if err := rows.Scan(&at, &x.Client, &x.Harness, &x.Role, &x.Pool, &x.Member, &x.Model, &x.Override, &x.Outcome,
			&x.DurationMS, &x.Session, &x.Cwd); err != nil {
			return nil, fmt.Errorf("telemetry: steps: %w", err)
		}
		x.Host, x.At = host, time.UnixMilli(at)
		out = append(out, x)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("telemetry: steps: %w", err)
	}
	for i := 0; i+1 < len(out); i++ {
		a, b := out[i], out[i+1]
		if a.Outcome == "ok" || a.Client != b.Client || a.Harness != b.Harness || a.Role != b.Role {
			continue
		}
		start := b.At.Add(-time.Duration(b.DurationMS) * time.Millisecond)
		gap := start.Sub(a.At)
		out[i].retried = gap >= -time.Second && gap <= RetryWithin
	}
	return out, nil
}

// MemberSignals adds up host's Steps since since per Pool member. A Step the owner overrode counts as an override of
// the member Vesta chose, and nothing else: the call went elsewhere.
func (s *Store) MemberSignals(host string, since time.Time) (map[MemberKey]Signals, error) {
	steps, err := s.loadSteps(host, since)
	if err != nil {
		return nil, err
	}
	out := map[MemberKey]Signals{}
	for _, x := range steps {
		if x.Pool == "" || x.Member == "" {
			continue
		}
		k := MemberKey{x.Pool, x.Member}
		g := out[k]
		switch {
		case x.Override != "":
			g.Overrides++
		default:
			g.Steps++
			switch x.Outcome {
			case "cancelled":
				g.Cancels++
			case "error":
				g.Errors++
			}
			if x.retried {
				g.Retries++
			}
		}
		out[k] = g
	}
	return out, nil
}

// RolesKept counts host's Steps since since per Harness and Role, and how many of them Vesta chose and the owner kept,
// sorted by Harness then Role.
func (s *Store) RolesKept(host string, since time.Time) ([]RoleKept, error) {
	steps, err := s.loadSteps(host, since)
	if err != nil {
		return nil, err
	}
	var out []RoleKept
	for _, x := range steps {
		if x.Role == "" {
			continue
		}
		i := slices.IndexFunc(out, func(k RoleKept) bool { return k.Harness == x.Harness && k.Role == x.Role })
		if i < 0 {
			out = append(out, RoleKept{Harness: x.Harness, Role: x.Role})
			i = len(out) - 1
		}
		out[i].Steps++
		if x.Pool != "" && x.Override == "" && x.Outcome != "cancelled" && !x.retried {
			out[i].Kept++
		}
	}
	slices.SortFunc(out, func(a, b RoleKept) int {
		if a.Harness != b.Harness {
			return strings.Compare(a.Harness, b.Harness)
		}
		return strings.Compare(a.Role, b.Role)
	})
	return out, nil
}

// RoleMember names a Pool member as one Harness Role used it.
type RoleMember struct{ Role, Pool, Member string }

// Kept is how many Steps one Pool member was chosen for, the overridden ones included, and how many of them the owner
// kept: not overridden, not cancelled, not retried.
type Kept struct{ Steps, Kept int }

// MemberKept counts host's Steps since since per Role and Pool member, for the calibration of Exam reports against how
// the member did online. A Step with no Pool or member counts for none.
func (s *Store) MemberKept(host string, since time.Time) (map[RoleMember]Kept, error) {
	steps, err := s.loadSteps(host, since)
	if err != nil {
		return nil, err
	}
	out := map[RoleMember]Kept{}
	for _, x := range steps {
		if x.Role == "" || x.Pool == "" || x.Member == "" {
			continue
		}
		k := RoleMember{x.Role, x.Pool, x.Member}
		g := out[k]
		g.Steps++
		if x.Override == "" && x.Outcome != "cancelled" && !x.retried {
			g.Kept++
		}
		out[k] = g
	}
	return out, nil
}

// Signal names of a Struggle.
const (
	SignalOverride  = "override"
	SignalCancelled = "cancelled"
	SignalRetried   = "retried"
	SignalError     = "error"
)

// Struggle is a Step of a known session that went wrong: the owner overrode it or cancelled it, retried it, or it failed.
type Struggle struct {
	Step
	Signals []string `json:"signals"`
}

// Struggles lists host's Steps since since that report their session and carry at least one signal, oldest first.
func (s *Store) Struggles(host string, since time.Time) ([]Struggle, error) {
	steps, err := s.loadSteps(host, since)
	if err != nil {
		return nil, err
	}
	var out []Struggle
	for _, x := range steps {
		if x.Session == "" {
			continue
		}
		var sig []string
		if x.Override != "" {
			sig = append(sig, SignalOverride)
		}
		if x.Outcome == "cancelled" {
			sig = append(sig, SignalCancelled)
		}
		if x.Outcome == "error" {
			sig = append(sig, SignalError)
		}
		if x.retried {
			sig = append(sig, SignalRetried)
		}
		if len(sig) > 0 {
			out = append(out, Struggle{x.Step, sig})
		}
	}
	slices.SortStableFunc(out, func(a, b Struggle) int { return a.At.Compare(b.At) })
	return out, nil
}
