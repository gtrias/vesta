package roles

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/exam"
)

// What a member's saved Exam report says (ADR 0017): a fresh report that clears the Role's bar passed; one that does
// not, failed; none, or none to compare with, is missing; one the Exam or the candidate's launch has left behind is
// stale. The reference is the model the Role uses now, which the others are compared with.
const (
	ExamPassed    = "passed"
	ExamFailed    = "failed"
	ExamMissing   = "missing"
	ExamStale     = "stale"
	ExamReference = "reference"
)

// MemberExam is where one model stands against the Role's Exam: a member of the Role's Pool, or a candidate with a
// saved report that the Pool does not list.
type MemberExam struct {
	Member    string `json:"member"`    // as the Pool lists it; "" for a candidate outside it
	Candidate string `json:"candidate"` // the model the report names
	InPool    bool   `json:"in_pool"`
	Status    string `json:"status"`
	Why       string `json:"why"`
	// Completion is the candidate's completion rate in the mode the bar judges (strict), 0 to 1; nil with no fresh report.
	Completion *float64 `json:"completion,omitempty"`
}

// RoleExam is a Role's evidence from the Exam that covers it: a status per Pool member, and advice drawn from the
// reports. It advises and warns; it never edits a Pool (ADR 0013, 0017).
type RoleExam struct {
	Exam      string       `json:"exam"`
	Reference string       `json:"reference"`
	Members   []MemberExam `json:"members"`
	Advice    []string     `json:"advice"`
}

// Attach fills the Exam of each Choice whose Role an Exam covers, from the Cookbook at cookbookDir. A Role no Exam
// covers keeps none and, as before, its Pool's members need a saved Audition (Warnings).
func Attach(choices []Choice, cat *cookbook.Catalog, cookbookDir string) {
	if cat == nil {
		return
	}
	for i := range choices {
		choices[i].Exam = Examine(cat, cookbookDir, choices[i].Harness, choices[i].Role, choices[i].Current)
	}
}

// examCandidate is the name a member's Attempts ask the endpoint for, and so the name of its saved report: an Alias as
// it is, a Provider model as provider/model.
func examCandidate(h string, m cookbook.PoolMember, plans map[string]cookbook.Plan) string {
	if m.Alias != "" {
		return m.Alias
	}
	return inHarness(h, m, plans)
}

// examModel writes a model a Harness reports in the name its report carries: omp names an Alias vesta/alias, and may
// add a ":selector".
func examModel(model string) string {
	return strings.TrimPrefix(ompModel(model), "vesta/")
}

// Examine is the evidence for Harness h's Role role from the first Exam of the Cookbook that covers the Role (its
// bars.json names it, or it holds a saved report for it); nil when none does. current is the model the Role uses now:
// the reference the others are compared with, else the Pool's first member.
func Examine(cat *cookbook.Catalog, cookbookDir, h, role, current string) *RoleExam {
	poolName, ok := cat.Roles[h][role]
	if !ok {
		return nil
	}
	names, _ := exam.Names(cookbookDir)
	for _, name := range names {
		dir := exam.Path(cookbookDir, name)
		bars, berr := exam.LoadBars(dir)
		if berr == nil && !exam.Covers(dir, role, bars) {
			continue
		}
		if berr != nil && !exam.Covers(dir, role, exam.Bars{}) {
			continue
		}
		return examine(cat, cookbookDir, name, bars, berr, h, role, poolName, current)
	}
	return nil
}

func examine(cat *cookbook.Catalog, cookbookDir, name string, bars exam.Bars, barsErr error, h, role, poolName, current string) *RoleExam {
	pool := cat.Pools[poolName]
	type member struct{ label, candidate string }
	members := make([]member, len(pool.Members))
	for i, m := range pool.Members {
		members[i] = member{m.String(), examCandidate(h, m, cat.Plans)}
	}
	ref := examModel(current)
	refWhy := "the model the Role uses now"
	if ref == "" && len(members) > 0 {
		ref, refWhy = members[0].candidate, "the Pool's first member"
	}
	out := &RoleExam{Exam: name, Reference: ref, Members: []MemberExam{}, Advice: []string{}}
	unusable := func(why string) *RoleExam {
		for _, m := range members {
			e := MemberExam{Member: m.label, Candidate: m.candidate, InPool: true, Status: ExamMissing, Why: why}
			if m.candidate == ref {
				e.Status, e.Why = ExamReference, refWhy
			}
			out.Members = append(out.Members, e)
		}
		return out
	}
	e, err := exam.Load(exam.Path(cookbookDir, name))
	if err != nil {
		return unusable(fmt.Sprintf("Exam %s cannot be read: %v", name, err))
	}
	if barsErr != nil {
		return unusable(fmt.Sprintf("Exam %s: %v", name, barsErr))
	}
	all, err := exam.LoadReports(cookbookDir, name)
	if err != nil {
		return unusable(fmt.Sprintf("Exam %s: its reports cannot be read: %v", name, err))
	}
	bar := bars.Roles[role]
	reports := map[string]exam.Report{} // fresh reports of this Role, by candidate; stale ones by their why
	staleWhy := map[string]string{}
	for _, r := range all {
		if r.Role != role {
			continue
		}
		digest, _, derr := exam.LaunchDigest(cat, r.Candidate)
		if derr != nil {
			digest = "" // its launch is gone from this Host: only the Exam's hash can say
		}
		if why := r.Stale(e.Hash, digest); why != "" {
			staleWhy[r.Candidate] = why
			continue
		}
		reports[r.Candidate] = r
	}
	refReport, haveRef := reports[ref]
	refMissing := ""
	switch {
	case haveRef:
	case staleWhy[ref] != "":
		refMissing = fmt.Sprintf("the reference %s has a stale report in Exam %s (%s): measure it again to compare with", ref, name, staleWhy[ref])
	default:
		refMissing = fmt.Sprintf("the reference %s has no saved report in Exam %s to compare with", ref, name)
	}
	listed := map[string]bool{}
	var passing []ranked
	for i, m := range members {
		listed[m.candidate] = true
		e := MemberExam{Member: m.label, Candidate: m.candidate, InPool: true}
		r, have := reports[m.candidate]
		if have {
			if mode, ok := r.ModeOf(); ok {
				c := mode.CompletionRate
				e.Completion = &c
			}
		}
		switch {
		case m.candidate == ref:
			e.Status, e.Why = ExamReference, refWhy
			if haveRef {
				if mode, ok := refReport.ModeOf(); ok {
					passing = append(passing, ranked{i, m.candidate, mode, refReport.Local})
				}
			}
		case !have && staleWhy[m.candidate] != "":
			e.Status, e.Why = ExamStale, fmt.Sprintf("its saved report in Exam %s is stale: %s", name, staleWhy[m.candidate])
		case !have:
			e.Status, e.Why = ExamMissing, fmt.Sprintf("no saved report in Exam %s: vesta exam probe, attempt, grade, then report --save", name)
		case refMissing != "":
			e.Status, e.Why = ExamMissing, refMissing
		default:
			v := exam.Evaluate(r, refReport, bar)
			if v.Pass {
				e.Status, e.Why = ExamPassed, fmt.Sprintf("clears the bar of Exam %s", name)
				mode, _ := r.Mode(v.Mode)
				passing = append(passing, ranked{i, m.candidate, mode, r.Local})
			} else {
				e.Status, e.Why = ExamFailed, strings.Join(v.Why, "; ")
			}
			out.Advice = append(out.Advice, memberAdvice(r, refReport, v, e, poolName))
		}
		out.Members = append(out.Members, e)
	}
	// Candidates with a fresh report that the Pool does not list.
	for _, r := range all {
		if r.Role != role || listed[r.Candidate] || r.Candidate == ref {
			continue
		}
		rep, have := reports[r.Candidate]
		if !have {
			continue
		}
		e := MemberExam{Candidate: r.Candidate}
		if mode, ok := rep.ModeOf(); ok {
			c := mode.CompletionRate
			e.Completion = &c
		}
		if refMissing != "" {
			e.Status, e.Why = ExamMissing, refMissing
			out.Members = append(out.Members, e)
			continue
		}
		v := exam.Evaluate(rep, refReport, bar)
		if v.Pass {
			e.Status, e.Why = ExamPassed, fmt.Sprintf("clears the bar of Exam %s", name)
		} else {
			e.Status, e.Why = ExamFailed, strings.Join(v.Why, "; ")
		}
		out.Advice = append(out.Advice, memberAdvice(rep, refReport, v, e, poolName))
		out.Members = append(out.Members, e)
	}
	if line := orderAdvice(passing, poolName); line != "" {
		out.Advice = append(out.Advice, line)
	}
	return out
}

// pct writes a completion rate as the advice lines do.
func pct(v float64) string { return fmt.Sprintf("%.0f %%", v*100) }

// costWords writes what a solved task cost in a mode's report: no quota and GPU-seconds for a local model, API-equivalent
// dollars for a Provider model, "nothing solved" when it solved none.
func costWords(m exam.ModeReport, local bool) string {
	switch {
	case local && m.GPUPerSolved != nil:
		return fmt.Sprintf("no quota, %.0f GPU-seconds per solved task", *m.GPUPerSolved)
	case local:
		return "no quota, nothing solved"
	case m.CostPerSolvedUSD != nil:
		return fmt.Sprintf("$%.2f per solved task (API-equivalent)", *m.CostPerSolvedUSD)
	}
	return "nothing solved"
}

// memberAdvice is the advice line for one candidate with a fresh report: what it solves against the reference, at what
// cost, and what to do with it.
func memberAdvice(r, ref exam.Report, v exam.BarResult, e MemberExam, pool string) string {
	m, _ := r.Mode(v.Mode)
	rm, _ := ref.Mode(v.Mode)
	line := fmt.Sprintf("%s solves %s against the reference %s's %s, %s", e.Candidate, pct(m.CompletionRate), ref.Candidate,
		pct(rm.CompletionRate), costWords(m, r.Local))
	switch {
	case v.Pass && !e.InPool:
		return line + ": add as last member of pool " + pool
	case v.Pass:
		return line + ": passes the bar"
	case e.InPool:
		line += ": below the bar (" + strings.Join(v.Why, "; ") + "): consider dropping it from pool " + pool
	default:
		line += ": below the bar (" + strings.Join(v.Why, "; ") + "): keep it out of pool " + pool
	}
	if v.ForgivingOnly {
		line += "; it passes in forgiving mode, so a Dialect or chat template fix would admit it"
	}
	return line
}

// ranked is a member of the Pool that clears the bar (or is the reference), with the report's figures.
type ranked struct {
	pos   int // its place in the Pool
	name  string
	mode  exam.ModeReport
	local bool
}

// orderAdvice says which of the members that passed, and the reference, goes first: the cheapest per solved task. ""
// when the first of them in the Pool's order already is the cheapest, or fewer than two have reports. It advises a
// change of order; the Strategies still apply in the Pool's order (ADR 0013), so quota rules are not overridden.
func orderAdvice(passing []ranked, pool string) string {
	if len(passing) < 2 {
		return ""
	}
	best := slices.MinFunc(passing, func(a, b ranked) int {
		return cmp.Or(exam.CostRank(a.mode, b.mode), cmp.Compare(a.pos, b.pos))
	})
	first := passing[0]
	if best.pos == first.pos {
		return ""
	}
	return fmt.Sprintf("list %s ahead of %s in pool %s: it solves a task at %s, against %s", best.name, first.name, pool,
		costWords(best.mode, best.local), costWords(first.mode, first.local))
}
