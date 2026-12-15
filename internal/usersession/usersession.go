// Package usersession says whether this user has a systemd user session, the thing `systemctl --user`, Berth's service
// and vesta's own unit need. A container, WSL without systemd, `su` and `sudo su` have none, and the commands that need
// one fail with an empty reason; Check turns that into a cause and a fix.
package usersession

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strings"
	"time"
)

// Problem is why there is no user session. The zero Problem means there is one.
type Problem struct {
	Reason string // what is missing, one sentence
	Fix    string // what to do about it
}

// Probe is what Check asks of the machine; tests replace its parts.
type Probe struct {
	Getenv   func(string) string
	LookPath func(string) (string, error)
	// Output runs a command and returns its stdout and stderr together.
	Output func(ctx context.Context, name string, args ...string) (string, error)
}

// Real is the Probe of this machine.
func Real() Probe {
	return Probe{
		Getenv:   os.Getenv,
		LookPath: exec.LookPath,
		Output: func(ctx context.Context, name string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
			return string(out), err
		},
	}
}

// Check returns the Problem that keeps `systemctl --user` from working, or the zero Problem when it works. It asks, in
// order: is systemctl here, is XDG_RUNTIME_DIR set (a login session sets it), does the user manager answer.
func (p Probe) Check(ctx context.Context) Problem {
	if _, err := p.LookPath("systemctl"); err != nil {
		return Problem{
			Reason: "systemctl is not on PATH, so this machine does not run systemd",
			Fix:    "run vesta serve under your own supervisor, or use a Linux with systemd",
		}
	}
	if p.Getenv("XDG_RUNTIME_DIR") == "" {
		return Problem{
			Reason: "XDG_RUNTIME_DIR is empty: this shell is not a login session (a container, su, sudo su, or ssh without pam_systemd)",
			Fix:    "log in again as this user (a console, or ssh straight to the account), or export XDG_RUNTIME_DIR=/run/user/$(id -u) when that directory exists",
		}
	}
	out, err := p.Output(ctx, "systemctl", "--user", "show-environment")
	if err == nil {
		return Problem{}
	}
	why := strings.TrimSpace(lastLine(out))
	if why == "" {
		why = err.Error()
	}
	return Problem{
		Reason: "systemctl --user cannot reach your systemd user manager: " + why,
		Fix:    "log in again as this user so systemd starts your user manager (`loginctl enable-linger $USER` as root keeps it running without a login); in a container or WSL without systemd there is none, and vesta serve has to run by hand",
	}
}

// Linger reports whether the user manager of the current user outlives their last login, which a Host's services need
// to run when nobody is logged in.
func (p Probe) Linger(ctx context.Context) (bool, error) {
	name := p.Getenv("USER")
	if name == "" {
		u, err := user.Current()
		if err != nil {
			return false, err
		}
		name = u.Username
	}
	out, err := p.Output(ctx, "loginctl", "show-user", name, "--property=Linger", "--value")
	if err != nil {
		return false, fmt.Errorf("loginctl show-user %s: %s", name, strings.TrimSpace(lastLine(out)))
	}
	return strings.TrimSpace(out) == "yes", nil
}

// lastLine is the last non-empty line of s.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
