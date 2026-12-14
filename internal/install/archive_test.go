package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/install/mark"
)

type entry struct {
	name, body, link string
	typ              byte
}

func tarball(t *testing.T, es ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Typeflag: typ, Mode: 0o755, Linkname: e.link}
		if typ == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestFetchArchiveVerifiesThenUnpacks(t *testing.T) {
	good := tarball(t, entry{name: "llama-b1/", typ: tar.TypeDir}, entry{name: "llama-b1/llama-server", body: "#!/bin/sh\n"},
		entry{name: "llama-b1/libx.dylib", typ: tar.TypeSymlink, link: "llama-server"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Write(good)
	}))
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "engines", "x", "abc")
	var log bytes.Buffer

	if err := fetchArchive(context.Background(), srv.URL+"/a.tar.gz", strings.Repeat("0", 64), dir, &log); err == nil ||
		!strings.Contains(err.Error(), "the launch pins") {
		t.Fatalf("a wrong hash: %v", err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("a refused archive left its directory")
	}
	if err := fetchArchive(context.Background(), srv.URL+"/missing", sum(good), dir, &log); err == nil {
		t.Fatal("a 404 was accepted")
	}
	if err := fetchArchive(context.Background(), srv.URL+"/a.tar.gz", sum(good), dir, &log); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "llama-b1", "llama-server"))
	if err != nil || fi.Mode()&0o100 == 0 {
		t.Fatalf("binary not unpacked executable: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "llama-b1", "libx.dylib")); err != nil {
		t.Fatal(err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), ".*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestUntarRefusesEscapes(t *testing.T) {
	for name, e := range map[string]entry{
		"dotdot":       {name: "../evil", body: "x"},
		"abs link":     {name: "l", typ: tar.TypeSymlink, link: "/etc/passwd"},
		"link outside": {name: "a/l", typ: tar.TypeSymlink, link: "../../x"},
		"hardlink":     {name: "h", typ: tar.TypeLink, link: "x"},
	} {
		err := untar(bytes.NewReader(tarball(t, e)), t.TempDir())
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestInstallArchive installs a launch pinned to an archive served over HTTP: unpacked under the data directory, the
// preparation run with ${engine} substituted, the mark written, and Fit says installed; a changed pin is not.
func TestInstallArchive(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	body := tarball(t, entry{name: "bin/tool", body: "#!/bin/sh\necho prepared > prepared.txt\n"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(body) }))
	defer srv.Close()
	l := cookbook.Launch{ID: "arch", Kind: "host", Install: "archive:" + srv.URL + "/e.tar.gz#sha256=" + sum(body),
		Archive: &cookbook.ArchiveInstall{Prepare: []string{"${engine}/bin/tool"}}, Command: []string{"${engine}/bin/tool"}}
	cat := &cookbook.Catalog{
		Cards:    map[string]cookbook.Card{card: {ID: card}},
		Launches: map[string]cookbook.Launch{"arch": l},
		Recipes:  []cookbook.Recipe{{ID: card + "/m.arch.64k", Engine: "arch@abc", Card: card}},
	}
	h := config.Host{Name: "mac", Cards: []string{card}, Cookbook: t.TempDir(), Store: t.TempDir()}
	i := New(context.Background(), h, cookbook.NewLive(cat), nil)
	i.machine = fittest.Machine{}

	if st, err := i.Start("m.arch.64k", false); err != nil || !st.Running() {
		t.Fatalf("start: %+v %v", st, err)
	}
	if st := wait(t, i, "m.arch.64k"); st.Phase != PhaseDone {
		t.Fatalf("install: %+v", st)
	}
	engine := mark.EngineDir("arch", sum(body))
	if b, err := os.ReadFile(filepath.Join(mark.RunDir("arch"), "prepared.txt")); err != nil || string(b) != "prepared\n" {
		t.Fatalf("preparation did not run in the run directory: %q %v", b, err)
	}
	if !strings.HasPrefix(engine, config.DataDir()) {
		t.Fatalf("engine dir %s is outside the data directory", engine)
	}
	r := cat.Recipes[0]
	v, err := fit.Of(h, fittest.Machine{}, cat, nil, r)
	if err != nil || v.Installed() != nil {
		t.Fatalf("not installed after install: %v %v", err, v.Installed())
	}
	// The engine directory is gone: not installed.
	if err := os.RemoveAll(engine); err != nil {
		t.Fatal(err)
	}
	if v, _ = fit.Of(h, fittest.Machine{}, cat, nil, r); v.Installed() == nil {
		t.Fatal("installed without its engine directory")
	}
	// A launch pinned to another archive is not installed by this mark.
	l.Install = "archive:" + srv.URL + "/e.tar.gz#sha256=" + strings.Repeat("1", 64)
	cat.Launches["arch"] = l
	if v, _ = fit.Of(h, fittest.Machine{}, cat, nil, r); v.Installed() == nil {
		t.Fatal("a mark of another archive counts")
	}
}
