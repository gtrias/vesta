package control

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/install"
)

const nixOut = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-strata"

// buildNix builds by returning nixOut.
type buildNix struct{}

func (buildNix) Available(context.Context) error { return nil }
func (buildNix) Build(_ context.Context, _, _, _ string, log io.Writer) (string, error) {
	_, _ = io.WriteString(log, "built\n")
	return nixOut, nil
}
func (buildNix) Eval(context.Context, string, string) (string, error) { return nixOut, nil }

func TestInstallRoutes(t *testing.T) {
	if rr := do(Handler(newDeps(t)), "GET", "/install?model=x", ""); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("no Installer: %d", rr.Code)
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	const card = "rtx-3090-24gb"
	cat := &cookbook.Catalog{
		Cards: map[string]cookbook.Card{card: {ID: card}},
		Launches: map[string]cookbook.Launch{"strata": {ID: "strata", Kind: "host", Install: "nix:" + nixOut,
			Nix: &cookbook.NixInstall{Package: "strata"}}},
		Recipes: []cookbook.Recipe{{ID: card + "/m.strata.128k", Engine: "strata@abc", Card: card}},
	}
	h := config.Host{Name: "vicuna", Cards: []string{card}, Cookbook: t.TempDir()}
	d := newDeps(t)
	d.Installer = install.New(context.Background(), h, cookbook.NewLive(cat), buildNix{})
	mux := Handler(d)

	if rr := do(mux, "POST", "/install", `{"model":"nope"}`); rr.Code != http.StatusNotFound {
		t.Fatalf("unknown model: %d %s", rr.Code, rr.Body)
	}
	if rr := do(mux, "POST", "/install", `{"model":"m.strata.128k","source":"ipfs"}`); rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "unknown weights source") {
		t.Fatalf("unknown source: %d %s", rr.Code, rr.Body)
	}
	if rr := do(mux, "POST", "/install", `{"model":"m.strata.128k"}`); rr.Code != http.StatusOK {
		t.Fatalf("POST: %d %s", rr.Code, rr.Body)
	}
	var got struct {
		install.Status
		Log    string `json:"log"`
		Offset int64  `json:"offset"`
	}
	for deadline := time.Now().Add(5 * time.Second); ; {
		rr := do(mux, "GET", "/install?model=m.strata.128k&log=1&offset=0", "")
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("GET: %d %s", rr.Code, rr.Body)
		}
		if !got.Running() || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got.Phase != install.PhaseDone || !strings.Contains(got.Log, "built") || got.Offset != int64(len(got.Log)) {
		t.Fatalf("GET = %+v", got)
	}
	if rr := do(mux, "DELETE", "/install?model=m.strata.128k", ""); rr.Code != http.StatusOK ||
		!strings.Contains(rr.Body.String(), `"phase":"done"`) {
		t.Fatalf("DELETE after done: %d %s", rr.Code, rr.Body)
	}
}
