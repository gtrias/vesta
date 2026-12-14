package weights

import (
	"bufio"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
)

// maxPlainFile bounds a file the hub keeps outside LFS that BuildLock reads to hash it: those are small by the hub's own
// rule, so a larger one is not what it should be.
const maxPlainFile = 256 << 20

// BuildLock lists every file of w's revision with its sha256, from the hub while it answers. LFS files carry theirs in the
// tree; the others are read and hashed, and checked against the git blob hash the tree gives them.
func BuildLock(ctx context.Context, w cookbook.Weights) (LockEntry, error) {
	if err := check(w); err != nil {
		return LockEntry{}, err
	}
	entries, err := tree(ctx, w.Repo, w.Revision)
	if err != nil {
		return LockEntry{}, err
	}
	var le LockEntry
	for _, t := range entries {
		if t.Type != "file" {
			continue
		}
		f := LockFile{Path: t.Path, Size: t.Size}
		if t.LFS != nil {
			f.SHA256 = t.LFS.OID
		} else {
			if f.SHA256, err = plainSHA256(ctx, w, t); err != nil {
				return LockEntry{}, err
			}
		}
		le.Files = append(le.Files, f)
	}
	slices.SortFunc(le.Files, func(a, b LockFile) int { return strings.Compare(a.Path, b.Path) })
	return le, le.check(key(w))
}

// plainSHA256 reads t, a file the hub keeps outside LFS, and returns its sha256 once its git blob hash is the tree's.
func plainSHA256(ctx context.Context, w cookbook.Weights, t treeEntry) (string, error) {
	if t.Size > maxPlainFile {
		return "", fmt.Errorf("%s@%s: %s is %d bytes and not in LFS; the hub's tree is not what it should be", w.Repo, w.Revision, t.Path, t.Size)
	}
	resp, err := get(ctx, resolveURL(w.Repo, w.Revision, t.Path), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	what := fmt.Sprintf("%s@%s: %s", w.Repo, w.Revision, t.Path)
	if resp.StatusCode != http.StatusOK {
		return "", statusError(resp, what)
	}
	s256, s1 := sha256.New(), sha1.New()
	fmt.Fprintf(s1, "blob %d\x00", t.Size)
	n, err := io.Copy(io.MultiWriter(s256, s1), resp.Body)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	if n != t.Size || hex.EncodeToString(s1.Sum(nil)) != t.OID {
		return "", fmt.Errorf("%s: the bytes do not hash as the tree's commit says", what)
	}
	return hex.EncodeToString(s256.Sum(nil)), nil
}

// Catalogs are the public torrent catalogs sources are found in. A source is only ever added to the lock after its file
// hashes agree with the lock's own, which came from the hub.
type Catalogs struct {
	PirateFace string // base URL; "" = PIRATEFACE_URL, else https://pirateface.co
	OpenFace   string // base URL; "" = OPENFACE_URL, else https://openface.co

	once   sync.Once
	openOK map[string]openEntry // "<repo>@<revision>" of the OpenFace catalog
	openEr error
}

type catalogFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type openEntry struct {
	Files      []catalogFile
	Magnet     string
	InfohashV1 string
	InfohashV2 string
}

func baseURL(set, env, def string) string {
	if set != "" {
		return strings.TrimRight(set, "/")
	}
	if v := os.Getenv(env); v != "" {
		return strings.TrimRight(v, "/")
	}
	return def
}

var catalogClient = &http.Client{Timeout: 60 * time.Second}

// Discover looks up the torrents of w's revision in the catalogs and returns those whose per-file sha256 agree with
// files, the lock's own list: a catalog that lists a file with another hash, or none of the lock's files, is left out
// (its reason is in notes). err is a catalog that could not be asked at all; the other catalog's answer stands.
func (c *Catalogs) Discover(ctx context.Context, w cookbook.Weights, files []LockFile) (found []LockSource, notes []string, errs []error) {
	if s, note, err := c.pirateFace(ctx, w, files); err != nil {
		errs = append(errs, fmt.Errorf("pirateface: %w", err))
	} else if note != "" {
		notes = append(notes, "pirateface: "+note)
	} else {
		found = append(found, s)
	}
	if s, note, err := c.openFace(ctx, w, files); err != nil {
		errs = append(errs, fmt.Errorf("openface: %w", err))
	} else if note != "" {
		notes = append(notes, "openface: "+note)
	} else {
		found = append(found, s)
	}
	return found, notes, errs
}

// agree reports why cat, a catalog's file list, cannot be trusted against lock, "" when it can: every file it lists is
// one the lock lists, with the same sha256 (a file without a hash is not compared), and at least one was compared.
func agree(lock []LockFile, cat []catalogFile) string {
	compared := 0
	for _, f := range cat {
		i := slices.IndexFunc(lock, func(l LockFile) bool { return l.Path == f.Path })
		switch {
		case i < 0:
			return fmt.Sprintf("lists %s, which the revision does not have", f.Path)
		case f.SHA256 == "":
		case f.SHA256 != lock[i].SHA256:
			return fmt.Sprintf("%s has sha256 %s there, %s in the lock", f.Path, f.SHA256, lock[i].SHA256)
		default:
			compared++
		}
	}
	if compared == 0 {
		return "no file hash to compare"
	}
	return ""
}

func (c *Catalogs) pirateFace(ctx context.Context, w cookbook.Weights, files []LockFile) (LockSource, string, error) {
	base := baseURL(c.PirateFace, "PIRATEFACE_URL", "https://pirateface.co")
	var r struct {
		Revision string        `json:"revision"`
		Status   string        `json:"status"`
		Files    []catalogFile `json:"files"`
		Magnet   string        `json:"magnet"`
		Infohash string        `json:"infohash"`
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/torrents?repo="+url.QueryEscape(w.Repo), nil)
	if err != nil {
		return LockSource{}, "", err
	}
	resp, err := catalogClient.Do(req)
	if err != nil {
		return LockSource{}, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return LockSource{}, "does not list the repo", nil
	}
	if resp.StatusCode != http.StatusOK {
		return LockSource{}, "", fmt.Errorf("%s", resp.Status)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&r); err != nil {
		return LockSource{}, "", err
	}
	switch {
	case r.Revision != w.Revision:
		return LockSource{}, "lists " + r.Revision + ", not the pinned revision", nil
	case r.Status != "" && r.Status != "approved":
		return LockSource{}, "the torrent is " + r.Status, nil
	case !strings.HasPrefix(r.Magnet, "magnet:?"):
		return LockSource{}, "gives no magnet (its license may need accepting at the site)", nil
	}
	if why := agree(files, r.Files); why != "" {
		return LockSource{}, why, nil
	}
	return LockSource{Type: LockTorrent, Magnet: r.Magnet, InfohashV1: strings.ToLower(r.Infohash), InfohashV2: btmh(r.Magnet), Via: "pirateface"}, "", nil
}

// btmh is the sha256 infohash of a v2 or hybrid magnet link, "" when it has none.
func btmh(magnet string) string {
	_, q, _ := strings.Cut(magnet, "?")
	vals, err := url.ParseQuery(q)
	if err != nil {
		return ""
	}
	for _, xt := range vals["xt"] {
		if h, ok := strings.CutPrefix(xt, "urn:btmh:1220"); ok && len(h) == 64 {
			return strings.ToLower(h)
		}
	}
	return ""
}

func (c *Catalogs) openFace(ctx context.Context, w cookbook.Weights, files []LockFile) (LockSource, string, error) {
	c.once.Do(func() {
		base := baseURL(c.OpenFace, "OPENFACE_URL", "https://openface.co")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/snapshot/catalog.jsonl", nil)
		if err != nil {
			c.openEr = err
			return
		}
		resp, err := catalogClient.Do(req)
		if err != nil {
			c.openEr = err
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			c.openEr = fmt.Errorf("%s", resp.Status)
			return
		}
		c.openOK = map[string]openEntry{}
		sc := bufio.NewScanner(io.LimitReader(resp.Body, 256<<20))
		sc.Buffer(nil, 64<<20)
		for sc.Scan() {
			var line struct {
				Manifest struct {
					RepoID     string        `json:"repo_id"`
					Revision   string        `json:"revision"`
					Files      []catalogFile `json:"files"`
					Magnet     string        `json:"magnet_uri"`
					InfohashV1 string        `json:"infohash_v1"`
					InfohashV2 string        `json:"infohash_v2"`
				} `json:"manifest"`
			}
			if json.Unmarshal(sc.Bytes(), &line) != nil || line.Manifest.RepoID == "" {
				continue
			}
			m := line.Manifest
			c.openOK[m.RepoID+"@"+m.Revision] = openEntry{m.Files, m.Magnet, strings.ToLower(m.InfohashV1), strings.ToLower(m.InfohashV2)}
		}
		c.openEr = sc.Err()
	})
	if c.openEr != nil {
		return LockSource{}, "", c.openEr
	}
	e, ok := c.openOK[key(w)]
	switch {
	case !ok:
		return LockSource{}, "does not list the revision", nil
	case !strings.HasPrefix(e.Magnet, "magnet:?"):
		return LockSource{}, "gives no magnet", nil
	}
	if why := agree(files, e.Files); why != "" {
		return LockSource{}, why, nil
	}
	return LockSource{Type: LockTorrent, Magnet: e.Magnet, InfohashV1: e.InfohashV1, InfohashV2: e.InfohashV2, Via: "openface"}, "", nil
}
