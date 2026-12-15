package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

func pgit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func pcommit(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	pgit(t, dir, "add", name)
	pgit(t, dir, "commit", "-m", name)
}

// pullFixture returns an upstream, and a clone of it.
func pullFixture(t *testing.T) (up, clone string) {
	t.Helper()
	root := t.TempDir()
	up, clone = filepath.Join(root, "up"), filepath.Join(root, "clone")
	if err := os.Mkdir(up, 0o755); err != nil {
		t.Fatal(err)
	}
	pgit(t, up, "init", "-q", "-b", "main")
	pcommit(t, up, "a")
	if out, err := exec.Command("git", "clone", "-q", up, clone).CombinedOutput(); err != nil {
		t.Fatalf("clone: %v\n%s", err, out)
	}
	return up, clone
}

func TestPullOnce(t *testing.T) {
	t.Run("fast-forward", func(t *testing.T) {
		up, clone := pullFixture(t)
		pcommit(t, up, "b")
		live := cookbook.NewLive(nil)
		if !pullOnce(clone, live) || live.PullProblem() != nil {
			t.Fatalf("pull = problem %+v", live.PullProblem())
		}
		if _, err := os.Stat(filepath.Join(clone, "b")); err != nil {
			t.Fatal("clone did not get b")
		}
	})
	t.Run("diverged", func(t *testing.T) {
		up, clone := pullFixture(t)
		pcommit(t, up, "b")
		pcommit(t, clone, "c")
		live := cookbook.NewLive(nil)
		if pullOnce(clone, live) {
			t.Fatal("diverged pull reported as moved")
		}
		if p := live.PullProblem(); p == nil || !p.Diverged {
			t.Fatalf("problem = %+v, want diverged", p)
		}
		if _, err := os.Stat(filepath.Join(clone, "b")); err == nil {
			t.Fatal("diverged clone was merged")
		}
	})
	t.Run("no upstream", func(t *testing.T) {
		dir := t.TempDir()
		pgit(t, dir, "init", "-q", "-b", "main")
		pcommit(t, dir, "a")
		live := cookbook.NewLive(nil)
		if pullOnce(dir, live) || live.PullProblem() != nil {
			t.Fatalf("no upstream: problem %+v", live.PullProblem())
		}
	})
	t.Run("unreachable upstream", func(t *testing.T) {
		up, clone := pullFixture(t)
		if err := os.RemoveAll(up); err != nil {
			t.Fatal(err)
		}
		live := cookbook.NewLive(nil)
		if pullOnce(clone, live) {
			t.Fatal("failed pull reported as moved")
		}
		if p := live.PullProblem(); p == nil || p.Diverged || p.Error == "" {
			t.Fatalf("problem = %+v, want a git error", p)
		}
	})
	t.Run("recovers", func(t *testing.T) {
		up, clone := pullFixture(t)
		pcommit(t, up, "b")
		pcommit(t, clone, "c")
		live := cookbook.NewLive(nil)
		pullOnce(clone, live)
		pgit(t, clone, "reset", "-q", "--hard", "origin/main~0")
		if !pullOnce(clone, live) || live.PullProblem() != nil {
			t.Fatal("problem not cleared")
		}
	})
}
