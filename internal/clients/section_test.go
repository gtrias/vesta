package clients

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
	"github.com/vestahq/vesta/internal/fleet"
)

// testCatalog is one proven-shaped recipe: alias "inkling" -> basalt launch, 262144 context, reasoning model.
func testCatalog() *cookbook.Catalog {
	rec := cookbook.Recipe{
		ID:     "rtx-5090-32gb/inkling-2-mini.basalt.256k",
		Model:  "inkling-2-mini",
		Engine: "basalt-launch@abc123",
		Card:   "rtx-5090-32gb",
	}
	return &cookbook.Catalog{
		Cards:    map[string]cookbook.Card{"rtx-5090-32gb": {ID: "rtx-5090-32gb"}},
		Launches: map[string]cookbook.Launch{"basalt-launch": {ID: "basalt-launch", Engine: "basalt", Ctx: 262144}},
		Recipes:  []cookbook.Recipe{rec},
		Aliases:  map[string]string{"inkling": rec.ID},
		Dialects: map[string]string{"basalt-launch": "basalt"},
		Models:   map[string]map[string]any{"inkling-2-mini": {"reasoning": true}},
	}
}

func TestBuildSectionForOneHost(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{
		Name:   "alpaca",
		Cards:  []string{"rtx-5090-32gb"},
		Listen: []string{"127.0.0.1:7700", "100.64.0.1:7700"},
	}
	s, err := BuildSection(h, testCatalog(), nil, Client{Name: "omp"}, keys)
	if err != nil {
		t.Fatal(err)
	}
	if s.Host != "alpaca" || s.BaseURL != "http://127.0.0.1:7700/v1" || s.KeyPath != keys.KeyPath("omp") {
		t.Fatalf("section = %+v", s)
	}
	if len(s.Models) != 1 {
		t.Fatalf("models = %+v", s.Models)
	}
	m := s.Models[0]
	if m.ID != "inkling" || m.Name != "inkling-2-mini · basalt · 256k · alpaca" || !m.Reasoning || m.Vision {
		t.Fatalf("model = %+v", m)
	}
	if !slices.Contains(m.Efforts, "medium") || slices.Contains(m.Efforts, "none") || m.DefaultEffort != "medium" {
		t.Fatalf("efforts = %v default %q", m.Efforts, m.DefaultEffort)
	}
	if m.ContextWindow != 262144 || m.MaxTokens != 32768 {
		t.Fatalf("context %d max %d", m.ContextWindow, m.MaxTokens)
	}
}

func TestBuildSectionCarriesClaudeCodeRoles(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	cat := testCatalog()
	cat.Roles = map[string]map[string]string{"omp": {"plan": "plan"}, "claude-code": {"sonnet": "default"}}
	s, err := BuildSection(h, cat, nil, Client{Name: "claude-code"}, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ClaudeCodeRoles) != 1 || s.ClaudeCodeRoles["sonnet"] != "default" {
		t.Fatalf("ClaudeCodeRoles = %v", s.ClaudeCodeRoles)
	}
}

func TestBuildSectionRejectsKeyPathWithSpace(t *testing.T) {
	keys, err := OpenKeys(filepath.Join(t.TempDir(), "my dir"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	if _, err := BuildSection(h, testCatalog(), nil, Client{Name: "omp"}, keys); err == nil {
		t.Fatal("key path with a space accepted; omp's !cat command would break")
	}
}

func TestListenAddrPrefersLoopback(t *testing.T) {
	cases := []struct {
		name   string
		listen []string
		want   string
	}{
		{"loopback only", []string{"127.0.0.1:7700"}, "127.0.0.1:7700"},
		{"localhost only", []string{"localhost:7700"}, "localhost:7700"},
		{"loopback after LAN", []string{"100.64.0.1:7700", "127.0.0.1:7700"}, "127.0.0.1:7700"},
		{"wildcard v4 only", []string{"0.0.0.0:7700"}, "127.0.0.1:7700"},
		{"wildcard v6 only", []string{"[::]:7700"}, "127.0.0.1:7700"},
		{"empty host only", []string{":7700"}, "127.0.0.1:7700"},
		{"wildcard beside LAN", []string{"100.64.0.1:7700", "[::]:7700"}, "127.0.0.1:7700"},
		{"LAN only", []string{"100.64.0.1:7700"}, "100.64.0.1:7700"},
	}
	for _, c := range cases {
		if got := listenAddr(c.listen); got != c.want {
			t.Errorf("%s: listenAddr(%v) = %s, want %s", c.name, c.listen, got, c.want)
		}
	}
}

func TestReachFindingSendsKeyAndReportsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vesta_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	good := filepath.Join(t.TempDir(), "good.key")
	if err := os.WriteFile(good, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f := reachFinding("omp", Section{BaseURL: srv.URL + "/v1", KeyPath: good}); f.Level != "ok" {
		t.Fatalf("good key: %+v", f)
	}

	bad := filepath.Join(t.TempDir(), "bad.key")
	if err := os.WriteFile(bad, []byte("vesta_wrong\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if f := reachFinding("omp", Section{BaseURL: srv.URL + "/v1", KeyPath: bad}); f.Level != "error" || !strings.Contains(f.Message, "401") {
		t.Fatalf("wrong key: %+v", f)
	}

	missing := filepath.Join(t.TempDir(), "missing.key")
	if f := reachFinding("omp", Section{BaseURL: srv.URL + "/v1", KeyPath: missing}); f.Level != "error" {
		t.Fatalf("missing key: %+v", f)
	}
}

func TestProbeNeverUsesEnvironmentProxy(t *testing.T) {
	tr, ok := probeClient.Transport.(*http.Transport)
	if !ok || tr.Proxy != nil {
		t.Fatal("probe client may send the bearer key through HTTP_PROXY")
	}
}

func TestBuildSectionSkipsAliasesNoHostOfTheFleetCanRun(t *testing.T) {
	cat := testCatalog()
	cat.Cards["other-card"] = cookbook.Card{ID: "other-card"}
	other := cookbook.Recipe{ID: "other-card/inkling-2-mini.basalt.256k", Model: "inkling-2-mini", Engine: "basalt-launch@abc123", Card: "other-card"}
	cat.Recipes = append(cat.Recipes, other)
	cat.Aliases["elsewhere"] = other.ID
	cat.Aliases["dangling"] = "rtx-5090-32gb/no-such-recipe"
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	s, err := BuildSection(h, cat, nil, Client{Name: "omp"}, keys)
	if err != nil {
		t.Fatalf("section failed on an alias this host cannot run: %v", err)
	}
	if len(s.Models) != 1 || s.Models[0].ID != "inkling" {
		t.Fatalf("models = %+v; want only inkling", s.Models)
	}
}

func TestBuildSectionLeavesOutModelsThatDoNotChat(t *testing.T) {
	cat := testCatalog()
	cls := cookbook.Recipe{ID: "rtx-5090-32gb/oculus.classify", Model: "oculus", Engine: "oculus-launch@abc123", Card: "rtx-5090-32gb"}
	cat.Recipes = append(cat.Recipes, cls)
	cat.Launches["oculus-launch"] = cookbook.Launch{ID: "oculus-launch", Engine: "oculus", Ctx: 512}
	cat.Dialects["oculus-launch"] = "none"
	cat.Aliases["oculus"] = cls.ID
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	s, err := BuildSection(h, cat, nil, Client{Name: "omp"}, keys)
	if err != nil {
		t.Fatalf("section failed on a classifier alias: %v", err)
	}
	if len(s.Models) != 1 || s.Models[0].ID != "inkling" {
		t.Fatalf("models = %+v; want only inkling", s.Models)
	}
	// GET /v1/models lists the classifier, so a Harness that names it is not told it is unserved.
	if !s.Served["oculus"] || !s.Served["inkling"] || s.Served["anthropic/claude-sonnet-5-5"] || len(s.Served) != 2 {
		t.Fatalf("served = %v; want inkling and oculus", s.Served)
	}
}

func TestBuildSectionRejectsKeyPathGlobsAndComments(t *testing.T) {
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	for _, c := range []string{"*", "?", "[", "]", "{", "}", "~", "#", "!"} {
		keys, err := OpenKeys(filepath.Join(t.TempDir(), "k"+c))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := keys.Add("omp", "omp"); err != nil {
			t.Fatal(err)
		}
		if _, err := BuildSection(h, testCatalog(), nil, Client{Name: "omp"}, keys); err == nil {
			t.Errorf("key path with %q accepted; omp's !cat command would misread it", c)
		}
	}
}

func TestBuildSectionListsTheFleetAndNamesEachHost(t *testing.T) {
	cat := testCatalog()
	cat.Cards["rtx-3090-24gb"] = cookbook.Card{ID: "rtx-3090-24gb"}
	qwen := cookbook.Recipe{ID: "rtx-3090-24gb/qwen3.8-27b.vllm.150k", Model: "qwen3.8-27b", Engine: "basalt-launch@abc123", Card: "rtx-3090-24gb"}
	cat.Recipes = append(cat.Recipes, qwen)
	cat.Aliases["qwen"] = qwen.ID
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	// vicuna also has a 5090 here: inkling must still be listed as this Host's (fleet.Route's order).
	peers := []fleet.Peer{{Name: "vicuna", URL: "http://100.64.0.2:7700", Cards: []string{"rtx-3090-24gb", "rtx-5090-32gb"}}}
	s, err := BuildSection(h, cat, peers, Client{Name: "omp"}, keys)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range s.Models {
		names = append(names, m.ID+"="+m.Name)
	}
	want := []string{"inkling=inkling-2-mini · basalt · 256k · alpaca", "qwen=qwen3.8-27b · basalt · 256k · vicuna"}
	if !slices.Equal(names, want) {
		t.Fatalf("models = %q, want %q", names, want)
	}
}

func TestBuildSectionNamesTheDefaultAliasItServes(t *testing.T) {
	cat := testCatalog()
	cls := cookbook.Recipe{ID: "rtx-5090-32gb/oculus.classify", Model: "oculus", Engine: "oculus-launch@abc123", Card: "rtx-5090-32gb"}
	cat.Recipes = append(cat.Recipes, cls)
	cat.Launches["oculus-launch"] = cookbook.Launch{ID: "oculus-launch", Engine: "oculus", Ctx: 512}
	cat.Dialects["oculus-launch"] = "none"
	cat.Aliases["oculus"] = cls.ID
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	for def, want := range map[string]string{"inkling": "inkling", "oculus": "", "": ""} {
		cat.Default = def
		s, err := BuildSection(h, cat, nil, Client{Name: "omp"}, keys)
		if err != nil {
			t.Fatal(err)
		}
		if s.Default != want || s.Primary().ID != "inkling" {
			t.Errorf("default alias %q: Default %q, Primary %q; want %q and inkling", def, s.Default, s.Primary().ID, want)
		}
	}
}

func TestPrimaryIsTheDefaultElseTheFirstModel(t *testing.T) {
	s := testSection("http://127.0.0.1:7700/v1", "/k")
	s.Default = "coder-3d"
	if got := s.Primary().ID; got != "coder-3d" {
		t.Fatalf("Primary = %s, want the default coder-3d", got)
	}
	s.Default = ""
	if got := s.Primary().ID; got != "inkling" {
		t.Fatalf("Primary = %s, want the first model inkling", got)
	}
}

func TestBuildSectionDescribesAPoolByItsMembersOnTheFleet(t *testing.T) {
	cat := testCatalog()
	cav := cookbook.Recipe{ID: "rtx-5090-32gb/caveling.vision", Model: "caveling", Engine: "vision-launch@abc123", Card: "rtx-5090-32gb"}
	qwen := cookbook.Recipe{ID: "rtx-3090-24gb/qwen.vllm", Model: "qwen", Engine: "basalt-launch@abc123", Card: "rtx-3090-24gb"}
	cat.Recipes = append(cat.Recipes, cav, qwen)
	cat.Launches["vision-launch"] = cookbook.Launch{ID: "vision-launch", Engine: "basalt", Ctx: 131072, Vision: true}
	cat.Dialects["vision-launch"] = "basalt"
	cat.Aliases["caveling"], cat.Aliases["qwen"] = cav.ID, qwen.ID
	cat.Pools = cookbooktest.Pools(map[string][]string{"auto": {"qwen", "inkling", "caveling"}, "away": {"qwen"}, "gone": {"nowhere"}})
	cat.Aliases["nowhere"] = "rtx-4060/none"
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	peers := []fleet.Peer{{Name: "vicuna", URL: "http://c:7700", Cards: []string{"rtx-3090-24gb"}}}
	s, err := BuildSection(h, cat, peers, Client{Name: "omp"}, keys)
	if err != nil {
		t.Fatal(err)
	}
	var pools []ModelEntry
	for _, m := range s.Models {
		if m.Pool {
			pools = append(pools, m)
		}
	}
	// qwen runs on vicuna, so "away" is offered here too; "gone" has no member on any Host.
	if len(pools) != 2 || pools[0].ID != "auto" || pools[1].ID != "away" {
		t.Fatalf("pools = %+v, want auto and away", pools)
	}
	p := pools[0]
	if p.Name != "auto · pool: qwen, inkling, caveling" || !p.Vision || !p.Reasoning || p.ContextWindow != 262144 ||
		p.MaxTokens != 32768 {
		t.Fatalf("pool = %+v", p)
	}
	if want := []string{"low", "medium", "high", "xhigh"}; !slices.Equal(p.Efforts, want) || p.DefaultEffort != "medium" {
		t.Fatalf("efforts %v default %q, want %v and medium", p.Efforts, p.DefaultEffort, want)
	}
	s.Models = append([]ModelEntry{p}, s.Models...)
	if got := s.Primary().ID; got == "auto" {
		t.Fatal("Primary is the Pool; a Pool is never the model a client asks for by default")
	}
}
