package weights

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

func TestLockRoundTripAndChecks(t *testing.T) {
	dir := t.TempDir()
	if l, err := ReadLock(dir); err != nil || l != nil {
		t.Fatalf("no lock file: %v, %v", l, err)
	}
	key := "org/m@" + rev
	le := LockEntry{
		Files:   []LockFile{{Path: "b", Size: 2, SHA256: strings.Repeat("b", 64)}, {Path: "a/x", Size: 1, SHA256: strings.Repeat("a", 64)}},
		Sources: []LockSource{{Type: LockHTTP, URL: "https://m.example/{repo}/{path}"}, {Type: LockTorrent, Magnet: "magnet:?xt=urn:btih:abc", Via: "x"}},
	}
	if err := WriteLock(dir, Lock{key: le}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadLock(dir)
	if err != nil || len(got[key].Files) != 2 || got[key].Files[0].Path != "a/x" || len(got[key].Sources) != 2 {
		t.Fatalf("ReadLock = %+v, %v", got, err)
	}
	bad := map[string]LockEntry{
		"key not a pin":    {Files: le.Files},
		"escapes":          {Files: []LockFile{{Path: "../x", SHA256: strings.Repeat("a", 64)}}},
		"no hash":          {Files: []LockFile{{Path: "x", SHA256: "abc"}}},
		"no files":         {},
		"duplicate":        {Files: []LockFile{le.Files[0], le.Files[0]}},
		"torrent no link":  {Files: le.Files, Sources: []LockSource{{Type: LockTorrent}}},
		"http no {path}":   {Files: le.Files, Sources: []LockSource{{Type: LockHTTP, URL: "https://m.example/x"}}},
		"http file scheme": {Files: le.Files, Sources: []LockSource{{Type: LockHTTP, URL: "file:///{path}"}}},
		"unknown type":     {Files: le.Files, Sources: []LockSource{{Type: "ipfs"}}},
	}
	for name, e := range bad {
		k := key
		if name == "key not a pin" {
			k = "org/m"
		}
		if err := WriteLock(t.TempDir(), Lock{k: e}); err == nil {
			t.Errorf("%s: WriteLock accepted it", name)
		}
	}
	// a misspelt member is an error on read, not a silent default
	if err := os.WriteFile(LockPath(dir), []byte(`{"`+key+`":{"files":[],"sorces":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLock(dir); err == nil {
		t.Fatal("an unknown member was accepted")
	}
}

func TestBuildLockHashesSmallFilesFromTheirBytes(t *testing.T) {
	hb := twoShards()
	h := fetchSetup(t, hb)
	_ = h
	le, err := BuildLock(context.Background(), cookbook.Weights{Repo: "org/m", Revision: rev})
	if err != nil {
		t.Fatal(err)
	}
	want := lockOf(hb)
	if len(le.Files) != len(want.Files) {
		t.Fatalf("files = %+v", le.Files)
	}
	for _, f := range le.Files {
		var found bool
		for _, w := range want.Files {
			if w.Path == f.Path {
				found = true
				if w != f {
					t.Errorf("%s = %+v, want %+v", f.Path, f, w)
				}
			}
		}
		if !found {
			t.Errorf("unexpected %s", f.Path)
		}
	}
	// the hub's tree and the bytes of a small file disagree: refuse to lock
	hb.serve = map[string][]byte{"README.md": []byte("# other\n")}
	if _, err := BuildLock(context.Background(), cookbook.Weights{Repo: "org/m", Revision: rev}); err == nil || !strings.Contains(err.Error(), "README.md") {
		t.Fatalf("err = %v", err)
	}
}

// catalogs fakes both catalogs for repo org/m at rev with the files of hb; breakSum makes them list another hash for it.
func catalogs(t *testing.T, hb *hub, breakSum string) *Catalogs {
	t.Helper()
	le := lockOf(hb)
	var cf []map[string]string
	var of []map[string]any
	for _, f := range le.Files {
		sum := f.SHA256
		if f.Path == breakSum {
			sum = strings.Repeat("0", 64)
		}
		cf = append(cf, map[string]string{"path": f.Path, "sha256": sum})
		of = append(of, map[string]any{"path": f.Path, "sha256": sum})
	}
	pf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/torrents" || r.URL.Query().Get("repo") != "org/m" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"revision": rev, "status": "approved", "files": cf, "infohash": "3CDE64A976B4935500D86BA090B14CD47FFEBFA7", "magnet": magnet})
	}))
	t.Cleanup(pf.Close)
	of_ := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/snapshot/catalog.jsonl" {
			http.NotFound(w, r)
			return
		}
		var b bytes.Buffer
		for _, repo := range []string{"other/x", "org/m"} {
			_ = json.NewEncoder(&b).Encode(map[string]any{"manifest": map[string]any{"repo_id": repo, "revision": rev, "files": of,
				"magnet_uri": "magnet:?xt=urn:btih:aaaa", "infohash_v1": "aaaa", "infohash_v2": strings.Repeat("c", 64)}})
		}
		_, _ = w.Write(b.Bytes())
	}))
	t.Cleanup(of_.Close)
	return &Catalogs{PirateFace: pf.URL, OpenFace: of_.URL}
}

func TestDiscover(t *testing.T) {
	hb := twoShards()
	le := lockOf(hb)
	w := cookbook.Weights{Repo: "org/m", Revision: rev}
	found, notes, errs := catalogs(t, hb, "").Discover(context.Background(), w, le.Files)
	if len(errs) != 0 || len(notes) != 0 || len(found) != 2 {
		t.Fatalf("found %+v notes %v errs %v", found, notes, errs)
	}
	if found[0].Via != "pirateface" || found[0].InfohashV1 != "3cde64a976b4935500d86ba090b14cd47ffebfa7" ||
		found[0].InfohashV2 != "64e23d3f3ef3c1353233eeab071a0ce2cb08b764aa29141462303b718753a977" || found[1].Via != "openface" || found[1].InfohashV2 != strings.Repeat("c", 64) {
		t.Fatalf("found = %+v", found)
	}
	// a catalog that lists a file with another hash is not trusted; the other still is
	found, notes, _ = catalogs(t, hb, "README.md").Discover(context.Background(), w, le.Files)
	if len(found) != 0 || len(notes) != 2 || !strings.Contains(notes[0], "README.md has sha256") {
		t.Fatalf("found %+v notes %v", found, notes)
	}
	// another revision is not the pinned one
	found, notes, _ = catalogs(t, hb, "").Discover(context.Background(), cookbook.Weights{Repo: "org/m", Revision: strings.Repeat("b", 40)}, le.Files)
	if len(found) != 0 || len(notes) != 2 {
		t.Fatalf("other revision: found %+v notes %v", found, notes)
	}
	// a catalog that is down is an error of its own, not a verdict
	dead := &Catalogs{PirateFace: "http://127.0.0.1:1", OpenFace: "http://127.0.0.1:1"}
	if found, _, errs := dead.Discover(context.Background(), w, le.Files); len(found) != 0 || len(errs) != 2 {
		t.Fatalf("dead catalogs: found %+v errs %v", found, errs)
	}
}
