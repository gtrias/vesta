package local

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// guardAttr gives the guard a session of its own, so a signal to vesta's group does not reach it.
func guardAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

type psRow struct {
	pid, pgid int
	rssKiB    uint64
}

// psRows lists every process: `ps -axo pid=,pgid=,rss=` is the same on macOS and Linux.
func psRows(ctx context.Context) ([]psRow, error) {
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,pgid=,rss=").Output()
	if err != nil {
		return nil, err
	}
	return parsePS(string(out)), nil
}

func parsePS(s string) []psRow {
	var rows []psRow
	for l := range strings.Lines(s) {
		f := strings.Fields(l)
		if len(f) != 3 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		pgid, e2 := strconv.Atoi(f[1])
		rss, e3 := strconv.ParseUint(f[2], 10, 64)
		if e1 == nil && e2 == nil && e3 == nil {
			rows = append(rows, psRow{pid, pgid, rss})
		}
	}
	return rows
}

// procStart is what ps says the start time of pid is ("" when it cannot say): with the pid it tells a process from
// another that was given the same pid later.
func procStart(pid int) string {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
