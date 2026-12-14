package main

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/weights"
)

// lockHub serves org/repo at the fixture's pin: a weights file kept in LFS and a README that is not.
func lockHub(t *testing.T) (shard, readme []byte, trees *atomic.Int32) {
	t.Helper()
	shard, readme = bytes.Repeat([]byte("w"), 300), []byte("# repo\n")
	rev := strings.Repeat("a", 40)
	trees = new(atomic.Int32)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/models/org/repo/tree/"+rev, func(w http.ResponseWriter, r *http.Request) {
		trees.Add(1)
		sum := sha256.Sum256(shard)
		s1 := sha1.New()
		fmt.Fprintf(s1, "blob %d\x00%s", len(readme), readme)
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"type": "file", "path": "m.gguf", "size": len(shard), "oid": "x", "lfs": map[string]any{"oid": hex.EncodeToString(sum[:])}},
			{"type": "file", "path": "README.md", "size": len(readme), "oid": hex.EncodeToString(s1.Sum(nil))},
		})
	})
	mux.HandleFunc("GET /org/repo/resolve/"+rev+"/README.md", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(readme) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	t.Setenv("HF_ENDPOINT", srv.URL)
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HF_HOME", t.TempDir())
	return shard, readme, trees
}

func TestCookbookLockWritesTheLockWithCatalogTorrents(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	shard, readme, trees := lockHub(t)
	shardSum, readmeSum := sha256.Sum256(shard), sha256.Sum256(readme)
	rev := strings.Repeat("a", 40)
	const magnet = "magnet:?xt=urn:btih:3cde64a976b4935500d86ba090b14cd47ffebfa7&tr=udp%3A%2F%2Ft.example%3A1%2Fannounce"
	pf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"revision": rev, "status": "approved", "infohash": "3cde64a976b4935500d86ba090b14cd47ffebfa7", "magnet": magnet,
			"files": []map[string]string{{"path": "m.gguf", "sha256": hex.EncodeToString(shardSum[:])}, {"path": "README.md", "sha256": hex.EncodeToString(readmeSum[:])}}})
	}))
	defer pf.Close()
	of := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	of.Close() // openface is down: its error is a note, not a failure
	t.Setenv("PIRATEFACE_URL", pf.URL)
	t.Setenv("OPENFACE_URL", of.URL)

	var out bytes.Buffer
	if err := cookbookLock(&out, []string{"--all"}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "ok    org/repo@"+rev+": 2 files, torrent via pirateface") || !strings.Contains(out.String(), "not asked: openface") {
		t.Fatalf("output = %q", out.String())
	}
	lock, err := weights.ReadLock(cook)
	if err != nil {
		t.Fatal(err)
	}
	le := lock["org/repo@"+rev]
	if len(le.Files) != 2 || le.Files[0].Path != "README.md" || le.Files[0].SHA256 != hex.EncodeToString(readmeSum[:]) ||
		le.Files[1].SHA256 != hex.EncodeToString(shardSum[:]) || len(le.Sources) != 1 || le.Sources[0].Magnet != magnet {
		t.Fatalf("lock = %+v", le)
	}
	// a second run keeps the files without asking the hub, and keeps the torrent while its catalog is down
	pf.Close()
	before := trees.Load()
	out.Reset()
	if err := cookbookLock(&out, []string{"--all"}); err != nil {
		t.Fatal(err)
	}
	if trees.Load() != before {
		t.Fatal("a locked pin asked the hub for its tree again")
	}
	if lock, _ = weights.ReadLock(cook); len(lock["org/repo@"+rev].Sources) != 1 {
		t.Fatalf("the torrent was dropped while its catalog was down: %+v", lock)
	}
	// no model and no --all is a usage error
	out.Reset()
	if err := cookbookLock(&out, nil); err == nil {
		t.Fatal("no model and no --all: want a usage error")
	}
}

func TestCookbookLockReportsAPinTheHubDoesNotKnow(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	t.Setenv("HF_ENDPOINT", srv.URL)
	t.Setenv("HF_HOME", t.TempDir())
	t.Setenv("PIRATEFACE_URL", srv.URL)
	t.Setenv("OPENFACE_URL", srv.URL)
	var out bytes.Buffer
	err := cookbookLock(&out, []string{"--all"})
	if err == nil || !strings.Contains(err.Error(), "1 pin not locked") || !strings.Contains(out.String(), "error org/repo@") {
		t.Fatalf("err = %v, out = %q", err, out.String())
	}
	if _, statErr := os.Stat(weights.LockPath(cook)); statErr == nil {
		t.Fatal("a lock file for a pin that could not be locked")
	}
}

// With a source other than the hub configured, `cookbook check` warns about the pins the lock lacks.
func TestCookbookCheckWarnsAboutUnlockedPins(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	_, cat, err := loadMerged(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := lockFinding(h, cat); ok {
		t.Fatal("a Host that fetches from the hub alone has no lock finding")
	}
	h.Sources = []string{"hf", "torrent"}
	f, ok := lockFinding(h, cat)
	if !ok || f.Level != preflight.Warn || !strings.Contains(f.Message, "1 pin") || !strings.Contains(f.Fix, "cookbook lock --all") {
		t.Fatalf("finding = %+v, %v", f, ok)
	}
	if err := weights.WriteLock(cook, weights.Lock{"org/repo@" + strings.Repeat("a", 40): {Files: []weights.LockFile{{Path: "x", SHA256: strings.Repeat("a", 64)}}}}); err != nil {
		t.Fatal(err)
	}
	if f, _ := lockFinding(h, cat); f.Level != preflight.OK {
		t.Fatalf("locked: %+v", f)
	}
	if err := os.WriteFile(weights.LockPath(cook), []byte(`{"bad":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if f, _ := lockFinding(h, cat); f.Level != preflight.Error {
		t.Fatalf("a lock that does not read: %+v", f)
	}
}
