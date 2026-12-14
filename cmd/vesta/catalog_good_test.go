package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
)

const ghostAlias = `{"ghost": "no-card/no.recipe"}`

func goodFile(t *testing.T) *lastGood {
	t.Helper()
	return &lastGood{file: filepath.Join(t.TempDir(), "catalog-good.json")}
}

func TestStartCatalogGoodLoadIsRecordedAndHasNoRefusal(t *testing.T) {
	cb := gitCookbook(t)
	h := config.Host{Cookbook: cb, Registry: config.Registries{{Name: "registry", Path: emptyCookbook(t)}}}
	good := goodFile(t)
	cat, heads, refusal := startCatalog(h, good)
	if cat == nil || refusal != nil || heads[0] != revParse(t, cb) {
		t.Fatalf("start: catalog %v, refusal %+v, heads %v", cat, refusal, heads)
	}
	if _, err := os.Stat(good.file); err != nil {
		t.Fatalf("the good commits were not recorded: %v", err)
	}
}

func TestStartCatalogWithoutALastGoodServesAnEmptyCatalog(t *testing.T) {
	cb := gitCookbook(t)
	commitFile(t, cb, "vesta/aliases.json", ghostAlias)
	h := config.Host{Cookbook: cb, Registry: config.Registries{{Name: "registry", Path: emptyCookbook(t)}}}
	cat, heads, refusal := startCatalog(h, goodFile(t))
	if refusal == nil || !strings.Contains(refusal.Error, "ghost") || !strings.Contains(refusal.Serving, "empty Catalog") {
		t.Fatalf("refusal = %+v, want the check error and an empty Catalog", refusal)
	}
	if len(cat.Recipes) != 0 || len(cat.Aliases) != 0 {
		t.Fatalf("catalog has %d recipes, %d aliases; want none", len(cat.Recipes), len(cat.Aliases))
	}
	if heads[0] != revParse(t, cb) || refusal.Heads[0] != heads[0][:7] {
		t.Fatalf("heads %v, refusal heads %v: want the bad HEAD, read before the load", heads, refusal.Heads)
	}
}

// The last good commits are loaded from git, not from the working tree that now fails Check.
func TestStartCatalogServesTheLastGoodCommits(t *testing.T) {
	cb := gitCookbook(t)
	commitFile(t, cb, "models.json", `{"models": {"qwen3.8-27b": {"name": "Qwen3.8-27B"}}}`)
	good := goodFile(t)
	h := config.Host{Cookbook: cb, Registry: config.Registries{{Name: "registry", Path: emptyCookbook(t)}}}
	if _, _, refusal := startCatalog(h, good); refusal != nil {
		t.Fatalf("first start refused: %+v", refusal)
	}
	goodHead := revParse(t, cb)
	commitFile(t, cb, "vesta/aliases.json", ghostAlias)
	cat, _, refusal := startCatalog(h, good)
	if refusal == nil || !strings.Contains(refusal.Serving, "last good Catalog") || !strings.Contains(refusal.Serving, goodHead[:7]) {
		t.Fatalf("refusal = %+v, want the last good Catalog at %s", refusal, goodHead[:7])
	}
	if _, ok := cat.Models["qwen3.8-27b"]; !ok || len(cat.Aliases) != 0 {
		t.Fatalf("the last good Catalog is wrong: models %v, aliases %v", cat.Models, cat.Aliases)
	}
}

// A Cookbook that lives in a subdirectory of its repository (a Registry clone's registry/) is restored too.
func TestStartCatalogRestoresASubdirectoryOfTheRepository(t *testing.T) {
	repo := gitCookbook(t)
	sub := filepath.Join(repo, "registry")
	commitFile(t, repo, "registry/models.json", `{"models": {"m": {"name": "M"}}}`)
	h := config.Host{Cookbook: emptyCookbook(t), Registry: config.Registries{{Name: "registry", Path: sub}}}
	good := goodFile(t)
	if _, _, refusal := startCatalog(h, good); refusal != nil {
		t.Fatalf("first start refused: %+v", refusal)
	}
	commitFile(t, repo, "registry/launches/bad.json", `{not json`)
	cat, _, refusal := startCatalog(h, good)
	if refusal == nil {
		t.Fatal("a malformed launch file was accepted")
	}
	if _, ok := cat.Models["m"]; !ok {
		t.Fatalf("the Registry's last good commit was not restored: models %v, serving %q", cat.Models, refusal.Serving)
	}
}

func TestWatcherKeepsTheRefusalUntilAGoodCommit(t *testing.T) {
	w, cb, live, _, _ := watched(t)
	commitFile(t, cb, "vesta/aliases.json", ghostAlias)
	if w.check() {
		t.Fatal("a Catalog that fails check was swapped in")
	}
	r := live.Refusal()
	if r == nil || !strings.Contains(r.Error, "ghost") || r.Heads[0] != revParse(t, cb)[:7] || r.Serving != "the previous Catalog" {
		t.Fatalf("refusal after a bad commit = %+v", r)
	}
	commitFile(t, cb, "vesta/aliases.json", `{}`)
	if !w.check() || live.Refusal() != nil {
		t.Fatalf("a good commit did not heal: refusal %+v", live.Refusal())
	}
}

// A commit that lands between the HEAD read and the load is loaded by the first check, not lost.
func TestWatcherLoadsACommitThatLandedAfterTheHeadsWereRead(t *testing.T) {
	cb := gitCookbook(t)
	h := config.Host{Cookbook: cb, Registry: config.Registries{{Name: "registry", Path: emptyCookbook(t)}}}
	dirs := catalogDirs(h)
	heads := readDirHeads(dirs)
	cat, err := loadCatalog(h)
	if err != nil {
		t.Fatal(err)
	}
	commitFile(t, cb, "models.json", `{"models": {"late": {"name": "Late"}}}`)
	live := cookbook.NewLive(cat)
	w := newCatalogWatcher(dirs, heads, func() (*cookbook.Catalog, error) { return loadCatalog(h) }, live, nil)
	if !w.check() {
		t.Fatal("the commit that landed after the heads were read was not loaded")
	}
	if _, ok := live.Current().Models["late"]; !ok {
		t.Fatal("the late commit is not in the Catalog")
	}
}

func getJSON(t *testing.T, o serveOpts, path string, v any) {
	t.Helper()
	resp, err := socketClient(o.Sock).Get("http://vesta" + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
}

// A Cookbook whose HEAD fails Check does not stop serve: the endpoint and the socket answer, /metrics and /status
// say why, and the next good commit clears it.
func TestServeStartsOnABadCookbookAndHeals(t *testing.T) {
	cb := gitCookbook(t)
	commitFile(t, cb, "vesta/aliases.json", ghostAlias)
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Cookbook: cb, Registry: config.Registries{{Name: "registry", Path: emptyCookbook(t)}}}
	good := goodFile(t)
	cat, heads, refusal := startCatalog(h, good)
	if refusal == nil {
		t.Fatal("startCatalog accepted a Cookbook that fails check")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	o := newServeOpts(t, &syncBuf{}, net.Listen)
	o.Host = h
	o.Catalog = cookbook.NewLive(cat)
	o.Catalog.Refuse(*refusal)
	o.CatalogHeads, o.Good, o.WatchEvery = heads, good, 20*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, o, []net.Listener{ln}, nil)

	awaitUnauthorized(t, ln.Addr().String())
	awaitSocket(t, o.Sock)
	var m control.MetricsReply
	getJSON(t, o, "/metrics", &m)
	if m.CatalogError == nil || !strings.Contains(m.CatalogError.Error, "ghost") {
		t.Fatalf("/metrics catalog_error = %+v, want the check error", m.CatalogError)
	}
	var st control.StatusReply
	getJSON(t, o, "/status", &st)
	if st.CatalogError == nil {
		t.Fatal("/status does not carry catalog_error")
	}

	commitFile(t, cb, "vesta/aliases.json", `{}`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		m = control.MetricsReply{}
		getJSON(t, o, "/metrics", &m)
		if m.CatalogError == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a good commit did not clear catalog_error within 5s: %+v", m.CatalogError)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The swap clears catalog_error before it writes the file, so the file can be a moment behind the metrics.
	for {
		_, err := os.Stat(good.file)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the healed Catalog was not recorded as the last good one: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve: %v", err)
	}
}
