package draft

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

func TestSaveCommitsOnlyTheDraftAndPushes(t *testing.T) {
	f := cookbooktest.New(t)
	if err := os.WriteFile(filepath.Join(f.Dir, "models.json"), []byte(`{"models": {}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	pushErr, err := (&Store{Dir: f.Dir}).Save(context.Background(), p)
	if err != nil || pushErr != nil {
		t.Fatalf("Save: %v, push %v", err, pushErr)
	}
	if got := f.Git(t, "show", "--name-only", "--format=%s", "HEAD"); got != "Draft "+p.ID+": ctx=131072, kv=int8, seqs=2\n\n"+p.Path {
		t.Fatalf("commit:\n%s", got)
	}
	if got := f.Git(t, "status", "--porcelain"); got != "?? models.json" {
		t.Fatalf("status %q: other work must stay out of the commit", got)
	}
	if f.RemoteGit(t, "rev-parse", "HEAD") != f.Git(t, "rev-parse", "HEAD") {
		t.Fatal("the commit was not pushed")
	}
	c := f.Catalog(t)
	if _, err := c.Resolve(p.ID, cards); err != nil {
		t.Fatalf("the saved Draft does not load: %v", err)
	}
	again, err := Build(c, cards, shorter())
	if err != nil || !again.Exists {
		t.Fatalf("the same request after saving: %+v, %v; want Exists", again, err)
	}
}

func TestSaveKeepsTheCommitWhenPushFails(t *testing.T) {
	f := cookbooktest.New(t)
	f.Git(t, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	pushErr, err := (&Store{Dir: f.Dir}).Save(context.Background(), p)
	if err != nil || pushErr == nil {
		t.Fatalf("Save: %v, push %v; want only a push error", err, pushErr)
	}
	if !strings.HasPrefix(f.Git(t, "log", "-1", "--format=%s"), "Draft "+p.ID) {
		t.Fatal("the commit is gone after a failed push")
	}
}

func TestSaveRefusesAConflictingPlan(t *testing.T) {
	f := cookbooktest.New(t)
	other, err := Build(f.Catalog(t), cards, Request{Base: cookbooktest.BaseID, Values: map[string]any{"kv": "int8"}})
	if err != nil || other.Conflict == "" {
		t.Fatalf("plan %+v, %v; want a conflict", other, err)
	}
	if _, err := (&Store{Dir: f.Dir}).Save(context.Background(), other); !errors.Is(err, ErrConflict) {
		t.Fatalf("Save: %v, want ErrConflict", err)
	}
}

func TestSaveRefusesAFileAlreadyOnDisk(t *testing.T) {
	f := cookbooktest.New(t)
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(f.Dir, p.Path)
	if err := os.WriteFile(abs, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	head := f.Git(t, "rev-parse", "HEAD")
	if _, err := (&Store{Dir: f.Dir}).Save(context.Background(), p); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v, want ErrConflict", err)
	}
	if f.Git(t, "rev-parse", "HEAD") != head {
		t.Fatal("a refused save committed")
	}
}

func TestDelete(t *testing.T) {
	f := cookbooktest.New(t)
	s := &Store{Dir: f.Dir}
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	c := f.Catalog(t)
	if _, err := s.Delete(context.Background(), c, cookbooktest.BaseID); !errors.Is(err, ErrConflict) {
		t.Fatalf("aliased Draft: %v, want ErrConflict", err)
	}
	if _, err := s.Delete(context.Background(), c, "nope/nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown id: %v, want ErrNotFound", err)
	}
	pushErr, err := s.Delete(context.Background(), c, p.ID)
	if err != nil || pushErr != nil {
		t.Fatalf("Delete: %v, push %v", err, pushErr)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, p.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file still there: %v", err)
	}
	if got := f.RemoteGit(t, "log", "-1", "--format=%s"); got != "Remove Draft "+p.ID {
		t.Fatalf("origin's last commit %q", got)
	}
	if _, err := f.Catalog(t).Resolve(p.ID, cards); !errors.Is(err, cookbook.ErrNoRecipe) {
		t.Fatalf("the deleted Draft still resolves: %v", err)
	}
}

func TestCommitWritesOneFileCommitsItAndPushes(t *testing.T) {
	f := cookbooktest.New(t)
	if err := os.WriteFile(filepath.Join(f.Dir, "other.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: f.Dir}
	commit, pushErr, err := s.Commit(context.Background(), "vesta/auditions/default/a_b.json", []byte("one\n"), "Audition one")
	if err != nil || pushErr != nil {
		t.Fatalf("Commit: %v, push %v", err, pushErr)
	}
	if commit != f.Git(t, "rev-parse", "HEAD") || commit != f.RemoteGit(t, "rev-parse", "HEAD") {
		t.Fatalf("commit %s is not HEAD, or not pushed", commit)
	}
	if got := f.Git(t, "show", "--name-only", "--format=%s", "HEAD"); got != "Audition one\n\nvesta/auditions/default/a_b.json" {
		t.Fatalf("commit:\n%s", got)
	}
	if got := f.Git(t, "status", "--porcelain"); got != "?? other.json" {
		t.Fatalf("status %q: other work must stay out of the commit", got)
	}

	// The same content again is no commit; new content replaces the file in a second commit.
	if c, _, err := s.Commit(context.Background(), "vesta/auditions/default/a_b.json", []byte("one\n"), "again"); err != nil || c != "" {
		t.Fatalf("same content: commit %q, %v; want none", c, err)
	}
	c2, _, err := s.Commit(context.Background(), "vesta/auditions/default/a_b.json", []byte("two\n"), "Audition two")
	if err != nil || c2 == "" || c2 == commit {
		t.Fatalf("new content: commit %q, %v", c2, err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.Dir, "vesta/auditions/default/a_b.json")); string(b) != "two\n" {
		t.Fatalf("file holds %q", b)
	}
}

func TestCommitRefusesAPathOutsideTheCheckout(t *testing.T) {
	f := cookbooktest.New(t)
	for _, rel := range []string{"../x.json", "/etc/x.json"} {
		if _, _, err := (&Store{Dir: f.Dir}).Commit(context.Background(), rel, []byte("x"), "m"); !errors.Is(err, ErrInvalid) {
			t.Errorf("Commit(%s) = %v, want ErrInvalid", rel, err)
		}
	}
}

func TestCommitKeepsTheCommitWhenPushFails(t *testing.T) {
	f := cookbooktest.New(t)
	f.Git(t, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	commit, pushErr, err := (&Store{Dir: f.Dir}).Commit(context.Background(), "x/y.json", []byte("x"), "m")
	if err != nil || pushErr == nil || commit != f.Git(t, "rev-parse", "HEAD") {
		t.Fatalf("commit %q, push %v, err %v; want the commit and only a push error", commit, pushErr, err)
	}
}

// rejectCommits installs a pre-commit hook that fails every commit in f's checkout.
func rejectCommits(t *testing.T, f cookbooktest.Fixture) {
	t.Helper()
	hook := filepath.Join(f.Dir, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho no commits today >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSaveRollsBackWhenTheCommitFails(t *testing.T) {
	f := cookbooktest.New(t)
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	head, status := f.Git(t, "rev-parse", "HEAD"), f.Git(t, "status", "--porcelain")
	rejectCommits(t, f)
	pushErr, err := (&Store{Dir: f.Dir}).Save(context.Background(), p)
	if err == nil || pushErr != nil || !strings.Contains(err.Error(), "no commits today") {
		t.Fatalf("Save: %v, push %v; want the hook's refusal", err, pushErr)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, p.Path)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the Draft file is left behind: %v", err)
	}
	if got := f.Git(t, "status", "--porcelain"); got != status {
		t.Fatalf("status %q, was %q: nothing may stay staged or untracked", got, status)
	}
	if f.Git(t, "rev-parse", "HEAD") != head {
		t.Fatal("a failed save moved HEAD")
	}
	// With the hook gone, the same Plan saves: the failure left no file to conflict with.
	if err := os.Remove(filepath.Join(f.Dir, ".git", "hooks", "pre-commit")); err != nil {
		t.Fatal(err)
	}
	if _, err := (&Store{Dir: f.Dir}).Save(context.Background(), p); err != nil {
		t.Fatalf("Save after the hook is gone: %v", err)
	}
}

func TestDeleteRollsBackWhenTheCommitFails(t *testing.T) {
	f := cookbooktest.New(t)
	s := &Store{Dir: f.Dir}
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	c := f.Catalog(t)
	head, status := f.Git(t, "rev-parse", "HEAD"), f.Git(t, "status", "--porcelain")
	rejectCommits(t, f)
	if _, err := s.Delete(context.Background(), c, p.ID); err == nil || !strings.Contains(err.Error(), "no commits today") {
		t.Fatalf("Delete: %v, want the hook's refusal", err)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, p.Path)); err != nil {
		t.Fatalf("the Draft file is gone after a failed delete: %v", err)
	}
	if got := f.Git(t, "status", "--porcelain"); got != status {
		t.Fatalf("status %q, was %q: the removal must not stay staged", got, status)
	}
	if f.Git(t, "rev-parse", "HEAD") != head {
		t.Fatal("a failed delete moved HEAD")
	}
	if _, err := f.Catalog(t).Resolve(p.ID, cards); err != nil {
		t.Fatalf("the Draft no longer resolves: %v", err)
	}
}

func TestCommitRollsBackWhenTheCommitFails(t *testing.T) {
	f := cookbooktest.New(t)
	s := &Store{Dir: f.Dir}
	if _, _, err := s.Commit(context.Background(), "vesta/old.json", []byte("old\n"), "add old"); err != nil {
		t.Fatal(err)
	}
	head, status := f.Git(t, "rev-parse", "HEAD"), f.Git(t, "status", "--porcelain")
	rejectCommits(t, f)
	for _, rel := range []string{"vesta/old.json", "vesta/new.json"} {
		if _, _, err := s.Commit(context.Background(), rel, []byte("changed\n"), "change"); err == nil {
			t.Fatalf("Commit %s: want the hook's refusal", rel)
		}
	}
	if b, err := os.ReadFile(filepath.Join(f.Dir, "vesta/old.json")); err != nil || string(b) != "old\n" {
		t.Fatalf("an existing file after a failed commit: %q, %v; want its old content", b, err)
	}
	if _, err := os.Stat(filepath.Join(f.Dir, "vesta/new.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a new file is left behind: %v", err)
	}
	if got := f.Git(t, "status", "--porcelain"); got != status || f.Git(t, "rev-parse", "HEAD") != head {
		t.Fatalf("status %q, was %q; HEAD must not move", got, status)
	}
}

// otherClone clones f's origin into a new directory, with an identity, and returns a function that runs git there.
func otherClone(t *testing.T, f cookbooktest.Fixture) (dir string, git func(args ...string) string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "other")
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("clone", "-q", f.Remote, dir)
	git = func(args ...string) string {
		return run(append([]string{"-C", dir, "-c", "user.name=other", "-c", "user.email=other@localhost", "-c", "commit.gpgsign=false"}, args...)...)
	}
	return dir, git
}

func TestSaveRebasesAndPushesWhenTheRemoteMovedOn(t *testing.T) {
	f := cookbooktest.New(t)
	dir, other := otherClone(t, f)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("from elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	other("add", "notes.txt")
	other("commit", "-q", "-m", "elsewhere")
	other("push", "-q")
	// Uncommitted work in the checkout, tracked and untracked, must survive the rebase.
	if err := os.WriteFile(filepath.Join(f.Dir, "models.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.Dir, "vesta", "aliases.json"), []byte(`{"m": "`+cookbooktest.BaseID+`", "x": "`+cookbooktest.BaseID+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	pushErr, err := (&Store{Dir: f.Dir}).Save(context.Background(), p)
	if err != nil || pushErr != nil {
		t.Fatalf("Save: %v, push %v", err, pushErr)
	}
	if f.RemoteGit(t, "rev-parse", "HEAD") != f.Git(t, "rev-parse", "HEAD") {
		t.Fatal("the rebased commit was not pushed")
	}
	if got := f.RemoteGit(t, "show", "HEAD~1:notes.txt"); got != "from elsewhere" {
		t.Fatalf("the remote's own commit is gone: %q", got)
	}
	if got := f.Git(t, "status", "--porcelain"); got != "M vesta/aliases.json\n?? models.json" {
		t.Fatalf("status %q: the uncommitted work must come back", got)
	}
}

func TestSaveAbortsARebaseThatConflicts(t *testing.T) {
	f := cookbooktest.New(t)
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	dir, other := otherClone(t, f)
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p.Path)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, p.Path), []byte("{\"other\": true}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other("add", "-A")
	other("commit", "-q", "-m", "same path, other content")
	other("push", "-q")
	pushErr, err := (&Store{Dir: f.Dir}).Save(context.Background(), p)
	if err != nil || pushErr == nil {
		t.Fatalf("Save: %v, push %v; want only a push error", err, pushErr)
	}
	if strings.Contains(pushErr.Error(), "\n") || len(pushErr.Error()) > 140 {
		t.Fatalf("push error is not one short line: %q", pushErr)
	}
	if got := f.Git(t, "status", "--porcelain", "--branch"); strings.Contains(got, "rebas") || strings.Contains(got, "UU") {
		t.Fatalf("a rebase is left half done:\n%s", got)
	}
	if !strings.HasPrefix(f.Git(t, "log", "-1", "--format=%s"), "Draft "+p.ID) {
		t.Fatal("the local commit is gone after the aborted rebase")
	}
}

func TestSavingAnExistingDraftPushesWhatTheBranchIsAheadBy(t *testing.T) {
	f := cookbooktest.New(t)
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	f.Git(t, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	s := &Store{Dir: f.Dir}
	if pushErr, err := s.Save(context.Background(), p); err != nil || pushErr == nil {
		t.Fatalf("first save: %v, push %v; want a push error", err, pushErr)
	}
	f.Git(t, "remote", "set-url", "origin", f.Remote)
	again, err := Build(f.Catalog(t), cards, shorter())
	if err != nil || !again.Exists {
		t.Fatalf("plan %+v, %v; want Exists", again, err)
	}
	pushErr, err := s.Save(context.Background(), again)
	if err != nil || pushErr != nil {
		t.Fatalf("second save: %v, push %v", err, pushErr)
	}
	if f.RemoteGit(t, "rev-parse", "HEAD") != f.Git(t, "rev-parse", "HEAD") {
		t.Fatal("the earlier commit was never pushed")
	}
}

func TestSavingTheSameBytesTwiceIsNotAConflict(t *testing.T) {
	f := cookbooktest.New(t)
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: f.Dir}
	if _, err := s.Save(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	head := f.Git(t, "rev-parse", "HEAD")
	// A second request built its Plan before the first save reloaded the Catalog, so it does not say Exists.
	pushErr, err := s.Save(context.Background(), p)
	if err != nil || pushErr != nil {
		t.Fatalf("second save: %v, push %v", err, pushErr)
	}
	if f.Git(t, "rev-parse", "HEAD") != head {
		t.Fatal("saving identical bytes committed again")
	}
}

func TestCommitOfIdenticalBytesPushesWhatTheBranchIsAheadBy(t *testing.T) {
	f := cookbooktest.New(t)
	f.Git(t, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	s := &Store{Dir: f.Dir}
	if _, pushErr, err := s.Commit(context.Background(), "x/y.json", []byte("x"), "m"); err != nil || pushErr == nil {
		t.Fatalf("first: %v, push %v; want a push error", err, pushErr)
	}
	f.Git(t, "remote", "set-url", "origin", f.Remote)
	commit, pushErr, err := s.Commit(context.Background(), "x/y.json", []byte("x"), "m")
	if err != nil || pushErr != nil || commit != "" {
		t.Fatalf("second: commit %q, push %v, err %v; want no commit and no error", commit, pushErr, err)
	}
	if f.RemoteGit(t, "rev-parse", "HEAD") != f.Git(t, "rev-parse", "HEAD") {
		t.Fatal("the earlier commit was never pushed")
	}
}

func TestSaveRefusesUncommittedWorkThatConflictsWithTheRemote(t *testing.T) {
	f := cookbooktest.New(t)
	dir, other := otherClone(t, f)
	aliases := "vesta/aliases.json"
	if err := os.WriteFile(filepath.Join(dir, aliases), []byte(`{"remote": "`+cookbooktest.BaseID+`"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other("commit", "-q", "-am", "alias from elsewhere")
	other("push", "-q")
	mine := []byte(`{"local": "` + cookbooktest.BaseID + `"}` + "\n")
	if err := os.WriteFile(filepath.Join(f.Dir, aliases), mine, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := Build(f.Catalog(t), cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	pushErr, err := (&Store{Dir: f.Dir}).Save(context.Background(), p)
	if err != nil || pushErr == nil {
		t.Fatalf("Save: %v, push %v; want only a push error", err, pushErr)
	}
	if !strings.Contains(pushErr.Error(), "stash") || !strings.Contains(pushErr.Error(), aliases) {
		t.Fatalf("the error must name the stash and the dirty file: %v", pushErr)
	}
	if got := f.Git(t, "ls-files", "-u"); got != "" {
		t.Fatalf("the index is left unmerged:\n%s", got)
	}
	if b, _ := os.ReadFile(filepath.Join(f.Dir, aliases)); strings.Contains(string(b), "<<<<<<<") || strings.Contains(string(b), ">>>>>>>") {
		t.Fatalf("conflict markers are left in %s:\n%s", aliases, b)
	}
	if got := f.Git(t, "status", "--porcelain"); got != "" {
		t.Fatalf("the checkout is not clean: %q", got)
	}
	if got := f.Git(t, "show", "stash@{0}:"+aliases); got != strings.TrimSpace(string(mine)) {
		t.Fatalf("the stash does not hold the uncommitted work: %q", got)
	}
	if !strings.HasPrefix(f.Git(t, "log", "-1", "--format=%s"), "Draft "+p.ID) {
		t.Fatal("the Draft commit is gone")
	}
	if f.RemoteGit(t, "rev-parse", "HEAD") == f.Git(t, "rev-parse", "HEAD") {
		t.Fatal("the commit was pushed although the checkout could not be put back")
	}
}

func TestCommitReturnsTheShaOnTheBranchAfterARebasingPush(t *testing.T) {
	f := cookbooktest.New(t)
	dir, other := otherClone(t, f)
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("from elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	other("add", "notes.txt")
	other("commit", "-q", "-m", "elsewhere")
	other("push", "-q")
	commit, pushErr, err := (&Store{Dir: f.Dir}).Commit(context.Background(), "vesta/auditions/default/a_b.json", []byte("one\n"), "Audition one")
	if err != nil || pushErr != nil {
		t.Fatalf("Commit: %v, push %v", err, pushErr)
	}
	if commit == "" || commit != f.Git(t, "rev-parse", "HEAD") || commit != f.RemoteGit(t, "rev-parse", "HEAD") {
		t.Fatalf("commit %s is not the branch's HEAD %s", commit, f.Git(t, "rev-parse", "HEAD"))
	}
}
