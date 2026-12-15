// Package service plans the install and removal of `vesta serve` as a user service: a systemd user unit on Linux, a
// LaunchAgent on macOS. A Plan is data (files to write or remove, commands to run), so `vesta init --dry-run` can print
// it and tests can read it; Apply carries it out. Nothing here uses sudo.
package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	osuser "os/user"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/vestahq/vesta/deploy"
	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
)

// UnitName is the systemd user unit's name.
const UnitName = "vesta.service"

// Spec is the machine a service is installed on.
type Spec struct {
	GOOS string
	UID  int
	// User is the login name, for `loginctl enable-linger`.
	User string
	Home string
	// ConfigDir is the user's config directory ($XDG_CONFIG_HOME or ~/.config), where systemd's user units live.
	ConfigDir string
	// Exe is the absolute path of the vesta binary the service runs.
	Exe string
}

// userConfigDir is $XDG_CONFIG_HOME or ~/.config: the parent of Vesta's own directory, where systemd looks for user units.
func userConfigDir(home string) string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return d
	}
	return filepath.Join(home, ".config")
}

// Local is the Spec of this machine and the running binary.
func Local() (Spec, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Spec{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return Spec{}, err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	user := os.Getenv("USER")
	if u, err := osuser.Current(); err == nil {
		user = u.Username
	}
	return Spec{GOOS: runtime.GOOS, UID: os.Getuid(), User: user, Home: home, ConfigDir: userConfigDir(home), Exe: exe}, nil
}

// Step is one thing a Plan does: write a file, remove one, make a directory, or run a command. Desc says it in one line.
type Step struct {
	Desc   string
	Write  string // path of the file to write with Body
	Body   []byte
	Remove string // path to remove; an absent file is fine
	Mkdir  string
	Cmd    []string
	// Optional steps that fail are reported in Note, not as a failure: Note says what to do instead.
	Optional bool
	Silent   bool // with Optional: a failure is the normal case and says nothing
	Note     string
}

// Plan is an ordered list of Steps.
type Plan []Step

// Descs are the Steps' descriptions.
func (p Plan) Descs() []string {
	out := make([]string, len(p))
	for i, s := range p {
		out[i] = s.Desc
	}
	return out
}

// Runner runs one command and returns its output, stdout and stderr together.
type Runner func(ctx context.Context, name string, args ...string) (string, error)

// ExecRunner is the Runner of this machine.
func ExecRunner(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// Apply runs p in order and stops at the first Step that fails, unless it is Optional: then its Note (or the error) goes to
// warn and the next Step runs. A file already holding Body is left alone.
func Apply(ctx context.Context, p Plan, run Runner, warn func(string)) error {
	for _, s := range p {
		var err error
		switch {
		case s.Write != "":
			if cur, rerr := os.ReadFile(s.Write); rerr == nil && bytes.Equal(cur, s.Body) {
				continue
			}
			if err = os.MkdirAll(filepath.Dir(s.Write), 0o755); err == nil {
				err = atomicfile.Write(s.Write, s.Body, 0o644)
			}
		case s.Remove != "":
			if err = os.Remove(s.Remove); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		case s.Mkdir != "":
			err = os.MkdirAll(s.Mkdir, 0o755)
		case len(s.Cmd) > 0:
			var out string
			if out, err = run(ctx, s.Cmd[0], s.Cmd[1:]...); err != nil && strings.TrimSpace(out) != "" {
				err = fmt.Errorf("%w: %s", err, lastLine(out))
			}
		}
		if err == nil {
			continue
		}
		if s.Optional && s.Silent {
			continue
		}
		if s.Optional {
			msg := s.Note
			if msg == "" {
				msg = s.Desc + ": " + err.Error()
			}
			warn(msg)
			continue
		}
		return fmt.Errorf("%s: %w", s.Desc, err)
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// UnitPath is where the systemd unit is written, PlistPath the LaunchAgent. Path is the one of this Spec's OS.
func (s Spec) UnitPath() string { return filepath.Join(s.ConfigDir, "systemd", "user", UnitName) }

func (s Spec) PlistPath() string {
	return filepath.Join(s.Home, "Library", "LaunchAgents", config.LaunchdLabel+".plist")
}

// Path is the service file of this Spec's OS.
func (s Spec) Path() string {
	if s.GOOS == "darwin" {
		return s.PlistPath()
	}
	return s.UnitPath()
}

func (s Spec) defaultExe() string { return filepath.Join(s.Home, ".local", "bin", "vesta") }

// Render is the service file for this Spec, the embedded one with the binary's path and the home directory filled in.
func (s Spec) Render() ([]byte, error) {
	if s.GOOS == "darwin" {
		text := strings.ReplaceAll(deploy.PlistTemplate, "@HOME@/.local/bin/vesta", xmlEscape(s.Exe))
		return []byte(strings.ReplaceAll(text, "@HOME@", xmlEscape(s.Home))), nil
	}
	const line = "ExecStart=%h/.local/bin/vesta serve"
	if !strings.Contains(deploy.Unit, line) {
		return nil, errors.New("the embedded vesta.service has no ExecStart line to fill in")
	}
	if s.Exe == s.defaultExe() || s.Exe == "" {
		return []byte(deploy.Unit), nil
	}
	if strings.ContainsAny(s.Exe, " \t\"'\\%$") {
		return nil, fmt.Errorf("%s has a character a systemd unit cannot hold unquoted: move vesta to a plain path such as ~/.local/bin/vesta", s.Exe)
	}
	return []byte(strings.Replace(deploy.Unit, line, "ExecStart="+s.Exe+" serve", 1)), nil
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// StateDir is the directory the LaunchAgent's log goes in.
func (s Spec) logDir() string { return filepath.Join(s.Home, ".local", "state", "vesta") }

// target is launchd's name for this user's service.
func (s Spec) target() string { return fmt.Sprintf("gui/%d/%s", s.UID, config.LaunchdLabel) }

// Install is the plan that writes the service file and, when start is set, starts the service now and at every login.
func (s Spec) Install(start bool) (Plan, error) {
	body, err := s.Render()
	if err != nil {
		return nil, err
	}
	path := s.Path()
	if s.GOOS == "darwin" {
		p := Plan{
			{Desc: "make " + s.logDir() + " (the LaunchAgent's log)", Mkdir: s.logDir()},
			{Desc: "write " + path, Write: path, Body: body},
		}
		if start {
			p = append(p,
				Step{Desc: "launchctl bootout gui/" + fmt.Sprint(s.UID) + " " + path + " (when it was loaded)", Cmd: []string{"launchctl", "bootout", "gui/" + fmt.Sprint(s.UID), path}, Optional: true, Silent: true},
				Step{Desc: "launchctl bootstrap gui/" + fmt.Sprint(s.UID) + " " + path, Cmd: []string{"launchctl", "bootstrap", "gui/" + fmt.Sprint(s.UID), path}})
		}
		return p, nil
	}
	p := Plan{
		{Desc: "write " + path, Write: path, Body: body},
		{Desc: "systemctl --user daemon-reload", Cmd: []string{"systemctl", "--user", "daemon-reload"}},
	}
	if start {
		p = append(p, Step{Desc: "systemctl --user enable --now " + UnitName, Cmd: []string{"systemctl", "--user", "enable", "--now", UnitName}})
		if s.User != "" {
			p = append(p, Step{Desc: "loginctl enable-linger " + s.User + " (keeps the service running after you log out)", Cmd: []string{"loginctl", "enable-linger", s.User},
				Optional: true, Note: "linger is off, so vesta stops when you log out; run once: sudo loginctl enable-linger " + s.User})
		}
	} else {
		p = append(p, Step{Desc: "systemctl --user enable " + UnitName, Cmd: []string{"systemctl", "--user", "enable", UnitName}})
	}
	return p, nil
}

// Uninstall is the plan that stops and disables the service and removes its file.
func (s Spec) Uninstall() Plan {
	path := s.Path()
	if s.GOOS == "darwin" {
		return Plan{
			{Desc: "launchctl bootout gui/" + fmt.Sprint(s.UID) + " " + path, Cmd: []string{"launchctl", "bootout", "gui/" + fmt.Sprint(s.UID), path}, Optional: true, Silent: true},
			{Desc: "remove " + path, Remove: path},
		}
	}
	return Plan{
		{Desc: "systemctl --user disable --now " + UnitName, Cmd: []string{"systemctl", "--user", "disable", "--now", UnitName}, Optional: true, Silent: true},
		{Desc: "remove " + path, Remove: path},
		{Desc: "systemctl --user daemon-reload", Cmd: []string{"systemctl", "--user", "daemon-reload"}, Optional: true, Silent: true},
	}
}

// Status is what is known about the service.
type Status struct {
	Path      string `json:"path"`
	Installed bool   `json:"installed"` // the file exists
	Current   bool   `json:"current"`   // it is the file this vesta would write
	Enabled   string `json:"enabled"`   // systemd's is-enabled answer; "" on a Mac
	Active    string `json:"active"`    // systemd's is-active answer, or "loaded" / "not loaded" on a Mac
}

// Status reads the service file and asks the service manager.
func (s Spec) Status(ctx context.Context, run Runner) Status {
	st := Status{Path: s.Path()}
	cur, err := os.ReadFile(st.Path)
	if err != nil {
		return st
	}
	st.Installed = true
	if want, err := s.Render(); err == nil {
		st.Current = bytes.Equal(cur, want)
	}
	if s.GOOS == "darwin" {
		if _, err := run(ctx, "launchctl", "print", s.target()); err == nil {
			st.Active = "loaded"
		} else {
			st.Active = "not loaded"
		}
		return st
	}
	en, _ := run(ctx, "systemctl", "--user", "is-enabled", UnitName)
	ac, _ := run(ctx, "systemctl", "--user", "is-active", UnitName)
	st.Enabled, st.Active = firstWord(en), firstWord(ac)
	return st
}

func firstWord(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return "unknown"
	}
	return f[0]
}

// Restart is the Step that restarts a running service, so it reads a changed host.json.
func (s Spec) Restart() Step {
	if s.GOOS == "darwin" {
		return Step{Desc: "launchctl kickstart -k " + s.target(), Cmd: []string{"launchctl", "kickstart", "-k", s.target()}}
	}
	return Step{Desc: "systemctl --user restart " + UnitName, Cmd: []string{"systemctl", "--user", "restart", UnitName}}
}
