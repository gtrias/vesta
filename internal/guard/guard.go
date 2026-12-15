// Package guard is the process `vesta guard` runs between `vesta serve` and an engine on a Host without Berth: it
// starts the engine in a process group of its own, forwards SIGTERM and SIGINT to it, and stops it when the parent
// that started the guard exits, which it learns from the parent death signal it asks for on Linux (as Pdeathsig does
// for a Berth wrapper) and from kqueue on macOS.
package guard

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Started is the line the guard writes to Options.Started once the engine runs, followed by its pid.
const Started = "started"

// Options is one guard run.
type Options struct {
	Parent int           // pid whose exit stops the engine
	Grace  time.Duration // how long the engine gets after SIGTERM before its group is killed
	Argv   []string      // the engine
	// ParentFile, when set, names a file holding a pid: on SIGUSR1 the guard reads it and watches that pid instead,
	// and cancels a stop the old parent's exit began. A restarted `vesta serve` adopts the guard this way.
	ParentFile string
	Started    io.Writer // receives "started <engine pid>\n"; nil discards it
}

// Run starts the engine and returns its exit code once it has ended (128+signal for a signal). The engine's stdio,
// directory and environment are the guard's own. An error means the engine could not be started.
func Run(ctx context.Context, o Options) (int, error) {
	if len(o.Argv) == 0 {
		return 2, errors.New("no engine command")
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT, syscall.SIGUSR1)
	defer signal.Stop(sigs)

	cmd := exec.Command(o.Argv[0], o.Argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return 127, err
	}
	pgid := cmd.Process.Pid
	if o.Started != nil {
		fmt.Fprintf(o.Started, "%s %d\n", Started, pgid)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	stopWatch := func() {}
	defer func() { stopWatch() }()
	watch := func(pid int) <-chan struct{} {
		stopWatch()
		wctx, cancel := context.WithCancel(ctx)
		stopWatch = cancel
		return watchParent(wctx, pid)
	}
	parentGone := watch(o.Parent)
	var kill <-chan time.Time // fires when the grace after a SIGTERM is over
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	term := func() {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		if timer == nil {
			timer = time.NewTimer(o.Grace)
			kill = timer.C
		}
	}
	for {
		select {
		case err := <-exited:
			// What the engine left in its group must not outlive it.
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			return exitCode(err), nil
		case s := <-sigs:
			switch s {
			case syscall.SIGUSR1:
				pid, ok := readPid(o.ParentFile)
				if !ok {
					continue
				}
				if timer != nil {
					timer.Stop()
					timer, kill = nil, nil
				}
				parentGone = watch(pid)
			default:
				_ = syscall.Kill(-pgid, s.(syscall.Signal))
				if timer == nil {
					timer = time.NewTimer(o.Grace)
					kill = timer.C
				}
			}
		case <-parentGone:
			parentGone = nil
			term()
		case <-kill:
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			kill = nil
		case <-ctx.Done():
			term()
			ctx = context.Background()
		}
	}
}

func readPid(path string) (int, bool) {
	if path == "" {
		return 0, false
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return pid, err == nil && pid > 0
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var x *exec.ExitError
	if errors.As(err, &x) {
		if ws, ok := x.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return x.ExitCode()
	}
	return 1
}
