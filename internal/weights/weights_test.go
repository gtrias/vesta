package weights

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

const rev = "ed40e7da625f594fc9c4990f5f66be24873c22d7"

// putIn creates dir/name with some content.
func putIn(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("w"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDirPrefersAdopted(t *testing.T) {
	adopted := t.TempDir()
	putIn(t, adopted, "m.basalt")
	h := config.Host{Store: t.TempDir(), Adopted: map[string]string{"org/m@" + rev: adopted}}
	w := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"m.basalt"}}
	got, err := Dir(h, w)
	if err != nil {
		t.Fatal(err)
	}
	if got != adopted {
		t.Fatalf("Dir = %q, want %q", got, adopted)
	}
}

func TestDirFailsOnMissingAdoptedFile(t *testing.T) {
	adopted := t.TempDir()
	putIn(t, adopted, "present.gguf")
	h := config.Host{Store: t.TempDir(), Adopted: map[string]string{"org/m@" + rev: adopted}}
	w := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"absent.gguf"}}
	if _, err := Dir(h, w); err == nil {
		t.Fatal("missing file: want error")
	}
}

func TestDirRejectsBadRepo(t *testing.T) {
	for _, repo := range []string{"../../etc", "org/../x", "org", "a/b/c", "org/.", "org/..", "org/", "/org/m", "org/m/"} {
		store := t.TempDir()
		h := config.Host{Store: store}
		w := cookbook.Weights{Repo: repo, Revision: rev, Files: cookbook.OneOrMany{"m.gguf"}}
		_, err := Dir(h, w)
		if err == nil {
			t.Fatalf("repo %q: want error", repo)
		}
		if !strings.Contains(err.Error(), "repo") {
			t.Fatalf("repo %q: error %q does not name the repo field", repo, err)
		}
	}
}

func TestDirRejectsBadRevision(t *testing.T) {
	for _, revision := range []string{"", "ED40E7DA625F594FC9C4990F5F66BE24873C22D7", "ed40e7da", "../../../../etc", rev + "0"} {
		h := config.Host{Store: t.TempDir()}
		w := cookbook.Weights{Repo: "org/m", Revision: revision, Files: cookbook.OneOrMany{"m.gguf"}}
		_, err := Dir(h, w)
		if err == nil {
			t.Fatalf("revision %q: want error", revision)
		}
		if !strings.Contains(err.Error(), "revision") {
			t.Fatalf("revision %q: error %q does not name the revision field", revision, err)
		}
	}
}

func TestDirRejectsEscapingFiles(t *testing.T) {
	for _, f := range []string{"../x", "/etc/passwd", "a/../../x", ""} {
		h := config.Host{Store: t.TempDir()}
		w := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{f}}
		_, err := Dir(h, w)
		if err == nil {
			t.Fatalf("file %q: want error", f)
		}
		if !strings.Contains(err.Error(), "files") {
			t.Fatalf("file %q: error %q does not name the files field", f, err)
		}
	}
}

// atLaunch is a launch whose weights entries link at the given paths, all to the same installed directory.
func atLaunch(ats ...string) cookbook.Launch {
	l := cookbook.Launch{ID: "l"}
	for _, at := range ats {
		l.Weights = append(l.Weights, cookbook.Weights{Repo: "org/m", Revision: rev, At: at, Files: cookbook.OneOrMany{"Q2_0/*"}})
	}
	return l
}

func TestCheckAtOverlap(t *testing.T) {
	for _, tc := range []struct {
		ats     []string
		overlap bool
	}{
		{[]string{"a", "a"}, true},
		{[]string{"a", "a/b"}, true},
		{[]string{"a/b", "a"}, true},
		{[]string{"a", "./a/"}, true},
		{[]string{"a/b", "a/c/../b/x"}, true},
		{[]string{"a", "b"}, false},
		{[]string{"a/b", "a/c"}, false},
		{[]string{"a", "ab"}, false}, // a name that only starts with the other's is not nested in it
		{[]string{"w"}, false},
	} {
		err := CheckAt(atLaunch(tc.ats...))
		if tc.overlap != (err != nil) {
			t.Errorf("CheckAt(%v) = %v, want overlap=%v", tc.ats, err, tc.overlap)
		} else if err != nil && !strings.Contains(err.Error(), "overlap") {
			t.Errorf("CheckAt(%v) = %q: want it to say they overlap", tc.ats, err)
		}
	}
}

func TestLinkRefusalCreatesNothing(t *testing.T) {
	h := config.Host{Store: t.TempDir()}
	store := installed(t, h, map[string]int{"Q2_0/m.gguf": 1}, []string{"Q2_0/*"})
	snapshot := func(root string) []string {
		var got []string
		_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, _ error) error { got = append(got, p); return nil })
		return got
	}
	storeBefore := snapshot(h.Store)

	for _, ats := range [][]string{{"a", "a"}, {"a", "a/b"}, {"a/b", "a"}, {"ok", "../out"}, {"ok", "."}} {
		run := t.TempDir()
		if err := Link(h, atLaunch(ats...), run); err == nil {
			t.Errorf("Link at %v: want refusal", ats)
		}
		if got := snapshot(run); len(got) != 1 {
			t.Errorf("Link at %v refused but left %v in the run dir", ats, got[1:])
		}
	}

	// A later entry whose weights are not installed also leaves the earlier link out.
	l := atLaunch("first", "second")
	l.Weights[1].Repo = "org/other"
	run := t.TempDir()
	if err := Link(h, l, run); err == nil {
		t.Error("Link with weights that are not installed: want an error")
	}
	if got := snapshot(run); len(got) != 1 {
		t.Errorf("Link failed but left %v in the run dir", got[1:])
	}

	// Separate entries are fine, and link to the store, not into it.
	run = t.TempDir()
	if err := Link(h, atLaunch("a", "b"), run); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"a", "b"} {
		if got, _ := os.Readlink(filepath.Join(run, at)); got != store {
			t.Errorf("%s -> %q, want %q", at, got, store)
		}
	}
	if got := snapshot(h.Store); !slices.Equal(got, storeBefore) {
		t.Errorf("the store changed: %v, was %v", got, storeBefore)
	}
}

// An adopted directory with pattern files counts when each pattern matches a file, and its size is the matching files'.
func TestAdoptedDirReadsPatterns(t *testing.T) {
	adopted := t.TempDir()
	putIn(t, filepath.Join(adopted, "Q2_0"), "m-00001.gguf")
	putIn(t, filepath.Join(adopted, "Q2_0"), "m-00002.gguf")
	putIn(t, filepath.Join(adopted, "IQ3_S"), "m.gguf")
	h := config.Host{Store: t.TempDir(), Adopted: map[string]string{"org/m@" + rev: adopted}}
	w := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"Q2_0/*"}}
	if got, err := Dir(h, w); err != nil || got != adopted {
		t.Fatalf("Dir = %q, %v: want the adopted directory", got, err)
	}
	if n, err := Size(h, w); err != nil || n != 2 {
		t.Fatalf("Size = %d, %v: want the two Q2_0 files", n, err)
	}
	w.Files = cookbook.OneOrMany{"Q2_0/*", "mmproj*.gguf"}
	if _, err := Dir(h, w); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a pattern that matches nothing: Dir err = %v, want not exist", err)
	}
	w.Files = cookbook.OneOrMany{"Q2_0"} // a directory names its files
	if n, err := Size(h, w); err != nil || n != 2 {
		t.Fatalf("directory name: Size = %d, %v", n, err)
	}
}

// A symlink that an older launch left at a parent of at is removed, so the link is not made inside what it points at.
func TestLinkReplacesStaleParentSymlink(t *testing.T) {
	h := config.Host{Store: t.TempDir()}
	store := installed(t, h, map[string]int{"Q2_0/m.gguf": 1}, []string{"Q2_0/*"})
	l := cookbook.Launch{ID: "l", Weights: []cookbook.Weights{{Repo: "org/m", Revision: rev, At: "models", Files: cookbook.OneOrMany{"Q2_0/*"}}}}
	run := t.TempDir()
	if err := Link(h, l, run); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadDir(store)

	l.Weights[0].At = "models/main"
	if err := Link(h, l, run); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadDir(store); len(after) != len(before) {
		t.Fatalf("the store gained entries: %v, was %v", after, before)
	}
	if fi, err := os.Lstat(filepath.Join(run, "models")); err != nil || !fi.IsDir() {
		t.Fatalf("models is %v, %v: want a real directory", fi, err)
	}
	if got, _ := os.Readlink(filepath.Join(run, "models", "main")); got != store {
		t.Fatalf("models/main -> %q, want %q", got, store)
	}
}
