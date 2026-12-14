//go:build !darwin

package guard

import "context"

// watchParent returns a channel that closes once pid has exited. Only macOS has kqueue; elsewhere (CI on Linux, where
// the guard is tested) the pid is polled.
func watchParent(ctx context.Context, pid int) <-chan struct{} {
	gone := make(chan struct{})
	go pollParent(ctx, pid, gone)
	return gone
}
