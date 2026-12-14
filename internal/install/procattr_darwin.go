package install

import "syscall"

// cmdSysProcAttr puts a step in its own process group. macOS has no Pdeathsig, so a dead vesta does not signal it.
func cmdSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
