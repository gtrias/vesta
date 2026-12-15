package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/exam"
)

type examOnlineOptions struct {
	name, since string
	pass, kept  float64
	minSteps    int
}

// examOnlineFlags are the flags of `exam calibrate` (with the pass rule's numbers) and `exam propose`.
func examOnlineFlags(name string, rule bool) (*flag.FlagSet, *examOnlineOptions) {
	o := &examOnlineOptions{}
	fs := newFlagSet(name)
	fs.StringVar(&o.name, "exam", "main", "the Exam's `NAME`")
	fs.StringVar(&o.since, "since", "7d", "look back `WINDOW`: days as 7d or a duration as 12h")
	if rule {
		fs.Float64Var(&o.pass, "pass", exam.DefaultRule.PassCompletion, "a report passed when its better Harness mode completed at least this `SHARE` of Attempts and its Probe passed")
		fs.IntVar(&o.minSteps, "min-steps", exam.DefaultRule.MinSteps, "a member needs this many `STEPS` online before it can contest a report")
		fs.Float64Var(&o.kept, "kept", exam.DefaultRule.KeptFloor, "a member is poor online when the owner kept fewer than this `SHARE` of its Steps")
	}
	return fs, o
}

// parseOnline reads the flags of `exam sub`.
func parseOnline(sub string, args []string, rule bool) (examOnlineOptions, error) {
	fs, o := examOnlineFlags("exam "+sub, rule)
	if err := fs.Parse(args); err != nil {
		return *o, usageWhy("exam", sub, err.Error())
	}
	if fs.NArg() != 0 {
		return *o, usageWhy("exam", sub, fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	if !exam.ValidName(o.name) {
		return *o, usageWhy("exam", sub, fmt.Sprintf("--exam %q: use lowercase letters, digits, - _ and .", o.name))
	}
	return *o, checkSince(o.since)
}

func (o examOnlineOptions) query() string {
	return "exam=" + url.QueryEscape(o.name) + "&since=" + url.QueryEscape(o.since)
}

// examCalibrate sets each saved Exam report beside how its candidate did online (GET /exams/calibration).
func examCalibrate(args []string, out io.Writer) error {
	o, err := parseOnline("calibrate", args, true)
	if err != nil {
		return err
	}
	q := o.query() + "&pass=" + strconv.FormatFloat(o.pass, 'f', -1, 64) + "&kept=" + strconv.FormatFloat(o.kept, 'f', -1, 64) +
		"&min_steps=" + strconv.Itoa(o.minSteps)
	var reply control.CalibrationReply
	if err := call(http.MethodGet, "/exams/calibration?"+q, nil, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	if len(reply.Rows) == 0 {
		fmt.Fprintf(out, "no saved report of Exam %s\n", reply.Exam)
		return nil
	}
	fmt.Fprintf(out, "Exam %s against the last %s: a report passes at %.0f %% completion and a passed Probe; a member is poor online below %.0f %% of its Steps kept (from %d Steps)\n",
		reply.Exam, reply.Window, reply.Rule.PassCompletion*100, reply.Rule.KeptFloor*100, reply.Rule.MinSteps)
	for _, c := range reply.Rows {
		fmt.Fprintf(out, "%s / %s  %s  completion %.0f %%, online %d Steps", c.Role, c.Candidate, c.Status, c.Completion*100, c.Steps)
		if c.Steps > 0 {
			fmt.Fprintf(out, ", %.0f %% kept", c.Share*100)
		}
		fmt.Fprintln(out)
		switch c.Status {
		case exam.StatusContested:
			fmt.Fprintf(out, "  exam passed, online poor: %s\n", c.Next)
			if len(c.Look) > 0 {
				fmt.Fprintf(out, "  look first at: %s\n", strings.Join(c.Look, ", "))
			}
		case exam.StatusStale:
			fmt.Fprintf(out, "  stale: %s\n", c.Stale)
		}
	}
	return nil
}

// Proposed is a Proposal and whether `vesta exam add --session` can make its Exercise now.
type proposed struct {
	exam.Proposal
	Ready bool   `json:"ready"`
	Why   string `json:"why,omitempty"` // what is missing when not ready
	Add   string `json:"add,omitempty"` // the command that adds it when ready
}

// examPropose lists the omp sessions that struggled in an Exam's repos (GET /exams/proposals), with whether each one
// has what an Exercise needs: its file on this Host, a commit from before it started and the owner's own fix.
func examPropose(args []string, out io.Writer) error {
	o, err := parseOnline("propose", args, false)
	if err != nil {
		return err
	}
	var reply control.ProposalsReply
	if err := call(http.MethodGet, "/exams/proposals?"+o.query(), nil, &reply); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := ompSessions()
	if err != nil {
		return err
	}
	rows := make([]proposed, 0, len(reply.Proposals))
	for _, p := range reply.Proposals {
		rows = append(rows, check(ctx, dir, p))
	}
	if jsonOut {
		return printJSON(out, map[string]any{"exam": reply.Exam, "window": reply.Window, "proposals": rows})
	}
	if len(rows) == 0 {
		fmt.Fprintf(out, "no session struggled in the repos of Exam %s over the last %s\n", reply.Exam, reply.Window)
		return nil
	}
	for _, r := range rows {
		fmt.Fprintf(out, "%s  %s  %s  %s\n", r.Session, r.Repo.Name, fmtTime(r.Last), signalText(r.Signals))
		if r.Ready {
			fmt.Fprintf(out, "  ready: %s\n", r.Add)
		} else {
			fmt.Fprintf(out, "  not yet: %s\n", r.Why)
		}
	}
	return nil
}

// check finds out whether the session of p can be an Exercise on this Host.
func check(ctx context.Context, dir string, p exam.Proposal) proposed {
	r := proposed{Proposal: p}
	path, err := exam.FindSession(dir, p.Session)
	if err != nil {
		r.Why = err.Error()
		return r
	}
	s, err := exam.ReadSession(path)
	if err != nil {
		r.Why = err.Error()
		return r
	}
	repo, err := exam.RepoAt(p.Repo.Path)
	if err != nil {
		r.Why = err.Error()
		return r
	}
	if _, err := exam.FromSession(ctx, repo, s, "", "", "", "", false); err != nil {
		r.Why = err.Error()
		return r
	}
	r.Ready, r.Add = true, fmt.Sprintf("vesta exam add %s --session %s --repo %s", p.Exam, p.Session, p.Repo.Path)
	return r
}

// signalText is "2 overrides, 1 retry" for a session's signals.
func signalText(sig map[string]int) string {
	var parts []string
	for _, k := range []string{"override", "cancelled", "retried", "error"} {
		if n := sig[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, k))
		}
	}
	return strings.Join(parts, ", ")
}
