// Package containers finds and removes the docker containers of Deployments by their label (executor.ContainerLabel),
// for every Executor that starts container launches: a container whose docker client was killed keeps running on its
// own, and only its label says whose it is.
package containers

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// List returns the containers labelled with a Deployment name, as container ID to Deployment name; name "" lists every
// Deployment's. Exited and created ones are listed too: removing them is part of a stop. docker is the CLI to run; a
// machine without it has none.
func List(ctx context.Context, docker, name string) (map[string]string, error) {
	filter := "label=" + executor.ContainerLabel
	if name != "" {
		filter += "=" + name
	}
	out, err := exec.CommandContext(ctx, docker, "ps", "-a", "--filter", filter,
		"--format", `{{.ID}} {{.Label "`+executor.ContainerLabel+`"}}`).Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("docker ps --filter %s: %w%s", filter, err, stderrOf(err))
	}
	got := map[string]string{}
	for line := range strings.Lines(string(out)) {
		if id, dep, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			got[id] = dep
		}
	}
	return got, nil
}

// Remove removes the containers labelled name and returns once none is left. docker refuses to remove a container whose
// --rm removal is already under way, so a refused removal is retried every poll until grace has passed.
func Remove(ctx context.Context, docker, name string, grace, poll time.Duration) error {
	deadline := time.Now().Add(grace)
	last := ""
	for {
		ids, err := List(ctx, docker, name)
		if err != nil || len(ids) == 0 {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("remove container of %s: still there after %s: %s", name, grace, last)
		}
		out, err := exec.CommandContext(ctx, docker, append([]string{"rm", "-f"}, slices.Sorted(maps.Keys(ids))...)...).CombinedOutput()
		if err == nil {
			continue // the next listing confirms they are gone
		}
		last = strings.TrimSpace(string(out))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(poll):
		}
	}
}

// stderrOf is ": <stderr>" of a failed command run with Output, or "".
func stderrOf(err error) string {
	var x *exec.ExitError
	if errors.As(err, &x) && len(x.Stderr) > 0 {
		return ": " + strings.TrimSpace(string(x.Stderr))
	}
	return ""
}
