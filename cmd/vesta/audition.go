package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/units"
)

func init() {
	commands["audition"] = command{usage: auditionUsage, json: true, run: runAudition, flags: func(sub string) *flag.FlagSet {
		switch sub {
		case "sample":
			return auditionSampleFlags(&audition.SampleOptions{}, new(uint64))
		case "run":
			fs, _, _, _, _ := auditionRunFlags()
			return fs
		}
		return nil
	}}
}

const auditionUsage = `audition sample --role default|task [--n 15] [--days 14] [--seed 1] [--short 100000] [--max-context 420000] [--reference provider/model]
audition run --role ROLE --candidate provider/model [--force] [--timeout 900]
audition ls
audition save ROLE CANDIDATE
audition import DIR`

// auditionStore is the Host's Samples and answers. Tests replace it.
var auditionStore = func() *audition.Store {
	return &audition.Store{Dir: filepath.Join(config.DataDir(), "auditions")}
}

func runAudition(args []string, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("audition", "")
	}
	switch args[0] {
	case "sample":
		return auditionSample(args[1:], out)
	case "run":
		if jsonOut {
			return fmt.Errorf("audition run does not take --json: %w", errUsage)
		}
		return auditionRun(args[1:], out)
	case "ls":
		return auditionLs(args[1:], out)
	case "save":
		if len(args) != 3 {
			break
		}
		var reply struct {
			Commit    string `json:"commit"`
			PushError string `json:"push_error"`
		}
		if err := call(http.MethodPost, "/auditions/save", map[string]string{"role": args[1], "candidate": args[2]}, &reply); err != nil {
			return err
		}
		switch {
		case jsonOut:
			return printJSON(out, reply)
		case reply.Commit == "":
			fmt.Fprintln(out, "the Cookbook already holds this summary")
		default:
			fmt.Fprintf(out, "saved in commit %s\n", reply.Commit[:min(12, len(reply.Commit))])
		}
		if reply.PushError != "" {
			fmt.Fprintln(out, "not pushed: "+reply.PushError)
		}
		return nil
	case "import":
		if len(args) != 2 {
			break
		}
		dir, err := filepath.Abs(args[1])
		if err != nil {
			return err
		}
		var rep audition.ImportReport
		if err := call(http.MethodPost, "/auditions/import", map[string]string{"dir": dir}, &rep); err != nil {
			return err
		}
		if jsonOut {
			return printJSON(out, rep)
		}
		fmt.Fprintf(out, "imported %d samples, %d answers, %d verdicts\n", rep.Samples, rep.Answers, rep.Verdicts)
		return nil
	}
	return usageErr("audition", args[0])
}

// ompSessions is omp's sessions directory.
func ompSessions() (string, error) {
	home, err := clients.OmpHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "sessions"), nil
}

// auditionSample picks steps of omp's sessions for a Role, locally, not through the daemon.
func auditionSample(args []string, out io.Writer) error {
	o := audition.SampleOptions{}
	seed := new(uint64)
	fs := auditionSampleFlags(&o, seed)
	if err := fs.Parse(args); err != nil {
		return usageWhy("audition", "sample", err.Error())
	}
	if o.Role == "" {
		return usageWhy("audition", "sample", "--role is required")
	}
	if fs.NArg() != 0 {
		return usageWhy("audition", "sample", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	o.Seed = *seed
	var err error
	if o.Sessions, err = ompSessions(); err != nil {
		return err
	}
	if o.Reference == "" {
		homes, err := roles.ResolveHomes()
		if err != nil {
			return err
		}
		current, errs := roles.Current(homes)
		if o.Reference = current["omp"][o.Role]; o.Reference == "" {
			return fmt.Errorf("omp's config gives Role %s no model (%v): pass --reference", o.Role, errs)
		}
	}
	rep, err := auditionStore().SampleSessions(o)
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, rep)
	}
	fmt.Fprintf(out, "Role %s, reference %s\n", o.Role, o.Reference)
	for _, g := range rep.Groups {
		fmt.Fprintf(out, "%-13s %5d steps, %d picked\n", g.Group, g.Steps, g.Picked)
	}
	fmt.Fprintf(out, "%d samples in %s\n", rep.Picked, filepath.Join(auditionStore().Dir, "samples"))
	if rep.Picked == 0 {
		fmt.Fprintf(out, "next: vesta audition sample --role %s --days %d\n", o.Role, 2*o.Days)
	} else {
		fmt.Fprintf(out, "next: vesta audition run --role %s --candidate provider/model\n", o.Role)
	}
	return nil
}

// auditionSampleFlags defines the flags of audition sample into o and seed.
func auditionSampleFlags(o *audition.SampleOptions, seed *uint64) *flag.FlagSet {
	fs := flag.NewFlagSet("audition sample", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.Role, "role", "", "which `ROLE` to sample: default or task (required)")
	fs.IntVar(&o.N, "n", 15, "number of `SAMPLES` to pick")
	fs.IntVar(&o.Days, "days", 14, "leave out sessions older than this many `DAYS`")
	fs.Uint64Var(seed, "seed", 1, "shuffle `SEED`, a number: the same seed picks the same samples")
	fs.IntVar(&o.Short, "short", 100_000, "a context below this many `TOKENS` is short")
	fs.IntVar(&o.MaxContext, "max-context", 420_000, "skip steps with a context longer than this many `TOKENS`")
	fs.StringVar(&o.Reference, "reference", "", "sample the steps of this `PROVIDER/MODEL` (default: the model omp's config gives the Role)")
	return fs
}

// ompBinary is omp's executable for Auditions; tests replace it.
var ompBinary = "omp"

// auditionRunFlags defines the flags of audition run and returns where they are read.
func auditionRunFlags() (fs *flag.FlagSet, role, candidate *string, force *bool, timeout *int) {
	fs = flag.NewFlagSet("audition run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	role = fs.String("role", "", "whose Samples are answered: the `ROLE`, default or task (required)")
	candidate = fs.String("candidate", "", "the `PROVIDER/MODEL` that answers (required)")
	force = fs.Bool("force", false, "run even when the candidate's Plan is ahead of Pace or out")
	timeout = fs.Int("timeout", 900, "one answer may take this many `SECONDS`")
	return fs, role, candidate, force, timeout
}

// auditionRun has a candidate answer the Role's Samples it has not answered, through omp. It prints the estimated cost
// first and refuses when the candidate's Plan is ahead of Pace or its ceiling is full, unless --force.
func auditionRun(args []string, out io.Writer) error {
	fs, role, candidate, force, timeout := auditionRunFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("audition", "run", err.Error())
	}
	if *role == "" || *candidate == "" {
		return usageWhy("audition", "run", "--role and --candidate are required")
	}
	if fs.NArg() != 0 {
		return usageWhy("audition", "run", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	store := auditionStore()
	unlock, err := store.LockCandidate(*candidate)
	if err != nil {
		if errors.Is(err, audition.ErrCandidateBusy) {
			return fmt.Errorf("%w: wait for it to end, or run another candidate", err)
		}
		return err
	}
	defer unlock()
	todo, total, err := store.Todo(*role, *candidate)
	if err != nil {
		return err
	}
	if total == 0 {
		return fmt.Errorf("no samples for Role %s: vesta audition sample --role %s picks some (Roles are %s and %s)",
			*role, *role, audition.RoleDefault, audition.RoleTask)
	}
	_, _, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	if err := audition.CheckCandidate(cat, *candidate); err != nil {
		return err
	}
	if len(todo) == 0 {
		fmt.Fprintf(out, "nothing to run: %s has answered every sample of Role %s\n", *candidate, *role)
		fmt.Fprintln(out, "next: open the Roles view on this Host's web UI")
		return nil
	}
	fmt.Fprintf(out, "%d samples to answer, estimated cost $%.2f API-equivalent (what omp recorded for the reference)\n",
		len(todo), audition.Estimate(todo))
	if !*force {
		if why, err := paceRefusal(cat, *candidate); err != nil {
			return err
		} else if why != "" {
			return fmt.Errorf("not running %s: %s; --force runs it anyway", *candidate, why)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	runner := audition.Runner{Omp: ompBinary, Timeout: time.Duration(*timeout) * time.Second}
	var answered, failed, streak, rechecked int
	var spent float64
	for i, ix := range todo {
		x, ok, err := store.Sample(ix.ID)
		if err != nil || !ok {
			return fmt.Errorf("sample %s: %v", ix.ID, err)
		}
		if !*force && answered > 0 && answered%auditionRecheckEvery == 0 && answered != rechecked {
			rechecked = answered
			why, err := paceRefusal(cat, *candidate)
			if err != nil {
				return fmt.Errorf("stopped after %d answers: %w", answered, err)
			}
			if why != "" {
				finishAudition(store, out, answered, failed, spent)
				return fmt.Errorf("stopped after %d answers, %d left: %s; run again later, or --force", answered, len(todo)-i, why)
			}
		}
		a, err := runner.Ask(ctx, *candidate, x)
		if ctx.Err() != nil {
			return fmt.Errorf("interrupted after %d answers", answered)
		}
		if err != nil {
			failed++
			streak++
			fmt.Fprintf(out, "  [%d/%d] %s error: %s\n", i+1, len(todo), x.ID, errLine(err.Error(), 200))
			if streak >= auditionMaxFailures {
				finishAudition(store, out, answered, failed, spent)
				return fmt.Errorf("stopped after %d failures in a row, %d samples left; fix omp or the candidate, then run again",
					streak, len(todo)-i-1)
			}
			continue
		}
		streak = 0
		if err := store.PutAnswer(x.ID, a); err != nil {
			return err
		}
		answered++
		spent += a.CostUSD
		fmt.Fprintf(out, "  [%d/%d] %s %-12s %6.1fs\n", i+1, len(todo), x.ID, x.Group, float64(a.DurationMS)/1000)
	}
	if err := finishAudition(store, out, answered, failed, spent); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d samples failed; run again to retry them", failed)
	}
	fmt.Fprintln(out, "next: open the Roles view on this Host's web UI")
	return nil
}

// auditionMaxFailures is how many answers in a row may fail before audition run stops: omp or the candidate is down,
// and asking on only wastes time and the Plan's quota.
const auditionMaxFailures = 3

// auditionRecheckEvery is how many answers pass between two looks at the candidate's Plan, so a long run stops when
// its Plan falls behind Pace.
const auditionRecheckEvery = 5

// paceRefusal is why the candidate's Plan keeps an Audition from running now, asked of the daemon, or "" when it may
// run or no Plan pays for the candidate.
func paceRefusal(cat *cookbook.Catalog, candidate string) (string, error) {
	if _, paid := audition.PlanOf(cat.Plans, candidate); !paid {
		return "", nil
	}
	var plans control.PlansReply
	if err := call(http.MethodGet, "/plans?fleet=1", nil, &plans); err != nil {
		return "", err
	}
	return audition.Refusal(cat.Plans, plans.Plans, candidate), nil
}

// finishAudition learns the prices from the answers so far and prints the run's totals.
func finishAudition(store *audition.Store, out io.Writer, answered, failed int, spent float64) error {
	if answered > 0 {
		if err := store.LearnPrices(); err != nil {
			return err
		}
	}
	fmt.Fprintf(out, "%d answered, %d failed, $%.2f API-equivalent\n", answered, failed, spent)
	return nil
}

// errLine is the first line of s, cut to n bytes.
func errLine(s string, n int) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > n {
		s = s[:n] + "..."
	}
	return s
}

// auditionLs prints each Audition: its tally against the reference, medians, costs and what is left to judge.
func auditionLs(args []string, out io.Writer) error {
	if len(args) != 0 {
		return usageErr("audition", "ls")
	}
	var reply control.AuditionsReply
	if err := call(http.MethodGet, "/auditions", nil, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	if len(reply.Auditions) == 0 {
		fmt.Fprintln(out, "no Auditions")
		fmt.Fprintln(out, "next: "+auditionStart(auditionStore()))
		return nil
	}
	for _, a := range reply.Auditions {
		fmt.Fprintf(out, "%-8s %-32s vs %s\n", a.Role, a.Candidate, a.Reference)
		pct := 0.0
		if a.N > 0 {
			pct = float64(a.Win+a.Tie) / float64(a.N)
		}
		fmt.Fprintf(out, "         %d judged: %d win, %d tie, %d loss (%s tie or win), median %.0f s vs %.0f s, $%.2f vs $%.2f\n",
			a.N, a.Win, a.Tie, a.Loss, units.Pct(pct), a.MedianS.Candidate, a.MedianS.Reference, a.CostUSD.Candidate, a.CostUSD.Reference)
		if g, t, ok := a.Worst(); ok {
			fmt.Fprintf(out, "         worst %s %d/%d/%d (W/T/L)\n", g, t.Win, t.Tie, t.Loss)
		}
		var notes []string
		if a.Left > 0 {
			notes = append(notes, fmt.Sprintf("%d pairs left to judge", a.Left))
		}
		if a.Unpriced > 0 {
			notes = append(notes, fmt.Sprintf("%d steps unpriced: the candidate's cost is omp's real one there", a.Unpriced))
		}
		if a.Stale {
			notes = append(notes, "stale: the reference is no longer what the Role uses")
		}
		if a.Saved {
			notes = append(notes, "saved in the Cookbook")
		}
		if len(notes) > 0 {
			fmt.Fprintf(out, "         %s\n", strings.Join(notes, "; "))
		}
		switch {
		case a.Left > 0:
			fmt.Fprintln(out, "         next: open the Roles view on this Host's web UI")
		case a.Stale || a.Saved:
		case !a.WorthSaving():
			fmt.Fprintf(out, "         next: nothing to save: under %s tie or win\n", units.Pct(float64(audition.SaveMinPct)/100))
		default:
			fmt.Fprintf(out, "         next: vesta audition save %s %s\n", a.Role, a.Candidate)
		}
	}
	return nil
}

// auditionStart is the command that begins an Audition on this Host: run, with the flags it needs, when the store holds
// Samples (for the first Role that has some), else sample.
func auditionStart(store *audition.Store) string {
	idx, _ := store.Index()
	for _, role := range []string{audition.RoleDefault, audition.RoleTask} {
		if slices.ContainsFunc(idx, func(x audition.Sample) bool { return x.Role == role }) {
			return "vesta audition run --role " + role + " --candidate provider/model"
		}
	}
	return "vesta audition sample --role default"
}
