package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fleet"
)

func TestModelsListsTheFleet(t *testing.T) {
	d, _ := draftDeps(t)
	if rec := send(t, Handler(d), http.MethodGet, "/models", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without a source: %d", rec.Code)
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"host": "vicuna", "recipes": {}}`))
	}))
	defer peer.Close()
	fl, err := fleet.Open(t.TempDir(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := fl.Put(fleet.Peer{Name: "vicuna", URL: peer.URL, Cards: []string{"rtx-3090-24gb"}}); err != nil {
		t.Fatal(err)
	}
	if err := fl.SetToken("vicuna", "tok"); err != nil {
		t.Fatal(err)
	}
	const short = "needs 99 GiB RAM; test has 8 GiB"
	d.Fleet, d.Models = fl, NewModelsSource(nil, func() fit.Report {
		return fit.Report{Why: map[string]string{cookbooktest.BaseID: short}, Installed: map[string]bool{cookbooktest.BaseID: false}}
	})

	rec := send(t, Handler(d), http.MethodGet, "/models?sort=bogus", "")
	var got ModelsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got.Sort != "smartest" || len(got.Hosts) != 2 || !got.Hosts[0].Local || got.Hosts[1].Name != "vicuna" ||
		got.Hosts[1].Status != "ok" || got.Hosts[1].UI != peer.URL+"/ui/" {
		t.Fatalf("sort %q hosts %+v", got.Sort, got.Hosts)
	}
	if len(got.Models) != 1 || len(got.Models[0].Recipes) != 1 {
		t.Fatalf("models = %+v", got.Models)
	}
	r := got.Models[0].Recipes[0]
	if r.ID != cookbooktest.BaseID || !r.Local || r.Status != "draft" || !r.Template || r.Launch != nil || r.Runnable ||
		r.Short != short {
		t.Fatalf("recipe = %+v", r)
	}
	if rec := send(t, Handler(d), http.MethodGet, "/models?sort=used", ""); !json.Valid(rec.Body.Bytes()) ||
		rec.Code != http.StatusOK {
		t.Fatalf("sort=used: %d", rec.Code)
	}
}

// The download counts of several Registry clones are merged, the first Registry's count winning a model both have.
func TestModelsSourceMergesDownloadsOfSeveralRegistries(t *testing.T) {
	var dirs []string
	for i, body := range []string{
		`{"name": "shared", "downloads": {"last_30d": 10}}`,
		`{"name": "shared", "downloads": {"last_30d": 99}}`,
	} {
		root := t.TempDir()
		reg := filepath.Join(root, "registry")
		models := filepath.Join(root, "data", "registry", "model")
		for _, d := range []string{reg, models} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		files := map[string]string{"shared.json": body, "only.json": `{"name": "only` + string(rune('a'+i)) + `", "downloads": {"last_30d": 5}}`}
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(models, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		dirs = append(dirs, reg)
	}
	got := NewModelsSource(dirs, nil).downloadCounts()
	if got["shared"] != 10 || got["onlya"] != 5 || got["onlyb"] != 5 {
		t.Fatalf("downloads = %v, want shared 10 (the first Registry's) and both only* models", got)
	}
}
