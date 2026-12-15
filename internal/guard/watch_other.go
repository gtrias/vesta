//go:build !darwin && !linux

package guard

import "context"

// watchParent returns a channel that closes once pid has exited. macOS has kqueue and Linux the parent death signal;
// elsewhere the pid is polled.
func watchParent(ctx context.Context, pid int) <-chan struct{} {
	gone := make(chan struct{})
	go pollParent(ctx, pid, gone)
	return gone
}
