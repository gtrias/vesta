package deploy

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"
)

// Yielder reads and stops the processes of a Host that give up the card to a Deployment (host.json's yield).
type Yielder interface {
	// Active reports whether unit is active. An inactive or unknown unit is false, not an error.
	Active(ctx context.Context, unit string) (bool, error)
	// Stop stops unit when it is active and reports whether it did; the unit's processes have exited when it returns.
	Stop(ctx context.Context, unit string) (stopped bool, err error)
}

// Yielded is a unit a start stopped to get the card. The JSON names are part of the control API.
type Yielded struct {
	Unit string    `json:"unit"`
	For  string    `json:"for"` // the Deployment whose start stopped it
	At   time.Time `json:"at"`
}

// yieldCard stops every unit host.json lists that is active and not kept, for the start of key, and waits for a sample
// taken after they went (one whose reading is at least readingLag newer than the stop), so the card is judged on what
// they no longer hold. It returns the units it stopped. A unit that cannot be
// stopped is logged and left: the start goes on to judge the card as it is. Callers hold opMu.
func (m *Manager) yieldCard(ctx context.Context, key string) []string {
	var stopped []string
	for _, unit := range m.host.Yield {
		if m.isKept(unit) {
			continue
		}
		ok, err := m.yielder.Stop(ctx, unit)
		if err != nil {
			slog.Warn("yield the card", "unit", unit, "deployment", key, "err", err)
			continue
		}
		if !ok {
			continue
		}
		stopped = append(stopped, unit)
		m.forgetUnits()
		m.mu.Lock()
		m.yielded = append(slices.DeleteFunc(m.yielded, func(y Yielded) bool { return y.Unit == unit }),
			Yielded{Unit: unit, For: key, At: time.Now()})
		m.mu.Unlock()
	}
	if len(stopped) > 0 {
		slog.Info("stopped units that hold the card for a start", "units", strings.Join(stopped, ", "), "deployment", key)
		m.awaitSample(ctx, time.Now().Add(m.timing.readingLag))
	}
	return stopped
}

// Yielded lists the units a start stopped since this process began, oldest first. It never returns nil.
func (m *Manager) Yielded() []Yielded {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Yielded{}, m.yielded...)
}

// SetYielder sets what stops the units of host.json's yield (the service manager of the OS, yield.For, by default). Call it before the Manager serves.
func (m *Manager) SetYielder(y Yielder) { m.yielder = y }
