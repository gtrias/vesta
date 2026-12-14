package ui

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// TestSecurityHeadersOnEveryReply: the page, an asset, a 404, and the API with and without a session.
func TestSecurityHeadersOnEveryReply(t *testing.T) {
	u := newTestUI(t)
	cookie := u.webCookie(t, "laptop")
	for _, c := range []struct {
		target string
		cookie *http.Cookie
	}{
		{"/ui/", nil}, {"/ui/pair", nil}, {"/ui/app.js", nil}, {"/ui/missing.js", nil},
		{"/ui/api/status", nil}, {"/ui/api/status", cookie},
	} {
		var rec *httptest.ResponseRecorder
		if c.cookie != nil {
			rec = u.do("GET", c.target, "", nil, c.cookie)
		} else {
			rec = u.do("GET", c.target, "", nil)
		}
		h := rec.Header()
		for k, want := range map[string]string{
			"X-Content-Type-Options": "nosniff",
			"Referrer-Policy":        "no-referrer",
			"X-Frame-Options":        "DENY",
		} {
			if h.Get(k) != want {
				t.Errorf("%s (status %d): %s = %q, want %q", c.target, rec.Code, k, h.Get(k), want)
			}
		}
		policy := h.Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'"} {
			if !strings.Contains(policy, want) {
				t.Errorf("%s (status %d): CSP %q lacks %q", c.target, rec.Code, policy, want)
			}
		}
	}
}

// TestCSPPinsTheInlineThemeScript recomputes the hash of index.html's inline script by hand: editing the script
// moves the hash with it (the CSP is derived from the embedded page), and a second inline script, which the CSP
// would silently allow, fails here.
func TestCSPPinsTheInlineThemeScript(t *testing.T) {
	page := string(embeddedFile(t, "index.html"))
	var inline []string
	for rest := page; ; {
		i := strings.Index(rest, "<script")
		if i < 0 {
			break
		}
		rest = rest[i:]
		openEnd := strings.Index(rest, ">")
		tag := rest[:openEnd+1]
		closeAt := strings.Index(rest, "</script>")
		if !strings.Contains(tag, "src=") {
			inline = append(inline, rest[openEnd+1:closeAt])
		}
		rest = rest[closeAt+len("</script>"):]
	}
	if len(inline) != 1 {
		t.Fatalf("index.html has %d inline scripts, want exactly the theme script", len(inline))
	}
	sum := sha256.Sum256([]byte(inline[0]))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	rec := newTestUI(t).do("GET", "/ui/", "", nil)
	policy := rec.Header().Get("Content-Security-Policy")
	var scriptSrc string
	for _, d := range strings.Split(policy, ";") {
		if d = strings.TrimSpace(d); strings.HasPrefix(d, "script-src ") {
			scriptSrc = d
		}
	}
	if !strings.Contains(scriptSrc, want) {
		t.Errorf("script-src %q lacks the hash of the inline theme script %s", scriptSrc, want)
	}
	if strings.Contains(scriptSrc, "unsafe-inline") || strings.Contains(scriptSrc, "unsafe-eval") {
		t.Errorf("script-src %q allows unsafe scripts", scriptSrc)
	}
}

// uiWith is a UI whose control handler is h.
func uiWith(t *testing.T, h http.Handler) (*testUI, *http.Cookie) {
	t.Helper()
	u := newTestUI(t)
	u.h = Handler(Deps{Control: h, Keys: u.keys, Pairing: u.codes})
	return u, u.webCookie(t, "laptop")
}

func jsonOf(n int) string { return `{"text":"` + strings.Repeat("vesta ", n) + `"}` }

func TestAPIJSONIsGzippedWhenAccepted(t *testing.T) {
	body := jsonOf(500)
	u, c := uiWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = io.WriteString(w, body)
	}))
	rec := u.do("GET", "/ui/api/status", "", map[string]string{"Accept-Encoding": "gzip"}, c)
	mustStatus(t, rec, 200)
	if rec.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("Content-Encoding %q, Vary %q", rec.Header().Get("Content-Encoding"), rec.Header().Get("Vary"))
	}
	if rec.Header().Get("Content-Length") != "" {
		t.Errorf("Content-Length %q survives compression", rec.Header().Get("Content-Length"))
	}
	if got := gunzip(t, rec.Body.Bytes()); string(got) != body {
		t.Errorf("decompressed body differs: %d bytes, want %d", len(got), len(body))
	}
	if rec.Body.Len() >= len(body)/4 {
		t.Errorf("compressed %d of %d bytes", rec.Body.Len(), len(body))
	}
	plain := u.do("GET", "/ui/api/status", "", nil, c)
	if plain.Header().Get("Content-Encoding") != "" || plain.Body.String() != body {
		t.Errorf("without Accept-Encoding the reply must be plain; got encoding %q, %d bytes", plain.Header().Get("Content-Encoding"), plain.Body.Len())
	}
}

func TestAPIJSONUnderThresholdStaysPlain(t *testing.T) {
	body := jsonOf(2)
	u, c := uiWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, body)
	}))
	rec := u.do("GET", "/ui/api/status", "", map[string]string{"Accept-Encoding": "gzip"}, c)
	mustStatus(t, rec, http.StatusConflict)
	if rec.Header().Get("Content-Encoding") != "" || rec.Body.String() != body {
		t.Errorf("small reply: encoding %q, body %q", rec.Header().Get("Content-Encoding"), rec.Body.String())
	}
}

// TestAPIEventStreamIsNeverCompressed: GET /stream is text/event-stream; compressing it would buffer events
// behind gzip's window. Each event must be flushed through as written.
func TestAPIEventStreamIsNeverCompressed(t *testing.T) {
	event := "event: state\ndata: " + strings.Repeat("x", 3000) + "\n\n"
	u, c := uiWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, event)
		w.(http.Flusher).Flush()
	}))
	rec := u.do("GET", "/ui/api/stream", "", map[string]string{"Accept-Encoding": "gzip"}, c)
	mustStatus(t, rec, 200)
	if rec.Header().Get("Content-Encoding") != "" {
		t.Errorf("event stream got Content-Encoding %q", rec.Header().Get("Content-Encoding"))
	}
	if rec.Body.String() != event {
		t.Errorf("event stream body altered: %d bytes, want %d", rec.Body.Len(), len(event))
	}
	if !rec.Flushed {
		t.Error("Flush did not reach the client")
	}
}

// TestAPIFlushedJSONStartsCompressing: a JSON reply that flushes is a stream; it is not held back for the
// threshold.
func TestAPIFlushedJSONStartsCompressing(t *testing.T) {
	u, c := uiWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"a":1}`+"\n")
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, `{"b":2}`+"\n")
	}))
	rec := u.do("GET", "/ui/api/status", "", map[string]string{"Accept-Encoding": "gzip"}, c)
	if !rec.Flushed || rec.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("flushed %v, Content-Encoding %q", rec.Flushed, rec.Header().Get("Content-Encoding"))
	}
	if got := string(gunzip(t, rec.Body.Bytes())); got != `{"a":1}`+"\n"+`{"b":2}`+"\n" {
		t.Errorf("decompressed %q", got)
	}
}
