package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/deploy"
)

func init() {
	commands["keep"] = command{
		usage: "keep [--for DURATION] [--note TEXT] UNIT\nkeep --release UNIT...\nkeep",
		json:  true, host: true, run: runKeep,
		flags: func(string) *flag.FlagSet {
			fs, _, _, _ := keepFlags()
			return fs
		},
	}
}

// keepFlags defines the flags of keep.
func keepFlags() (fs *flag.FlagSet, forTime, note *string, release *bool) {
	fs = newFlagSet("keep")
	forTime = fs.String("for", "", "keep the card this `DURATION` (4h, 90m); without it, until you release it")
	note = fs.String("note", "", "one line of `TEXT` for whoever is refused, in the error and the web UI")
	release = fs.Bool("release", false, "end the Keep of each UNIT")
	return fs, forTime, note, release
}

// parseKeepArgs reads keep's flags and its UNITs, which may come before, between or after the flags.
func parseKeepArgs(args []string) (units []string, forTime, note string, release bool, err error) {
	fs, f, n, r := keepFlags()
	for {
		if err = fs.Parse(args); err != nil {
			return nil, "", "", false, usageWhy("keep", "", err.Error())
		}
		if fs.NArg() == 0 {
			break
		}
		units = append(units, fs.Arg(0))
		args = fs.Args()[1:]
	}
	return units, *f, *n, *r, nil
}

// runKeep keeps the card for a unit host.json lists under yield: vesta stops neither it nor lets a model start while it
// is kept. With --release it ends a Keep; with no arguments it lists the units and their Keeps.
func runKeep(args []string, out io.Writer) error {
	units, forTime, note, release, err := parseKeepArgs(args)
	if err != nil {
		return err
	}
	switch {
	case release && (forTime != "" || note != ""):
		return usageWhy("keep", "", "--release takes no --for or --note")
	case release && len(units) == 0:
		return usageWhy("keep", "", "--release needs a UNIT")
	case !release && len(units) > 1:
		return usageWhy("keep", "", "keep takes one UNIT; --release takes several")
	case len(units) == 0 && (forTime != "" || note != ""):
		return usageWhy("keep", "", "--for and --note need a UNIT")
	}
	var reply control.KeepReply
	switch {
	case len(units) == 0:
		if err := call("GET", "/keep", nil, &reply); err != nil {
			return err
		}
	case release:
		released := map[string]bool{}
		for _, u := range units {
			if err := call("POST", "/keep", map[string]any{"unit": u, "release": true}, &reply); err != nil {
				return err
			}
			released[u] = reply.Released
		}
		if jsonOut {
			return printJSON(out, reply)
		}
		for _, u := range units {
			msg := "the card is no longer kept for " + u + onHost()
			if !released[u] {
				msg = "the card was not kept for " + u + onHost() + "; nothing to release"
			}
			if _, err := fmt.Fprintln(out, msg); err != nil {
				return err
			}
		}
		return nil
	default:
		if err := call("POST", "/keep", map[string]any{"unit": units[0], "for": forTime, "note": note}, &reply); err != nil {
			return err
		}
		if jsonOut {
			return printJSON(out, reply)
		}
		_, err := fmt.Fprintln(out, keptMessage(reply.Units, units[0]))
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	return printUnits(out, reply.Units)
}

// keptMessage says what a keep did: the card is kept for unit until when, and what that means for models.
func keptMessage(units []deploy.UnitView, unit string) string {
	for _, u := range units {
		if u.Unit != unit || u.Kept == nil {
			continue
		}
		until := "until you release it (vesta keep" + hostArg() + " --release " + unit + ")"
		if u.Kept.Until != nil {
			until = "until " + u.Kept.Until.Local().Format("15:04")
		}
		return fmt.Sprintf("the card is kept for %s%s %s: models cannot start and it is not stopped%s", unit, onHost(), until, noteText(u.Kept))
	}
	return "kept " + unit
}

// noteText is a Keep's note in parentheses after a space, or "".
func noteText(k *deploy.Keep) string {
	if k == nil || k.Note == "" {
		return ""
	}
	return " (" + k.Note + ")"
}

// printUnits lists the yield units with their state and Keep, or says there are none.
func printUnits(out io.Writer, units []deploy.UnitView) error {
	if len(units) == 0 {
		_, err := fmt.Fprintln(out, "no unit to keep the card for: host.json has no yield"+onHost())
		return err
	}
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "UNIT\tSTATE\tKEPT")
	for _, u := range units {
		state := "stopped"
		if u.Active {
			state = "running"
		}
		kept := "-"
		if u.Kept != nil {
			kept = "since " + u.Kept.At.Local().Format("15:04")
			if u.Kept.Until != nil {
				kept += " until " + u.Kept.Until.Local().Format("15:04")
			}
			kept += noteText(u.Kept)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", u.Unit, state, kept)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := io.WriteString(out, table.String())
	return err
}

// keptLines are the lines `vesta ps` shows for the Keeps in force.
func keptLines(kept []deploy.Keep) []string {
	lines := make([]string, 0, len(kept))
	for _, k := range kept {
		until := "until released"
		if k.Until != nil {
			until = "until " + k.Until.Local().Format("15:04")
		}
		lines = append(lines, fmt.Sprintf("kept: the card is kept for %s %s%s; models cannot start (vesta keep%s --release %s)",
			k.Unit, until, noteText(&k), hostArg(), k.Unit))
	}
	return lines
}
