package ui

import (
	"compress/gzip"
	"net/http"
	"strings"
)

// minGzip is the size under which a JSON reply goes out as it is: gzip adds 20 bytes of framing and tiny error
// bodies would grow.
const minGzip = 1024

// gzipJSON compresses a JSON reply when it is at least minGzip bytes. Any other content type passes through
// untouched, in particular the text/event-stream of GET /stream, which must reach the browser as it is written:
// Flush on a JSON reply flushes the gzip stream. It holds the first minGzip bytes of a JSON reply back to decide.
type gzipJSON struct {
	http.ResponseWriter
	status int
	state  gzState
	buf    []byte
	gz     *gzip.Writer
}

type gzState int

const (
	gzUndecided gzState = iota // no header written yet
	gzHolding                  // a JSON reply, held back until it reaches minGzip or ends
	gzPlain                    // passes through
	gzCompressing
)

func (g *gzipJSON) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipJSON) WriteHeader(code int) {
	if g.state != gzUndecided {
		return
	}
	if code >= 100 && code < 200 { // informational: not the final header
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.status = code
	h := g.Header()
	if !strings.HasPrefix(h.Get("Content-Type"), "application/json") || h.Get("Content-Encoding") != "" ||
		code == http.StatusNoContent || code == http.StatusNotModified {
		g.state = gzPlain
		g.ResponseWriter.WriteHeader(code)
		return
	}
	h.Add("Vary", "Accept-Encoding")
	g.state = gzHolding
}

func (g *gzipJSON) Write(p []byte) (int, error) {
	if g.state == gzUndecided {
		g.WriteHeader(http.StatusOK)
	}
	switch g.state {
	case gzHolding:
		g.buf = append(g.buf, p...)
		if len(g.buf) >= minGzip {
			g.compress()
		}
		return len(p), nil
	case gzCompressing:
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

// compress ends the holding: it writes the header and the held bytes through a gzip stream.
func (g *gzipJSON) compress() {
	h := g.Header()
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	g.ResponseWriter.WriteHeader(g.status)
	g.gz = gzip.NewWriter(g.ResponseWriter)
	g.state = gzCompressing
	_, _ = g.gz.Write(g.buf)
	g.buf = nil
}

// Flush sends what is written so far. A held JSON reply starts compressing first: a handler that flushes is
// streaming, and holding it back would stall it.
func (g *gzipJSON) Flush() {
	if g.state == gzUndecided {
		g.WriteHeader(http.StatusOK)
	}
	switch g.state {
	case gzHolding:
		g.compress()
		fallthrough
	case gzCompressing:
		_ = g.gz.Flush()
	}
	if fl, ok := g.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

// finish ends the reply: a held one goes out plain, a compressed one gets its gzip trailer.
func (g *gzipJSON) finish() {
	switch g.state {
	case gzHolding:
		g.ResponseWriter.WriteHeader(g.status)
		_, _ = g.ResponseWriter.Write(g.buf)
	case gzCompressing:
		_ = g.gz.Close()
	}
}
