package endpoint

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/peerapi"
	"github.com/vestahq/vesta/internal/weights"
)

const shareRev = "ed40e7da625f594fc9c4990f5f66be24873c22d7"

// shareHarness has a store with org/m@rev holding one verified file, and serve_weights as given.
func shareHarness(t *testing.T, serve bool) *harness {
	t.Helper()
	store := t.TempDir()
	h := newHarness("http://unused")
	h.srv.deps.Host = config.Host{Name: "gpu-a", Cards: []string{"rtx-5090-32gb"}, Store: store, ServeWeights: serve}
	dir := filepath.Join(store, "org/m@"+shareRev)
	if err := os.MkdirAll(filepath.Join(dir, "Q2_0"), 0o755); err != nil {
		t.Fatal(err)
	}
	for p, b := range map[string]string{"Q2_0/a.gguf": "0123456789", "unlisted.bin": "x"} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(b), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := weights.Manifest{Repo: "org/m", Revision: shareRev, Files: []weights.File{{Path: "Q2_0/a.gguf", Size: 10, SHA256: strings.Repeat("a", 64)}}}
	if err := weights.WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	return h
}

// A peer reads a verified file, with Range; the route answers nobody else, a Host that does not share, or a file the
// manifest does not list.
func TestSharedWeights(t *testing.T) {
	path := peerapi.Weights + "/org/m@" + shareRev + "/Q2_0/a.gguf"
	h := shareHarness(t, true)
	rr := h.do("GET", path, "Bearer key-peer", "")
	if rr.Code != http.StatusOK || rr.Body.String() != "0123456789" {
		t.Fatalf("peer: %d %q", rr.Code, rr.Body.String())
	}
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Authorization", "Bearer key-peer")
	req.Header.Set("Range", "bytes=4-")
	rr = httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusPartialContent || rr.Body.String() != "456789" {
		t.Fatalf("range: %d %q", rr.Code, rr.Body.String())
	}
	if rr := h.do("GET", path, "Bearer key-omp", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("a client that is not a peer: %d", rr.Code)
	}
	for _, p := range []string{"/org/m@" + shareRev + "/unlisted.bin", "/org/m@" + shareRev + "/missing", "/org/m@" + shareRev, "/org/m/Q2_0/a.gguf"} {
		if rr := h.do("GET", peerapi.Weights+p, "Bearer key-peer", ""); rr.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, rr.Code)
		}
	}
	if rr := shareHarness(t, false).do("GET", path, "Bearer key-peer", ""); rr.Code != http.StatusNotFound || !strings.Contains(rr.Body.String(), "serve_weights") {
		t.Fatalf("a Host that does not share: %d %s", rr.Code, rr.Body.String())
	}
}
