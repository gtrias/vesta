package fit

import (
	"testing"
	"time"
)

// PinNow makes Fit's clock read at for the rest of the test.
func PinNow(t *testing.T, at time.Time) {
	t.Helper()
	prev := now
	now = func() time.Time { return at }
	t.Cleanup(func() { now = prev })
}
