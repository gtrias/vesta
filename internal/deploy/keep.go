package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/strictjson"
)

// ErrKept is wrapped by a start's error while a unit is kept: the card is reserved for it, so no Deployment is started.
// The error also wraps ErrNoRoom, so a Pool moves on to another member and the endpoint answers 409.
var ErrKept = errors.New("the card is kept for a unit")

// ErrUnknownUnit is wrapped by Keep's error for a unit that host.json does not list under yield.
var ErrUnknownUnit = errors.New("not a unit host.json lists under yield")

// maxKeepNote bounds a Keep's note, in characters.
const maxKeepNote = 200

// unitsTTL is how long Units reuses what systemctl said: the web UI's stream asks every second.
const unitsTTL = 3 * time.Second

// Keep is the card reserved for a unit host.json lists under yield: while it lasts no Deployment is started and the
// unit is never stopped for one. The JSON names are part of the control API and of the record file.
type Keep struct {
	Unit string    `json:"unit"`
	At   time.Time `json:"at"`
	// Until is when the Keep ends by itself; nil keeps the card until it is released.
	Until *time.Time `json:"until"`
	Note  string     `json:"note,omitempty"`
}

// UnitView is a unit of host.json's yield as the web UI and the CLI show it: whether it runs now and whether the card is
// kept for it.
type UnitView struct {
	Unit   string `json:"unit"`
	Active bool   `json:"active"`
	Kept   *Keep  `json:"kept"`
}

// keepState is the state behind Keep and Unkeep. It has its own lock, taken after nothing else, so a Keep never waits for a
// start.
type keepState struct {
	mu   sync.Mutex
	file string // the record a Keep outlasts a restart in; "" keeps it in this process only
	by   map[string]Keep
}

// unitCache caches the active state of the yield units for unitsTTL.
type unitCache struct {
	mu     sync.Mutex
	at     time.Time
	active map[string]bool
}

// Keep reserves the card for unit, which host.json must list under yield, for d (0: until Unkeep) with a note for
// whoever is refused. Keeping a unit again replaces its Keep. A start already past its check is not stopped: Keep
// refuses the next ones.
func (m *Manager) Keep(unit string, d time.Duration, note string) (Keep, error) {
	if !slices.Contains(m.host.Yield, unit) {
		return Keep{}, fmt.Errorf("%w: %s", ErrUnknownUnit, unit)
	}
	if d < 0 {
		return Keep{}, errors.New("keep: the duration cannot be negative")
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > maxKeepNote || strings.ContainsAny(note, "\r\n") {
		return Keep{}, fmt.Errorf("keep: the note is one line of at most %d characters", maxKeepNote)
	}
	now := m.now()
	k := Keep{Unit: unit, At: now, Note: note}
	if d > 0 {
		until := now.Add(d)
		k.Until = &until
	}
	m.kept.mu.Lock()
	defer m.kept.mu.Unlock()
	prev, had := m.kept.by[unit]
	m.kept.by[unit] = k
	if err := m.saveKeepsLocked(); err != nil {
		if had {
			m.kept.by[unit] = prev
		} else {
			delete(m.kept.by, unit)
		}
		return Keep{}, err
	}
	return k, nil
}

// Unkeep ends the Keep of unit and reports whether there was one.
func (m *Manager) Unkeep(unit string) (bool, error) {
	m.kept.mu.Lock()
	defer m.kept.mu.Unlock()
	prev, had := m.kept.by[unit]
	if !had {
		return false, nil
	}
	delete(m.kept.by, unit)
	if err := m.saveKeepsLocked(); err != nil {
		m.kept.by[unit] = prev
		return false, err
	}
	return true, nil
}

// Kept lists the Keeps in force, by unit. It never returns nil.
func (m *Manager) Kept() []Keep {
	m.kept.mu.Lock()
	defer m.kept.mu.Unlock()
	return m.liveKeepsLocked()
}

// isKept reports whether unit has a Keep in force.
func (m *Manager) isKept(unit string) bool {
	m.kept.mu.Lock()
	defer m.kept.mu.Unlock()
	k, ok := m.kept.by[unit]
	return ok && !k.over(m.now())
}

// over reports whether the Keep has ended by itself at now.
func (k Keep) over(now time.Time) bool { return k.Until != nil && !now.Before(*k.Until) }

// liveKeepsLocked drops the Keeps that ended and returns the rest by unit. Callers hold m.kept.mu.
func (m *Manager) liveKeepsLocked() []Keep {
	now := m.now()
	out := make([]Keep, 0, len(m.kept.by))
	for u, k := range m.kept.by {
		if k.over(now) {
			delete(m.kept.by, u)
			continue
		}
		out = append(out, k)
	}
	slices.SortFunc(out, func(a, b Keep) int { return strings.Compare(a.Unit, b.Unit) })
	return out
}

// saveKeepsLocked records the Keeps in force in the record file, if there is one. Callers hold m.kept.mu.
func (m *Manager) saveKeepsLocked() error {
	if m.kept.file == "" {
		return nil
	}
	b, err := json.Marshal(m.liveKeepsLocked())
	if err != nil {
		return err
	}
	if err := atomicfile.Write(m.kept.file, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("record the keep: %w", err)
	}
	return nil
}

// PersistKeeps makes a Keep outlast this process: from now on Keep and Unkeep record the Keeps in force in path, and the
// ones it holds now, that have not ended and whose unit host.json still lists, are in force again. Call it before the
// Manager serves.
func (m *Manager) PersistKeeps(path string) error {
	m.kept.mu.Lock()
	defer m.kept.mu.Unlock()
	m.kept.file = path
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the keep record: %w", err)
	}
	var recorded []Keep
	if err := strictjson.Decode(b, &recorded); err != nil {
		return fmt.Errorf("read the keep record %s: %w", path, err)
	}
	now := m.now()
	for _, k := range recorded {
		if !k.over(now) && slices.Contains(m.host.Yield, k.Unit) {
			m.kept.by[k.Unit] = k
		}
	}
	return nil
}

// Units lists host.json's yield units, in its order, with whether each is active and whether the card is kept for it. A
// unit's active state is up to unitsTTL old, so the web UI's stream does not run systemctl every second. It never
// returns nil.
func (m *Manager) Units() []UnitView {
	out := make([]UnitView, 0, len(m.host.Yield))
	if len(m.host.Yield) == 0 {
		return out
	}
	active := m.activeUnits()
	m.kept.mu.Lock()
	kept := m.liveKeepsLocked()
	m.kept.mu.Unlock()
	for _, u := range m.host.Yield {
		v := UnitView{Unit: u, Active: active[u]}
		if i := slices.IndexFunc(kept, func(k Keep) bool { return k.Unit == u }); i >= 0 {
			v.Kept = &kept[i]
		}
		out = append(out, v)
	}
	return out
}

// activeUnits is the active state of every yield unit, read at most every unitsTTL. The map is replaced, never changed,
// so callers may read it without the lock.
func (m *Manager) activeUnits() map[string]bool {
	m.unit.mu.Lock()
	defer m.unit.mu.Unlock()
	if m.unit.active != nil && m.now().Sub(m.unit.at) < unitsTTL {
		return m.unit.active
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	active := make(map[string]bool, len(m.host.Yield))
	for _, u := range m.host.Yield {
		on, err := m.yielder.Active(ctx, u)
		if err != nil {
			slog.Warn("read a yield unit's state", "unit", u, "err", err)
		}
		active[u] = on
	}
	m.unit.active, m.unit.at = active, m.now()
	return active
}

// forgetUnits drops what activeUnits read, so the next Units asks systemctl again (a unit was just stopped).
func (m *Manager) forgetUnits() {
	m.unit.mu.Lock()
	m.unit.active = nil
	m.unit.mu.Unlock()
}

// keptError is a start refused because the card is kept for a unit; it wraps ErrKept and ErrNoRoom.
type keptError struct {
	key   string
	keeps []Keep
}

func (e keptError) Error() string {
	return "start " + e.key + ": " + e.reason() + "; " + e.hint().NextFor("")
}
func (e keptError) Unwrap() []error { return []error{ErrKept, ErrNoRoom} }

// reason is what the Keeps say, without the next step: the unit, when it ends and the note of each.
func (e keptError) reason() string {
	parts := make([]string, len(e.keeps))
	for i, k := range e.keeps {
		p := k.Unit
		if k.Until != nil {
			p += " until " + k.Until.Local().Format("15:04 MST")
		}
		if k.Note != "" {
			p += " (" + k.Note + ")"
		}
		parts[i] = p
	}
	return "the card is kept for " + strings.Join(parts, ", ")
}

func (e keptError) hint() Hint {
	units := make([]string, len(e.keeps))
	for i, k := range e.keeps {
		units[i] = k.Unit
	}
	return Hint{Kind: HintKept, Model: e.key, Unit: units[0], Reason: e.reason(),
		Next: "release it with " + vesta("keep", "--release", strings.Join(units, " "))}
}
