package weights

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

// lockOf is the lock entry of everything hb serves, whole revision.
func lockOf(hb *hub, sources ...LockSource) LockEntry {
	var le LockEntry
	for p, b := range hb.files {
		sum := sha256.Sum256(b)
		le.Files = append(le.Files, LockFile{Path: p, Size: int64(len(b)), SHA256: hex.EncodeToString(sum[:])})
	}
	le.Sources = sources
	return le
}

// withLock writes the Cookbook of h with a lock holding le for org/m@rev.
func withLock(t *testing.T, h config.Host, le LockEntry) config.Host {
	t.Helper()
	h.Cookbook = t.TempDir()
	if err := WriteLock(h.Cookbook, Lock{"org/m@" + rev: le}); err != nil {
		t.Fatal(err)
	}
	return h
}

func readDir(t *testing.T, h config.Host, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(StoreDir(h, q2), p))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// With the revision in the lock, the hub's tree is not asked: an install survives the tree being down, and every
// file, small ones too, is verified by sha256.
func TestFetchListsFromTheLock(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	hb.status = http.StatusInternalServerError // the tree is down
	h = withLock(t, h, lockOf(hb))
	var log bytes.Buffer
	if err := Fetch(context.Background(), h, q2, &log); err != nil {
		t.Fatal(err)
	}
	if len(hb.auth) != 0 {
		t.Fatalf("the tree was asked %d times", len(hb.auth))
	}
	if !strings.Contains(log.String(), "listed by the lock") {
		t.Fatalf("log = %q", log.String())
	}
	m, _, _ := ReadManifest(StoreDir(h, q2))
	if len(m.Files) != 3 || slices.ContainsFunc(m.Files, func(f File) bool { return f.SHA256 == "" || f.GitSHA1 != "" }) {
		t.Fatalf("manifest = %+v", m)
	}
	if n, err := Remaining(context.Background(), h, q2); err != nil || n != 0 {
		t.Fatalf("Remaining after the install = %d, %v", n, err)
	}
}

// The lock, not the hub, says what bytes are right.
func TestFetchLockHashBeatsTheHub(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	le := lockOf(hb)
	for i := range le.Files {
		if le.Files[i].Path == "README.md" {
			le.Files[i].SHA256 = strings.Repeat("0", 64)
		}
	}
	h = withLock(t, h, le)
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "README.md: downloaded hash") {
		t.Fatalf("err = %v", err)
	}
	if _, ok, _ := ReadManifest(StoreDir(h, q2)); ok {
		t.Fatal("a manifest after a failed fetch")
	}
}

// A mirror in the lock takes over when the hub fails, and never sees the hub's token.
func TestFetchHTTPMirrorAfterHub(t *testing.T) {
	hb := twoShards()
	hb.cdn = http.StatusServiceUnavailable
	h := fetchSetup(t, hb)
	t.Setenv("HF_TOKEN", "hf_secret")
	var mu sync.Mutex
	var auth, paths []string
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		p := strings.TrimPrefix(r.URL.Path, "/m/org/m/"+rev+"/")
		b, ok := hb.files[p]
		if !ok {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(b))
	}))
	defer mirror.Close()
	h = withLock(t, h, lockOf(hb, LockSource{Type: LockHTTP, URL: mirror.URL + "/m/{repo}/{revision}/{path}"}))
	h.Sources = []string{"hf", "http"}
	var log bytes.Buffer
	if err := Fetch(context.Background(), h, q2, &log); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	if b := readDir(t, h, "Q2_0/m-00001.gguf"); !bytes.Equal(b, hb.files["Q2_0/m-00001.gguf"]) {
		t.Fatal("wrong bytes")
	}
	for _, a := range auth {
		if a != "" {
			t.Fatalf("the mirror got Authorization %q", a)
		}
	}
	if !slices.Contains(paths, "/m/org/m/"+rev+"/Q2_0/m-00001.gguf") {
		t.Fatalf("paths = %v", paths)
	}
	if !strings.Contains(log.String(), "from http") {
		t.Fatalf("log = %q", log.String())
	}
}

// A mirror that serves other bytes is refused and the next source is tried; when none verifies, every verdict is named.
func TestFetchEverySourceFails(t *testing.T) {
	hb := twoShards()
	hb.cdn = http.StatusServiceUnavailable
	h := fetchSetup(t, hb)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 4))
	}))
	defer mirror.Close()
	h = withLock(t, h, lockOf(hb, LockSource{Type: LockHTTP, URL: mirror.URL + "/{path}"}))
	h.Sources = []string{"hf", "http", "torrent", "peers"}
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"hf: ", "http: ", "torrent: the weights lock lists no torrent", "peers: "} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err %q lacks %q", err, want)
		}
	}
	if _, ok, _ := ReadManifest(StoreDir(h, q2)); ok {
		t.Fatal("a manifest after a failed fetch")
	}
}

// Sources other than the hub need the lock: without an entry they are left out with the reason.
func TestFetchOtherSourcesNeedTheLock(t *testing.T) {
	hb := twoShards()
	hb.cdn = http.StatusServiceUnavailable
	h := fetchSetup(t, hb)
	h.Sources = []string{"hf", "peers", "torrent"}
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "peers: no weights lock entry") || !strings.Contains(err.Error(), "torrent: no weights lock entry") {
		t.Fatalf("err = %v", err)
	}
	h.Sources = []string{"peers"}
	err = Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no source") {
		t.Fatalf("peers alone, unlocked: %v", err)
	}
}

// fakePeer serves files of its map under peerapi's route for a key, 404 for others.
func fakePeer(t *testing.T, key string, files map[string][]byte, served *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/v1/vesta/weights/org/m@"+rev+"/")
		b, ok := files[p]
		if !ok {
			http.NotFound(w, r)
			return
		}
		*served = append(*served, p)
		http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(b))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// peersConfig writes hosts.json and one key file per peer where fleet.Open reads them.
func peersConfig(t *testing.T, peers map[string]string, urls map[string]string, order []string) {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	var hosts []string
	for _, name := range order {
		hosts = append(hosts, fmt.Sprintf(`{"name":%q,"url":%q,"cards":["rtx"]}`, name, urls[name]))
		p := filepath.Join(cfg, "vesta", "peers", name+".key")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(peers[name]+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg, "vesta", "hosts.json"), []byte(`{"hosts":[`+strings.Join(hosts, ",")+`]}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Peers are asked in order for each file: one without the file, and one that sends other bytes, are passed over.
func TestFetchFromPeers(t *testing.T) {
	hb := twoShards()
	hb.cdn = http.StatusServiceUnavailable
	h := fetchSetup(t, hb)
	var s1, s2, s3 []string
	empty := fakePeer(t, "k-empty", map[string][]byte{}, &s1)
	bad := fakePeer(t, "k-bad", map[string][]byte{"Q2_0/m-00001.gguf": bytes.Repeat([]byte("z"), 1000)}, &s2)
	good := fakePeer(t, "k-good", hb.files, &s3)
	peersConfig(t, map[string]string{"empty": "k-empty", "bad": "k-bad", "good": "k-good"},
		map[string]string{"empty": empty.URL, "bad": bad.URL, "good": good.URL}, []string{"empty", "bad", "good"})
	h = withLock(t, h, lockOf(hb))
	h.Sources = []string{"peers"}
	var log bytes.Buffer
	if err := Fetch(context.Background(), h, q2, &log); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	for p, b := range hb.files {
		if !matches(PatternKey(q2.Files), p) {
			continue
		}
		if got := readDir(t, h, p); !bytes.Equal(got, b) {
			t.Fatalf("%s: wrong bytes", p)
		}
	}
	if !slices.Contains(s2, "Q2_0/m-00001.gguf") || len(s3) != 3 {
		t.Fatalf("bad peer served %v, good peer %v", s2, s3)
	}
	if _, err := os.Stat(filepath.Join(StoreDir(h, q2), "Q2_0/m-00001.gguf.part")); err == nil {
		t.Fatal("the bad peer's .part stays")
	}
}

// A peer that holds the wrong key says so; nothing is stored.
func TestFetchFromPeersRefusedKey(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	var s []string
	p := fakePeer(t, "right", hb.files, &s)
	peersConfig(t, map[string]string{"cube": "wrong"}, map[string]string{"cube": p.URL}, []string{"cube"})
	h = withLock(t, h, lockOf(hb))
	h.Sources = []string{"peers"}
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "refused this Host's key") || len(s) != 0 {
		t.Fatalf("err = %v, served %v", err, s)
	}
}

func TestOpenShared(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	f, fi, err := OpenShared(h, "org/m", rev, "Q2_0/m-00002.gguf")
	if err != nil || fi.Size() != 500 {
		t.Fatalf("OpenShared = %v, %v", fi, err)
	}
	f.Close()
	dir := StoreDir(h, q2)
	// a file the manifest does not list, a traversal, a .part, another revision and an adopted directory are not shared
	if err := os.WriteFile(filepath.Join(dir, "stray.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ repo, rev, path string }{
		{"org/m", rev, "stray.bin"}, {"org/m", rev, "../x"}, {"org/m", rev, "IQ3_S/m.gguf"},
		{"org/m", strings.Repeat("b", 40), "README.md"}, {"org/m", "nope", "README.md"}, {"../m", rev, "README.md"},
	} {
		if f, _, err := OpenShared(h, c.repo, c.rev, c.path); err == nil {
			f.Close()
			t.Errorf("OpenShared(%v) was allowed", c)
		}
	}
	h.Adopted = map[string]string{"org/m@" + rev: dir}
	if f, _, err := OpenShared(h, "org/m", rev, "README.md"); err == nil {
		f.Close()
		t.Error("an adopted directory was shared")
	}
	// a file that changed size after it was verified is not shared
	h.Adopted = nil
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, _, err := OpenShared(h, "org/m", rev, "README.md"); err == nil {
		f.Close()
		t.Error("a file of another size was shared")
	}
}
