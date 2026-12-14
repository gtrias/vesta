package ui

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// asset is one embedded file with what serving it needs: its content type, a strong ETag over the bytes and,
// when gzip makes the file smaller, a gzip copy with its own ETag. Both are made once, at the first request.
type asset struct {
	ct      string
	plain   []byte
	etag    string
	gz      []byte // nil when the file does not compress or gzip does not shrink it
	gzETag  string
	varying bool // the reply depends on Accept-Encoding
}

// contentTypes are the types the embed holds. mime.TypeByExtension depends on the OS's mime tables, which would
// make a served type (and the CSP's view of it) differ between machines, and knows nothing of LICENSE-uPlot.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".json": "application/json",
	".svg":  "image/svg+xml",
	".txt":  "text/plain; charset=utf-8",
}

func contentType(name string) string {
	if ct, ok := contentTypes[path.Ext(name)]; ok {
		return ct
	}
	if path.Ext(name) == "" {
		return "text/plain; charset=utf-8" // LICENSE-uPlot
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func compressible(ct string) bool {
	return strings.HasPrefix(ct, "text/") || strings.HasPrefix(ct, "application/json") || strings.HasPrefix(ct, "image/svg+xml")
}

// embedded maps an embedded file's name (below assets/) to its asset.
var embedded = sync.OnceValue(func() map[string]*asset {
	m := map[string]*asset{}
	err := fs.WalkDir(assets, "assets", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets, p)
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(p, "assets/")
		sum := sha256.Sum256(b)
		tag := hex.EncodeToString(sum[:16])
		a := &asset{ct: contentType(name), plain: b, etag: `"` + tag + `"`}
		if compressible(a.ct) {
			a.varying = true
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			_, _ = zw.Write(b)
			_ = zw.Close()
			if buf.Len() < len(b) {
				a.gz = buf.Bytes()
				a.gzETag = `"` + tag + `-gzip"`
			}
		}
		m[name] = a
		return nil
	})
	if err != nil {
		panic("ui: embedded assets: " + err.Error()) // the embed is part of the binary; this cannot happen
	}
	return m
})

// serveAsset answers GET and HEAD for an embedded file through http.ServeContent: 304 on If-None-Match, Range,
// Content-Length on HEAD. The files are revalidated on every load (no-cache) so a deploy shows at once, and a
// reload costs headers only.
func serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	a, ok := embedded()[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", a.ct)
	h.Set("Cache-Control", "no-cache")
	body, etag := a.plain, a.etag
	if a.varying {
		h.Add("Vary", "Accept-Encoding")
	}
	// A Range request is answered from the plain bytes: a byte range of a gzip copy is no use to a client that
	// asked for the file's own bytes. http.ServeContent leaves Content-Length out when Content-Encoding is
	// set, so a HEAD would not say how long the body is.
	if a.gz != nil && r.Header.Get("Range") == "" && acceptsGzip(r) {
		body, etag = a.gz, a.gzETag
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(body)))
	}
	h.Set("ETag", etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
}

// acceptsGzip reports whether the request's Accept-Encoding lists gzip with a non-zero weight.
func acceptsGzip(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept-Encoding") {
		for _, part := range strings.Split(v, ",") {
			coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
			if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
				continue
			}
			params = strings.ReplaceAll(params, " ", "")
			if q, ok := strings.CutPrefix(strings.ToLower(params), "q="); ok {
				if f, ok := strings.CutPrefix(q, "0"); ok && strings.Trim(f, ".0") == "" {
					return false
				}
			}
			return true
		}
	}
	return false
}
