// Package mark is what vesta install leaves in a launch's run directory when it finishes: the Nix store path it built,
// the archive it unpacked or the Python environment it built from a lock, and the preparation it ran, or the container
// image it pulled. Install writes it last; a Host's Fit reads it to tell whether the launch is installed.
package mark

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
)

// file is the mark's name in the run directory.
const file = ".vesta-install.json"

// RunDir is a launch's run directory: where a host launch starts and its preparation runs.
func RunDir(launchID string) string { return filepath.Join(config.StateDir(), "run", launchID) }

// OutLink is the link to a launch's built package; it is the package's Nix gcroot.
func OutLink(launchID string) string { return filepath.Join(config.StateDir(), "nix", launchID) }

// EngineDir is where vesta install unpacks the archive a launch pins by sha256 (hex), or builds the Python environment
// of the lock with that sha256: one directory per pin, so an engine of another build never overwrites the one a running
// Deployment uses.
func EngineDir(launchID, sha string) string {
	return filepath.Join(config.DataDir(), "engines", launchID, sha[:12])
}

// Mark is what a finished install wrote: the store path it built, the preparation it ran, the image reference it
// pulled (a container launch), and when.
type Mark struct {
	Out     string    `json:"out,omitempty"`
	Archive string    `json:"archive,omitempty"` // an archive launch: the sha256 of the archive unpacked
	Python  string    `json:"python,omitempty"`  // a Python launch: the sha256 of the lock its environment was built from
	Prepare []string  `json:"prepare,omitempty"`
	Image   string    `json:"image,omitempty"`
	At      time.Time `json:"at"`
}

// Read reads a launch's mark; ok is false when there is none.
func Read(launchID string) (m Mark, ok bool, err error) {
	b, err := os.ReadFile(filepath.Join(RunDir(launchID), file))
	if errors.Is(err, fs.ErrNotExist) {
		return Mark{}, false, nil
	}
	if err != nil {
		return Mark{}, false, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return Mark{}, false, fmt.Errorf("install mark of %s: %w", launchID, err)
	}
	return m, true, nil
}

// Write writes a launch's mark through a temporary file, so a reader never sees half of one. It makes the run
// directory when there is none.
func Write(launchID string, m Mark) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	dir := RunDir(launchID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, file)
	return atomicfile.Write(path, append(b, '\n'), 0o644)
}

// Remove deletes a launch's mark: an install that runs again is not installed until it finishes.
func Remove(launchID string) error {
	err := os.Remove(filepath.Join(RunDir(launchID), file))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
