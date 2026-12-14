// Package yield reads and stops the processes a Host lists in host.json's "yield" so that a Deployment gets the card: systemd
// user units, such as a demo that keeps a model in GPU memory. Vesta never starts them again.
package yield

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Units stops systemd user units with systemctl --user.
type Units struct{}

// Active reports whether unit is active. An inactive or unknown unit is false, not an error; only a systemctl that cannot
// run at all is.
func (Units) Active(ctx context.Context, unit string) (bool, error) {
	// is-active exits 0 for an active unit and non-zero for any other state. "--" keeps a unit name from being read as
	// an option.
	err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", "--", unit).Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit):
		return false, nil
	default:
		return false, fmt.Errorf("systemctl is-active %s: %w", unit, err)
	}
}

// Stop stops unit when it is active and reports whether it did. An inactive or unknown unit is not an error: there is
// nothing to stop. The stop returns once the unit's processes have exited, so the card memory they held is free.
func (u Units) Stop(ctx context.Context, unit string) (bool, error) {
	if active, err := u.Active(ctx, unit); err != nil || !active {
		return false, err
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "stop", "--", unit).CombinedOutput(); err != nil {
		return false, fmt.Errorf("systemctl stop %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
	}
	return true, nil
}
