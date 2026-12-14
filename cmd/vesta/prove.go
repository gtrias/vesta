package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/vestahq/vesta/internal/prove"
)

func init() {
	commands["prove"] = command{usage: "prove [--keep-running] MODEL", json: true, run: runProve, flags: func(string) *flag.FlagSet {
		fs := newFlagSet("prove")
		fs.Bool("keep-running", false, "leave the Deployment up after the gates instead of stopping it")
		return fs
	}}
}

// errNotProven is the exit of a prove whose gates failed: the result is printed, and the command exits 1.
var errNotProven = errors.New("the gates did not pass")

// runProve has the daemon run the Registry lab's gates against MODEL on this Host and prints what they found. The
// call lasts as long as the gates (minutes); Ctrl-C ends it and the Deployment stops.
func runProve(args []string, out io.Writer) error {
	var model string
	keep := false
	for _, a := range args {
		switch {
		case a == "--keep-running" || a == "-keep-running":
			keep = true
		case model == "" && !strings.HasPrefix(a, "-"):
			model = a
		default:
			return usageErr("prove", "")
		}
	}
	if model == "" {
		return usageErr("prove", "")
	}
	var res prove.Result
	if err := call("POST", "/prove", prove.Request{Model: model, KeepRunning: keep}, &res); err != nil {
		return withHint(err, model)
	}
	if jsonOut {
		if err := printJSON(out, res); err != nil {
			return err
		}
	} else {
		printProve(out, res)
	}
	if !res.Passed {
		return fmt.Errorf("%s: %w (failed: %s)", res.Recipe, errNotProven, res.Failed)
	}
	return nil
}

// printProve writes the verdict and the numbers on one line, then where the proof and the evidence went and whether
// the Deployment still runs, indented below.
func printProve(out io.Writer, r prove.Result) {
	verdict := "passed"
	if !r.Passed {
		verdict = "failed: " + r.Failed
	}
	fmt.Fprintf(out, "%s  %s  gates %s  decode %.0f t/s", r.Recipe, verdict, r.Gates, r.TPS)
	if r.Prefill > 0 {
		fmt.Fprintf(out, "  prefill %.0f t/s", r.Prefill)
	}
	fmt.Fprintf(out, "  peak %s\n", fmtBytes(r.PeakVRAM))
	if r.Path != "" {
		line := "proof: " + r.Path
		if r.Commit != "" {
			line += " (commit " + r.Commit[:min(12, len(r.Commit))] + ")"
		}
		fmt.Fprintln(out, "  "+line)
	}
	if r.PushError != "" {
		printWrapped(out, "  push failed: ", "    ", r.PushError+"; the commit stays in the Cookbook")
	}
	if r.Note != "" {
		printWrapped(out, "  ", "    ", r.Note)
	}
	printWrapped(out, "  evidence: ", "    ", r.Evidence)
	if r.Running {
		fmt.Fprintf(out, "  %s is still running (vesta down %s)\n", r.Deployment, r.Deployment)
	} else {
		fmt.Fprintf(out, "  %s stopped\n", r.Deployment)
	}
}
