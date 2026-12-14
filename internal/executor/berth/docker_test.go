package berth

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

// No test reaches the Host's docker: an Executor finds none unless a test gives it fakeDocker.
func init() { dockerBin = "vesta-test-no-docker" }

// fakeDocker writes a stand-in for the docker CLI over a state file of "<id> <deployment>" lines, one per labelled
// container, seeded with containers. It answers `ps -a --filter label=vesta.deployment[=name] --format ...` and
// `rm -f <id>...`. It returns the CLI's path and a func that reads the containers left.
func fakeDocker(t *testing.T, containers map[string]string) (string, func() map[string]string) {
	t.Helper()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	var seed strings.Builder
	for id, dep := range containers {
		seed.WriteString(id + " " + dep + "\n")
	}
	if err := os.WriteFile(state, []byte(seed.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
state='` + state + `'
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
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	left := func() map[string]string {
		b, err := os.ReadFile(state)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for line := range strings.Lines(string(b)) {
			if id, dep, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
				got[id] = dep
			}
		}
		return got
	}
	return bin, left
}

// The vicuna orphan of 2026-12-07: Berth's stop ladder killed the docker client of a container launch before its
// container showed up, the wrapper exited and the lease went, and the container kept the card. Stop is not done until
// the container labelled with the Deployment is gone; other Deployments' containers stay.
func TestStopOwnedRemovesContainerThatOutlivedWrapper(t *testing.T) {
	bin := fakeWrapper(t, `sleep 0.3`)
	sock := berthdGranting(t, "vllm", func(req msg) msg { return msg{Op: opStop, Engine: req.Engine} })
	docker, left := fakeDocker(t, map[string]string{"c1": "vllm", "c2": "basalt"})
	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	e.docker = docker

	if _, err := e.Start(context.Background(), executor.Spec{Name: "vllm", Argv: []string{"engine"}, Container: "vesta-vllm"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Stop(context.Background(), "vllm"); err != nil {
		t.Fatal(err)
	}
	if got, want := left(), map[string]string{"c2": "basalt"}; !maps.Equal(got, want) {
		t.Errorf("containers left = %v, want %v", got, want)
	}
}

// A container that runs with no lease at all (left by an earlier vesta, say) is stopped by name too.
func TestStopRemovesContainerWithoutLease(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStop:
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named vllm under a lease"})
		case opStatus:
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{}})
		}
	})
	docker, left := fakeDocker(t, map[string]string{"c1": "vllm"})
	e := New(config.BerthConfig{Socket: sock})
	e.docker = docker

	if err := e.Stop(context.Background(), "vllm"); err != nil {
		t.Fatal(err)
	}
	if got := left(); len(got) != 0 {
		t.Errorf("containers left = %v, want none", got)
	}
}

// A container that refuses to go makes Stop fail: the engine may still run.
func TestStopFailsWhileContainerStays(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch req.Op {
		case opStop:
			_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "no running engine named vllm under a lease"})
		case opStatus:
			_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{}})
		}
	})
	docker := fakeWrapper(t, `case "$1" in
ps) echo "c1 vllm" ;;
rm) echo "Error response from daemon: removal of container c1 is already in progress" >&2; exit 1 ;;
esac`)
	quickPolls(t)
	prevGrace := stopGrace
	stopGrace = 200 * time.Millisecond
	t.Cleanup(func() { stopGrace = prevGrace })
	e := New(config.BerthConfig{Socket: sock})
	e.docker = docker

	err := e.Stop(context.Background(), "vllm")
	if err == nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatalf("Stop = %v, want the removal's refusal", err)
	}
}

// Unleased names each Deployment whose labelled container runs without a lease, so Reconcile can find it; Usage stays
// on the leases.
func TestUnleasedListsContainerWithoutLease(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: []lease{{Engine: "basalt", Used: 5}}}})
	})
	docker, _ := fakeDocker(t, map[string]string{"c1": "basalt", "c2": "vllm"})
	e := New(config.BerthConfig{Socket: sock})
	e.docker = docker

	unleased, err := e.Unleased(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(unleased, []string{"vllm"}) {
		t.Errorf("unleased = %v, want [vllm]", unleased)
	}
	usage, err := e.Usage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]uint64{"basalt": 5}; !maps.Equal(usage, want) {
		t.Errorf("usage = %v, want %v", usage, want)
	}
}
