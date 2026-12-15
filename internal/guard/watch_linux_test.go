package guard

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The test binary plays two parts besides the tests, chosen by watchRole: "parent" starts a "watcher" child and waits
// to be killed; "watcher" watches its parent and writes to watchOut what it sees.
const (
	watchRole = "VESTA_GUARD_TEST_ROLE"
	watchOut  = "VESTA_GUARD_TEST_OUT"
)

func TestMain(m *testing.M) {
	switch os.Getenv(watchRole) {
	case "parent":
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), watchRole+"=watcher")
		if err := c.Start(); err != nil {
			os.Exit(1)
		}
		time.Sleep(time.Hour)
		os.Exit(0)
	case "watcher":
		os.Exit(watcher())
	}
	os.Exit(m.Run())
}

func watcher() int {
	out := os.Getenv(watchOut)
	gone := watchParent(context.Background(), os.Getppid())
	var sig int32
	if err := unix.Prctl(unix.PR_GET_PDEATHSIG, uintptr(unsafe.Pointer(&sig)), 0, 0, 0); err != nil {
		return 1
	}
	_ = os.WriteFile(out, fmt.Appendf(nil, "armed %d\n", sig), 0o644)
	select {
	case <-gone:
		f, err := os.OpenFile(out, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return 1
		}
		defer f.Close()
		_, _ = f.WriteString("gone\n")
		return 0
	case <-time.After(30 * time.Second):
		return 1
	}
}

// On Linux the guard learns its parent's death from the kernel's parent death signal, not by polling.
func TestWatchParentUsesTheParentDeathSignal(t *testing.T) {
	out := t.TempDir() + "/watch"
	parent := exec.Command(os.Args[0])
	parent.Env = append(os.Environ(), watchRole+"=parent", watchOut+"="+out)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill() })
	read := func(want string) string {
		t.Helper()
		var got string
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			b, _ := os.ReadFile(out)
			if got = string(b); strings.Contains(got, want) {
				return got
			}
		}
		t.Fatalf("watcher wrote %q; want %q", got, want)
		return ""
	}
	if got, want := read("armed"), fmt.Sprintf("armed %d\n", syscall.SIGUSR2); got != want {
		t.Fatalf("watcher wrote %q; want %q: the parent death signal is not set", got, want)
	}
	_ = parent.Process.Kill()
	_, _ = parent.Process.Wait()
	read("gone")
}

// A pid that is not the guard's parent (the serve that adopted it) is polled: no death signal is asked for.
func TestWatchParentPollsAPidThatIsNotTheParent(t *testing.T) {
	sleeper := exec.Command("sleep", "300")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gone := watchParent(ctx, sleeper.Process.Pid)
	_ = sleeper.Process.Kill()
	_, _ = sleeper.Process.Wait()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not see the pid exit")
	}
}
