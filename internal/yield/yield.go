// Package yield reads and stops the processes a Host lists in host.json's "yield" so that a Deployment gets the card: a
// demo that keeps a model in GPU memory, run as a systemd user unit on Linux and as a launchd job on macOS. Vesta never
// starts them again.
package yield

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Units reads and stops the jobs of host.json's yield, which the operating system's service manager runs.
type Units interface {
	// Active reports whether unit is active. An inactive or unknown unit is false, not an error; only a service manager
	// that cannot be asked at all is.
	Active(ctx context.Context, unit string) (bool, error)
	// Stop stops unit when it is active and reports whether it did. An inactive or unknown unit is not an error. The
	// unit's processes have exited when it returns, so the card memory they held is free.
	Stop(ctx context.Context, unit string) (stopped bool, err error)
}

// For is the Units of the operating system goos (a runtime.GOOS value): launchd on darwin, systemd anywhere else.
func For(goos string) Units {
	if goos == "darwin" {
		return NewLaunchd(os.Getuid())
	}
	return Systemd{}
}

// StartCommand is the command that starts unit again by hand, for a message: Vesta stops a yielded unit and never starts
// it. A name that ends in ".service" is a systemd user service and anything else a launchd label; the name, not this
// machine's OS, decides, since the message may come from a peer on the other OS. (A launchd label that ends in ".service"
// gets the systemctl command.)
func StartCommand(unit string) string {
	if strings.HasSuffix(unit, ".service") {
		return "systemctl --user start " + unit
	}
	return "launchctl kickstart gui/$(id -u)/" + unit
}

// Systemd stops systemd user units with systemctl --user.
type Systemd struct{}

// Active reports whether unit is active. An inactive or unknown unit is false, not an error; only a systemctl that cannot
// run at all is.
func (Systemd) Active(ctx context.Context, unit string) (bool, error) {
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
func (u Systemd) Stop(ctx context.Context, unit string) (bool, error) {
	if active, err := u.Active(ctx, unit); err != nil || !active {
		return false, err
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "--user", "stop", "--", unit).CombinedOutput(); err != nil {
		return false, fmt.Errorf("systemctl stop %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
	}
	return true, nil
}
