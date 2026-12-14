package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/telemetry"
)

// draftDeps serves the cookbooktest Cookbook with a Drafts store on it and a Reload that loads it again.
func draftDeps(t *testing.T) (Deps, cookbooktest.Fixture) {
	t.Helper()
	f := cookbooktest.New(t)
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	h := config.Host{Name: "test", Cards: []string{cookbooktest.Card}, Cookbook: f.Dir}
	live := cookbook.NewLive(f.Catalog(t))
	reload := func() error {
		c, err := cookbook.Load(f.Dir, "cookbook")
		if err != nil {
			return err
		}
		live.Swap(c)
		return nil
	}
	return Deps{Host: h, Catalog: live, Manager: deploy.New(h, live, nopExec{}, st), Store: st,
		Drafts: &draft.Store{Dir: f.Dir}, Reload: reload}, f
}

func send(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

func TestProfilesListsTemplatesWithTheirRecipes(t *testing.T) {
	d, _ := draftDeps(t)
	rec := send(t, Handler(d), http.MethodGet, "/profiles", "")
	var got []ProfileView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(got) != 1 || got[0].ID != cookbooktest.Profile || !got[0].Template || got[0].Kind != "host" || len(got[0].Pin) != 12 {
		t.Fatalf("profiles = %+v", got)
	}
	r := got[0].Recipes
	if len(r) != 1 || r[0].ID != cookbooktest.BaseID || r[0].Alias != cookbooktest.Alias || !r[0].Draft ||
		r[0].Values["kv"] != "fp8" || r[0].Ctx != 262144 || r[0].State != "stopped" || r[0].Error != "" ||
		!slices.Contains(r[0].Launch.Command, "--max-context") {
		t.Fatalf("recipes = %+v", r)
	}
}

func TestDraftRoutes(t *testing.T) {
	d, f := draftDeps(t)
	h := Handler(d)
	body := `{"base": "` + cookbooktest.BaseID + `", "values": {"ctx": 131072, "seqs": 2, "kv": "int8"}, "variant": "two"}`
	id := cookbooktest.Card + "/m.fake.128k.two"

	rec := send(t, h, http.MethodPost, "/drafts/preview", body)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"id":"`+id+`"`) ||
		!strings.Contains(rec.Body.String(), `"--parallel","2"`) {
		t.Fatalf("preview: %d %s", rec.Code, rec.Body)
	}
	if _, err := d.Catalog.Current().Resolve(id, d.Host.Cards); err == nil {
		t.Fatal("preview saved the Draft")
	}

	rec = send(t, h, http.MethodPost, "/drafts", body)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"push_error":""`) {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if _, err := d.Catalog.Current().Resolve(id, d.Host.Cards); err != nil {
		t.Fatalf("the Catalog was not reloaded before the reply: %v", err)
	}
	if got := f.RemoteGit(t, "log", "-1", "--format=%s"); !strings.HasPrefix(got, "Draft "+id) {
		t.Fatalf("origin's last commit %q", got)
	}
	if rec := send(t, h, http.MethodPost, "/drafts", body); rec.Code != http.StatusOK {
		t.Fatalf("the same Draft again: %d %s, want 200", rec.Code, rec.Body)
	}
	other := strings.Replace(body, `"int8"`, `"fp8"`, 1)
	if rec := send(t, h, http.MethodPost, "/drafts", other); rec.Code != http.StatusConflict {
		t.Fatalf("the same id with other settings: %d %s, want 409", rec.Code, rec.Body)
	}
	if rec := send(t, h, http.MethodPost, "/drafts", `{"base": "`+cookbooktest.BaseID+`", "values": {"threads": 8}}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown setting: %d %s, want 400", rec.Code, rec.Body)
	}

	if rec := send(t, h, http.MethodDelete, "/drafts?id="+cookbooktest.BaseID, ""); rec.Code != http.StatusConflict {
		t.Fatalf("delete an aliased Draft: %d %s, want 409", rec.Code, rec.Body)
	}
	if rec := send(t, h, http.MethodDelete, "/drafts?id=nope/nope", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete an unknown id: %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := send(t, h, http.MethodDelete, "/drafts?id="+id, ""); rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, err := d.Catalog.Current().Resolve(id, d.Host.Cards); err == nil {
		t.Fatal("the deleted Draft still resolves")
	}
}

func TestDraftWritesNeedAStore(t *testing.T) {
	d, _ := draftDeps(t)
	d.Drafts = nil
	h := Handler(d)
	body := `{"base": "` + cookbooktest.BaseID + `", "values": {"kv": "int8"}}`
	if rec := send(t, h, http.MethodPost, "/drafts", body); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("save without a store: %d, want 503", rec.Code)
	}
	if rec := send(t, h, http.MethodPost, "/drafts/preview", body); rec.Code != http.StatusOK {
		t.Fatalf("preview without a store: %d, want 200", rec.Code)
	}
}
