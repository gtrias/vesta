package berth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

func init() {
	// No test may start the real berthd of the machine it runs on.
	systemctlStart = func(context.Context) error { return errors.New("systemctl is not available in tests") }
}

// With berthd stopped (no socket), Start starts it once and then runs the wrapper, which is granted.
func TestStartStartsBerthdWhenItsSocketIsMissing(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "berth.sock")
	bin := fakeWrapper(t, `echo "berth: granted lease-7" >&2
sleep 30`)
	e := New(config.BerthConfig{Bin: bin, Socket: sock})
	starts := 0
	e.startUnit = func(context.Context) error {
		starts++
		ln, err := net.Listen("unix", sock) // berthd coming up
		if err != nil {
			return err
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				var req msg
				_ = json.NewDecoder(c).Decode(&req)
				reply := msg{Op: req.Op}
				if req.Op == opStatus {
					reply.Status = &status{Leases: []lease{{ID: "lease-7", Engine: "basalt", State: leaseActive}}}
				}
				_ = json.NewEncoder(c).Encode(reply)
				c.Close()
			}
		}()
		return nil
	}
	p, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}, Log: filepath.Join(t.TempDir(), "e.log")})
	if err != nil {
		t.Fatalf("Start = %v; want berthd started and the lease granted", err)
	}
	defer e.Stop(context.Background(), "basalt")
	_ = p
	if starts != 1 {
		t.Errorf("berthd started %d times; want once", starts)
	}
}

// When berthd cannot be started the wrapper still runs and gives Berth's reason; the start error names nothing new.
func TestStartGoesOnWhenBerthdCannotBeStarted(t *testing.T) {
	bin := fakeWrapper(t, `echo "berth: berthd unreachable; not starting basalt" >&2
exit 75`)
	e := New(config.BerthConfig{Bin: bin, Socket: filepath.Join(t.TempDir(), "none.sock")})
	e.startUnit = func(context.Context) error { return errors.New("unit not found") }
	_, err := e.Start(context.Background(), executor.Spec{Name: "basalt", Argv: []string{"engine"}, Log: filepath.Join(t.TempDir(), "e.log")})
	if err == nil || !strings.Contains(err.Error(), "berthd unreachable") {
		t.Errorf("err = %v; want Berth's reason", err)
	}
}

func TestDownReportsTheMissingSocket(t *testing.T) {
	e := New(config.BerthConfig{Socket: filepath.Join(t.TempDir(), "none.sock")})
	if why := e.Down(context.Background()); !strings.Contains(why, "berthd is unreachable") {
		t.Errorf("Down = %q", why)
	}
	sock := berthdGranting(t, "x", nil)
	if _, err := os.Stat(sock); err != nil {
		t.Fatal(err)
	}
	if why := New(config.BerthConfig{Socket: sock}).Down(context.Background()); why != "" {
		t.Errorf("Down with berthd up = %q", why)
	}
}
