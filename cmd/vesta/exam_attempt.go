package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/exam"
)

type examAttemptOptions struct {
	name, candidate, client, url, mode, omp string
	exercises                               []string
	attempts, wall, turns                   int
	network                                 bool
}

func examAttemptFlags() (*flag.FlagSet, *examAttemptOptions) {
	o := &examAttemptOptions{}
	fs := newFlagSet("exam attempt")
	fs.StringVar(&o.name, "exam", "main", "the Exam's `NAME`")
	fs.StringVar(&o.candidate, "candidate", "", "the model `NAME` the endpoint serves: a Cookbook alias or a Pool (required)")
	fs.Var((*listFlag)(&o.exercises), "exercise", "run only this Exercise `ID` (repeatable; default every Exercise of the Exam)")
	fs.IntVar(&o.attempts, "attempts", 3, "`N` Attempts per Exercise and mode, each in a clean checkout")
	fs.StringVar(&o.mode, "mode", "both", "Harness `MODE`: strict, forgiving (repairs the slips of local models' tool calls) or both")
	fs.IntVar(&o.wall, "wall", int(exam.DefaultWall/time.Second), "wall-time cap of one Attempt in `SECONDS`")
	fs.IntVar(&o.turns, "turns", exam.DefaultTurns, "the cap of `N` turns of one Attempt")
	fs.BoolVar(&o.network, "network", false, "let the Attempt's tools reach the network (a dependency install); by default only the endpoint")
	fs.StringVar(&o.client, "client", "exam", "the Client `NAME` whose key the Harness sends, so telemetry marks the calls")
	fs.StringVar(&o.url, "url", "", "the endpoint's base `URL` (default: this Host's listen address, with /v1)")
	fs.StringVar(&o.omp, "omp", "omp", "the omp `BINARY` that is the Harness")
	return fs, o
}

// listFlag is a repeatable string flag.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// examAttempt runs the Attempts of an Exam's Exercises one at a time and prints how each ended. It does not grade: the
// diff each Attempt left is in the --json output for the grader.
func examAttempt(args []string, out io.Writer) error {
	fs, o := examAttemptFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("exam", "attempt", err.Error())
	}
	var modes []string
	switch {
	case o.candidate == "":
		return usageWhy("exam", "attempt", "--candidate is required")
	case fs.NArg() != 0:
		return usageWhy("exam", "attempt", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	case !exam.ValidName(o.name):
		return usageWhy("exam", "attempt", fmt.Sprintf("--exam %q: use lowercase letters, digits and -", o.name))
	case !clients.ValidName(o.client):
		return usageWhy("exam", "attempt", fmt.Sprintf("--client %q: use lowercase letters, digits and -", o.client))
	case o.attempts < 1 || o.wall < 1 || o.turns < 1:
		return usageWhy("exam", "attempt", "--attempts, --wall and --turns must be positive")
	case o.mode == "both":
		modes = []string{exam.ModeStrict, exam.ModeForgiving}
	case exam.ValidMode(o.mode):
		modes = []string{o.mode}
	default:
		return usageWhy("exam", "attempt", fmt.Sprintf("--mode %q: use strict, forgiving or both", o.mode))
	}
	cookbook, err := examCookbookDir()
	if err != nil {
		return err
	}
	dir := exam.Path(cookbook, o.name)
	e, err := exam.Load(dir)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no Exam %q in the Cookbook\nnext: vesta exam build --repo PATH --name %s", o.name, o.name)
	}
	if err != nil {
		return err
	}
	var todo []exam.Exercise
	for _, en := range e.Exercises {
		if len(o.exercises) > 0 && !slices.Contains(o.exercises, en.ID) {
			continue
		}
		x, err := exam.LoadExercise(dir, en.ID)
		if err != nil {
			return err
		}
		todo = append(todo, x)
	}
	for _, id := range o.exercises {
		if !slices.ContainsFunc(todo, func(x exam.Exercise) bool { return x.ID == id }) {
			return fmt.Errorf("the Exam %s has no Exercise %q", o.name, id)
		}
	}
	base := o.url
	if base == "" {
		h, err := config.Load(config.DefaultPath())
		if err != nil {
			return err
		}
		base = clients.EndpointBase(h.Listen)
	}
	keyPath := clients.KeyPath(config.ConfigDir(), o.client)
	if _, err := os.Stat(keyPath); err != nil {
		return fmt.Errorf("no key for Client %s (%s)\nnext: vesta clients add %s --harness other", o.client, keyPath, o.client)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var all []exam.Attempt
	for _, x := range todo {
		for _, mode := range modes {
			h := exam.Harness{Omp: o.omp, BaseURL: base, KeyFile: keyPath, Model: o.candidate, Mode: mode,
				Wall: time.Duration(o.wall) * time.Second, Turns: o.turns, Network: o.network}
			for n := 1; n <= o.attempts; n++ {
				a, err := exam.RunAttempt(ctx, x, n, h)
				if err != nil {
					return err
				}
				all = append(all, a)
				if !jsonOut {
					fmt.Fprintln(out, attemptLine(a))
				}
				if a.Stop == exam.StopCancelled {
					return finishAttempts(out, all, errors.New("cancelled"))
				}
			}
		}
	}
	return finishAttempts(out, all, nil)
}

func finishAttempts(out io.Writer, all []exam.Attempt, err error) error {
	if jsonOut {
		if all == nil {
			all = []exam.Attempt{}
		}
		if perr := printJSON(out, all); perr != nil {
			return perr
		}
	}
	return err
}

// attemptLine is one Attempt of the output: "  fix-1  strict     #1  done      42.0s  7 turns  3 files".
func attemptLine(a exam.Attempt) string {
	line := fmt.Sprintf("  %-24s %-9s #%d  %-9s %6.1fs  %2d turns  %d calls (%d failed)  %d silent  %d files",
		a.Exercise, a.Mode, a.Number, a.Stop, float64(a.WallMillis)/1000, a.Turns, a.ToolCalls, a.ToolErrors, a.SilentStops, len(a.Files))
	if a.Repaired > 0 {
		line += fmt.Sprintf("  %d repaired", a.Repaired)
	}
	if a.Detail != "" {
		line += "  " + errLine(a.Detail, 60)
	}
	return line
}
