package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// git runs git in dir with a throwaway identity and no signing.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)
	if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// gitCookbook is emptyCookbook committed to a fresh git repository.
func gitCookbook(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir := emptyCookbook(t)
	git(t, dir, "init", "-q")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "empty cookbook")
	return dir
}

// commitFile writes rel under dir with body and commits it.
func commitFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", rel)
	git(t, dir, "commit", "-q", "-m", rel)
}

// watched builds a watcher over a git Cookbook and a plain-directory Registry (not watched), counting loads and swaps.
func watched(t *testing.T) (w *catalogWatcher, cb string, live *cookbook.Live, loads, swaps *int) {
	t.Helper()
	cb = gitCookbook(t)
	h := config.Host{Cookbook: cb, Registry: config.Registries{{Name: "registry", Path: emptyCookbook(t)}}}
	cat, err := loadCatalog(h)
	if err != nil {
		t.Fatal(err)
	}
	live = cookbook.NewLive(cat)
	loads, swaps = new(int), new(int)
	load := func() (*cookbook.Catalog, error) {
		*loads++
		return loadCatalog(h)
	}
	w = newCatalogWatcher(catalogDirs(h), nil, load, live, func() { *swaps++ })
	return w, cb, live, loads, swaps
}

func TestWatcherSwapsOnANewCommit(t *testing.T) {
	w, cb, live, loads, swaps := watched(t)
	if w.check() || *loads != 0 {
		t.Fatal("the watcher reloaded with no new commit")
	}
	commitFile(t, cb, "models.json", `{"models": {"qwen3.8-27b": {"name": "Qwen3.8-27B"}}}`)
	if !w.check() || *swaps != 1 {
		t.Fatalf("check after a commit: swaps = %d, want 1", *swaps)
	}
	if _, ok := live.Current().Models["qwen3.8-27b"]; !ok {
		t.Fatal("the swapped-in Catalog lacks the committed model")
	}
}

func TestWatcherKeepsTheOldCatalogWhenCheckFails(t *testing.T) {
	w, cb, live, loads, swaps := watched(t)
	before := live.Current()
	commitFile(t, cb, "vesta/aliases.json", `{"ghost": "no-card/no.recipe"}`)
	if w.check() || live.Current() != before || *swaps != 0 {
		t.Fatal("a Catalog that fails check was swapped in")
	}
	if w.check() || *loads != 1 {
		t.Fatalf("loads = %d, want 1: the refused commit was loaded again", *loads)
	}
}

func TestWatcherSkipsDirectoriesThatAreNotRepositories(t *testing.T) {
	live := cookbook.NewLive(&cookbook.Catalog{})
	w := newCatalogWatcher([]string{emptyCookbook(t)}, nil, func() (*cookbook.Catalog, error) {
		return nil, errors.New("must not load")
	}, live, func() { t.Error("must not swap") })
	if w.check() {
		t.Fatal("a directory that is not a repository was reloaded")
	}
}

// A handler that committed reloads at once; the watcher's next tick must not load the same commit again.
func TestReloadSwapsNowAndRecordsTheHead(t *testing.T) {
	w, cb, live, loads, swaps := watched(t)
	commitFile(t, cb, "models.json", `{"models": {"qwen3.8-27b": {"name": "Qwen3.8-27B"}}}`)
	if err := w.reload(); err != nil || *swaps != 1 {
		t.Fatalf("reload: %v, swaps = %d", err, *swaps)
	}
	if _, ok := live.Current().Models["qwen3.8-27b"]; !ok {
		t.Fatal("the reloaded Catalog lacks the committed model")
	}
	if w.check() || *loads != 1 {
		t.Fatalf("check after reload: loads = %d, want 1", *loads)
	}
	commitFile(t, cb, "vesta/aliases.json", `{"ghost": "no-card/no.recipe"}`)
	if err := w.reload(); err == nil || *swaps != 1 {
		t.Fatalf("reload of a Catalog that fails check: %v, swaps = %d", err, *swaps)
	}
}

// revParse is what git itself says HEAD is in dir.
func revParse(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// noFork fails the test when the watcher asks git for a HEAD, and counts the forks.
func noFork(t *testing.T) *int {
	t.Helper()
	forks := new(int)
	old := gitHead
	gitHead = func(dir string) (string, error) {
		*forks++
		return old(dir)
	}
	t.Cleanup(func() { gitHead = old })
	return forks
}

func TestHeadReadsGitFilesWithoutForking(t *testing.T) {
	cb := gitCookbook(t)
	sub := filepath.Join(cb, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	forks := noFork(t)
	for _, dir := range []string{cb, sub} {
		got, err := headOf(dir)
		if err != nil || got != revParse(t, cb) {
			t.Fatalf("headOf(%s) = %q, %v; git says %q", dir, got, err, revParse(t, cb))
		}
	}
	commitFile(t, cb, "a.json", "{}")
	if got, _ := headOf(cb); got != revParse(t, cb) {
		t.Fatalf("headOf after a commit = %q, want %q", got, revParse(t, cb))
	}
	if *forks != 0 {
		t.Fatalf("headOf forked git %d times, want 0", *forks)
	}
}

// A Registry that is a symlink to a directory inside a clone elsewhere reads the clone's HEAD without forking git.
func TestHeadThroughASymlinkedDirectoryWithoutForking(t *testing.T) {
	cb := gitCookbook(t)
	inner := filepath.Join(cb, "registry")
	if err := os.Mkdir(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "registry")
	if err := os.Symlink(inner, link); err != nil {
		t.Fatal(err)
	}
	forks := noFork(t)
	got, err := headOf(link)
	if err != nil || got != revParse(t, cb) {
		t.Fatalf("headOf(symlink) = %q, %v; git says %q", got, err, revParse(t, cb))
	}
	if *forks != 0 {
		t.Fatalf("headOf forked git %d times through a symlink, want 0", *forks)
	}
}

func TestHeadFollowsPackedRefsAndDetachedHead(t *testing.T) {
	cb := gitCookbook(t)
	commitFile(t, cb, "a.json", "{}")
	git(t, cb, "pack-refs", "--all", "--prune")
	forks := noFork(t)
	if got, _ := headOf(cb); got != revParse(t, cb) {
		t.Fatalf("packed branch: headOf = %q, want %q", got, revParse(t, cb))
	}
	first := revParse(t, cb)
	commitFile(t, cb, "b.json", "{}") // writes a loose ref over the packed one
	if got, _ := headOf(cb); got != revParse(t, cb) || got == first {
		t.Fatalf("loose over packed: headOf = %q, want %q", got, revParse(t, cb))
	}
	git(t, cb, "checkout", "-q", "--detach", "HEAD~1")
	if got, _ := headOf(cb); got != first {
		t.Fatalf("detached HEAD: headOf = %q, want %q", got, first)
	}
	if *forks != 0 {
		t.Fatalf("headOf forked git %d times, want 0", *forks)
	}
}

func TestHeadInAWorktree(t *testing.T) {
	cb := gitCookbook(t)
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, cb, "worktree", "add", "-q", "-b", "other", wt)
	commitFile(t, wt, "w.json", "{}")
	forks := noFork(t)
	if got, _ := headOf(wt); got != revParse(t, wt) {
		t.Fatalf("worktree: headOf = %q, want %q", got, revParse(t, wt))
	}
	if got, _ := headOf(cb); got != revParse(t, cb) || got == revParse(t, wt) {
		t.Fatalf("main checkout: headOf = %q, want %q", got, revParse(t, cb))
	}
	if *forks != 0 {
		t.Fatalf("headOf forked git %d times, want 0", *forks)
	}
}

func TestHeadForksWhenTheFilesDoNotSettleIt(t *testing.T) {
	cb := gitCookbook(t)
	// A branch git cannot read straight from files: HEAD names a ref that exists nowhere. git then says why.
	if err := os.WriteFile(filepath.Join(cb, ".git", "HEAD"), []byte("ref: refs/heads/nowhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	forks := noFork(t)
	if _, err := headOf(cb); err == nil {
		t.Fatal("headOf of an unborn branch: want git's error")
	}
	if *forks != 1 {
		t.Fatalf("forks = %d, want 1", *forks)
	}
	if _, err := headOf(t.TempDir()); err == nil {
		t.Fatal("headOf of a directory outside git: want an error")
	}
}

func TestWatcherDoesNotForkGitWhileIdle(t *testing.T) {
	w, cb, _, _, swaps := watched(t)
	forks := noFork(t)
	for range 3 {
		w.check()
	}
	commitFile(t, cb, "models.json", `{"models": {"qwen3.8-27b": {"name": "Qwen3.8-27B"}}}`)
	if !w.check() || *swaps != 1 {
		t.Fatal("the watcher missed a commit")
	}
	if *forks != 0 {
		t.Fatalf("watcher forked git %d times, want 0", *forks)
	}
}
