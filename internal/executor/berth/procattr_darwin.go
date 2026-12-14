package berth

import "syscall"

// wrapperSysProcAttr is the wrapper's process attributes on macOS, which has no Pdeathsig: the wrapper gets its own
// process group and a dead vesta does not signal it.
func wrapperSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
