package endpoint

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
)

// Every reply carries the request's id as X-Request-Id (OpenAI's name) and Request-Id (Anthropic's), and telemetry
// keeps it in the request's row, so an error a Harness shows can be matched to a Recent requests row. The id is made
// when the request arrives; a peer Host forwarding a request sends its id, which the Host serving it adopts, so both
// Hosts' rows share it. An id the engine answers with that differs from ours moves to X-Engine-Request-Id.
const (
	requestIDHeader       = "X-Request-Id"
	anthropicIDHeader     = "Request-Id"
	engineRequestIDHeader = "X-Engine-Request-Id"
)

// maxRequestIDLen bounds an id a peer sends.
const maxRequestIDLen = 64

type requestIDKey struct{}

// newRequestID returns a short random id: "req_" and 12 hex digits.
func newRequestID() string {
	var b [6]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand.Read)
	return "req_" + hex.EncodeToString(b[:])
}

// validRequestID reports whether s is an id worth adopting: short, and only letters, digits and "_.-", so it is safe
// in a log line, a header and a SQL row alike.
func validRequestID(s string) bool {
	if s == "" || len(s) > maxRequestIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// requestIDFrom returns the id of the request ctx belongs to, "" outside the endpoint's handler.
func requestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// useRequestID sets id on w's reply headers and returns ctx carrying it.
func useRequestID(ctx context.Context, w http.ResponseWriter, id string) context.Context {
	w.Header().Set(requestIDHeader, id)
	w.Header().Set(anthropicIDHeader, id)
	return context.WithValue(ctx, requestIDKey{}, id)
}

// withRequestID gives every request an id before anything else can answer it, so even an authentication failure
// carries one.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(useRequestID(r.Context(), w, newRequestID())))
	})
}

// adoptedRequestID returns the id a peer Host sent for r, and false when the caller is not a peer or sent none that
// is valid. Any other caller's X-Request-Id is not believed: a Harness may reuse one, and two requests must not share.
func adoptedRequestID(r *http.Request, harness string) (string, bool) {
	if harness != "peer" {
		return "", false
	}
	id := r.Header.Get(requestIDHeader)
	return id, validRequestID(id)
}

// setRequestID makes h's request id id and drops the Anthropic spelling a caller may have sent, for the call to an
// engine or a peer.
func setRequestID(h http.Header, id string) {
	h.Del(anthropicIDHeader)
	if id == "" {
		h.Del(requestIDHeader)
		return
	}
	h.Set(requestIDHeader, id)
}
