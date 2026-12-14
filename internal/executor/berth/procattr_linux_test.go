package berth

import (
	"syscall"
	"testing"
)

// On Linux the kernel SIGTERMs the wrapper when vesta dies, which is how Berth releases the lease of an engine vesta
// no longer supervises.
func TestWrapperSysProcAttrSignalsOnVestaDeath(t *testing.T) {
	if a := wrapperSysProcAttr(); a.Pdeathsig != syscall.SIGTERM {
		t.Errorf("wrapperSysProcAttr = %+v; want Pdeathsig SIGTERM", a)
	}
}
