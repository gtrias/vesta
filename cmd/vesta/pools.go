package main

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/duration"
)

func init() {
	commands["pools"] = command{usage: "pools [--since 30d]", json: true, run: runPools, flags: func(string) *flag.FlagSet {
		fs, _ := poolsFlags()
		return fs
	}}
}

// poolsFlags defines the flags of pools. The daemon's default window is 30d, so the flag's default is empty.
func poolsFlags() (fs *flag.FlagSet, since *string) {
	fs = newFlagSet("pools")
	since = fs.String("since", "", "report the last `WINDOW`: days as 7d or a duration as 12h (default 30d)")
	return fs, since
}

// runPools prints each Pool across the Fleet over a window (GET /pools?fleet=1&since=), then the peers that did not
// answer. --since takes days as 7d or a duration as 12h; the daemon's default is 30d. --json prints the reply as is.
func runPools(args []string, out io.Writer) error {
	fs, since := poolsFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("pools", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("pools", "", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	path := "/pools?fleet=1"
	if *since != "" {
		if err := checkSince(*since); err != nil {
			return err
		}
		path += "&since=" + url.QueryEscape(*since)
	}
	var reply control.PoolsReply
	if err := call(http.MethodGet, path, nil, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	if len(reply.Pools) == 0 {
		fmt.Fprintln(out, "no Pools: the Cookbook has no vesta/pools.json")
		return nil
	}
	fmt.Fprintf(out, "last %s\n", reply.Window)
	printWrapped(out, "", "  ", poolLegend)
	fmt.Fprintln(out)
	for i, rep := range reply.Pools {
		if i > 0 {
			fmt.Fprintln(out)
		}
		printPool(out, rep)
	}
	if len(reply.Unreachable) > 0 {
		fmt.Fprintln(out, "\nnot reached: "+control.JoinUnreached(reply.Unreachable))
	}
	return nil
}

// poolReasons are the reasons a Pool chose a member, in the order printPool shows their counts: READY, FIRST and
// CONTEXT columns.
var poolReasons = []string{"ready", "first", "context"}

// poolLegend says what the request columns of a Pool's table count.
const poolLegend = "READY, FIRST and CONTEXT count the Pool's requests each member answered, by why the Pool chose it: " +
	"ready (it held its card), first (the first in order that fit; it loaded), context (the most context). " +
	"LOADS counts the times it became ready, whoever asked. A plan row shows the calls Harnesses made to it instead; " +
	"\"no Host\" means no Host the report reached serves the alias. " +
	"STEPS counts the calls Harnesses made on a member for a Role; OVERRIDES the steps where the owner put another model " +
	"in its place (/model, --model, /vesta off); CANCELS and ERRORS the steps that ended so; RETRIES the cancelled or " +
	"failed ones tried again within a minute. KEPT is each Role's share of its last 7 days' steps that Vesta chose " +
	"and the owner kept: not overridden, cancelled or retried."

// printPool writes the Pool's name, a table with a row per member in order, the switches it would have avoided by
// client (most first), then its advice.
func printPool(out io.Writer, rep control.PoolReport) {
	fmt.Fprintln(out, rep.Name)
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  #\tALIAS\tHOST\tINPUT\tWINDOW\tDECODE\tREADY\tFIRST\tCONTEXT\tLOADS")
	notes := make([]string, len(rep.Members)) // what goes under a row: no room for it within maxCols
	for i, m := range rep.Members {
		cells := make([]string, 10)
		cells[0], cells[1] = fmt.Sprintf("  %d", i+1), m.Alias
		switch {
		case m.Plan != "":
			cells[2] = "plan " + m.Plan
			notes[i] = fmt.Sprintf("called by Harnesses: %d calls, %s tokens, %s", m.Calls, fmtTokens(m.Tokens),
				duration.Short(time.Duration(m.DurationMS)*time.Millisecond))
		case m.Recipe == "":
			cells[2] = "no Host"
		default:
			cells[2], cells[3], cells[4] = m.Host, "text", fmtCtx(m.Ctx)
			if m.Vision {
				cells[3] = "vision"
			}
			cells[5] = "unmeasured"
			if m.DecodeTPS > 0 {
				cells[5] = fmt.Sprintf("%.0f tok/s", m.DecodeTPS)
			}
			for j, r := range poolReasons {
				cells[6+j] = fmt.Sprint(m.Requests[r])
			}
			cells[9] = fmt.Sprint(m.Loads)
			if m.CannotStart != "" {
				notes[i] = "cannot start (see advice)"
			}
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	_ = tw.Flush()
	for i, line := range strings.Split(strings.TrimRight(table.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
		if i > 0 && notes[i-1] != "" {
			fmt.Fprintln(out, "     "+notes[i-1])
		}
		if i > 0 {
			for _, e := range rep.Members[i-1].Exams {
				printWrapped(out, fmt.Sprintf("     exam, Role %s: %s: ", e.Role, e.Status), "       ", e.Why)
			}
		}
	}
	printSignals(out, rep)
	printStep(out, rep)
	total, byClient := 0, make([]string, 0, len(rep.Avoidable))
	for _, c := range slices.SortedFunc(maps.Keys(rep.Avoidable), func(a, b string) int {
		return cmp.Or(cmp.Compare(rep.Avoidable[b], rep.Avoidable[a]), cmp.Compare(a, b))
	}) {
		total += rep.Avoidable[c]
		byClient = append(byClient, fmt.Sprintf("%s %d", c, rep.Avoidable[c]))
	}
	line := fmt.Sprintf("switches it would have avoided: %d", total)
	if total > 0 {
		line += " (" + strings.Join(byClient, ", ") + ")"
	}
	printWrapped(out, "  ", "    ", line)
	for _, k := range rep.Kept {
		printWrapped(out, "  ", "    ", keptLine(k))
	}
	for _, a := range rep.Advice {
		printWrapped(out, "  advice: ", "    ", a)
	}
}

// printSignals writes what the Harnesses' steps said of each member that has any: a table of steps, overrides, cancels,
// retries and errors over the window, in the Pool's order.
func printSignals(out io.Writer, rep control.PoolReport) {
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(tw, "  #\tMEMBER\tSTEPS\tOVERRIDES\tCANCELS\tRETRIES\tERRORS\t")
	found := false
	for i, m := range rep.Members {
		g := m.Signals
		if g.Steps+g.Overrides == 0 {
			continue
		}
		found = true
		fmt.Fprintf(tw, "  %d\t%s\t%d\t%d\t%d\t%d\t%d\t\n", i+1, m.Alias, g.Steps, g.Overrides, g.Cancels, g.Retries, g.Errors)
	}
	if !found {
		printWrapped(out, "  ", "    ", "no steps reported on its members")
		return
	}
	_ = tw.Flush()
	for _, line := range strings.Split(strings.TrimRight(table.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
	}
}

// keptLine says what share of a Role's steps over the last 7 days Vesta chose and the owner kept.
func keptLine(k control.RoleShare) string {
	if k.Steps == 0 {
		return fmt.Sprintf("kept, %s %s: no steps in 7 days", k.Harness, k.Role)
	}
	return fmt.Sprintf("kept, %s %s: %.0f%% of %d steps in 7 days", k.Harness, k.Role, k.Share*100, k.Steps)
}

// stepClasses are the step Strategy's classes in the order printStep shows them.
var stepClasses = []string{"tool-short", "tool-long", "reply-short", "reply-long"}

// printStep writes what the Pool's step Strategy did: its setting, the evidence it holds per member and class (fit,
// unfit, unknown), and per class the requests it saw, those it dropped a member from (or would have, in shadow) and
// how the two groups ended. Nothing for a Pool without it.
func printStep(out io.Writer, rep control.PoolReport) {
	st := rep.Step
	if st == nil {
		return
	}
	printWrapped(out, "  ", "    ", fmt.Sprintf("step Strategy: %s; a group counts with %d judged pairs; a member with no evidence is %s",
		map[string]string{"on": "on", "shadow": "shadow (records what it would drop, drops nothing)"}[st.Mode], st.MinVerdicts, st.Unknown))
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  #\tMEMBER\t"+strings.ToUpper(strings.Join(stepClasses, "\t")))
	for i, m := range rep.Members {
		cells := []string{fmt.Sprintf("  %d", i+1), m.Alias}
		for _, c := range stepClasses {
			cells = append(cells, st.Evidence[m.Alias][c])
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	_ = tw.Flush()
	for _, line := range strings.Split(strings.TrimRight(table.String(), "\n"), "\n") {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
	}
	if len(st.Classes) == 0 {
		printWrapped(out, "  ", "    ", "no request carried a class in the window")
		return
	}
	for _, u := range st.Classes {
		printWrapped(out, "  ", "    ", fmt.Sprintf("%s: %d requests, %d rerouted; ended ok/error/cancelled: all %d/%d/%d, rerouted %d/%d/%d",
			u.Class, u.Requests, u.Rerouted, u.OK, u.Errors, u.Cancelled, u.ReOK, u.ReErrors, u.ReCancels))
	}
}
