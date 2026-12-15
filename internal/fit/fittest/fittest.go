// Package fittest lays out what a Host's Fit reads, for tests: a Machine with fixed room and Nix store paths, weights
// installed in a Store as vesta install leaves them, and a Nix launch's install mark.
package fittest

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/install/mark"
	"github.com/vestahq/vesta/internal/weights"
)

// Machine is a fit.Machine with a fixed room, the Nix store paths it has and the container images docker has. The zero
// Machine has unknown room, which never says no, an empty Nix store and every image.
type Machine struct {
	RAM, DiskFree uint64
	// WiredLimitMiB is sysctl iogpu.wired_limit_mb: 0 is the default.
	WiredLimitMiB uint64
	StorePaths    []string
	// Images are the references docker has; nil means it has them all, an empty list none.
	Images []string
	// Disks are the filesystems by path prefix, the longest prefix of a path being its disk. A path with none is on
	// one disk, of DiskFree bytes, with the store: Dev 1.
	Disks map[string]fit.Disk
}

func (m Machine) Room(config.Host) fit.Room { return fit.Room{RAM: m.RAM, DiskFree: m.DiskFree} }

func (m Machine) Memory(h config.Host, unified bool) gpumem.Memory {
	return gpumem.Of(h, unified, m.RAM, m.WiredLimitMiB)
}

func (m Machine) Disk(path string) fit.Disk {
	best, found := "", false
	for p := range m.Disks {
		if (path == p || strings.HasPrefix(path, strings.TrimSuffix(p, "/")+"/")) && (!found || len(p) > len(best)) {
			best, found = p, true
		}
	}
	if found {
		return m.Disks[best]
	}
	if m.DiskFree > 0 {
		return fit.Disk{Free: m.DiskFree, Dev: 1}
	}
	return fit.Disk{}
}

func (m Machine) HasStorePath(path string) bool { return slices.Contains(m.StorePaths, path) }

func (m Machine) HasImage(ref string) bool { return m.Images == nil || slices.Contains(m.Images, ref) }

// PutWeights installs w in h's Store as a fetch of its whole revision would: each of files, a path in the repo with
// its size in bytes (sparse), and the manifest. Adopted weights are not the Store's; give the Host's Adopted instead.
func PutWeights(t testing.TB, h config.Host, w cookbook.Weights, files map[string]int64) {
	t.Helper()
	dir := weights.StoreDir(h, w)
	m := weights.Manifest{Repo: w.Repo, Revision: w.Revision, Files: []weights.File{}, Complete: [][]string{nil}}
	for p, n := range files {
		path := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(n); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		m.Files = append(m.Files, weights.File{Path: p, Size: n, SHA256: "x"})
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := weights.WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
}

// Installed writes the mark vesta install leaves for l, a Nix, archive or Python launch: its pinned store path (or
// archive sha256 or lock sha256, with its directory made) and its preparation. For a Nix launch the Machine must also have that
// store path for l to be installed. Run directories are under XDG_STATE_HOME, which the
// test should point at a temp dir.
func Installed(t testing.TB, l cookbook.Launch) {
	t.Helper()
	if l.Archive != nil {
		_, sha, ok := l.ArchivePin()
		if !ok {
			t.Fatalf("launch %s pins no archive (install %q)", l.ID, l.Install)
		}
		if err := os.MkdirAll(mark.EngineDir(l.ID, sha), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mark.Write(l.ID, mark.Mark{Archive: sha, Prepare: l.Archive.Prepare, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if l.Python != nil {
		sha, ok := l.PythonLock()
		if !ok {
			t.Fatalf("launch %s has no valid python lock", l.ID)
		}
		if err := os.MkdirAll(mark.EngineDir(l.ID, sha), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := mark.Write(l.ID, mark.Mark{Python: sha, Prepare: l.Python.Prepare, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		return
	}
	out, ok := l.NixOut()
	if !ok {
		t.Fatalf("launch %s pins no Nix store path (install %q)", l.ID, l.Install)
	}
	if err := mark.Write(l.ID, mark.Mark{Out: out, Prepare: l.Nix.Prepare, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
}
