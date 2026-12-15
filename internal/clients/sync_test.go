package clients

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
)

func TestSyncAllThenCheckAllIsClean(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("claude", "claude-code"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("opencode", "opencode"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("pi", "pi"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("codex", "codex"); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("scripts", "other"); err != nil {
		t.Fatal(err)
	}
	h := config.Host{
		Name:   "alpaca",
		Cards:  []string{"rtx-5090-32gb"},
		Listen: []string{srv.Listener.Addr().String()}, // loopback: the test server
	}
	homes := Homes{Omp: t.TempDir(), OpenCode: t.TempDir(), Pi: t.TempDir(), Codex: t.TempDir()}
	configDir := t.TempDir()

	findings := SyncAll(h, testCatalog(), nil, keys, homes, configDir)
	if hasFinding(findings, "error", "") {
		t.Fatalf("SyncAll errors: %+v", findings)
	}
	if _, err := os.Stat(filepath.Join(homes.Omp, "models.yml")); err != nil {
		t.Fatalf("models.yml not written: %v", err)
	}
	for _, p := range []string{
		filepath.Join(homes.OpenCode, "opencode.json"),
		filepath.Join(homes.Pi, "models.json"),
		filepath.Join(homes.Codex, "vesta.config.toml"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s not written: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(configDir, "claude-code.settings.json")); err != nil {
		t.Fatalf("settings not written: %v", err)
	}

	findings = SyncAll(h, testCatalog(), nil, keys, homes, configDir)
	for _, f := range findings {
		if f.Level == "ok" && f.Message != "up to date" {
			t.Fatalf("second SyncAll should report up to date: %+v", f)
		}
	}

	findings = CheckAll(h, testCatalog(), nil, keys, homes, configDir)
	for _, f := range findings {
		if f.Level == "error" {
			t.Fatalf("CheckAll error: %+v", f)
		}
	}
	if !hasFinding(findings, "ok", "endpoint answers at") {
		t.Fatalf("CheckAll did not probe the endpoint: %+v", findings)
	}
}

func TestCheckAllNamesTheClientAndFlagsADefaultAliasNoHostServes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"omp", "pi"} {
		if _, err := keys.Add(name, name); err != nil {
			t.Fatal(err)
		}
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{srv.Listener.Addr().String()}}
	homes := Homes{Omp: t.TempDir(), Pi: t.TempDir()}
	cat := testCatalog()

	cat.Default = "inkling"
	var def []Finding
	for _, f := range CheckAll(h, cat, nil, keys, homes, t.TempDir()) {
		if f.Client == "" && f.Host != "" {
			def = append(def, f)
		} else if f.Client != "omp" && f.Client != "pi" {
			t.Fatalf("finding without a Client: %+v", f)
		}
	}
	if len(def) != 1 || def[0].Level != "ok" || def[0].Host != "alpaca" {
		t.Fatalf("served default: %+v", def)
	}

	cat.Default = "removed"
	fs := CheckAll(h, cat, nil, keys, homes, t.TempDir())
	if !hasFinding(fs, "warn", "default alias removed (vesta/default.json) is not served") {
		t.Fatalf("unserved default not flagged: %+v", fs)
	}
}

func TestSyncAllWithNoClientsSaysSo(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	findings := CheckAll(h, testCatalog(), nil, keys, Homes{Omp: t.TempDir()}, t.TempDir())
	if len(findings) != 1 || findings[0].Level != "warn" || !strings.Contains(findings[0].Message, "vesta clients add") {
		t.Fatalf("findings = %+v", findings)
	}
}

func TestOmpHomeHonoursAgentDirEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	got, err := OmpHome()
	if err != nil {
		t.Fatal(err)
	}
	if got != dir {
		t.Fatalf("OmpHome() = %q, want %q", got, dir)
	}
}

func TestSyncerWritesWithTheCurrentCatalog(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	live := cookbook.NewLive(testCatalog())
	s := &Syncer{
		Host:      config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}},
		Catalog:   live,
		Peers:     func() []fleet.Peer { return nil },
		Keys:      keys,
		Homes:     Homes{Omp: home},
		ConfigDir: t.TempDir(),
	}
	s.Sync()
	next := testCatalog()
	coder := cookbook.Recipe{ID: "rtx-5090-32gb/coder.basalt.256k", Model: "coder", Engine: "basalt-launch@abc123", Card: "rtx-5090-32gb"}
	next.Recipes = append(next.Recipes, coder)
	next.Aliases["coder-3d"] = coder.ID
	live.Swap(next)
	s.Sync()
	raw, err := os.ReadFile(filepath.Join(home, "models.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "id: coder-3d") {
		t.Fatalf("models.yml lacks the alias the swapped-in Catalog added:\n%s", raw)
	}
}

func TestResolveHomes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HERMES_HOME", "")
	got, err := ResolveHomes()
	if err != nil {
		t.Fatal(err)
	}
	want := Homes{
		Omp:      filepath.Join(home, ".omp", "agent"),
		OpenCode: filepath.Join(home, ".config", "opencode"),
		Pi:       filepath.Join(home, ".pi", "agent"),
		Codex:    filepath.Join(home, ".codex"),
		Hermes:   filepath.Join(home, ".hermes"),
	}
	if got != want {
		t.Fatalf("ResolveHomes() = %+v, want %+v", got, want)
	}

	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	got, err = ResolveHomes()
	if err != nil {
		t.Fatal(err)
	}
	if got.OpenCode != filepath.Join(xdg, "opencode") {
		t.Fatalf("OpenCode = %q, want it under XDG_CONFIG_HOME", got.OpenCode)
	}

	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	got, err = ResolveHomes()
	if err != nil {
		t.Fatal(err)
	}
	if got.Codex != codexHome {
		t.Fatalf("Codex = %q, want CODEX_HOME", got.Codex)
	}
}

// Removing a Client leaves its Harness files as they were: Naming lists those that still name the key (before it is
// deleted), and CheckAll warns about each Harness that has files but no Client.
func TestRemovedClientsFilesAreNamedAndChecked(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"omp", "claude-code", "codex"} {
		if _, err := keys.Add(name, name); err != nil {
			t.Fatal(err)
		}
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	homes := Homes{Omp: t.TempDir(), Codex: t.TempDir()}
	configDir := t.TempDir()
	if f := SyncAll(h, testCatalog(), nil, keys, homes, configDir); hasFinding(f, "error", "") {
		t.Fatalf("SyncAll: %+v", f)
	}
	s := &Syncer{Host: h, Catalog: cookbook.NewLive(testCatalog()), Peers: func() []fleet.Peer { return nil },
		Keys: keys, Homes: homes, ConfigDir: configDir}

	got := s.Naming("omp")
	want := []string{filepath.Join(homes.Omp, "models.yml"), filepath.Join(homes.Omp, "extensions", "vesta.ts")}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("Naming(omp) = %v, want %v", got, want)
	}
	// Claude Code's settings hold the token, not the key path.
	if got := s.Naming("claude-code"); len(got) != 1 || got[0] != filepath.Join(configDir, "claude-code.settings.json") {
		t.Fatalf("Naming(claude-code) = %v", got)
	}
	if got := s.Naming("codex"); len(got) < 2 {
		t.Fatalf("Naming(codex) = %v, want every vesta profile", got)
	}
	if got := s.Naming("nobody"); got != nil {
		t.Fatalf("Naming(nobody) = %v", got)
	}

	for _, name := range []string{"omp", "claude-code"} {
		if err := keys.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
	var warns []string
	for _, f := range CheckAll(h, testCatalog(), nil, keys, homes, configDir) {
		if f.Level == "warn" && f.Client == "" && f.Host == "" && strings.Contains(f.Message, "removed Client") {
			warns = append(warns, f.Harness)
		}
	}
	if strings.Join(warns, ",") != "omp,claude-code" {
		t.Fatalf("orphan warnings for %v, want omp and claude-code (codex still has its Client)", warns)
	}

	// Adding the Client back and syncing leaves nothing to warn about.
	if _, err := keys.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	for _, f := range CheckAll(h, testCatalog(), nil, keys, Homes{Omp: homes.Omp, Codex: homes.Codex}, t.TempDir()) {
		if f.Harness == "omp" && strings.Contains(f.Message, "removed Client") {
			t.Fatalf("omp warned with a Client present: %+v", f)
		}
	}
}

// One Harness whose home cannot be written (Codex's, here a file where the directory should be) is an error Finding
// naming that Client, and the other Clients' configs are still written.
func TestSyncAllOneBrokenHarnessDoesNotStopTheOthers(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]string{{"omp", "omp"}, {"codex", "codex"}, {"opencode", "opencode"}} {
		if _, err := keys.Add(c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	h := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	codexHome := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(codexHome, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	homes := Homes{Omp: t.TempDir(), OpenCode: t.TempDir(), Codex: codexHome}

	findings := SyncAll(h, testCatalog(), nil, keys, homes, t.TempDir())

	byClient := map[string]Finding{}
	for _, f := range findings {
		if _, dup := byClient[f.Client]; dup {
			t.Fatalf("two findings for %q: %+v", f.Client, findings)
		}
		byClient[f.Client] = f
	}
	if f := byClient["codex"]; f.Level != "error" || f.Harness != "codex" || f.Message == "" {
		t.Fatalf("codex finding = %+v, want an error naming the Harness", f)
	}
	for _, name := range []string{"omp", "opencode"} {
		if f := byClient[name]; f.Level != "ok" || f.Message != "updated" {
			t.Errorf("%s finding = %+v, want ok updated", name, f)
		}
	}
	for _, p := range []string{filepath.Join(homes.Omp, "models.yml"), filepath.Join(homes.OpenCode, "opencode.json")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s not written after another Harness failed: %v", p, err)
		}
	}
}

// With no alias at all every Harness is told what to do about it, and the ones that can be configured without a model
// still get their provider, so a tool that is already set up keeps it.
func TestSyncAllWithoutAnAliasSaysWhatToDoAndStillWritesTheSection(t *testing.T) {
	keys, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"omp", "claude-code", "opencode", "pi", "codex", "hermes"} {
		if _, err := keys.Add(h, h); err != nil {
			t.Fatal(err)
		}
	}
	cat := testCatalog()
	cat.Aliases = map[string]string{}
	host := config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"}, Listen: []string{"127.0.0.1:7700"}}
	homes := Homes{Omp: t.TempDir(), OpenCode: t.TempDir(), Pi: t.TempDir(), Codex: t.TempDir(), Hermes: t.TempDir()}

	const hint = "no alias yet: vesta try, or vesta alias add NAME RECIPE"
	findings := SyncAll(host, cat, nil, keys, homes, t.TempDir())
	warned := 0
	for _, f := range findings {
		if strings.Contains(f.Message, "no alias runs") {
			t.Errorf("the old message is back: %+v", f)
		}
		if f.Message == hint && f.Level == LevelWarn {
			warned++
		}
		if f.Harness == "claude-code" && f.Level == LevelError && f.Message != hint {
			t.Errorf("claude-code error = %q, want %q", f.Message, hint)
		}
	}
	if warned != 6 {
		t.Fatalf("findings = %+v; want the hint as a warning once per Client", findings)
	}
	for _, f := range findings {
		if f.Level == LevelError && f.Harness != "claude-code" {
			t.Errorf("%s failed without an alias: %+v", f.Harness, f)
		}
	}
	for _, file := range []string{filepath.Join(homes.Omp, "models.yml"), filepath.Join(homes.Pi, "models.json"),
		filepath.Join(homes.Hermes, "config.yaml")} {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the section was not written: %v", err)
		}
	}
}
