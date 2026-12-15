package local

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/executor"
)

func startSleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	c := exec.Command("sleep", "300")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill() })
	return c
}

func execGuard(t *testing.T, parent int, argv ...string) *exec.Cmd {
	t.Helper()
	args := append([]string{"guard", "--parent", strconv.Itoa(parent), "--grace", "2s", "--"}, argv...)
	c := exec.Command(os.Args[0], args...)
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Process.Kill() })
	return c
}

// fakeDocker writes a stand-in for the docker CLI over a state file of "<id> <deployment>" lines, one per labelled
// container, seeded with containers. It answers `ps -a --filter label=vesta.deployment[=name] --format ...` and
// `rm -f <id>...`. It returns the CLI's path and a func that reads the containers left.
func fakeDocker(t *testing.T, containers map[string]string) (string, func() map[string]string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "docker")
	script := `#!/bin/sh
state="$(dirname "$0")/state"
touch "$state"
case "$1" in
ps)
	want=${4#label=` + executor.ContainerLabel + `}
	want=${want#=}
	while read -r id dep; do
		if [ -z "$want" ] || [ "$dep" = "$want" ]; then echo "$id $dep"; fi
	done < "$state"
	;;
rm)
	shift 2
	for id in "$@"; do
		grep -v "^$id " "$state" > "$state.tmp"
		mv "$state.tmp" "$state"
	done
	;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for id, dep := range containers {
		addContainer(t, bin, id, dep)
	}
	left := func() map[string]string {
		b, err := os.ReadFile(filepath.Join(dir, "state"))
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if id, dep, ok := strings.Cut(l, " "); ok {
				got[id] = dep
			}
		}
		return got
	}
	return bin, left
}

// addContainer adds container id, labelled dep, to the state of the fakeDocker at bin.
func addContainer(t *testing.T, bin, id, dep string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(filepath.Dir(bin), "state"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(id + " " + dep + "\n"); err != nil {
		t.Fatal(err)
	}
}
