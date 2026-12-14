package httpjson

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestErrorIsAJSONObjectWithTheStatus(t *testing.T) {
	rr := httptest.NewRecorder()
	Error(rr, http.StatusConflict, `no "room"`)
	if rr.Code != http.StatusConflict || rr.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("got %d %q", rr.Code, rr.Header().Get("Content-Type"))
	}
	if got, want := rr.Body.String(), `{"error":"no \"room\""}`+"\n"; got != want {
		t.Fatalf("body %q, want %q", got, want)
	}
}
