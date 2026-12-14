// Package sockettest gives tests a directory short enough to hold a unix socket. t.TempDir is named after the test and
// sits under $TMPDIR, which on macOS is /var/folders/xx/.../T: a socket path past 104 bytes there is refused by bind
// (108 on Linux).
package sockettest

import (
	"os"
	"testing"
)

// Dir returns a new empty directory with a short name, removed when t ends.
func Dir(t testing.TB) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "v")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
