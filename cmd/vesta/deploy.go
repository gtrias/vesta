package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/gpumem"
	"github.com/vestahq/vesta/internal/units"
	"github.com/vestahq/vesta/internal/yield"
)

func init() {
	commands["up"] = command{usage: "up [--force] [--allow-image] MODEL", json: true, host: true, run: runUp, flags: func(string) *flag.FlagSet {
		fs := newFlagSet("up")
		fs.Bool("force", false, "start even when this Host lacks the RAM or disk the launch needs")
		fs.Bool("allow-image", false, "start a Registry recipe whose image is not in images.allow of host.json")
		return fs
	}}
	commands["ps"] = command{usage: "ps", json: true, host: true, run: runPs}
	commands["down"] = command{usage: "down [MODEL]", json: true, host: true, run: runDown}
	commands["free"] = command{usage: "free [--release]", json: true, host: true, run: runFree, flags: func(string) *flag.FlagSet {
		fs, _ := freeFlags()
		return fs
	}}
}

// progressEvery is how often `vesta up` redraws its status line while it waits. Tests shorten it.
var progressEvery = 2 * time.Second

// isTerminal reports whether w is a terminal, where `vesta up` may redraw a status line. Tests replace it.
var isTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	null, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(fi, null)
}

// runUp asks the server to start MODEL and waits until it is ready. --force, before or after MODEL, skips the check
// that this Host has the RAM and disk the recipe's launch needs. On a terminal it shows what the wait is for every
// couple of seconds; Ctrl-C stops waiting, not the load.
func runUp(args []string, out io.Writer) error {
	var model string
	force, allowImage := false, false
	for _, a := range args {
		switch {
		case a == "--allow-image" || a == "-allow-image":
			allowImage = true
		case a == "--force" || a == "-force":
			force = true
		case model == "" && !strings.HasPrefix(a, "-"):
			model = a
		default:
			return usageErr("up", "")
		}
	}
	if model == "" {
		return usageErr("up", "")
	}
	stop := func() {}
	if !jsonOut && isTerminal(out) {
		stop = showProgress(out, model)
	}
	var st deploy.Status
	err := call("POST", "/up", map[string]any{"model": model, "force": force, "allow_image": allowImage}, &st)
	stop()
	if err != nil {
		var intr interruptedError
		if errors.As(err, &intr) {
			return fmt.Errorf("stopped waiting; %s may keep loading: vesta ps%s, vesta down%s %s", model, hostArg(), hostArg(), model)
		}
		return withHint(err, model)
	}
	if jsonOut {
		return printJSON(out, st)
	}
	_, err = fmt.Fprintf(out, "ready %s at %s (served as %s)%s\n", st.Name, st.URL, st.Served, onHost())
	return err
}

// showProgress redraws one status line on out every progressEvery until the returned stop is called, which erases it.
// What it shows comes from GET /ps and /status of the Host the command runs on; a poll that fails shows nothing new.
func showProgress(out io.Writer, model string) (stop func()) {
	const erase = "\r\x1b[K"
	start := time.Now()
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		drawn := false
		defer func() {
			if drawn {
				fmt.Fprint(out, erase)
			}
		}()
		tick := time.NewTicker(progressEvery)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
			}
			var runs []deploy.Status
			var st struct {
				Claims []string `json:"claims"`
			}
			if call("GET", "/ps", nil, &runs) != nil || call("GET", "/status", nil, &st) != nil {
				continue
			}
			select {
			case <-done: // the answer came while the call to /up ended: do not draw over its output
				return
			default:
			}
			fmt.Fprint(out, erase+progressLine(model, time.Since(start), runs, st.Claims))
			drawn = true
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}

// progressLine says what `vesta up model` has been waiting for, for elapsed: the Deployment loading, the Deployment
// stopped to make room, or the cards not yet granted, and the claims holding the cards.
func progressLine(model string, elapsed time.Duration, runs []deploy.Status, claims []string) string {
	what := "waiting for the cards"
	if slices.ContainsFunc(runs, func(r deploy.Status) bool {
		return r.State == deploy.Starting && (r.Name == model || r.Alias == model || r.Recipe == model)
	}) {
		what = "loading"
	} else if i := slices.IndexFunc(runs, func(r deploy.Status) bool {
		return r.State == deploy.Starting || r.State == deploy.Ready
	}); i >= 0 {
		what = "stopping " + cmp.Or(runs[i].Alias, runs[i].Name) + " to make room"
	}
	line := fmt.Sprintf("%s: %s, %s", model, what, duration.Short(elapsed))
	if len(claims) > 0 {
		line += "; held by claim " + strings.Join(claims, ", ")
	}
	return line
}

// psAnswer is GET /ps?warnings=1: a control.PsReply, or the bare list of Deployments a daemon older than the warnings
// sends (it then has no warnings to show).
type psAnswer control.PsReply

func (a *psAnswer) UnmarshalJSON(b []byte) error {
	if len(bytes.TrimSpace(b)) > 0 && bytes.TrimSpace(b)[0] == '[' {
		return json.Unmarshal(b, &a.Deployments)
	}
	return json.Unmarshal(b, (*control.PsReply)(a))
}

// runPs lists the Deployments the server knows about, and under them the Host-level facts that explain a failure: the
// cards that fell off the bus and the Cookbook commit that was refused. --json prints the list of Deployments.
func runPs(args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: vesta ps: %w", errUsage)
	}
	var ans psAnswer
	if err := call("GET", "/ps?warnings=1", nil, &ans); err != nil {
		return err
	}
	list := ans.Deployments
	if jsonOut {
		truncateTimes(&list)
		return printJSON(out, list)
	}
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tSTATE\tALIAS\tURL\tPID\tCAUSE\tSERVED")
	for _, s := range list {
		// A stopped Deployment has no engine, so no address, process or served name to show.
		url, pid, served := "-", "-", "-"
		if s.State != deploy.Stopped {
			url, served = cmp.Or(s.URL, "-"), cmp.Or(servedName(s.Served), "-")
			if s.PID != 0 {
				pid = strconv.Itoa(s.PID)
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.Name, s.State, cmp.Or(s.Alias, "-"), url, pid, cmp.Or(s.Cause, "-"), served)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	// Why a run failed goes under its row, indented to the STATE column. The rows are aligned before the lines are
	// added, since a line of one cell would end the columns around it.
	lines := strings.Split(strings.TrimRight(table.String(), "\n"), "\n")
	indent := strings.Repeat(" ", strings.Index(lines[0], "STATE"))
	for i, line := range lines {
		if _, err := fmt.Fprintln(out, strings.TrimRight(line, " ")); err != nil {
			return err
		}
		if i == 0 {
			continue
		}
		// A start waiting for the card past card_wait says so in its detail too.
		if s := list[i-1]; (s.State == deploy.Failed || s.State == deploy.Starting) && s.Detail != "" {
			detail := "detail: " + s.Detail
			if s.Log != "" {
				detail += " (log: " + s.Log + ")"
			}
			printWrapped(out, indent, indent+"  ", detail)
		}
	}
	// A lost card explains the gpu-lost failures above it, an unusable one the starts refused as gpu-unusable.
	if ans.CatalogError != nil {
		printRefusal(out, ans.CatalogError)
	}
	for _, id := range ans.GPULost {
		fmt.Fprintf(out, "gpu-lost: %s fell off the bus; %s needs a reboot\n", id, cmp.Or(hostName, "this Host"))
	}
	if ans.GPUUnusable != "" {
		printWrapped(out, "", "  ", fmt.Sprintf("gpu-unusable: %s: %s", cmp.Or(hostName, "this Host"), ans.GPUUnusable))
	}
	if m := ans.Memory; m.Kind == gpumem.KindUnified && m.Limit > 0 {
		fmt.Fprintf(out, "%s: limit %s of %s RAM, one pool\n", m.Label, units.Bytes(m.Limit), units.Bytes(m.RAM))
	}
	for _, y := range ans.Yielded {
		printWrapped(out, "", "  ", fmt.Sprintf("yielded: %s was stopped %s for %s; vesta does not start it again (%s)",
			y.Unit, fmtAgo(time.Now(), y.At), y.For, yield.StartCommand(y.Unit)))
	}
	for _, line := range keptLines(ans.Kept) {
		printWrapped(out, "", "  ", line)
	}
	return nil
}

// servedName is the name an engine serves its model under, without the directories of a path inside its container.
func servedName(served string) string {
	if strings.Contains(served, "/") {
		return path.Base(served)
	}
	return served
}

// runDown stops MODEL, or every Deployment when no model is given, and says what it stopped.
func runDown(args []string, out io.Writer) error {
	if len(args) > 1 {
		return fmt.Errorf("usage: vesta down [MODEL]: %w", errUsage)
	}
	model := ""
	if len(args) == 1 {
		model = args[0]
	}
	var reply control.DownReply
	if err := call("POST", "/down", map[string]string{"model": model}, &reply); err != nil {
		return withHint(err, model)
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	var msg string
	switch {
	case reply.Stopped == nil: // a daemon older than the report
		msg = "stopped"
	case len(reply.Stopped) > 0:
		msg = "stopped " + haltedText(reply.Stopped)
	case model != "":
		msg = model + " was not running; nothing stopped"
	default:
		msg = "nothing was running; nothing stopped"
	}
	_, err := fmt.Fprintln(out, msg+onHost())
	return err
}

// freeFlags defines the flags of free.
func freeFlags() (fs *flag.FlagSet, release *bool) {
	fs = newFlagSet("free")
	release = fs.Bool("release", false, "return the cards to vesta, which vesta free held")
	return fs, release
}

// runFree stops every Deployment and holds the cards. With --release it returns them instead. Both say what changed.
func runFree(args []string, out io.Writer) error {
	fs, release := freeFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("free", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("free", "", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	var reply control.FreeReply
	if err := call("POST", "/free", map[string]bool{"release": *release}, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	releaseCmd := "vesta free" + hostArg() + " --release"
	var msg string
	switch {
	case reply.Stopped == nil && *release: // a daemon older than the report
		msg = "cards released" + onHost()
	case reply.Stopped == nil:
		msg = "cards held by vesta free" + onHost()
	case *release && reply.Released:
		msg = "cards released" + onHost() + ": clients can start engines again"
	case *release:
		msg = "no hold to release" + onHost() + ": the cards were not held by vesta free"
	case reply.AlreadyHeld:
		msg = "cards were already held by vesta free" + onHost() + "; nothing to stop. Clients get 409 until " + releaseCmd
	case len(reply.Stopped) > 0:
		msg = "stopped " + haltedText(reply.Stopped) + "; cards held by vesta free" + onHost() + ": clients get 409 until " + releaseCmd
	default:
		msg = "nothing was running; cards held by vesta free" + onHost() + ": clients get 409 until " + releaseCmd
	}
	_, err := fmt.Fprintln(out, msg)
	return err
}

// haltedText lists what down or free stopped: the alias when there is one, else the name, and the state it was in.
func haltedText(halted []deploy.Halted) string {
	parts := make([]string, len(halted))
	for i, h := range halted {
		parts[i] = fmt.Sprintf("%s (was %s)", cmp.Or(h.Alias, h.Name), h.State)
	}
	return strings.Join(parts, ", ")
}
