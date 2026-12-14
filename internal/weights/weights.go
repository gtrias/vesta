// Package weights is vesta's store of model weights: where a launch's weights are on this Host, whether they are
// installed, linking them into a run directory, and fetching them (Fetch).
package weights

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

var (
	repoPattern     = regexp.MustCompile(`^[A-Za-z0-9][\w.-]*/[A-Za-z0-9][\w.-]*$`)
	revisionPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// validRepo reports whether repo is org/repo with no segment that is "." or "..".
func validRepo(repo string) bool {
	if !repoPattern.MatchString(repo) {
		return false
	}
	for _, seg := range strings.Split(repo, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// check validates w's repo, revision and files, the patterns of its files in the repo.
func check(w cookbook.Weights) error {
	if !validRepo(w.Repo) {
		return fmt.Errorf("weights repo %q: want org/repo", w.Repo)
	}
	if !revisionPattern.MatchString(w.Revision) {
		return fmt.Errorf("weights revision %q: want 40 lowercase hex digits", w.Revision)
	}
	for _, f := range w.Files {
		if !filepath.IsLocal(f) {
			return fmt.Errorf("weights %s@%s files: %q escapes the weights directory", w.Repo, w.Revision, f)
		}
	}
	return nil
}

// key is "<repo>@<revision>", the name of w in the store and in h.Adopted.
func key(w cookbook.Weights) string { return w.Repo + "@" + w.Revision }

// StoreDir is where the store keeps w: <h.Store>/<repo>@<revision>.
func StoreDir(h config.Host, w cookbook.Weights) string { return filepath.Join(h.Store, key(w)) }

// IsAdopted reports whether w is a directory h adopted, which vesta uses but never verifies, fetches into or removes.
func IsAdopted(h config.Host, w cookbook.Weights) bool {
	_, ok := h.Adopted[key(w)]
	return ok
}

// Dir returns the directory that holds w's files. An adopted directory must exist and each of w.Files, a pattern as in
// a store, must match one of its files. A store directory must have a manifest that covers w's files (Fetch writes it);
// else the error wraps fs.ErrNotExist.
func Dir(h config.Host, w cookbook.Weights) (string, error) {
	dir, _, err := locate(h, w)
	return dir, err
}

// Size is the bytes of w's files on this Host: the files that match w's patterns in the manifest, or in an adopted
// directory (its whole tree when w lists none). The error wraps fs.ErrNotExist when w is not here.
func Size(h config.Host, w cookbook.Weights) (uint64, error) {
	_, n, err := locate(h, w)
	return n, err
}

// locate is Dir and Size in one read.
func locate(h config.Host, w cookbook.Weights) (dir string, size uint64, err error) {
	if err := check(w); err != nil {
		return "", 0, err
	}
	if dir, ok := h.Adopted[key(w)]; ok {
		if len(w.Files) == 0 {
			if _, err := os.Stat(dir); err != nil {
				return "", 0, fmt.Errorf("weights %s: %w", key(w), err)
			}
			files, err := treeFiles(dir)
			for _, f := range files {
				size += uint64(f.Size)
			}
			return dir, size, err
		}
		files, err := treeFiles(dir)
		if err != nil {
			return "", 0, fmt.Errorf("weights %s: %w", key(w), err)
		}
		for _, pat := range w.Files {
			if !slices.ContainsFunc(files, func(f File) bool { return matches([]string{pat}, f.Path) }) {
				return "", 0, fmt.Errorf("weights %s: no file of %s matches %q: %w", key(w), dir, pat, fs.ErrNotExist)
			}
		}
		k := PatternKey(w.Files)
		for _, f := range files {
			if matches(k, f.Path) {
				size += uint64(f.Size)
			}
		}
		return dir, size, nil
	}
	dir = StoreDir(h, w)
	m, ok, err := ReadManifest(dir)
	if err != nil {
		return "", 0, err
	}
	k := PatternKey(w.Files)
	if !ok || !m.Covers(k) {
		return "", 0, fmt.Errorf("weights %s: not installed: %w", key(w), fs.ErrNotExist)
	}
	for _, f := range m.Files {
		if matches(k, f.Path) {
			size += uint64(f.Size)
		}
	}
	return dir, size, nil
}

// treeFiles lists the regular files under dir (or the directory dir links to) by their slash path in it, with sizes.
// A link to a file counts as that file; a link to a directory or to nothing is left out.
func treeFiles(dir string) ([]File, error) {
	var files []File
	err := filepath.WalkDir(dir+string(filepath.Separator), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		fi, err := os.Stat(p)
		if errors.Is(err, fs.ErrNotExist) { // a link to nothing
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		files = append(files, File{Path: filepath.ToSlash(rel), Size: fi.Size()})
		return nil
	})
	return files, err
}

// Free is the free space of h's store, or of its nearest existing parent when the store is not made yet; 0 when it
// cannot be read.
func Free(h config.Host) uint64 {
	for dir := filepath.Clean(h.Store); h.Store != ""; dir = filepath.Dir(dir) {
		var st syscall.Statfs_t
		err := syscall.Statfs(dir, &st)
		if err == nil {
			return uint64(st.Bavail) * uint64(st.Bsize)
		}
		if !errors.Is(err, fs.ErrNotExist) || dir == filepath.Dir(dir) {
			break
		}
	}
	return 0
}

// Link makes each weights entry of l a symlink at <dir>/<at> to its directory (Dir), replacing an older link. A host
// launch starts, and its preparation runs, with them in place. Each at must stay inside dir and not overlap another; when any entry is refused or not installed, nothing is linked.
func Link(h config.Host, l cookbook.Launch, dir string) error {
	if err := CheckAt(l); err != nil {
		return err
	}
	srcs := make([]string, len(l.Weights))
	for i, w := range l.Weights {
		src, err := Dir(h, w)
		if err != nil {
			return err
		}
		srcs[i] = src
	}
	for i, w := range l.Weights {
		link := filepath.Join(dir, w.At)
		if err := clearParents(dir, w.At); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		if err := os.Remove(link); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := os.Symlink(srcs[i], link); err != nil {
			return err
		}
	}
	return nil
}

// clearParents removes each symlink among the directories between dir and at's last element. An earlier launch may have
// linked one of them (at was "models", is now "models/main"), and making the parents or the link through it would write
// into what it points at: an adopted directory or the store.
func clearParents(dir, at string) error {
	parts := strings.Split(filepath.Clean(at), string(filepath.Separator))
	p := dir
	for _, part := range parts[:len(parts)-1] {
		p = filepath.Join(p, part)
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			if err := os.Remove(p); err != nil {
				return err
			}
			return nil
		}
	}
	return nil
}

// CheckAt rejects host weights links that could land outside the run dir or overlap each other: an at that is not
// local, is the run dir itself, or nests inside another.
func CheckAt(l cookbook.Launch) error {
	for _, w := range l.Weights {
		if !filepath.IsLocal(w.At) || filepath.Clean(w.At) == "." {
			return fmt.Errorf("%s: weights at %q must be a path inside the run dir", l.ID, w.At)
		}
	}
	for i, a := range l.Weights {
		for _, b := range l.Weights[i+1:] {
			ca, cb := filepath.Clean(a.At), filepath.Clean(b.At)
			if ca == cb || strings.HasPrefix(cb, ca+"/") || strings.HasPrefix(ca, cb+"/") {
				return fmt.Errorf("%s: weights at %q and %q overlap", l.ID, a.At, b.At)
			}
		}
	}
	return nil
}
