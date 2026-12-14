package weights

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/strictjson"
)

// lockRel is where the Cookbook keeps its weights lock (spec 2026-12-11-alternative-weight-sources).
const lockRel = "vesta/weights.lock.json"

// LockPath is the weights lock of the Cookbook at cookbookDir.
func LockPath(cookbookDir string) string {
	return filepath.Join(cookbookDir, filepath.FromSlash(lockRel))
}

// LockFile is one file of a locked revision: the hash it must have, whatever source it comes from.
type LockFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// The Type of a LockSource.
const (
	LockTorrent = "torrent" // Magnet, a torrent of the revision's files
	LockHTTP    = "http"    // URL, a template with {repo}, {revision} and {path}
)

// LockSource is a place other than the hub the files of a locked revision can be had from. Where its files do not hash
// as the lock says, they are refused.
type LockSource struct {
	Type       string `json:"type"`
	Magnet     string `json:"magnet,omitempty"`
	InfohashV1 string `json:"infohash_v1,omitempty"`
	InfohashV2 string `json:"infohash_v2,omitempty"`
	URL        string `json:"url,omitempty"`
	Via        string `json:"via,omitempty"` // the catalog a torrent was found in
}

// LockEntry is a revision's whole file list, hashed, and its other sources. Patterns of a recipe pick from Files at
// install time.
type LockEntry struct {
	Files   []LockFile   `json:"files"`
	Sources []LockSource `json:"sources,omitempty"`
}

// Lock maps "<repo>@<revision>" to its entry. It is the trust root of a fetch that does not ask the hub: a commit pins
// a file's hash only as the hub lists it, so a source that is not the hub needs a hash of its own.
type Lock map[string]LockEntry

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ReadLock reads the weights lock of the Cookbook at dir; a Cookbook without one has an empty Lock.
func ReadLock(dir string) (Lock, error) {
	if dir == "" {
		return nil, nil
	}
	p := LockPath(dir)
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var l Lock
	if err := strictjson.Decode(b, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	for k, e := range l {
		if err := e.check(k); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	return l, nil
}

// WriteLock writes l as the weights lock of the Cookbook at dir, keys and files sorted, through a temporary file.
func WriteLock(dir string, l Lock) error {
	for k, e := range l {
		if err := e.check(k); err != nil {
			return err
		}
		slices.SortFunc(e.Files, func(a, b LockFile) int { return strings.Compare(a.Path, b.Path) })
		l[k] = e
	}
	b, err := json.MarshalIndent(l, "", "  ") // a map's keys marshal sorted
	if err != nil {
		return err
	}
	p := LockPath(dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(p, append(b, '\n'), 0o644)
}

// check reports the first thing wrong with e, the entry of key: a key that is no pin, a file that escapes the weights
// directory or lacks a hash, a source that cannot be used.
func (e LockEntry) check(key string) error {
	repo, rev, ok := strings.Cut(key, "@")
	if !ok || !validRepo(repo) || !revisionPattern.MatchString(rev) {
		return fmt.Errorf("lock key %q: want org/repo@<40 hex>", key)
	}
	if len(e.Files) == 0 {
		return fmt.Errorf("lock %s: no files", key)
	}
	seen := map[string]bool{}
	for _, f := range e.Files {
		switch {
		case !filepath.IsLocal(f.Path):
			return fmt.Errorf("lock %s: file %q escapes the weights directory", key, f.Path)
		case seen[f.Path]:
			return fmt.Errorf("lock %s: file %q is listed twice", key, f.Path)
		case f.Size < 0 || !sha256Hex.MatchString(f.SHA256):
			return fmt.Errorf("lock %s: file %q needs a size and a 64-digit sha256", key, f.Path)
		}
		seen[f.Path] = true
	}
	for _, s := range e.Sources {
		switch s.Type {
		case LockTorrent:
			if !strings.HasPrefix(s.Magnet, "magnet:?") {
				return fmt.Errorf("lock %s: a torrent source needs a magnet link", key)
			}
		case LockHTTP:
			u, err := url.Parse(s.URL)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || !strings.Contains(s.URL, "{path}") {
				return fmt.Errorf("lock %s: http source %q: want an http(s) URL with {path}", key, s.URL)
			}
		default:
			return fmt.Errorf("lock %s: source type %q: want %q or %q", key, s.Type, LockTorrent, LockHTTP)
		}
	}
	return nil
}

// entries are e's files as a listing.
func (e LockEntry) entries() []entry {
	out := make([]entry, len(e.Files))
	for i, f := range e.Files {
		out[i] = entry{Path: f.Path, Size: f.Size, SHA256: f.SHA256}
	}
	return out
}

// sourcesOf are the entry's sources of type t.
func (e LockEntry) sourcesOf(t string) []LockSource {
	var out []LockSource
	for _, s := range e.Sources {
		if s.Type == t {
			out = append(out, s)
		}
	}
	return out
}
