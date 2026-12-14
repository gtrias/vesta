package guard

import (
	"context"
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

// watchParent returns a channel that closes once pid has exited: a kqueue EVFILT_PROC with NOTE_EXIT, registered first
// and checked with kill(pid, 0) after, so a parent that died before the registration is not missed (ESRCH from the
// registration counts as dead too).
func watchParent(ctx context.Context, pid int) <-chan struct{} {
	gone := make(chan struct{})
	kq, err := unix.Kqueue()
	if err != nil {
		go pollParent(ctx, pid, gone)
		return gone
	}
	ev := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	if _, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil); err != nil {
		_ = unix.Close(kq)
		if errors.Is(err, unix.ESRCH) {
			close(gone)
		} else {
			go pollParent(ctx, pid, gone)
		}
		return gone
	}
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		_ = unix.Close(kq)
		close(gone)
		return gone
	}
	go func() {
		defer unix.Close(kq)
		out := make([]unix.Kevent_t, 1)
		wait := unix.Timespec{Nsec: 500_000_000}
		for ctx.Err() == nil {
			n, err := unix.Kevent(kq, nil, out, &wait)
			if err != nil && !errors.Is(err, unix.EINTR) {
				return
			}
			if n > 0 {
				close(gone)
				return
			}
		}
	}()
	return gone
}
