package ui

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func gunzip(t *testing.T, b []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return out
}

func embeddedFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := fs.ReadFile(assets, "assets/"+name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAssetETagAnswers304OnIfNoneMatch(t *testing.T) {
	u := newTestUI(t)
	for _, enc := range []string{"", "gzip"} {
		hdr := map[string]string{}
		if enc != "" {
			hdr["Accept-Encoding"] = enc
		}
		first := u.do("GET", "/ui/app.js", "", hdr)
		mustStatus(t, first, 200)
		etag := first.Header().Get("ETag")
		if !strings.HasPrefix(etag, `"`) || strings.HasPrefix(etag, "W/") {
			t.Fatalf("%q: ETag %q, want a strong tag", enc, etag)
		}
		hdr["If-None-Match"] = etag
		again := u.do("GET", "/ui/app.js", "", hdr)
		mustStatus(t, again, http.StatusNotModified)
		if again.Body.Len() != 0 {
			t.Errorf("%q: 304 carries a body of %d bytes", enc, again.Body.Len())
		}
		if again.Header().Get("ETag") != etag {
			t.Errorf("%q: 304 ETag %q, want %q", enc, again.Header().Get("ETag"), etag)
		}
		hdr["If-None-Match"] = `"something-else"`
		mustStatus(t, u.do("GET", "/ui/app.js", "", hdr), 200)
	}
}

// TestAssetETagFollowsContent: the two encodings of a file have different tags (a cache must not mix them), and
// two files with different bytes do too.
func TestAssetETagFollowsContent(t *testing.T) {
	u := newTestUI(t)
	plain := u.do("GET", "/ui/app.js", "", nil).Header().Get("ETag")
	gz := u.do("GET", "/ui/app.js", "", map[string]string{"Accept-Encoding": "gzip"}).Header().Get("ETag")
	other := u.do("GET", "/ui/api.js", "", nil).Header().Get("ETag")
	if plain == gz || plain == other {
		t.Errorf("tags collide: plain %s gzip %s api.js %s", plain, gz, other)
	}
}

func TestAssetGzipWhenAccepted(t *testing.T) {
	u := newTestUI(t)
	want := embeddedFile(t, "app.js")
	rec := u.do("GET", "/ui/app.js", "", map[string]string{"Accept-Encoding": "br, gzip;q=0.8"})
	mustStatus(t, rec, 200)
	if rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("Content-Encoding %q, want gzip", rec.Header().Get("Content-Encoding"))
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Errorf("Vary %q lacks Accept-Encoding", rec.Header().Get("Vary"))
	}
	if rec.Body.Len() >= len(want) {
		t.Errorf("gzip body %d bytes is not smaller than the file's %d", rec.Body.Len(), len(want))
	}
	if !bytes.Equal(gunzip(t, rec.Body.Bytes()), want) {
		t.Error("the gzip body does not decompress to the embedded file")
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Errorf("Content-Type %q, want text/javascript", ct)
	}
}

func TestAssetPlainWhenGzipNotAccepted(t *testing.T) {
	u := newTestUI(t)
	want := embeddedFile(t, "app.js")
	for _, ae := range []string{"", "identity", "gzip;q=0", "gzip; q=0.0, br"} {
		hdr := map[string]string{}
		if ae != "" {
			hdr["Accept-Encoding"] = ae
		}
		rec := u.do("GET", "/ui/app.js", "", hdr)
		mustStatus(t, rec, 200)
		if rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), want) {
			t.Errorf("Accept-Encoding %q: got Content-Encoding %q and %d bytes, want the plain file", ae, rec.Header().Get("Content-Encoding"), rec.Body.Len())
		}
		if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
			t.Errorf("Accept-Encoding %q: Vary %q lacks Accept-Encoding", ae, rec.Header().Get("Vary"))
		}
	}
}

func TestAssetHEADHasContentLengthAndNoBody(t *testing.T) {
	u := newTestUI(t)
	for _, ae := range []string{"", "gzip"} {
		hdr := map[string]string{"Accept-Encoding": ae}
		get := u.do("GET", "/ui/style.css", "", hdr)
		head := u.do("HEAD", "/ui/style.css", "", hdr)
		mustStatus(t, head, 200)
		if head.Body.Len() != 0 {
			t.Errorf("%q: HEAD has a body", ae)
		}
		n, err := strconv.Atoi(head.Header().Get("Content-Length"))
		if err != nil || n != get.Body.Len() {
			t.Errorf("%q: HEAD Content-Length %q, want %d", ae, head.Header().Get("Content-Length"), get.Body.Len())
		}
		if head.Header().Get("ETag") != get.Header().Get("ETag") {
			t.Errorf("%q: HEAD ETag differs from GET", ae)
		}
	}
}

func TestAssetContentTypes(t *testing.T) {
	u := newTestUI(t)
	for name, want := range map[string]string{
		"index.html":               "text/html; charset=utf-8",
		"style.css":                "text/css; charset=utf-8",
		"vendor/uPlot.min.css":     "text/css; charset=utf-8",
		"vendor/LICENSE-uPlot":     "text/plain; charset=utf-8",
		"vendor/uPlot.iife.min.js": "text/javascript; charset=utf-8",
	} {
		rec := u.do("GET", "/ui/"+name, "", nil)
		mustStatus(t, rec, 200)
		if got := rec.Header().Get("Content-Type"); got != want {
			t.Errorf("%s: Content-Type %q, want %q", name, got, want)
		}
	}
}

func TestAssetRangeIsServedFromPlainBytes(t *testing.T) {
	u := newTestUI(t)
	want := embeddedFile(t, "app.js")
	rec := u.do("GET", "/ui/app.js", "", map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-9"})
	mustStatus(t, rec, http.StatusPartialContent)
	if rec.Header().Get("Content-Encoding") != "" || !bytes.Equal(rec.Body.Bytes(), want[:10]) {
		t.Errorf("range: encoding %q, body %q, want the first 10 plain bytes", rec.Header().Get("Content-Encoding"), rec.Body.Bytes())
	}
}
