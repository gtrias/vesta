package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Holder is one process that holds card memory, as nvidia-smi's process table reports it. The table lists the
// graphics clients (a desktop shell) as well as the compute ones, which `--query-compute-apps` leaves out.
type Holder struct {
	PID   int    `json:"pid"`
	Name  string `json:"name"`  // the process's name, the base of the path nvidia-smi prints
	Bytes uint64 `json:"bytes"` // card memory it holds
}

// holderRE is one row of nvidia-smi's process table: `|    0   N/A  N/A   1234   G   /usr/bin/gnome-shell   16584MiB |`.
var holderRE = regexp.MustCompile(`^\|\s+(?:\d+|N/A)\s+\S+\s+\S+\s+(\d+)\s+(\S+)\s+(.+?)\s+(\d+)MiB\s*\|\s*$`)

// ParseHolders reads the process table at the end of nvidia-smi's output, largest holder first. A row that is not
// a process (the GPU table above it, a "No running processes found" line) is skipped; a process on two cards is
// summed.
func ParseHolders(out string) []Holder {
	var hs []Holder
	for _, line := range strings.Split(out, "\n") {
		m := holderRE.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m == nil {
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		mib, _ := strconv.ParseUint(m[4], 10, 64)
		name := strings.Fields(m[3])[0] // the table may follow the path with its arguments
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		if i := slices.IndexFunc(hs, func(h Holder) bool { return h.PID == pid }); i >= 0 {
			hs[i].Bytes += mib << 20
			continue
		}
		hs = append(hs, Holder{PID: pid, Name: name, Bytes: mib << 20})
	}
	slices.SortStableFunc(hs, func(a, b Holder) int {
		switch {
		case a.Bytes > b.Bytes:
			return -1
		case a.Bytes < b.Bytes:
			return 1
		}
		return 0
	})
	return hs
}

// NvidiaHolders runs nvidia-smi once and returns the processes that hold card memory.
func NvidiaHolders(ctx context.Context) ([]Holder, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nvidia-smi")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("nvidia-smi: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("nvidia-smi: %w", err)
	}
	return ParseHolders(string(out)), nil
}
