package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Runner runs Nix for the Installer and for vesta cookbook pin and check. NixRunner is the real one; tests inject fakes.
type Runner interface {
	// Available is nil when Nix and its daemon answer, else an error wrapping ErrNoNix.
	Available(ctx context.Context) error
	// Build builds pkg of flake, links it at outLink (its gcroot), writes Nix's log to log and returns its store path.
	Build(ctx context.Context, flake, pkg, outLink string, log io.Writer) (string, error)
	// Eval returns pkg's store path without building it.
	Eval(ctx context.Context, flake, pkg string) (string, error)
}

// NixFix is how to get a working Nix, for ErrNoNix and vesta host check. vesta passes the flakes flags itself, so the
// plain multi-user install is enough.
const NixFix = "install Nix with `sh <(curl -L https://nixos.org/nix/install) --daemon`, or start nix-daemon if it is installed"

// ErrNoNix is wrapped by Runner.Available's error when the Host has no working Nix.
var ErrNoNix = errors.New("no working Nix on this Host; " + NixFix)

// nixFlags turn on what the Nix CLI calls experimental, so a Host's nix.conf need not.
var nixFlags = []string{"--extra-experimental-features", "nix-command flakes"}

// NixRunner runs the nix command on this Host.
type NixRunner struct{}

func (NixRunner) Available(ctx context.Context) error {
	if _, err := exec.LookPath("nix"); err != nil {
		return ErrNoNix
	}
	out, err := exec.CommandContext(ctx, "nix", append(nixFlags, "store", "info")...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: nix store info: %s", ErrNoNix, strings.TrimSpace(string(out)))
	}
	return nil
}

func (NixRunner) Build(ctx context.Context, flake, pkg, outLink string, log io.Writer) (string, error) {
	if err := os.MkdirAll(filepath.Dir(outLink), 0o755); err != nil {
		return "", err
	}
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, "nix", append(nixFlags, "build", flake+"#"+pkg, "--out-link", outLink,
		"--print-out-paths", "-L")...)
	cmd.Stdout, cmd.Stderr = &stdout, log
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("nix build %s#%s: %w", flake, pkg, err)
	}
	return lastLine(stdout.String()), nil
}

func (NixRunner) Eval(ctx context.Context, flake, pkg string) (string, error) {
	attr := fmt.Sprintf("%s#packages.%s.%s.outPath", flake, nixSystem(), pkg)
	out, err := exec.CommandContext(ctx, "nix", append(nixFlags, "eval", "--raw", attr)...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("nix eval %s: %s", attr, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("nix eval %s: %w", attr, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// nixSystem is Nix's name for this machine's platform.
func nixSystem() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	return arch + "-" + runtime.GOOS
}

// Flake is the Cookbook's flake reference: its nix/ directory, as a path (no git, so a file not committed yet counts).
func Flake(cookbookDir string) string { return "path:" + filepath.Join(cookbookDir, "nix") }

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
