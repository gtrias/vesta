package local

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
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
