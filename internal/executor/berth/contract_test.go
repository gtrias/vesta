package berth

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/executor/executortest"
)

func TestExecutorContract(t *testing.T) {
	quickPolls(t)
	executortest.Run(t, func(t *testing.T) executortest.Harness {
		leases := t.TempDir()
		e := New(config.BerthConfig{Bin: leasingWrapper(t, leases), Socket: berthdLeasing(t, leases)})
		return executortest.Harness{Exec: e, Spec: executor.Spec{Name: "basalt", Argv: []string{"sleep", "300"}}}
	})
}

// leasingWrapper stands in for `berth run`: it records its pid under dir/<--as name>, as the lease Berth would grant,
// then execs the engine, so the engine's pid is the wrapper's.
func leasingWrapper(t *testing.T, dir string) string {
	return fakeWrapper(t, fmt.Sprintf(`while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do
  if [ "$1" = "--as" ]; then name=$2; shift; fi
  shift
done
shift
echo $$ > %q/"$name"
exec "$@"`, dir))
}

// berthdLeasing is a fake berthd over the leases leasingWrapper records: status lists the live ones as active, stop
// SIGTERMs the engine and drops its lease (refusing one it does not hold, as Berth does), and events and acquire keep
// their connection open until the client closes it, acquire after granting.
func berthdLeasing(t *testing.T, dir string) string {
	return fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		if err := json.NewDecoder(c).Decode(&req); err != nil {
			return
		}
		enc := json.NewEncoder(c)
		switch req.Op {
		case opStatus:
			var ls []lease
			for name := range liveLeases(dir) {
				ls = append(ls, lease{Engine: name, State: leaseActive, Used: 1 << 30})
			}
			_ = enc.Encode(msg{Op: opStatus, Status: &status{Leases: ls}})
		case opStop:
			pid, ok := liveLeases(dir)[req.Engine]
			if !ok {
				_ = enc.Encode(msg{Op: opRefused, Reason: "no running engine named " + req.Engine + " under a lease"})
				return
			}
			_ = os.Remove(filepath.Join(dir, req.Engine))
			_ = syscall.Kill(pid, syscall.SIGTERM)
			_ = enc.Encode(msg{Op: opStop})
		case opAcquire:
			_ = enc.Encode(msg{Op: opGranted})
			_, _ = io.Copy(io.Discard, c)
		case opEvents:
			_, _ = io.Copy(io.Discard, c)
		}
	})
}

// liveLeases maps each recorded lease whose process still runs to its pid. A lease whose process is gone is dropped.
func liveLeases(dir string) map[string]int {
	out := map[string]int{}
	entries, _ := os.ReadDir(dir)
	for _, ent := range entries {
		path := filepath.Join(dir, ent.Name())
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil {
			continue // the wrapper has created the file but not written its pid yet
		}
		if syscall.Kill(pid, 0) != nil {
			_ = os.Remove(path)
			continue
		}
		out[ent.Name()] = pid
	}
	return out
}
