package install

import "syscall"

// cmdSysProcAttr puts a step in its own process group and has the kernel SIGTERM it when vesta dies.
func cmdSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}
