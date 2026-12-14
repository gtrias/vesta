package berth

import "syscall"

// wrapperSysProcAttr makes the kernel SIGTERM the wrapper when vesta dies, so Berth forwards the signal to the
// engine's group and releases the lease instead of leaving the engine running unleased. Go caveat: Pdeathsig fires when
// the OS thread that started the process exits, not when vesta does. vesta never LockOSThreads the goroutines that
// start wrappers, so that thread lives as long as the process.
func wrapperSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
