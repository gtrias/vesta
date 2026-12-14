package yield

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Launchd stops launchd jobs of the user's GUI domain, the LaunchAgents a Mac Host lists by label. It reads them with
// launchctl print and stops them with launchctl stop, which leaves the job loaded: bootout would unload it, and Vesta
// never starts it again.
type Launchd struct {
	uid  int
	poll time.Duration // between two reads of a job that was told to stop
	wait time.Duration // how long a stopped job may keep running
}

// NewLaunchd is the Launchd of the GUI domain of user uid ("gui/UID").
func NewLaunchd(uid int) Launchd { return Launchd{uid: uid} }

// launchdPoll and launchdWait are the defaults of Launchd: launchctl stop returns at once, so Stop reads the job until its
// process has gone. launchd kills a job that ignores SIGTERM after its ExitTimeOut, 20 seconds unless the plist sets
// one.
const (
	launchdPoll = 200 * time.Millisecond
	launchdWait = 45 * time.Second
)

// notFound is launchctl's exit status for a service that is not loaded in the domain.
const notFound = 113

// target is what launchctl print takes: the job in the GUI domain.
func (l Launchd) target(label string) string { return fmt.Sprintf("gui/%d/%s", l.uid, label) }

// job is what launchctl print says about a job.
type job struct {
	loaded    bool
	running   bool
	keepAlive bool
}

// print reads label with launchctl print. A job that is not loaded is the zero job, not an error; only a launchctl that
// cannot run or that fails for another reason is.
func (l Launchd) print(ctx context.Context, label string) (job, error) {
	out, err := exec.CommandContext(ctx, "launchctl", "print", l.target(label)).CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		j := parsePrint(string(out))
		j.loaded = true
		return j, nil
	case errors.As(err, &exit) && exit.ExitCode() == notFound:
		return job{}, nil
	case errors.As(err, &exit):
		return job{}, fmt.Errorf("launchctl print %s: %w: %s", l.target(label), err, strings.TrimSpace(string(out)))
	default:
		return job{}, fmt.Errorf("launchctl print %s: %w", l.target(label), err)
	}
}

// parsePrint reads the text of launchctl print. The job is one block of `key = value` lines whose nested blocks (the
// environment, the arguments, the endpoints) are skipped: only the lines of the job itself count, so a `pid = ` inside a
// nested block is not the job's.
func parsePrint(out string) job {
	var j job
	depth := 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "}":
			depth--
			continue
		case strings.HasSuffix(line, "{"):
			depth++
			continue
		case depth > 1:
			continue
		}
		key, value, ok := strings.Cut(line, " = ")
		if !ok {
			continue
		}
		switch key {
		case "state":
			j.running = j.running || value == "running"
		case "pid":
			_, err := strconv.Atoi(value)
			j.running = j.running || err == nil
		case "properties":
			for _, p := range strings.Split(value, "|") {
				j.keepAlive = j.keepAlive || strings.TrimSpace(p) == "keepalive"
			}
		}
	}
	return j
}

// Active reports whether the job has a running process: its print says "state = running" or has a "pid =" line. A job
// that is not loaded or is waiting is false, not an error.
func (l Launchd) Active(ctx context.Context, label string) (bool, error) {
	j, err := l.print(ctx, label)
	return j.running, err
}

// KeepAlive reports whether launchd restarts the job when it exits, which undoes a Stop. A job that is not loaded is
// false.
func (l Launchd) KeepAlive(ctx context.Context, label string) (bool, error) {
	j, err := l.print(ctx, label)
	return j.keepAlive, err
}

// Stop stops label when it is running and reports whether it did. launchctl stop only signals the job, so Stop reads
// it until its process has exited, so the card memory it held is free; a job that is still running after the wait is an
// error.
func (l Launchd) Stop(ctx context.Context, label string) (bool, error) {
	if active, err := l.Active(ctx, label); err != nil || !active {
		return false, err
	}
	if out, err := exec.CommandContext(ctx, "launchctl", "stop", label).CombinedOutput(); err != nil {
		return false, fmt.Errorf("launchctl stop %s: %w: %s", label, err, strings.TrimSpace(string(out)))
	}
	poll, wait := l.poll, l.wait
	if poll == 0 {
		poll = launchdPoll
	}
	if wait == 0 {
		wait = launchdWait
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-deadline.C:
			return false, fmt.Errorf("launchctl stop %s: still running after %s", label, wait)
		case <-tick.C:
			active, err := l.Active(ctx, label)
			if err != nil {
				return false, err
			}
			if !active {
				return true, nil
			}
		}
	}
}
