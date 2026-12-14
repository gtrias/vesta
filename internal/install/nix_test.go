package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// nixOnPath puts a `nix` script with the given shell body first (and only) on PATH, and returns the file it writes its
// arguments to, one per line. The body runs with $@ as nix's arguments.
func nixOnPath(t *testing.T, body string) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + argsFile + "'\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(dir, "nix"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return argsFile
}

func argsOf(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// A package with several outputs prints one store path per output: Build returns the last one, and its log gets
// nix's stderr, the build log.
func TestNixRunnerBuildReturnsTheLastOutputPathAndLogsStderr(t *testing.T) {
	args := nixOnPath(t, `printf '/nix/store/aaa-strata-dev\n/nix/store/bbb-strata\n'
echo 'building strata' >&2`)
	outLink := filepath.Join(t.TempDir(), "gcroots", "launch-id")
	var log bytes.Buffer
	got, err := NixRunner{}.Build(context.Background(), "path:/cb/nix", "strata", outLink, &log)
	if err != nil || got != "/nix/store/bbb-strata" {
		t.Fatalf("Build = %q, %v; want the last path", got, err)
	}
	if !strings.Contains(log.String(), "building strata") || strings.Contains(log.String(), "/nix/store/") {
		t.Fatalf("log = %q: want nix's stderr and not the paths it printed on stdout", log.String())
	}
	if fi, err := os.Stat(filepath.Dir(outLink)); err != nil || !fi.IsDir() {
		t.Fatalf("the gcroot directory was not made: %v", err)
	}
	want := []string{"--extra-experimental-features", "nix-command flakes", "build", "path:/cb/nix#strata", "--out-link", outLink,
		"--print-out-paths", "-L"}
	if got := argsOf(t, args); strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("nix ran with %q, want %q", got, want)
	}
}

func TestNixRunnerBuildFailureNamesThePackageAndKeepsTheLog(t *testing.T) {
	nixOnPath(t, `echo 'error: builder for strata failed' >&2
exit 1`)
	var log bytes.Buffer
	got, err := NixRunner{}.Build(context.Background(), "path:/cb/nix", "strata", filepath.Join(t.TempDir(), "out"), &log)
	if err == nil || got != "" || !strings.Contains(err.Error(), "path:/cb/nix#strata") {
		t.Fatalf("Build = %q, %v; want an error naming the flake and package", got, err)
	}
	if !strings.Contains(log.String(), "builder for strata failed") {
		t.Fatalf("log = %q: the reason must reach the install log", log.String())
	}
}

// Eval asks for the package's outPath for this machine's platform, and a failure carries nix's own message.
func TestNixRunnerEvalReturnsTheStorePathOrNixsError(t *testing.T) {
	args := nixOnPath(t, `printf '/nix/store/ccc-strata\n'`)
	got, err := NixRunner{}.Eval(context.Background(), "path:/cb/nix", "strata")
	if err != nil || got != "/nix/store/ccc-strata" {
		t.Fatalf("Eval = %q, %v", got, err)
	}
	a := argsOf(t, args)
	attr := a[len(a)-1]
	if a[2] != "eval" || a[3] != "--raw" || attr != "path:/cb/nix#packages."+nixSystem()+".strata.outPath" {
		t.Fatalf("nix ran with %q", a)
	}

	nixOnPath(t, `echo "error: flake 'path:/cb/nix' does not provide attribute 'strata'" >&2
echo 'stdout noise'
exit 1`)
	got, err = NixRunner{}.Eval(context.Background(), "path:/cb/nix", "strata")
	if err == nil || got != "" || !strings.Contains(err.Error(), "does not provide attribute 'strata'") ||
		strings.Contains(err.Error(), "stdout noise") {
		t.Fatalf("Eval = %q, %v; want nix's stderr in the error", got, err)
	}
}

// A nix that is on PATH but whose daemon does not answer is reported as no working Nix, with what nix said.
func TestNixRunnerAvailableReportsTheDaemonsAnswer(t *testing.T) {
	nixOnPath(t, `echo 'error: cannot connect to socket at /nix/var/nix/daemon-socket/socket' >&2
exit 1`)
	err := NixRunner{}.Available(context.Background())
	if !errors.Is(err, ErrNoNix) || !strings.Contains(err.Error(), "cannot connect to socket") {
		t.Fatalf("Available = %v; want ErrNoNix with nix's message", err)
	}
	nixOnPath(t, `exit 0`)
	if err := (NixRunner{}).Available(context.Background()); err != nil {
		t.Fatalf("Available with a working nix = %v", err)
	}
}
