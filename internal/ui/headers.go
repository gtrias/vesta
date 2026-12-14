package ui

import (
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"sync"
)

// inlineScript matches a <script> with no attributes: the page's inline script, whose text the CSP pins by hash.
var inlineScript = regexp.MustCompile(`(?s)<script>(.*?)</script>`)

// csp is the Content-Security-Policy of every reply under /ui/. Scripts come from /ui/ and from the page's inline
// theme script, pinned by the sha256 of its text, computed from the embedded index.html so editing the script
// cannot leave a stale hash. Styles allow inline attributes: the views build markup with style="" for chart
// colours and widths.
var csp = sync.OnceValue(func() string {
	b, err := fs.ReadFile(assets, "assets/index.html")
	if err != nil {
		panic("ui: index.html: " + err.Error())
	}
	script := "script-src 'self'"
	for _, m := range inlineScript.FindAllSubmatch(b, -1) {
		sum := sha256.Sum256(m[1])
		script += " 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	return "default-src 'self'; " + script + "; style-src 'self' 'unsafe-inline'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
})

// secured sets the security headers on every reply and compresses the JSON of /ui/api/ for browsers that
// accept gzip. The embedded files compress themselves (serveAsset).
func secured(next http.Handler) http.Handler {
	policy := csp()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", policy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		if strings.HasPrefix(r.URL.Path, "/ui/api/") && r.Method != http.MethodHead && acceptsGzip(r) {
			gw := &gzipJSON{ResponseWriter: w}
			defer gw.finish()
			w = gw
		}
		next.ServeHTTP(w, r)
	})
}
