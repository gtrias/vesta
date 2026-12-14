package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/exam"
	"github.com/vestahq/vesta/internal/fleet"
)

type examProbeOptions struct {
	candidate, client, url string
	timeout                int
}

func examProbeFlags() (*flag.FlagSet, *examProbeOptions) {
	o := &examProbeOptions{}
	fs := newFlagSet("exam probe")
	fs.StringVar(&o.candidate, "candidate", "", "the model `NAME` the endpoint serves: a Cookbook alias or a Pool (required)")
	fs.StringVar(&o.client, "client", "exam", "the Client `NAME` whose key the Probe sends, so telemetry marks the calls")
	fs.StringVar(&o.url, "url", "", "the endpoint's base `URL` (default: this Host's listen address, with /v1)")
	fs.IntVar(&o.timeout, "timeout", 120, "each request may take this many `SECONDS`; a model may need that long to load")
	return fs, o
}

// examProbe asks the candidate the Probe's 20 scripted turns through this Host's endpoint, as the Exam Client, and
// prints the report. A Probe below the floor is printed and then an error: the Exam ends there.
func examProbe(args []string, out io.Writer) error {
	fs, o := examProbeFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("exam", "probe", err.Error())
	}
	switch {
	case o.candidate == "":
		return usageWhy("exam", "probe", "--candidate is required")
	case fs.NArg() != 0:
		return usageWhy("exam", "probe", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	case !clients.ValidName(o.client):
		return usageWhy("exam", "probe", fmt.Sprintf("--client %q: use lowercase letters, digits and -", o.client))
	case o.timeout < 1:
		return usageWhy("exam", "probe", "--timeout must be positive")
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
	key, err := fleet.ReadKey(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no key for Client %s (%s)\nnext: vesta clients add %s --harness other", o.client, keyPath, o.client)
	}
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	p := exam.Prober{BaseURL: base, Key: key, Model: o.candidate, Timeout: time.Duration(o.timeout) * time.Second}
	if !jsonOut {
		fmt.Fprintf(out, "Probe of %s through %s as Client %s\n", o.candidate, base, o.client)
		p.Progress = func(r exam.ProbeResult) { fmt.Fprintln(out, probeLine(r)) }
	}
	rep, err := p.Run(ctx, exam.ProbeCases())
	if err != nil {
		if ctx.Err() != nil {
			return errors.New("interrupted")
		}
		return err
	}
	if jsonOut {
		if err := printJSON(out, rep); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "%s: %d of %d turns right (%.0f %%), %d silent stops\n", verdictWord(rep.Pass), rep.Passed, rep.Ran,
			rep.Accuracy*100, rep.Silent)
		if rep.Stopped != "" {
			fmt.Fprintf(out, "stopped after %d of %d turns: %s\n", rep.Ran, rep.Total, rep.Stopped)
		}
	}
	if !rep.Pass {
		return fmt.Errorf("the Probe failed: %s needs at least %.0f %% right turns and at most %d silent stops, so no Exercise should run; "+
			"a failed Probe usually means a broken chat template, tool parser or Dialect", o.candidate, exam.MinAccuracy*100, exam.MaxSilent)
	}
	return nil
}

func verdictWord(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}

// probeLine is one case of the report: "  ok   read a file                     1.2s", and what went wrong on a failed one.
func probeLine(r exam.ProbeResult) string {
	mark := "ok"
	if r.Outcome != exam.OutcomePass {
		mark = "FAIL"
	}
	line := fmt.Sprintf("  %-4s %-28s %6.1fs", mark, r.Case, float64(r.Millis)/1000)
	if r.Outcome != exam.OutcomePass {
		line += "  " + r.Outcome + ": " + errLine(r.Detail, 60)
	}
	return line
}
