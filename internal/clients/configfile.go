package clients

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// keepBackups is how many of writeConfig's <base>.*.bak backups are kept per file; older ones are removed.
// <base>.orig, the file as Vesta first found it, is never removed.
const keepBackups = 5

// originalSuffix ends the name of the copy of a file as it was before Vesta first replaced it.
const originalSuffix = ".orig"

// maxBackupTries bounds the -n suffixes tried when a backup name is taken within the same nanosecond.
const maxBackupTries = 100

// backupPattern matches the backups writeConfig writes for base. Group 1 is the timestamp, group 2 the optional
// collision suffix.
func backupPattern(base string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(base) + `\.(\d{8}-\d{6}\.\d{9})(?:-(\d+))?\.bak$`)
}

// configTarget returns the file a writer writes for path: path itself, or the file it links to. A symlink survives
// the write and its target is updated; a dangling link is an error.
func configTarget(path string) (string, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return real, nil
}

// readConfig reads path. exists is false, and perm 0600, when the file is absent; otherwise perm is its mode.
func readConfig(path string) (data []byte, exists bool, perm os.FileMode, err error) {
	data, err = os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, 0o600, nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, false, 0, err
	}
	return data, true, fi.Mode().Perm(), nil
}

// writeConfig writes out to path with perm and reports true, unless out equals old. A symlink at path survives: the
// file it links to is replaced (see configTarget). Before replacing an existing file it copies old to
// <base>.<stamp>.bak and prunes that file's oldest backups; the first time, it also keeps old as <base>.orig, which is
// never pruned or overwritten. Both sit beside path, the name the Harness reads, and not beside the link's target:
// a target in a synced folder (omp's models.yml in Syncthing) would spread every Host's backups to the others and
// let their prunings delete each other's. A missing directory is created 0700.
func writeConfig(path string, old []byte, exists bool, out []byte, perm os.FileMode) (bool, error) {
	if exists && bytes.Equal(old, out) {
		return false, nil
	}
	target, err := configTarget(path)
	if err != nil {
		return false, err
	}
	dir, base := filepath.Dir(path), filepath.Base(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	if exists {
		if err := keepOriginal(dir, base, old, perm); err != nil {
			return false, err
		}
		if err := backUp(dir, base, old, perm); err != nil {
			return false, err
		}
	}
	return true, atomicfile.Write(target, out, perm)
}

// backUp copies data to a new <base>.<stamp>.bak in dir and prunes that file's oldest backups.
func backUp(dir, base string, data []byte, perm os.FileMode) error {
	if err := writeBackup(dir, base, data, perm); err != nil {
		return err
	}
	return pruneBackups(dir, base)
}

// keepOriginal writes data to <base>.orig in dir with perm unless that file exists: the copy of the file as it was
// before Vesta first replaced it.
func keepOriginal(dir, base string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(filepath.Join(dir, base+originalSuffix), os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Chmod(perm), f.Close())
}

// removeConfig backs the file at path up like writeConfig does, then deletes it. A file that is absent is not an
// error.
func removeConfig(path string) error {
	data, exists, perm, err := readConfig(path)
	if err != nil || !exists {
		return err
	}
	if err := backUp(filepath.Dir(path), filepath.Base(path), data, perm); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeBackup copies data to a new <base>.<stamp>.bak in dir, with perm. It never overwrites a backup: a name taken
// within the same nanosecond gets a -n suffix.
func writeBackup(dir, base string, data []byte, perm os.FileMode) error {
	stamp := time.Now().Format("20060102-150405.000000000")
	for n := range maxBackupTries {
		name := base + "." + stamp + ".bak"
		if n > 0 {
			name = fmt.Sprintf("%s.%s-%d.bak", base, stamp, n)
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return errors.Join(err, f.Chmod(perm), f.Close())
	}
	return fmt.Errorf("%s: no free backup name in %s", base, dir)
}

// pruneBackups removes all but the keepBackups newest backups writeConfig wrote for base in dir. Other files, the
// user's own *.bak files included, are never touched.
func pruneBackups(dir, base string) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	re := backupPattern(base)
	type backup struct {
		stamp string
		n     int
		name  string
	}
	var baks []backup
	for _, e := range ents {
		m := re.FindStringSubmatch(e.Name())
		if m == nil || e.IsDir() {
			continue
		}
		n := 0
		if m[2] != "" {
			n, _ = strconv.Atoi(m[2]) // the regexp allows digits only; overflow is not a real case
		}
		baks = append(baks, backup{stamp: m[1], n: n, name: e.Name()})
	}
	slices.SortFunc(baks, func(a, b backup) int {
		if c := strings.Compare(a.stamp, b.stamp); c != 0 {
			return c
		}
		return a.n - b.n
	})
	for _, b := range baks[:max(0, len(baks)-keepBackups)] {
		if err := os.Remove(filepath.Join(dir, b.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
