package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
)

// pullEvery is how often a Host that sets pull_cookbook pulls its Cookbook.
const pullEvery = time.Minute

// gitPullTimeout bounds one pull; git never prompts (GIT_TERMINAL_PROMPT=0, ssh BatchMode).
const gitPullTimeout = 60 * time.Second

// errNoUpstream says the checkout tracks no branch, so there is nothing to pull.
var errNoUpstream = fmt.Errorf("no upstream")

// errDiverged says the checkout has commits its upstream lacks, so a fast-forward is impossible.
var errDiverged = fmt.Errorf("diverged")

// gitPull fast-forwards dir to its upstream. It returns errNoUpstream when dir tracks none and errDiverged when it
// cannot fast-forward; it never merges or rebases.
var gitPull = func(dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), gitPullTimeout)
	defer cancel()
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		return strings.TrimSpace(out.String()), err
	}
	if _, err := run("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err != nil {
		return errNoUpstream
	}
	out, err := run("pull", "--ff-only", "-q")
	if err == nil {
		return nil
	}
	if strings.Contains(out, "fast-forward") || strings.Contains(out, "diverging") {
		return errDiverged
	}
	return fmt.Errorf("git pull: %s", out)
}

// pullOnce pulls dir and records the outcome in live; it returns whether the pull may have moved HEAD.
func pullOnce(dir string, live *cookbook.Live) bool {
	err := gitPull(dir)
	switch err {
	case nil:
		live.SetPull(nil)
		return true
	case errNoUpstream:
		live.SetPull(nil)
	case errDiverged:
		live.SetPull(&cookbook.PullProblem{Diverged: true, Error: "not a fast-forward", At: time.Now()})
	default:
		slog.Warn("cookbook pull", "dir", dir, "err", err)
		live.SetPull(&cookbook.PullProblem{Error: err.Error(), At: time.Now()})
	}
	return false
}

// pullCookbook pulls dir now and every interval until ctx ends, and calls reloaded after each pull so the watcher
// sees a new HEAD at once.
func pullCookbook(ctx context.Context, dir string, every time.Duration, live *cookbook.Live, reloaded func() bool) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if pullOnce(dir, live) {
			reloaded()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
