package weights

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// hub is a fake Hugging Face hub serving org/m at rev: its tree, and its files through a redirect to /cdn/.
type hub struct {
	files   map[string][]byte // path -> content, as committed
	lfs     map[string]bool   // paths kept in LFS
	serve   map[string][]byte // what /cdn/ serves instead, when set
	stall   map[string]int    // path -> bytes /cdn/ sends, once, before it stops sending and holds the connection
	status  int               // the tree's status, when set
	cdn     int               // the status /cdn/ answers instead of the file, when set
	mu      sync.Mutex
	ranges  []string // the Range header of each /cdn/ request
	fetched []string // the paths /cdn/ served
	auth    []string // the Authorization of each tree request
}

func (h *hub) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/models/org/m/tree/"+rev, func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.auth = append(h.auth, r.Header.Get("Authorization"))
		h.mu.Unlock()
		if h.status != 0 {
			w.WriteHeader(h.status)
			return
		}
		out := []map[string]any{{"type": "directory", "path": "Q2_0", "size": 0}}
		for p, b := range h.files {
			e := map[string]any{"type": "file", "path": p, "size": len(b)}
			if h.lfs[p] {
				sum := sha256.Sum256(b)
				e["oid"] = "pointer-sha1"
				e["lfs"] = map[string]any{"oid": hex.EncodeToString(sum[:]), "size": len(b)}
			} else {
				hs := sha1.New()
				fmt.Fprintf(hs, "blob %d\x00", len(b))
				hs.Write(b)
				e["oid"] = hex.EncodeToString(hs.Sum(nil))
			}
			out = append(out, e)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /org/m/resolve/"+rev+"/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cdn/"+strings.TrimPrefix(r.URL.Path, "/org/m/resolve/"+rev+"/"), http.StatusFound)
	})
	mux.HandleFunc("GET /cdn/", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/cdn/")
		if h.cdn != 0 {
			w.WriteHeader(h.cdn)
			return
		}
		b, ok := h.serve[p]
		if !ok {
			b = h.files[p]
		}
		h.mu.Lock()
		h.ranges = append(h.ranges, r.Header.Get("Range"))
		h.fetched = append(h.fetched, p)
		n, stall := h.stall[p]
		delete(h.stall, p)
		h.mu.Unlock()
		if stall {
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			_, _ = w.Write(b[:n])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		http.ServeContent(w, r, p, time.Time{}, bytes.NewReader(b))
	})
	return mux
}

// fetchSetup starts h and points HF at it, with no token, and returns a Host with an empty store.
func fetchSetup(t *testing.T, h *hub) config.Host {
	t.Helper()
	srv := httptest.NewServer(h.handler(t))
	t.Cleanup(srv.Close)
	t.Setenv("HF_ENDPOINT", srv.URL)
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HF_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // no hosts.json of the machine the test runs on
	return config.Host{Name: "vicuna", Store: t.TempDir()}
}

func twoShards() *hub {
	return &hub{
		files: map[string][]byte{
			"Q2_0/m-00001.gguf": bytes.Repeat([]byte("a"), 1000),
			"Q2_0/m-00002.gguf": bytes.Repeat([]byte("b"), 500),
			"README.md":         []byte("# m\n"),
			"IQ3_S/m.gguf":      bytes.Repeat([]byte("c"), 700),
		},
		lfs: map[string]bool{"Q2_0/m-00001.gguf": true, "Q2_0/m-00002.gguf": true, "IQ3_S/m.gguf": true},
	}
}

var q2 = cookbook.Weights{Repo: "org/m", Revision: rev, At: "weights", Files: cookbook.OneOrMany{"Q2_0/*", "README.md"}}

func TestFetchDownloadsAndWritesManifest(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	var log bytes.Buffer
	if err := Fetch(context.Background(), h, q2, &log); err != nil {
		t.Fatal(err)
	}
	dir := StoreDir(h, q2)
	for _, p := range []string{"Q2_0/m-00001.gguf", "Q2_0/m-00002.gguf", "README.md"} {
		if b, _ := os.ReadFile(filepath.Join(dir, p)); !bytes.Equal(b, hb.files[p]) {
			t.Fatalf("%s: %d bytes", p, len(b))
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "IQ3_S")); err == nil {
		t.Fatal("a file outside the patterns was fetched")
	}
	m, _, _ := ReadManifest(dir)
	if len(m.Files) != 3 || !m.Covers(PatternKey(q2.Files)) || m.Files[2].GitSHA1 == "" || m.Files[0].SHA256 == "" {
		t.Fatalf("manifest = %+v", m)
	}
	if got, err := Dir(h, q2); err != nil || got != dir {
		t.Fatalf("Dir after Fetch = %q, %v", got, err)
	}
	if !strings.Contains(log.String(), "Q2_0/m-00001.gguf: 100%") {
		t.Fatalf("log = %q", log.String())
	}
	hb.fetched = nil
	if err := Fetch(context.Background(), h, q2, &log); err != nil || len(hb.fetched) != 0 {
		t.Fatalf("a second fetch: %v, fetched %v", err, hb.fetched)
	}
}

// Remaining is what Fetch would still download: the hub's sizes less the verified files and the bytes of a .part.
func TestRemaining(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	ctx := context.Background()
	if n, err := Remaining(ctx, h, q2); err != nil || n != 1504 {
		t.Fatalf("empty store: %d, %v; want the two shards and the README, 1504", n, err)
	}
	p := filepath.Join(StoreDir(h, q2), "Q2_0/m-00001.gguf")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p+".part", hb.files["Q2_0/m-00001.gguf"][:400], 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := Remaining(ctx, h, q2); err != nil || n != 1104 {
		t.Fatalf("a .part of 400: %d, %v", n, err)
	}
	if err := Fetch(ctx, h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if n, err := Remaining(ctx, h, q2); err != nil || n != 0 {
		t.Fatalf("fetched: %d, %v", n, err)
	}
	if _, err := Remaining(ctx, h, cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"none/*"}}); err == nil {
		t.Fatal("no file matches: want an error")
	}
}

func TestFetchResumesPart(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	p := filepath.Join(StoreDir(h, q2), "Q2_0/m-00001.gguf")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p+".part", hb.files["Q2_0/m-00001.gguf"][:400], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(hb.fetched, "Q2_0/m-00001.gguf")
	if i < 0 || hb.ranges[i] != "bytes=400-" {
		t.Fatalf("fetched %v with ranges %v", hb.fetched, hb.ranges)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, hb.files["Q2_0/m-00001.gguf"]) {
		t.Fatal("the resumed file is not the committed one")
	}
}

// A file already in place is hashed, not downloaded; one of the right size but other bytes is downloaded again.
func TestFetchVerifiesFilesInPlace(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	dir := StoreDir(h, q2)
	for p, b := range hb.files {
		if p == "Q2_0/m-00002.gguf" {
			b = bytes.Repeat([]byte("x"), len(b))
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(hb.fetched, []string{"Q2_0/m-00002.gguf"}) {
		t.Fatalf("fetched %v, want only the file that did not verify", hb.fetched)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Q2_0/m-00002.gguf")); !bytes.Equal(b, hb.files["Q2_0/m-00002.gguf"]) {
		t.Fatal("the bad file was not replaced")
	}
}

func TestFetchBadHash(t *testing.T) {
	hb := twoShards()
	hb.serve = map[string][]byte{"Q2_0/m-00002.gguf": bytes.Repeat([]byte("z"), 500)}
	h := fetchSetup(t, hb)
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "Q2_0/m-00002.gguf: downloaded hash") {
		t.Fatalf("err = %v", err)
	}
	p := filepath.Join(StoreDir(h, q2), "Q2_0/m-00002.gguf")
	for _, f := range []string{p, p + ".part"} {
		if _, err := os.Stat(f); err == nil {
			t.Fatalf("%s stays", f)
		}
	}
	if _, ok, _ := ReadManifest(StoreDir(h, q2)); ok {
		t.Fatal("a manifest after a failed fetch")
	}
}

func TestFetchRefusals(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	none := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"Q8_0/*"}}
	if err := Fetch(context.Background(), h, none, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "no file") {
		t.Fatalf("patterns matching nothing: %v", err)
	}

	prev := freeSpace
	freeSpace = func(config.Host) uint64 { return 100 }
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	freeSpace = prev
	if err == nil || !strings.Contains(err.Error(), "vicuna has 0.0 GiB free") || len(hb.fetched) != 0 {
		t.Fatalf("no disk: %v, fetched %v", err, hb.fetched)
	}

	hb.status = http.StatusUnauthorized
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "HF_TOKEN") {
		t.Fatalf("gated: %v", err)
	}
}

func TestFetchTokenFile(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	if err := os.WriteFile(filepath.Join(os.Getenv("HF_HOME"), "token"), []byte("hf_secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if hb.auth[0] != "Bearer hf_secret" {
		t.Fatalf("Authorization = %q", hb.auth[0])
	}
}

// Two launches of one repo and revision with other patterns share the directory; each completes its own set.
func TestFetchTwoPatternSets(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	iq3 := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"IQ3_S/*"}}
	for _, w := range []cookbook.Weights{q2, iq3} {
		if err := Fetch(context.Background(), h, w, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	m, _, _ := ReadManifest(StoreDir(h, q2))
	if len(m.Files) != 4 || !m.Covers(PatternKey(q2.Files)) || !m.Covers(PatternKey(iq3.Files)) || m.Covers(nil) {
		t.Fatalf("manifest = %+v", m)
	}
	for _, w := range []cookbook.Weights{q2, iq3} {
		if n, err := Size(h, w); err != nil || n == 0 {
			t.Fatalf("Size(%v) = %d, %v", w.Files, n, err)
		}
	}
	if n, _ := Size(h, iq3); n != uint64(len(hb.files["IQ3_S/m.gguf"])) {
		t.Fatalf("Size(IQ3_S) = %d", n)
	}
}

// A body that stops sending is cut after the idle window with an error that says to run the install again; the bytes
// before the stall stay in the .part, and the next Fetch resumes from there.
func TestFetchStalledBodyKeepsPartAndResumes(t *testing.T) {
	hb := twoShards()
	const file = "Q2_0/m-00001.gguf"
	hb.stall = map[string]int{file: 400}
	h := fetchSetup(t, hb)
	idleTimeout = 150 * time.Millisecond
	t.Cleanup(func() { idleTimeout = 60 * time.Second })

	start := time.Now()
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), file+": no data for 150ms; run vesta install again to resume") {
		t.Fatalf("Fetch = %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the stall took %v to fail", d)
	}
	p := filepath.Join(StoreDir(h, q2), file)
	if b, _ := os.ReadFile(p + ".part"); !bytes.Equal(b, hb.files[file][:400]) {
		t.Fatalf(".part has %d bytes, want the first 400", len(b))
	}
	if _, err := os.Stat(p); err == nil {
		t.Fatal("a stalled file was put in place")
	}

	hb.fetched, hb.ranges = nil, nil
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(hb.fetched, file)
	if i < 0 || hb.ranges[i] != "bytes=400-" {
		t.Fatalf("fetched %v with ranges %v", hb.fetched, hb.ranges)
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(b, hb.files[file]) {
		t.Fatal("the resumed file is not the committed one")
	}
}

// A cancelled Fetch is not reported as a stall.
func TestFetchCancelIsNotAStall(t *testing.T) {
	hb := twoShards()
	hb.stall = map[string]int{"Q2_0/m-00001.gguf": 400}
	h := fetchSetup(t, hb)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	err := Fetch(ctx, h, q2, &bytes.Buffer{})
	if err == nil || strings.Contains(err.Error(), "no data") {
		t.Fatalf("Fetch = %v", err)
	}
}

// A progress line carries the percent, the bytes, the speed over the interval since the last line and the ETA at it.
func TestProgressLines(t *testing.T) {
	now := time.Unix(1000, 0)
	clock = func() time.Time { return now }
	t.Cleanup(func() { clock = time.Now })
	var log bytes.Buffer
	const size = 20 * 1e9
	p := newProgress(&log, "m.gguf", size, 0)
	chunk := make([]byte, 100_000_000)

	p.Write(chunk) // too early for a line
	now = now.Add(10 * time.Second)
	for range 4 {
		p.Write(chunk)
	}
	if log.Len() != 0 {
		t.Fatalf("a line before the interval: %q", log.String())
	}
	now = now.Add(20 * time.Second)
	p.Write(chunk) // 30 s in, 600 MB done: 20.0 MB/s, and 19.4 GB left at that speed is 970 s
	want := "  m.gguf: 3% (572.2 MiB of 18.6 GiB), 20.0 MB/s, ETA 16m10s\n"
	if log.String() != want {
		t.Fatalf("line = %q, want %q", log.String(), want)
	}

	log.Reset()
	for range 19 {
		p.Write(chunk)
	}
	now = now.Add(30 * time.Second)
	p.Write(chunk) // 2 GB in the second interval: 66.7 MB/s
	if got := log.String(); !strings.Contains(got, "66.7 MB/s") || !strings.Contains(got, "13% (") {
		t.Fatalf("second line = %q", got)
	}
}
