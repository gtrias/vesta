//go:build live

package berth

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

// orphanHelperEnv makes the test binary act as vesta: start an engine through Berth, print its wrapper pid, then wait
// to be killed.
const orphanHelperEnv = "VESTA_ORPHAN_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(orphanHelperEnv) == "1" {
		e := New(config.BerthConfig{})
		p, err := e.Start(context.Background(), executor.Spec{
			Name: "vesta-orphan", Argv: []string{"sleep", "306"}, Log: os.Getenv("VESTA_ORPHAN_LOG"),
		})
		if err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		fmt.Println("wrapper", p.PID())
		time.Sleep(time.Hour)
	}
	os.Exit(m.Run())
}

// TestLiveEngineDiesWithVesta: when vesta is SIGKILLed, the engine it started must not survive unleased.
func TestLiveEngineDiesWithVesta(t *testing.T) {
	log := t.TempDir() + "/engine.log"
	helper := exec.Command(os.Args[0], "-test.run=^$")
	helper.Env = append(os.Environ(), orphanHelperEnv+"=1", "VESTA_ORPHAN_LOG="+log)
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "wrapper ") {
		_ = helper.Process.Kill()
		t.Fatalf("helper said %q (%v)", line, err)
	}
	wrapper, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "wrapper ")))
	engine := childOf(t, wrapper)
	t.Logf("helper %d wrapper %d engine %d", helper.Process.Pid, wrapper, engine)

	_ = helper.Process.Signal(syscall.SIGKILL)
	_ = helper.Wait()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(engine, 0) != nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	b, _ := os.ReadFile(log)
	_ = syscall.Kill(engine, syscall.SIGKILL)
	t.Fatalf("engine %d still running 15s after vesta was killed; wrapper alive=%v; log:\n%s", engine,
		syscall.Kill(wrapper, 0) == nil, b)
}

// childOf returns the first child pid of pid (any thread), waiting up to 5 s for it to appear.
func childOf(t *testing.T, pid int) int {
	t.Helper()
	for range 50 {
		out, _ := exec.Command("pgrep", "-P", strconv.Itoa(pid)).Output()
		if f := strings.Fields(string(out)); len(f) > 0 {
			n, _ := strconv.Atoi(f[0])
			return n
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	t.Fatalf("no child under wrapper %d", pid)
	return 0
}
