package weights

import (
	"cmp"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/units"
)

// freeSpace is how Fetch reads the store's free space; tests stub it.
var freeSpace = Free

// entry is one file of a revision as a listing names it, with the hash it must come to: the sha256 of a file the lock
// lists or the hub keeps in LFS, else the git blob sha1 of a small hub file.
type entry struct {
	Path    string
	Size    int64
	SHA256  string
	GitSHA1 string
}

// file is the manifest entry of e.
func (e entry) file() File { return File(e) }

// newHash returns the hash that verifies e and the hex it must come to. A git blob hash starts with its header.
func (e entry) newHash() (hash.Hash, string) {
	if e.SHA256 != "" {
		return sha256.New(), e.SHA256
	}
	hs := sha1.New()
	hs.Write([]byte("blob " + strconv.FormatInt(e.Size, 10) + "\x00"))
	return hs, e.GitSHA1
}

// listing names the files of w's revision and where it learned them: "lock" when the Cookbook's weights lock has the
// revision (no hub is asked), else "hub", the hub's tree at the commit.
func listing(ctx context.Context, h config.Host, w cookbook.Weights) ([]entry, string, error) {
	lock, err := ReadLock(h.Cookbook)
	if err != nil {
		return nil, "", err
	}
	if le, ok := lock[key(w)]; ok {
		return le.entries(), "lock", nil
	}
	tree, err := tree(ctx, w.Repo, w.Revision)
	if err != nil {
		return nil, "", err
	}
	var out []entry
	for _, t := range tree {
		if t.Type != "file" {
			continue
		}
		e := entry{Path: t.Path, Size: t.Size, GitSHA1: t.OID}
		if t.LFS != nil {
			e.SHA256, e.GitSHA1 = t.LFS.OID, ""
		}
		out = append(out, e)
	}
	return out, "hub", nil
}

// Fetch puts w's files into the store, verified against the revision's listing (the Cookbook's weights lock, else the
// hub's tree at w's commit), and writes the manifest last (spec 2026-12-03-weights-in-llos-store). A file already in
// place at its size is hashed, not downloaded; a .part is resumed. The files still missing come from h's sources in
// order (Host.FetchSources), each file from the first that supplies bytes with the listed hash. It logs one line per
// file and its progress to log. w must not be adopted.
func Fetch(ctx context.Context, h config.Host, w cookbook.Weights, log io.Writer) error {
	if err := check(w); err != nil {
		return err
	}
	name := key(w)
	dir := StoreDir(h, w)
	k := PatternKey(w.Files)
	m, _, err := ReadManifest(dir)
	if err != nil {
		return err
	}
	m.Repo, m.Revision = w.Repo, w.Revision
	need, missing, trust, err := remaining(ctx, h, dir, w, m)
	if err != nil {
		return err
	}
	if free := freeSpace(h); free > 0 && missing > free {
		return fmt.Errorf("%s: needs %s more; %s has %s free", name, units.Bytes(missing), h.Name, units.Bytes(free))
	}
	fmt.Fprintf(log, "weights %s: %d files, %s to fetch (listed by the %s)\n", name, len(need), units.Size(missing), trust)
	var pending []entry
	for _, e := range need {
		ok, err := verifyInPlace(dir, e, log)
		if err != nil {
			return err
		}
		if ok {
			m.setFile(e)
			continue
		}
		pending = append(pending, e)
	}
	if len(pending) > 0 {
		done, err := fetchFrom(ctx, h, w, dir, pending, log)
		for _, e := range done {
			m.setFile(e)
		}
		if err != nil {
			return err
		}
	}
	slices.SortFunc(m.Files, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
	if !m.Covers(k) {
		m.Complete = append(m.Complete, k)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return WriteManifest(dir, m)
}

// setFile records e as verified, replacing an older entry of its path.
func (m *Manifest) setFile(e entry) {
	m.Files = slices.DeleteFunc(m.Files, func(x File) bool { return x.Path == e.Path })
	m.Files = append(m.Files, e.file())
}

// Remaining is the bytes Fetch of w would still download into h's store: the listed sizes of w's files at its commit,
// less what is in place or in a .part already. It asks the hub for the tree unless the weights lock lists the revision.
func Remaining(ctx context.Context, h config.Host, w cookbook.Weights) (uint64, error) {
	if err := check(w); err != nil {
		return 0, err
	}
	dir := StoreDir(h, w)
	m, _, err := ReadManifest(dir)
	if err != nil {
		return 0, err
	}
	_, missing, _, err := remaining(ctx, h, dir, w, m)
	return missing, err
}

// remaining lists the files of w's commit that are not verified in m, the bytes they still need on disk, and who
// listed them.
func remaining(ctx context.Context, h config.Host, dir string, w cookbook.Weights, m Manifest) (need []entry, missing uint64, trust string, err error) {
	name, k := key(w), PatternKey(w.Files)
	entries, trust, err := listing(ctx, h, w)
	if err != nil {
		return nil, 0, "", err
	}
	var want []entry
	for _, e := range entries {
		if matches(k, e.Path) {
			if !filepath.IsLocal(e.Path) {
				return nil, 0, "", fmt.Errorf("%s: the %s lists %q, which escapes the weights directory", name, trust, e.Path)
			}
			want = append(want, e)
		}
	}
	if len(want) == 0 {
		return nil, 0, "", fmt.Errorf("%s: no file of the revision matches %q", name, []string(w.Files))
	}
	for _, e := range want {
		if verified(m, e) {
			continue
		}
		need = append(need, e)
		missing += uint64(e.Size - onDisk(filepath.Join(dir, e.Path), e.Size))
	}
	return need, missing, trust, nil
}

// verified reports whether m lists e with e's hash.
func verified(m Manifest, e entry) bool {
	for _, f := range m.Files {
		if f.Path == e.Path {
			return f.Size == e.Size && f == e.file()
		}
	}
	return false
}

// onDisk is the bytes of a file already there toward one of size: the file at that size, else its .part.
func onDisk(path string, size int64) int64 {
	if fi, err := os.Stat(path); err == nil && fi.Size() == size {
		return size
	}
	if fi, err := os.Stat(path + ".part"); err == nil && fi.Size() <= size {
		return fi.Size()
	}
	return 0
}

// verifyInPlace hashes the file at e's path in dir when it is there at e's size and reports whether it is e. A file that
// is not is removed, so a source writes it afresh.
func verifyInPlace(dir string, e entry, log io.Writer) (bool, error) {
	dst := filepath.Join(dir, e.Path)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	fi, err := os.Stat(dst)
	if err != nil || fi.Size() != e.Size {
		return false, nil
	}
	fmt.Fprintf(log, "  %s: verifying the file in place\n", e.Path)
	got, want, err := hashFile(dst, e)
	if err != nil {
		return false, err
	}
	if got == want {
		return true, nil
	}
	fmt.Fprintf(log, "  %s: hash %s, want %s: fetching it again\n", e.Path, got, want)
	return false, os.Remove(dst)
}

// hashFile hashes the file at p as e's hash, returning what it came to and what it should.
func hashFile(p string, e entry) (got, want string, err error) {
	f, err := os.Open(p)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	hs, want := e.newHash()
	if _, err := io.Copy(hs, f); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(hs.Sum(nil)), want, nil
}

// transfer is one place to get one file's bytes from over HTTP: open sends the request (with the Range header it is
// given), status says what a reply that is no success means, what names the file in errors.
type transfer struct {
	what   string
	open   func(ctx context.Context, header http.Header) (*http.Response, error)
	status func(resp *http.Response, what string) error
}

// download fetches e into dst's .part through tr, resuming it, hashing as it writes, and renames it into place once it
// verifies. A file that does not verify is removed; an interrupted one stays for the next fetch to resume.
func download(ctx context.Context, tr transfer, e entry, dst string, log io.Writer) error {
	part := dst + ".part"
	hs, want := e.newHash()
	var off int64
	if fi, err := os.Stat(part); err == nil && fi.Size() <= e.Size {
		f, err := os.Open(part)
		if err != nil {
			return err
		}
		off, err = io.Copy(hs, f)
		f.Close()
		if err != nil {
			return err
		}
	} else if err := os.Remove(part); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if off < e.Size {
		if err := receive(ctx, tr, e, part, off, &hs, log); err != nil {
			return err
		}
	}
	if got := hex.EncodeToString(hs.Sum(nil)); got != want {
		os.Remove(part)
		return fmt.Errorf("%s: downloaded hash %s, the listing has %s", tr.what, got, want)
	}
	return os.Rename(part, dst)
}

// receive appends e's bytes from off to part, writing them through *hs too. A source that ignores the range sends the
// whole file, which starts part, and *hs, again.
func receive(ctx context.Context, tr transfer, e entry, part string, off int64, hs *hash.Hash, log io.Writer) error {
	var header http.Header
	if off > 0 {
		header = http.Header{"Range": {"bytes=" + strconv.FormatInt(off, 10) + "-"}}
		fmt.Fprintf(log, "  %s: resuming at %s of %s\n", e.Path, units.Size(uint64(off)), units.Size(uint64(e.Size)))
	} else {
		fmt.Fprintf(log, "  %s: %s\n", e.Path, units.Size(uint64(e.Size)))
	}
	resp, err := tr.open(ctx, header)
	if err != nil {
		return fmt.Errorf("%s: %w", tr.what, err)
	}
	defer resp.Body.Close()
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	switch {
	case resp.StatusCode == http.StatusPartialContent && off > 0:
	case resp.StatusCode == http.StatusOK:
		flags |= os.O_TRUNC
		off = 0
		*hs, _ = e.newHash()
	default:
		return tr.status(resp, tr.what)
	}
	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	p := newProgress(log, e.Path, e.Size, off)
	n, err := io.Copy(io.MultiWriter(f, *hs, p), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%s: %w", tr.what, err)
	}
	if off+n != e.Size {
		return fmt.Errorf("%s: got %d bytes, want %d", tr.what, off+n, e.Size)
	}
	p.finish()
	return nil
}

// progressEvery is how often a download logs a progress line; tests shorten it. clock is the time it reads.
var (
	progressEvery = 30 * time.Second
	clock         = time.Now
)

// progress logs a download every progressEvery: its percent, the speed over that interval and the time left at it.
type progress struct {
	log        io.Writer
	path       string
	size, done int64
	last       time.Time // when the last line (or the start) was
	lastDone   int64     // done at last
}

func newProgress(log io.Writer, path string, size, done int64) *progress {
	return &progress{log: log, path: path, size: size, done: done, last: clock(), lastDone: done}
}

func (p *progress) Write(b []byte) (int, error) {
	p.done += int64(len(b))
	if now := clock(); now.Sub(p.last) >= progressEvery && p.size > 0 {
		fmt.Fprintln(p.log, p.line(now))
		p.last, p.lastDone = now, p.done
	}
	return len(b), nil
}

// line is the progress line at now: percent, bytes done of the size, MB/s since the last line and the ETA at that speed.
func (p *progress) line(now time.Time) string {
	rate := float64(p.done-p.lastDone) / now.Sub(p.last).Seconds() // bytes/s
	eta := "unknown"
	if rate > 0 {
		eta = duration.Short(time.Duration(float64(p.size-p.done) / rate * float64(time.Second)))
	}
	return fmt.Sprintf("  %s: %d%% (%s of %s), %.1f MB/s, ETA %s", p.path, p.done*100/p.size,
		units.Size(uint64(p.done)), units.Size(uint64(p.size)), rate/1e6, eta)
}

// finish logs the end of a download that got all of size.
func (p *progress) finish() {
	fmt.Fprintf(p.log, "  %s: 100%% (%s)\n", p.path, units.Size(uint64(p.size)))
}
