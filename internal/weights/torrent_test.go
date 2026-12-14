package weights

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

// TestMain lets the test binary stand in for aria2c: the torrent source runs it with VESTA_FAKE_ARIA2 set.
func TestMain(m *testing.M) {
	if root := os.Getenv("VESTA_FAKE_ARIA2"); root != "" {
		os.Exit(fakeAria2(root, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeAria2 is the part of aria2c the torrent source uses, for a torrent named "t" whose files are the tree under root:
// metadata saves abc.torrent, -S lists the files in aria2c's format, a download copies the selected files under --dir/t.
// Every call's arguments are appended to $VESTA_FAKE_ARIA2_LOG, one line each.
func fakeAria2(root string, args []string) int {
	if lg := os.Getenv("VESTA_FAKE_ARIA2_LOG"); lg != "" {
		f, _ := os.OpenFile(lg, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(files)
	opt := func(name string) string {
		for _, a := range args {
			if v, ok := strings.CutPrefix(a, name+"="); ok {
				return v
			}
		}
		return ""
	}
	switch {
	case os.Getenv("VESTA_FAKE_ARIA2_HANG") != "" && opt("--bt-metadata-only") == "true":
		time.Sleep(time.Minute)
	case os.Getenv("VESTA_FAKE_ARIA2_FAIL") != "":
		fmt.Fprintln(os.Stderr, "no peers")
		return 7
	case opt("--bt-metadata-only") == "true":
		if err := os.WriteFile(filepath.Join(opt("--dir"), "abc.torrent"), []byte("torrent"), 0o644); err != nil {
			return 1
		}
	case len(args) == 2 && args[0] == "-S":
		fmt.Println("Files:\nidx|path/length\n===+====")
		for i, f := range files {
			fmt.Printf("%3d|./t/%s\n   |1KiB (1,000)\n---+----\n", i+1, f)
		}
	default:
		for _, i := range strings.Split(opt("--select-file"), ",") {
			n, _ := strconv.Atoi(i)
			b, err := os.ReadFile(filepath.Join(root, files[n-1]))
			if err != nil {
				return 1
			}
			dst := filepath.Join(opt("--dir"), "t", files[n-1])
			_ = os.MkdirAll(filepath.Dir(dst), 0o755)
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				return 1
			}
			_ = os.WriteFile(dst+".aria2", nil, 0o644)
		}
	}
	return 0
}

const magnet = "magnet:?xt=urn:btih:3cde64a976b4935500d86ba090b14cd47ffebfa7&xt=urn:btmh:122064e23d3f3ef3c1353233eeab071a0ce2cb08b764aa29141462303b718753a977" +
	"&tr=udp%3A%2F%2Ftracker.example%3A6969%2Fannounce&ws=https%3A%2F%2Fexample.org%2Fws%2F"

// torrentHost lays out a torrent of hb's files, points the fake aria2c at it and returns a Host that fetches from the
// torrent after a hub that is down, with the lock naming the magnet; the log has the fake's calls.
func torrentHost(t *testing.T, hb *hub, root map[string][]byte) (config.Host, string) {
	t.Helper()
	hb.cdn = http.StatusServiceUnavailable
	h := fetchSetup(t, hb)
	dir := t.TempDir()
	for p, b := range root {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	calls := filepath.Join(t.TempDir(), "calls")
	t.Setenv("VESTA_FAKE_ARIA2", dir)
	t.Setenv("VESTA_FAKE_ARIA2_LOG", calls)
	h = withLock(t, h, lockOf(hb, LockSource{Type: LockTorrent, Magnet: magnet, InfohashV1: "3cde64a976b4935500d86ba090b14cd47ffebfa7", Via: "test"}))
	h.Sources = []string{"hf", "torrent"}
	h.Torrent.Aria2c = os.Args[0]
	return h, calls
}

func TestFetchFromTorrent(t *testing.T) {
	hb := twoShards()
	h, calls := torrentHost(t, hb, hb.files)
	var log bytes.Buffer
	if err := Fetch(context.Background(), h, q2, &log); err != nil {
		t.Fatalf("%v\n%s", err, log.String())
	}
	for p, b := range hb.files {
		if p == "IQ3_S/m.gguf" {
			if _, err := os.Stat(filepath.Join(StoreDir(h, q2), p)); err == nil {
				t.Fatal("a file outside the patterns was taken from the torrent")
			}
			continue
		}
		if got := readDir(t, h, p); !bytes.Equal(got, b) {
			t.Fatalf("%s: wrong bytes", p)
		}
	}
	if _, err := os.Stat(filepath.Join(StoreDir(h, q2), stageDir)); err == nil {
		t.Fatal("the staging directory stays after a complete fetch")
	}
	if _, err := Dir(h, q2); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(calls)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("aria2c ran %d times: %q", len(lines), lines)
	}
	meta, dl := lines[0], lines[2]
	if strings.Contains(meta, "btmh") || strings.Contains(meta, "ws=") || !strings.Contains(meta, "--bt-tracker=udp://tracker.example:6969/announce") {
		t.Fatalf("metadata call: %s", meta)
	}
	// files sorted: IQ3_S/m.gguf=1, Q2_0/m-00001=2, Q2_0/m-00002=3, README.md=4: the patterns take 2, 3 and 4
	if !strings.Contains(dl, "--select-file=2,3,4") || !strings.Contains(dl, "--seed-time=0") || !strings.Contains(dl, "--max-upload-limit=256K") ||
		!strings.Contains(dl, "--bt-tracker=udp://tracker.example:6969/announce") {
		t.Fatalf("download call: %s", dl)
	}
}

// Bytes that do not hash as the lock says never reach their path, and the torrent's other good files do.
func TestFetchTorrentBadBytes(t *testing.T) {
	hb := twoShards()
	root := map[string][]byte{}
	for p, b := range hb.files {
		root[p] = b
	}
	root["Q2_0/m-00002.gguf"] = bytes.Repeat([]byte("z"), 500)
	h, _ := torrentHost(t, hb, root)
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "Q2_0/m-00002.gguf: torrent bytes hash") {
		t.Fatalf("err = %v", err)
	}
	dir := StoreDir(h, q2)
	if _, err := os.Stat(filepath.Join(dir, "Q2_0/m-00002.gguf")); err == nil {
		t.Fatal("bad bytes reached the file's path")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Q2_0/m-00001.gguf")); !bytes.Equal(b, hb.files["Q2_0/m-00001.gguf"]) {
		t.Fatal("the good file was not moved into place")
	}
	if _, ok, _ := ReadManifest(dir); ok {
		t.Fatal("a manifest after a failed fetch")
	}
}

// A torrent that lacks a wanted file, and aria2c failing, are errors that name the cause.
func TestFetchTorrentFailures(t *testing.T) {
	hb := twoShards()
	root := map[string][]byte{"README.md": hb.files["README.md"]}
	h, _ := torrentHost(t, hb, root)
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "the torrent does not contain it") {
		t.Fatalf("err = %v", err)
	}
	t.Setenv("VESTA_FAKE_ARIA2_FAIL", "1")
	h.Sources = []string{"torrent"}
	err = Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "aria2c") {
		t.Fatalf("err = %v", err)
	}
	h.Torrent.Aria2c = filepath.Join(t.TempDir(), "no-such-aria2c")
	err = Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "is not installed") {
		t.Fatalf("missing binary: %v", err)
	}
}

func TestV1MagnetAndTrackers(t *testing.T) {
	got := v1Magnet(magnet)
	if strings.Contains(got, "btmh") || strings.Contains(got, "ws=") || !strings.Contains(got, "btih%3A3cde64a976b4935500d86ba090b14cd47ffebfa7") {
		t.Fatalf("v1Magnet = %s", got)
	}
	if got := trackers(magnet); !slices.Equal(got, []string{"udp://tracker.example:6969/announce"}) {
		t.Fatalf("trackers = %v", got)
	}
	if v2 := btmh(magnet); v2 != "64e23d3f3ef3c1353233eeab071a0ce2cb08b764aa29141462303b718753a977" {
		t.Fatalf("btmh = %q", v2)
	}
}

// Peers that never send a magnet's metadata end the fetch after metadataWait, not never.
func TestFetchTorrentNoMetadata(t *testing.T) {
	prev := metadataWait
	metadataWait = 1
	defer func() { metadataWait = prev }()
	hb := twoShards()
	h, _ := torrentHost(t, hb, hb.files)
	t.Setenv("VESTA_FAKE_ARIA2_HANG", "1")
	h.Sources = []string{"torrent"}
	start := time.Now()
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no peer sent the torrent's metadata in 1s") || time.Since(start) > 20*time.Second {
		t.Fatalf("err = %v after %v", err, time.Since(start))
	}
}

// A torrent that lacks a file of the revision (Pirate Face leaves out dot files) supplies the rest, and the next source
// the missing one; with the torrent alone the fetch fails naming the file, and what the torrent had is in place.
func TestFetchTorrentPartialThenHub(t *testing.T) {
	hb := twoShards()
	root := map[string][]byte{}
	for p, b := range hb.files {
		if p != "README.md" {
			root[p] = b
		}
	}
	h, _ := torrentHost(t, hb, root)
	hb.cdn = 0
	h.Sources = []string{"torrent", "hf"}
	if err := Fetch(context.Background(), h, q2, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readDir(t, h, "README.md"); !bytes.Equal(got, hb.files["README.md"]) {
		t.Fatal("README.md was not fetched from the hub")
	}
	if got := readDir(t, h, "Q2_0/m-00001.gguf"); !bytes.Equal(got, hb.files["Q2_0/m-00001.gguf"]) {
		t.Fatal("the torrent's file is wrong")
	}
	if _, err := os.Stat(filepath.Join(StoreDir(h, q2), stageDir)); err == nil {
		t.Fatal("the staging directory stays after the torrent's files were moved into place")
	}
	if len(hb.fetched) != 1 || hb.fetched[0] != "README.md" {
		t.Fatalf("the hub served %v, want only README.md", hb.fetched)
	}
}

func TestFetchTorrentAloneNamesTheMissingFile(t *testing.T) {
	hb := twoShards()
	root := map[string][]byte{}
	for p, b := range hb.files {
		if p != "README.md" {
			root[p] = b
		}
	}
	h, _ := torrentHost(t, hb, root)
	h.Sources = []string{"torrent"}
	err := Fetch(context.Background(), h, q2, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "README.md: the torrent does not contain it") {
		t.Fatalf("err = %v", err)
	}
	if got := readDir(t, h, "Q2_0/m-00002.gguf"); !bytes.Equal(got, hb.files["Q2_0/m-00002.gguf"]) {
		t.Fatal("what the torrent had was not kept")
	}
}
