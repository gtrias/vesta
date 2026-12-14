package main

import (
	"io"
	"os"

	"github.com/vestahq/vesta/internal/guard"
)

func init() {
	commands["guard"] = command{
		usage: "guard --parent PID [--grace DURATION] [--parent-file PATH] [--started-fd N] -- COMMAND [ARG...]",
		run:   runGuard,
	}
}

// runGuard is internal: the local executor starts every engine behind it. It runs COMMAND in a process group of its
// own, forwards SIGTERM and SIGINT to it, stops it when PID exits, and exits with its status.
func runGuard(args []string, out io.Writer) error {
	os.Exit(guard.Main(args, os.Stderr))
	return nil
}
