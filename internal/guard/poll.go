package guard

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// pollParent closes gone once pid no longer exists, checking every 200 ms until ctx ends.
func pollParent(ctx context.Context, pid int, gone chan<- struct{}) {
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			close(gone)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
