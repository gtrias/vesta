package clients

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// writeConfig backs up per base name: pruning one file's backups never removes another's.
func TestWriteConfigBacksUpPerBaseName(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "models.json"), filepath.Join(dir, "opencode.json")
	for _, p := range []string{a, b} {
		if err := os.WriteFile(p, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := writeConfig(b, []byte("{}"), true, []byte(`{"b":0}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range keepBackups + 2 {
		old, _ := os.ReadFile(a)
		if _, err := writeConfig(a, old, true, []byte(`{"n":`+string(rune('0'+i))+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	count := func(base string) int {
		re := regexp.MustCompile(`^` + regexp.QuoteMeta(base) + `\.\d{8}-\d{6}\.\d{9}(-\d+)?\.bak$`)
		ents, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range ents {
			if re.MatchString(e.Name()) {
				n++
			}
		}
		return n
	}
	if n := count("models.json"); n != keepBackups {
		t.Fatalf("models.json backups = %d, want %d", n, keepBackups)
	}
	if n := count("opencode.json"); n != 1 {
		t.Fatalf("opencode.json backups = %d, want 1 (another file's pruning removed it)", n)
	}
	if fi, _ := os.Stat(a); fi.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v, want the file's own 0644 kept", fi.Mode().Perm())
	}
}

func TestWriteConfigCreatesPrivateFileAndDir(t *testing.T) {
	p := filepath.Join(t.TempDir(), "new", "models.json")
	data, exists, perm, err := readConfig(p)
	if err != nil || exists || data != nil || perm != 0o600 {
		t.Fatalf("readConfig absent = %q, %v, %v, %v", data, exists, perm, err)
	}
	changed, err := writeConfig(p, nil, false, []byte("{}\n"), perm)
	if err != nil || !changed {
		t.Fatalf("writeConfig = %v, %v", changed, err)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, %v; want 0600", fi.Mode().Perm(), err)
	}
	di, err := os.Stat(filepath.Dir(p))
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, %v; want 0700", di.Mode().Perm(), err)
	}
	if changed, err := writeConfig(p, []byte("{}\n"), true, []byte("{}\n"), 0o600); err != nil || changed {
		t.Fatalf("unchanged write = %v, %v; want no write", changed, err)
	}
}

func TestConfigTargetFollowsSymlink(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir()) // configTarget resolves them: /var is /private/var on macOS
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(dir, "real.json")
	if err := os.WriteFile(real, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "opencode.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got, err := configTarget(link); err != nil || got != real {
		t.Fatalf("configTarget = %q, %v; want %q", got, err, real)
	}
	dangling := filepath.Join(dir, "models.json")
	if err := os.Symlink(filepath.Join(dir, "gone"), dangling); err != nil {
		t.Fatal(err)
	}
	if _, err := configTarget(dangling); err == nil {
		t.Fatal("dangling link accepted")
	}
}

// <base>.orig keeps the file as it was before Vesta first replaced it, however many later syncs prune the .bak files.
func TestWriteConfigKeepsTheOriginalForever(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "models.json")
	if err := os.WriteFile(p, []byte(`{"mine":true}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	old := []byte(`{"mine":true}`)
	for i := range keepBackups + 3 {
		out := []byte(`{"n":` + string(rune('0'+i)) + `}`)
		if _, err := writeConfig(p, old, true, out, 0o640); err != nil {
			t.Fatal(err)
		}
		old = out
	}
	orig, err := os.ReadFile(p + ".orig")
	if err != nil || string(orig) != `{"mine":true}` {
		t.Fatalf(".orig = %q, %v; want the first file", orig, err)
	}
	if fi, _ := os.Stat(p + ".orig"); fi.Mode().Perm() != 0o640 {
		t.Fatalf(".orig mode = %v, want the file's 0640", fi.Mode().Perm())
	}
	baks, _ := filepath.Glob(p + ".*.bak")
	if len(baks) != keepBackups {
		t.Fatalf("backups = %d, want %d: .orig must not count as one nor be pruned", len(baks), keepBackups)
	}
}
