package exam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func errorsAs(err error, target any) bool { return errors.As(err, target) }

// Tree is a throwaway clone of a repo in which commits are checked out and commands run.
type Tree struct {
	Dir     string
	Timeout time.Duration
}

// Clone makes a Tree: a local clone of the repo at path, with nothing checked out, in a new temp directory. Remove it.
func Clone(ctx context.Context, repoPath string, timeout time.Duration) (*Tree, error) {
	dir, err := os.MkdirTemp("", "vesta-exam-*")
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "git", "clone", "-q", "--no-checkout", "--no-hardlinks", repoPath, dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return nil, fmt.Errorf("git clone %s: %s", repoPath, strings.TrimSpace(string(out)))
	}
	return &Tree{Dir: dir, Timeout: timeout}, nil
}

// Remove deletes the clone.
func (t *Tree) Remove() error { return os.RemoveAll(t.Dir) }

// Checkout puts the tree at commit, with no change of the last one left.
func (t *Tree) Checkout(ctx context.Context, commit string) error {
	if _, err := runGit(ctx, t.Dir, "checkout", "-q", "--force", commit); err != nil {
		return err
	}
	_, err := runGit(ctx, t.Dir, "clean", "-fdq")
	return err
}

// Run runs command with sh -c in the tree. Its error says how it failed and its last output.
func (t *Tree) Run(ctx context.Context, command string) error {
	ctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Dir = t.Dir
	cmd.Env = append(os.Environ(), "CI=1")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%q: %w", command, ctx.Err())
		}
		out := strings.TrimSpace(buf.String())
		if len(out) > 400 {
			out = "..." + out[len(out)-400:]
		}
		return fmt.Errorf("%q: %w: %s", command, err, out)
	}
	return nil
}

// ApplyPatch applies patch to the tree's files.
func (t *Tree) ApplyPatch(ctx context.Context, patch string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", t.Dir, "apply", "--whitespace=nowarn", "-")
	cmd.Stdin = strings.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git apply: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// Commands are what a repo is built and checked with.
type Commands struct {
	Build string // run at every parent; a failure drops the Exercise. Empty: no build step
	Test  string // the check's command; empty: detected from the test files, else none
}

// DetectBuild is the build command of the tree at its current checkout: go build for a Go module, else none.
func DetectBuild(dir string) string {
	if _, err := os.Stat(dir + "/go.mod"); err == nil {
		return "go build ./..."
	}
	return ""
}

// detectTest is the check command for test files in a Go module: go test of their packages.
func detectTest(dir string, testFiles []string) string {
	if _, err := os.Stat(dir + "/go.mod"); err != nil {
		return ""
	}
	seen := map[string]bool{}
	var pkgs []string
	for _, f := range testFiles {
		if !strings.HasSuffix(f, "_test.go") {
			continue
		}
		d := "."
		if i := strings.LastIndex(f, "/"); i >= 0 {
			d = f[:i]
		}
		if !seen[d] {
			seen[d] = true
			pkgs = append(pkgs, "./"+d)
		}
	}
	if len(pkgs) == 0 {
		return ""
	}
	return "go test " + strings.Join(pkgs, " ")
}

// Outcome of verifying a Candidate.
type Outcome struct {
	Exercise Exercise
	Drop     string // why the Candidate cannot be an Exercise, or ""
	Note     string // why a test-graded one fell back to the judge
}

// Verify checks a Candidate in the tree: it builds at the parent; when the merge changed tests, the check must fail at
// the parent with those tests applied and pass at the merge, else the Exercise is judge-graded.
func (t *Tree) Verify(ctx context.Context, c Candidate, cmds Commands) (Outcome, error) {
	x := Exercise{ID: c.Merge[:12], Repo: c.Repo, Parent: c.Parent, Merge: c.Merge, Kind: c.Kind,
		Instructions: c.Instructions, Reference: c.Reference, Files: c.Files, Lines: c.Lines, Graded: GradedJudge}
	if err := t.Checkout(ctx, c.Parent); err != nil {
		return Outcome{}, err
	}
	build := cmds.Build
	if build == "" {
		build = DetectBuild(t.Dir)
	}
	if build != "" {
		if err := t.Run(ctx, build); err != nil {
			if ctx.Err() != nil {
				return Outcome{}, ctx.Err()
			}
			return Outcome{Drop: "does not build at the parent"}, nil
		}
	}
	test := cmds.Test
	if test == "" {
		test = detectTest(t.Dir, c.TestFiles)
	}
	test = expandFiles(test, c.TestFiles)
	if c.TestPatch == "" || test == "" {
		return Outcome{Exercise: x, Note: "no test to run"}, nil
	}
	if err := t.ApplyPatch(ctx, c.TestPatch); err != nil {
		return Outcome{Exercise: x, Note: "tests do not apply at the parent"}, nil
	}
	if err := t.Run(ctx, test); err == nil {
		return Outcome{Exercise: x, Note: "check passes at the parent"}, nil
	} else if ctx.Err() != nil {
		return Outcome{}, ctx.Err()
	}
	if err := t.Checkout(ctx, c.Merge); err != nil {
		return Outcome{}, err
	}
	if build != "" { // the checkout cleaned what the build set up
		if err := t.Run(ctx, build); err != nil {
			if ctx.Err() != nil {
				return Outcome{}, ctx.Err()
			}
			return Outcome{Exercise: x, Note: "does not build at the merge"}, nil
		}
	}
	if err := t.Run(ctx, test); err != nil {
		if ctx.Err() != nil {
			return Outcome{}, ctx.Err()
		}
		return Outcome{Exercise: x, Note: "check fails at the merge"}, nil
	}
	x.Graded = GradedTests
	x.Check = &Check{Command: test, Files: c.TestFiles, TestPatch: c.TestPatch}
	return Outcome{Exercise: x}, nil
}

// expandFiles replaces {files} in a test command with the shell-quoted test files of the merge.
func expandFiles(cmd string, files []string) string {
	q := make([]string, len(files))
	for i, f := range files {
		q[i] = "'" + strings.ReplaceAll(f, "'", `'\''`) + "'"
	}
	return strings.ReplaceAll(cmd, "{files}", strings.Join(q, " "))
}
