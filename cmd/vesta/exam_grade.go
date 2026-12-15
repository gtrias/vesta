package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/exam"
)

type examGradeOptions struct {
	name, attempts, judge string
	checkTimeout          int
	judgeTimeout          int
	seed                  uint64
	confirmQuota, force   bool
}

func examGradeFlags() (*flag.FlagSet, *examGradeOptions) {
	o := &examGradeOptions{}
	fs := newFlagSet("exam grade")
	fs.StringVar(&o.name, "exam", "main", "the Exam's `NAME`")
	fs.StringVar(&o.attempts, "attempts", "-", "the `FILE` of Attempts that `vesta exam attempt --json` wrote, or - for standard input")
	fs.StringVar(&o.judge, "judge", "", "the judge `MODEL`, of another family and Provider than every candidate: provider/model or vesta/ALIAS (required unless every Exercise is test-graded)")
	fs.BoolVar(&o.confirmQuota, "confirm-quota", false, "say that spending the quota of the judge's Plan is agreed; a Plan model is never used without it")
	fs.BoolVar(&o.force, "force", false, "grade even when the judge's Plan is ahead of Pace or out")
	fs.IntVar(&o.checkTimeout, "check-timeout", int(exam.DefaultCheckTimeout/time.Second), "an Exercise's check may take this many `SECONDS`")
	fs.IntVar(&o.judgeTimeout, "judge-timeout", 600, "one judge call may take this many `SECONDS`")
	fs.Uint64Var(&o.seed, "seed", 0, "`SEED` of the random judge-graded sample of the human-check list (default: the time; the output names it)")
	return fs, o
}

// examJudge is the judge a model name stands for; tests replace it.
var examJudge = func(model string, timeout time.Duration) exam.Judge {
	return exam.OmpJudge{Omp: ompBinary, Name: model, Timeout: timeout}
}

// examGradeReply is what `exam grade` prints with --json.
type examGradeReply struct {
	Exam    string        `json:"exam"`
	Version int           `json:"version"`
	Hash    string        `json:"hash"`
	Judge   string        `json:"judge,omitempty"`
	Seed    uint64        `json:"seed"`
	Grades  []exam.Grade  `json:"grades"`
	Review  []exam.Review `json:"human_check"`
	Spent   float64       `json:"judge_cost_usd,omitempty"`
}

// examGrade grades the Attempts of a run of `exam attempt` against the Exam's Exercises: by the Exercise's check where
// it has one, by a judge of another family otherwise, and lists what a human should look at.
func examGrade(args []string, out io.Writer) error {
	fs, o := examGradeFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("exam", "grade", err.Error())
	}
	switch {
	case fs.NArg() != 0:
		return usageWhy("exam", "grade", fmt.Sprintf("unexpected arguments %q", fs.Args()))
	case !exam.ValidName(o.name):
		return usageWhy("exam", "grade", fmt.Sprintf("--exam %q: use lowercase letters, digits and -", o.name))
	case o.checkTimeout < 1 || o.judgeTimeout < 1:
		return usageWhy("exam", "grade", "--check-timeout and --judge-timeout must be positive")
	}
	attempts, err := readAttempts(o.attempts)
	if err != nil {
		return err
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
	exercises := map[string]exam.Exercise{}
	needJudge := false
	for _, a := range attempts {
		x, ok := exercises[a.Exercise]
		if !ok {
			if x, err = exam.LoadExercise(dir, a.Exercise); errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("the Exam %s has no Exercise %q (an Attempt of another Exam?)", o.name, a.Exercise)
			} else if err != nil {
				return err
			}
			exercises[a.Exercise] = x
		}
		needJudge = needJudge || x.Graded != exam.GradedTests || x.Check == nil
	}
	if needJudge && o.judge == "" {
		return usageWhy("exam", "grade", "--judge is required: some Exercises are judge-graded (a model of another family than the candidate, "+
			"e.g. anthropic/claude-sonnet-5-5; a Plan model also needs --confirm-quota)")
	}
	g := exam.Grader{CheckTimeout: time.Duration(o.checkTimeout) * time.Second}
	if o.judge != "" {
		if err := checkExamJudge(o, attempts); err != nil {
			return err
		}
		g.Judge = examJudge(o.judge, time.Duration(o.judgeTimeout)*time.Second)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	reply := examGradeReply{Exam: e.Name, Version: e.Version, Hash: e.Hash, Judge: o.judge, Seed: o.seed, Grades: []exam.Grade{}}
	if reply.Seed == 0 {
		reply.Seed = uint64(time.Now().UnixNano())
	}
	for _, a := range attempts {
		gr, err := g.Grade(ctx, exercises[a.Exercise], a)
		if err != nil {
			if ctx.Err() != nil {
				err = errors.New("interrupted")
			}
			finishGrades(out, &reply)
			return fmt.Errorf("stopped after %d of %d Attempts: %w", len(reply.Grades), len(attempts), err)
		}
		reply.Grades = append(reply.Grades, gr)
		if gr.Judge != nil {
			reply.Spent += gr.Judge.CostUSD
		}
		if !jsonOut {
			printWrapped(out, gradeHead(gr), "      ", gradeDetail(gr))
		}
	}
	return finishGrades(out, &reply)
}

// finishGrades adds the human-check list to reply and prints it (all of it with --json, else the list and a total).
func finishGrades(out io.Writer, r *examGradeReply) error {
	r.Review = exam.HumanCheck(r.Grades, r.Seed)
	if r.Review == nil {
		r.Review = []exam.Review{}
	}
	if jsonOut {
		return printJSON(out, r)
	}
	var solved float64
	ungraded := 0
	for _, g := range r.Grades {
		solved += g.Solved
		if g.Ungraded() {
			ungraded++
		}
	}
	line := fmt.Sprintf("%d Attempts graded, %.1f solved (a partial counts half)", len(r.Grades), solved)
	if ungraded > 0 {
		line += fmt.Sprintf(", %d ungraded (counted as failed)", ungraded)
	}
	if r.Spent > 0 {
		line += fmt.Sprintf("; the judge cost $%.2f API-equivalent", r.Spent)
	}
	fmt.Fprintln(out, line)
	if len(r.Review) == 0 {
		fmt.Fprintln(out, "nothing for a human to check")
		return nil
	}
	fmt.Fprintf(out, "human check (%d; sample seed %d):\n", len(r.Review), r.Seed)
	for _, v := range r.Review {
		fmt.Fprintf(out, "  %-24s %-9s #%d  %s: %s\n", v.Exercise, v.Mode, v.Attempt, v.Model, v.Why)
	}
	return nil
}

func gradeHead(g exam.Grade) string {
	return fmt.Sprintf("  %-24s %-9s #%d  %-5s %.1f  ", g.Exercise, g.Mode, g.Attempt, g.Graded, g.Solved)
}

// gradeDetail says in a sentence how an Attempt was graded.
func gradeDetail(g exam.Grade) string {
	var s string
	switch {
	case g.Tests != nil && g.Tests.Passed:
		s = "the check passed."
	case g.Tests != nil:
		s = "the check failed: " + errLine(g.Tests.Error, 80) + "."
	}
	if g.Judge != nil {
		if s != "" {
			s += " "
		}
		if g.Judge.Verdict == exam.VerdictUngraded {
			s += "the judge gave no valid verdict: " + errLine(g.Judge.Invalid, 80)
		} else {
			s += "judge " + g.Judge.Verdict + ": " + g.Judge.Reason
		}
	}
	if g.Disagree {
		s += " DISAGREE"
	}
	return s
}

func readAttempts(path string) ([]exam.Attempt, error) {
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	var attempts []exam.Attempt
	if err := json.Unmarshal(b, &attempts); err != nil {
		return nil, fmt.Errorf("--attempts %s: not the JSON array of `vesta exam attempt --json`: %w", path, err)
	}
	if len(attempts) == 0 {
		return nil, fmt.Errorf("--attempts %s holds no Attempts", path)
	}
	return attempts, nil
}

// checkExamJudge refuses a judge that is not a model this Host can ask, that shares a family or Provider with a candidate,
// or that spends a Plan's quota without --confirm-quota (or when the Plan is out of room, without --force).
func checkExamJudge(o *examGradeOptions, attempts []exam.Attempt) error {
	var candidates []string
	for _, a := range attempts {
		candidates = append(candidates, a.Model)
	}
	_, _, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	return checkJudgeModel(cat, o.judge, candidates, o.confirmQuota, o.force)
}

// checkJudgeModel is checkExamJudge over a catalog and the candidates' names.
func checkJudgeModel(cat *cookbook.Catalog, judge string, candidates []string, confirmQuota, force bool) error {
	for _, c := range candidates {
		if exam.SameFamily(judge, c) {
			return fmt.Errorf("--judge %s is of the family or Provider of the candidate %s: a judge must be another family "+
				"(next: vesta exam grade ... --judge MODEL of another family)", judge, c)
		}
	}
	if err := audition.CheckCandidate(cat, judge); err != nil {
		return err
	}
	plan, paid := audition.PlanOf(cat.Plans, judge)
	if !paid {
		return nil
	}
	if !confirmQuota {
		return fmt.Errorf("--judge %s spends the quota of Plan %s; a run that spends a Plan's quota needs your confirmation: add --confirm-quota",
			judge, plan)
	}
	if !force {
		if why, err := paceRefusal(cat, judge); err != nil {
			return err
		} else if why != "" {
			return fmt.Errorf("not grading with %s: %s; --force grades anyway", judge, why)
		}
	}
	return nil
}
