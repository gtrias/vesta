package berth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"
)

// daemonUp is how long StartDaemon waits for berthd's socket to answer after systemd started the unit.
const daemonUp = 10 * time.Second

// Down is why berthd cannot be reached, "" when its socket answers. It is cheap: one dial, no request.
func (e *Executor) Down(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	conn, err := e.dial(ctx)
	if err != nil {
		return fmt.Sprintf("berthd is unreachable: %v", err)
	}
	_ = conn.Close()
	return ""
}

// StartDaemon starts the berthd user service (`systemctl --user start berthd`) and returns once its socket answers.
// It does nothing when berthd already answers.
func (e *Executor) StartDaemon(ctx context.Context) error {
	if e.Down(ctx) == "" {
		return nil
	}
	slog.Warn("berthd is not running; starting it", "socket", e.sock)
	start := e.startUnit
	if start == nil {
		start = systemctlStart
	}
	if err := start(ctx); err != nil {
		return fmt.Errorf("start berthd: %w", err)
	}
	deadline := time.Now().Add(daemonUp)
	for {
		if e.Down(ctx) == "" {
			slog.Info("berthd started", "socket", e.sock)
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("berthd was started but %s does not answer; see `journalctl --user -u berthd`", e.sock)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// systemctlStart is a variable so tests never start the real berthd.
var systemctlStart = func(ctx context.Context) error {
	out, err := exec.CommandContext(ctx, "systemctl", "--user", "start", "berthd").CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}
