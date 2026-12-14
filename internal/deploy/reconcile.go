package deploy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// Reconcile stops the engines vesta would have started on this Host that this Manager has no live run for, so
// an engine left by a previous vesta (for example one run by hand that died), or one whose stop left its container
// running, does not hold the card unseen. Each such engine is stopped with CauseOrphan. A Deployment name that is
// not the Short() of a recipe for one of the Host's cards belongs to someone else and is left alone. Every orphan is
// tried, and the stop errors are joined. Executor.Stop returns nil for an engine already gone, so a lease that was
// ending on its own is recorded as stopped too. Watch runs it once after its first successful subscribe, so the
// executor is reachable, and again on each stray the executor reports; a start the card refuses runs it too. It holds
// opMu, so it cannot race Ensure.
func (m *Manager) Reconcile(ctx context.Context) error {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	_, err := m.reconcileLocked(ctx)
	return err
}

// reconcileLocked is Reconcile for a caller that holds opMu. It returns how many orphans it stopped.
func (m *Manager) reconcileLocked(ctx context.Context) (int, error) {
	usage, err := m.ex.Usage(ctx)
	if err != nil {
		return 0, fmt.Errorf("list leases: %w", err)
	}
	unleased, err := m.ex.Unleased(ctx)
	if err != nil {
		return 0, fmt.Errorf("list unleased engines: %w", err)
	}
	running := slices.Sorted(maps.Keys(usage))
	for _, name := range unleased {
		if !slices.Contains(running, name) {
			running = append(running, name)
		}
	}
	// ids maps each engine name vesta would start on this Host to its full recipe ID. The first recipe in
	// catalog order wins when two recipes share a name.
	ids := map[string]string{}
	for _, r := range m.cat.Current().Recipes {
		if !slices.Contains(m.host.Cards, r.Card) {
			continue
		}
		if _, ok := ids[r.Short()]; !ok {
			ids[r.Short()] = r.ID
		}
	}

	m.mu.Lock()
	var orphans []string
	for _, name := range running {
		if _, ok := ids[name]; !ok {
			continue
		}
		// A run that is not live (Failed, Drained, ...) owns no engine, so an engine under its name is an orphan.
		if r := m.runs[name]; r != nil && r.live() {
			continue
		}
		orphans = append(orphans, name)
	}
	m.mu.Unlock()

	var errs []error
	var stopped []string
	for _, name := range orphans {
		if err := m.ex.Stop(ctx, name); err != nil {
			errs = append(errs, fmt.Errorf("stop orphan %s: %w", name, err))
			continue
		}
		stopped = append(stopped, name)
		m.record(telemetry.Event{
			At:         time.Now(),
			Host:       m.host.Name,
			Deployment: name,
			Recipe:     ids[name],
			Kind:       telemetry.KindStopped,
			Cause:      string(CauseOrphan),
		})
	}
	if len(stopped) > 0 {
		slog.Info(fmt.Sprintf("reconciled: stopped %d orphan engine(s): %s", len(stopped), strings.Join(stopped, ", ")))
	}
	return len(stopped), errors.Join(errs...)
}
