package main

import (
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/units"
)

func init() {
	commands["plans"] = command{usage: "plans", json: true, run: runPlans}
}

// runPlans prints each Plan of the Cookbook with its quota from the freshest readings in the Fleet (GET
// /plans?fleet=1), what that does to its models, then the Hosts whose readings could not be read and the peers that
// did not answer. --json prints the reply as is.
func runPlans(args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: vesta plans: %w", errUsage)
	}
	var reply control.PlansReply
	if err := call(http.MethodGet, "/plans?fleet=1", nil, &reply); err != nil {
		return err
	}
	if jsonOut {
		truncateTimes(&reply)
		return printJSON(out, reply)
	}
	if len(reply.Plans) == 0 {
		fmt.Fprintln(out, "no Plans: the Cookbook has no vesta/plans.json")
	}
	now := time.Now()
	for i, p := range reply.Plans {
		if i > 0 {
			fmt.Fprintln(out)
		}
		printPlan(out, p, now)
	}
	if len(reply.Errors) > 0 {
		fmt.Fprintln(out, "\nnot read: "+strings.Join(reply.Errors, "; "))
	}
	if len(reply.Unreachable) > 0 {
		fmt.Fprintln(out, "\nnot reached: "+control.JoinUnreached(reply.Unreachable))
	}
	return nil
}

// printPlan writes a Plan's name, Provider and kind, a line per window, and what its state does to its models.
func printPlan(out io.Writer, p quota.PlanState, now time.Time) {
	fmt.Fprintf(out, "%s  %s, %s\n", p.Name, p.Provider, p.Kind)
	if q := p.Quota; q != nil {
		words, source := []string{"no reading"}, ""
		if r := q.Reading; r != nil {
			words, source = readingWords(*r, q.Stale, now)
			if !q.Stale {
				words = slices.Insert(words, 1, units.Pct(q.Elapsed)+" of the window passed", fmt.Sprintf("Pace %+.0f points", q.Pace))
			}
		}
		printWindow(out, "quota", q.Limit, words, source)
	}
	if c := p.Ceiling; c != nil {
		words, source := []string{"no reading"}, ""
		if r := c.Reading; r != nil {
			words, source = readingWords(*r, c.Stale, now)
		}
		printWindow(out, "ceiling", c.Limit, words, source)
	}
	printWrapped(out, "  → ", "    ", effectWords[p.Effect]+": "+p.Why)
}

// printWindow writes one window's line: its label and limit, the words joined by commas and the source in
// parentheses, wrapped under the first.
func printWindow(out io.Writer, label, limit string, words []string, source string) {
	lead := fmt.Sprintf("  %-8s %-24s ", label, limit)
	text := strings.Join(words, ", ")
	if source != "" {
		text += " (" + source + ")"
	}
	printWrapped(out, lead, strings.Repeat(" ", len(lead)), text)
}

// effectWords says what each quota.Effect does to a Plan's models.
var effectWords = map[string]string{
	quota.EffectNone:    "nothing moves",
	quota.EffectFirst:   "its models go first, Roles may move up",
	quota.EffectGiveWay: "its models give way",
	quota.EffectOut:     "its models are out",
}

// readingWords says what a window's newest reading tells: how much is used and when it resets, and as source which
// Host read it how long ago and whether that is too old to count. A reading whose reset has passed says so instead
// of the share used and the reset.
func readingWords(r quota.Reading, stale bool, now time.Time) (words []string, source string) {
	passed := r.ResetPassed(now)
	switch {
	case passed:
		words = append(words, "reset passed, reading ignored")
	default:
		words = append(words, units.Pct(r.Used)+" used")
		if !r.ResetsAt.IsZero() {
			words = append(words, "resets "+fmtReset(r.ResetsAt))
		}
	}
	source = r.Host + ", " + fmtAgo(now, r.RecordedAt)
	if stale && !passed {
		source += ", stale"
	}
	return words, source
}
