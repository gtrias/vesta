package migrate

import (
	"database/sql"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/sockettest"
	"github.com/vestahq/vesta/internal/telemetry"
)

// host lays out a Host's llamos directories under root and returns the Dirs of its vesta ones.
func host(t *testing.T, root string) Dirs {
	t.Helper()
	old := func(base string) string { return filepath.Join(root, base, OldName) }
	cfg, data, state := old("config"), old("share"), old("state")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(cfg, "host.json"), `{"store": "`+data+`/store", "registry": "`+data+`/registry"}`)
	write(filepath.Join(cfg, "clients.json"), `{"omp": {}}`)
	write(filepath.Join(cfg, "keys", "omp.key"), "key\n")
	write(filepath.Join(data, "store", "org", "m@abc", ".llamos-weights.json"), `{"files": []}`)
	write(filepath.Join(data, "local-ai-registry", "registry", "models.json"), `{}`)
	if err := os.Symlink(filepath.Join(data, "local-ai-registry", "registry"), filepath.Join(data, "registry")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nix/store/abc-strata", filepath.Join(data, "store", "strata")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(data, "auditions", "answers", "s1__llamos_inkling.json"), `{"model":"llamos/inkling","text":"hi"}`)
	write(filepath.Join(data, "auditions", "answers", "s1__anthropic_claude.json"), `{"model":"anthropic/claude","text":"hi"}`)
	write(filepath.Join(state, "run", "strata.nix", ".llamos-install.json"), `{}`)
	write(filepath.Join(state, "catalog-good.json"), `{"registry": "`+data+`/registry"}`)
	st, err := telemetry.Open(filepath.Join(state, "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	exec(t, filepath.Join(state, "telemetry.db"), `INSERT INTO verdicts (at, sample, model, pick, verdict, note) VALUES
		(1, 's1', 'llamos/inkling', 'A', 'candidate', ''), (2, 's1', 'llamos-cube/qwen', 'B', 'reference', ''),
		(3, 's1', 'anthropic/claude', 'A', 'tie', ''), (4, 's1', 'llamosish/x', 'A', 'tie', '')`)
	return Dirs{Config: filepath.Join(root, "config", NewName), Data: filepath.Join(root, "share", NewName), State: filepath.Join(root, "state", NewName)}
}

func exec(t *testing.T, db, query string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Exec(query); err != nil {
		t.Fatal(err)
	}
}

func models(t *testing.T, db string) []string {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.Query(`SELECT model FROM verdicts ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// tree is every file's content and every symlink's target under root, the telemetry database left out.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		switch {
		case strings.HasPrefix(e.Name(), "telemetry.db"):
		case e.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[rel] = "-> " + target
		case !e.IsDir():
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[rel] = string(b)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMigrateMovesTheHostAndReverseRestoresIt(t *testing.T) {
	root := t.TempDir()
	d := host(t, root)
	before := tree(t, root)

	steps, err := Plan(d)
	if err != nil {
		t.Fatal(err)
	}
	if after := tree(t, root); !maps.Equal(before, after) {
		t.Fatal("Plan changed the tree")
	}
	if err := Apply(d, steps); err != nil {
		t.Fatal(err)
	}
	got := tree(t, root)
	data := d.Data
	for path, want := range map[string]string{
		"config/llamos":                                           "-> " + d.Config,
		"share/llamos":                                            "-> " + d.Data,
		"state/llamos":                                            "-> " + d.State,
		"config/vesta/host.json":                                  `{"store": "` + data + `/store", "registry": "` + data + `/registry"}`,
		"config/vesta/clients.json":                               `{"omp": {}}`,
		"config/vesta/keys/omp.key":                               "key\n",
		"share/vesta/registry":                                    "-> " + filepath.Join(data, "local-ai-registry", "registry"),
		"share/vesta/store/strata":                                "-> /nix/store/abc-strata",
		"share/vesta/store/org/m@abc/.vesta-weights.json":         `{"files": []}`,
		"state/vesta/run/strata.nix/.vesta-install.json":          `{}`,
		"state/vesta/catalog-good.json":                           `{"registry": "` + data + `/registry"}`,
		"share/vesta/auditions/answers/s1__vesta_inkling.json":    `{"model":"vesta/inkling","text":"hi"}`,
		"share/vesta/auditions/answers/s1__anthropic_claude.json": `{"model":"anthropic/claude","text":"hi"}`,
	} {
		if got[path] != want {
			t.Errorf("%s = %q, want %q", path, got[path], want)
		}
	}
	for path := range got {
		if strings.Contains(filepath.Base(path), ".llamos-") || strings.Contains(path, "__llamos") {
			t.Errorf("%s keeps the old name", path)
		}
	}
	db := filepath.Join(d.State, "telemetry.db")
	if want := []string{"vesta/inkling", "vesta-cube/qwen", "anthropic/claude", "llamosish/x"}; !slices.Equal(models(t, db), want) {
		t.Errorf("verdicts = %v, want %v", models(t, db), want)
	}
	if _, err := Plan(d); err == nil || !strings.Contains(err.Error(), "already moved") {
		t.Errorf("a second Plan = %v, want the Host already moved", err)
	}

	if err := Reverse(d); err != nil {
		t.Fatal(err)
	}
	if after := tree(t, root); !maps.Equal(before, after) {
		for k := range maps.Keys(before) {
			if before[k] != after[k] {
				t.Errorf("%s = %q after Reverse, want %q", k, after[k], before[k])
			}
		}
		for k := range maps.Keys(after) {
			if _, ok := before[k]; !ok {
				t.Errorf("%s left after Reverse", k)
			}
		}
	}
	old := filepath.Join(root, "state", OldName, "telemetry.db")
	if want := []string{"llamos/inkling", "llamos-cube/qwen", "anthropic/claude", "llamosish/x"}; !slices.Equal(models(t, old), want) {
		t.Errorf("verdicts after Reverse = %v, want %v", models(t, old), want)
	}
}

func TestMigrateDryRunChangesNothingAndNamesEachStep(t *testing.T) {
	root := t.TempDir()
	d := host(t, root)
	steps, err := Plan(d)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, s := range steps {
		kinds = append(kinds, s.Kind)
	}
	for _, k := range []string{"move", "link", "rename", "relink", "rewrite", "answer", "verdicts"} {
		if !slices.Contains(kinds, k) {
			t.Errorf("no %s step in %v", k, kinds)
		}
	}
	if _, err := os.Lstat(d.State); err == nil {
		t.Error("Plan created the new state directory")
	}
}

func TestMigrateRefusesWhileADaemonAnswers(t *testing.T) {
	root := sockettest.Dir(t)
	d := host(t, root)
	sock := filepath.Join(root, "state", OldName, "control.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, err := Plan(d); err == nil || !strings.Contains(err.Error(), "stop llos.service") {
		t.Fatalf("Plan = %v, want a refusal naming the service", err)
	}
}

func TestMigrateRefusesWhenTheNewDirectoryExists(t *testing.T) {
	root := t.TempDir()
	d := host(t, root)
	if err := os.MkdirAll(d.Config, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Plan(d); err == nil || !strings.Contains(err.Error(), "both exist") {
		t.Fatalf("Plan = %v, want a refusal", err)
	}
}

func TestMigrateWalksAStoreOutsideTheDataDirectory(t *testing.T) {
	root := t.TempDir()
	d := host(t, root)
	store := filepath.Join(root, "disk", "store")
	marker := filepath.Join(store, "org", "big@def", ".llamos-weights.json")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	d.Store = store
	steps, err := Plan(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(d, steps); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(marker), ".vesta-weights.json")); err != nil {
		t.Fatalf("the outside store's marker was not renamed: %v", err)
	}
}

// An engine's cache written by root inside a container cannot be read: the walk skips it and the move takes it along.
func TestMigrateSkipsADirectoryItMayNotRead(t *testing.T) {
	root := t.TempDir()
	d := host(t, root)
	locked := filepath.Join(root, "state", OldName, "cache", "vllm", ".nv")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(d.State, "cache", "vllm", ".nv"), 0o700) })
	steps, err := Plan(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(d, steps); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(d.State, "cache", "vllm", ".nv")); err != nil {
		t.Fatalf("the unreadable directory did not move: %v", err)
	}
}
