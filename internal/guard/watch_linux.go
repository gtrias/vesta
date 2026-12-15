package guard

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// parentDeathSignal is the signal the kernel sends the guard when its parent dies (prctl PR_SET_PDEATHSIG). SIGUSR1 is
// taken: it tells the guard to re-read its parent.
const parentDeathSignal = syscall.SIGUSR2

// watchParent returns a channel that closes once pid has exited. When pid is this process's parent, the guard asks the
// kernel for parentDeathSignal at the parent's death, which is what Pdeathsig does for a Berth wrapper; it checks the
// parent once more after asking, so a parent that died first is not missed. The kernel also sends the signal when the
// parent thread that started the guard ends while the parent lives on, so a signal counts only once the guard has a new
// parent. Any other pid (the serve that adopted the guard, which is not its parent) is polled.
func watchParent(ctx context.Context, pid int) <-chan struct{} {
	gone := make(chan struct{})
	if pid != os.Getppid() {
		go pollParent(ctx, pid, gone)
		return gone
	}
	// The registration stays when ctx ends: the death signal may still come, and must not end the guard.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, parentDeathSignal)
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(parentDeathSignal), 0, 0, 0); err != nil {
		go pollParent(ctx, pid, gone)
		return gone
	}
	if os.Getppid() != pid {
		close(gone)
		return gone
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-sig:
				if os.Getppid() != pid {
					close(gone)
					return
				}
			}
		}
	}()
	return gone
}
