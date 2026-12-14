package weights

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// installed writes into the store dir of org/m@rev the files with the given sizes and a manifest completing keys.
func installed(t *testing.T, h config.Host, files map[string]int, keys ...[]string) string {
	t.Helper()
	w := cookbook.Weights{Repo: "org/m", Revision: rev}
	dir := StoreDir(h, w)
	m := Manifest{Repo: w.Repo, Revision: rev, Complete: keys}
	for p, n := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), make([]byte, n), 0o644); err != nil {
			t.Fatal(err)
		}
		m.Files = append(m.Files, File{Path: p, Size: int64(n), SHA256: "x"})
	}
	if err := WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPatternKeyAndCovers(t *testing.T) {
	if k := PatternKey(cookbook.OneOrMany{"b/*", "a/*", "b/*"}); !slices.Equal(k, []string{"a/*", "b/*"}) {
		t.Fatalf("PatternKey = %v: want sorted, once each", k)
	}
	if PatternKey(nil) != nil {
		t.Fatal("no files is the whole revision, nil")
	}
	m := Manifest{Complete: [][]string{{"Q2_0/*"}}}
	if !m.Covers([]string{"Q2_0/*"}) || m.Covers([]string{"IQ3_S/*"}) || m.Covers(nil) {
		t.Fatalf("Covers wrong for %v", m.Complete)
	}
	both := Manifest{Complete: [][]string{{"IQ3_S/*", "Q2_0/*"}, {"mmproj*"}}}
	if !both.Covers([]string{"Q2_0/*"}) || !both.Covers([]string{"mmproj*", "Q2_0/*"}) || both.Covers([]string{"Q2_0/*", "x/*"}) || both.Covers(nil) {
		t.Fatalf("a subset of the complete patterns is covered, another pattern is not: %v", both.Complete)
	}
	if whole := (Manifest{Complete: [][]string{nil}}); !whole.Covers([]string{"IQ3_S/*"}) || !whole.Covers(nil) {
		t.Fatal("the whole revision covers every pattern set")
	}
}

func TestMatches(t *testing.T) {
	cases := []struct {
		key  []string
		path string
		want bool
	}{
		{nil, "anything/at/all", true},
		{[]string{"Q2_0/*"}, "Q2_0/m-00001.gguf", true},
		{[]string{"Q2_0/*"}, "IQ3_S/m.gguf", false},
		{[]string{"*.gguf"}, "m.gguf", true},
		{[]string{"m.gguf"}, "m.gguf", true},
		{[]string{"vllm"}, "vllm/adapter_model.safetensors", true}, // a directory names its files
		{[]string{"vllm"}, "vllm2/x", false},
		{[]string{"*.gguf"}, "gguf/m-Q8_0.gguf", true}, // fnmatch: "*" crosses "/"
		{[]string{"m-Q?_0.gguf"}, "m-Q8_0.gguf", true},
		{[]string{"m-[QI]*.gguf"}, "m-IQ4.gguf", true},
		{[]string{"m-[!Q]*.gguf"}, "m-Q8.gguf", false},
		{[]string{"a.b"}, "axb", false}, // "." is itself
		{[]string{"x[!]"}, "x[!]", true},
	}
	for _, c := range cases {
		if got := matches(c.key, c.path); got != c.want {
			t.Errorf("matches(%q, %q) = %v, want %v", c.key, c.path, got, c.want)
		}
	}
}

// A store directory counts once its manifest covers the entry's patterns; the files' names are patterns, not stats.
func TestDirStoreNeedsManifest(t *testing.T) {
	h := config.Host{Store: t.TempDir()}
	w := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"Q2_0/*"}}
	putIn(t, filepath.Join(StoreDir(h, w), "Q2_0"), "m-00001.gguf")
	if _, err := Dir(h, w); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("no manifest: Dir err = %v, want not installed", err)
	}
	dir := installed(t, h, map[string]int{"Q2_0/m-00001.gguf": 3, "Q2_0/m-00002.gguf": 4, "IQ3_S/m.gguf": 9}, []string{"Q2_0/*"})
	if got, err := Dir(h, w); err != nil || got != dir {
		t.Fatalf("Dir = %q, %v", got, err)
	}
	if n, err := Size(h, w); err != nil || n != 7 {
		t.Fatalf("Size = %d, %v: want the two Q2_0 files", n, err)
	}
	other := cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"IQ3_S/*"}}
	if _, err := Dir(h, other); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a pattern set not complete: Dir err = %v", err)
	}
}

func TestSizeAdopted(t *testing.T) {
	adopted := t.TempDir()
	putIn(t, adopted, "a.gguf")
	putIn(t, filepath.Join(adopted, "sub"), "b.gguf")
	h := config.Host{Store: t.TempDir(), Adopted: map[string]string{"org/m@" + rev: adopted}}
	if n, err := Size(h, cookbook.Weights{Repo: "org/m", Revision: rev, Files: cookbook.OneOrMany{"a.gguf"}}); err != nil || n != 1 {
		t.Fatalf("listed files: Size = %d, %v", n, err)
	}
	if n, err := Size(h, cookbook.Weights{Repo: "org/m", Revision: rev}); err != nil || n != 2 {
		t.Fatalf("whole directory: Size = %d, %v", n, err)
	}
	h.Adopted["org/m@"+rev] = filepath.Join(adopted, "gone")
	if _, err := Dir(h, cookbook.Weights{Repo: "org/m", Revision: rev}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("an adopted directory that is gone: %v", err)
	}
}

func TestLink(t *testing.T) {
	h := config.Host{Store: t.TempDir()}
	dir := installed(t, h, map[string]int{"Q2_0/m.gguf": 1}, []string{"Q2_0/*"})
	l := cookbook.Launch{ID: "l", Weights: []cookbook.Weights{{Repo: "org/m", Revision: rev, At: "weights", Files: cookbook.OneOrMany{"Q2_0/*"}}}}
	run := t.TempDir()
	putIn(t, run, "weights") // an old file in the way is replaced
	for range 2 {
		if err := Link(h, l, run); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.Readlink(filepath.Join(run, "weights")); got != dir {
		t.Fatalf("link -> %q, want %q", got, dir)
	}
	l.Weights[0].At = "../out"
	if err := Link(h, l, run); err == nil {
		t.Fatal("an at outside the run dir")
	}
}
