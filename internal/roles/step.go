package roles

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/cookbook"
)

// The step Strategy keeps the members of a Pool fit for what a request asks, judged from the request's shape (no model
// reads its words) and the evidence the Cookbook keeps: saved Auditions per group and passing Exam reports. It only
// removes members it has evidence against; the Pool's own order decides among the rest.

// Class is what a step asks, from its shape. The names are the Audition groups', so a class means the same in the
// sampler, in a saved Audition and at request time.
type Class string

const (
	ToolShort  Class = "tool-short"
	ToolLong   Class = "tool-long"
	ReplyShort Class = "reply-short"
	ReplyLong  Class = "reply-long"
)

// ShortTokens is the context below which a step is short: the Audition sampler's default.
const ShortTokens = 100_000

// Shape is what a request shows of its step.
type Shape struct {
	Tools  bool // the request offers tools
	Tokens int  // its context, estimated high
}

// Classify is the Class of a request's Shape.
func Classify(s Shape) Class {
	switch {
	case s.Tools && s.Tokens < ShortTokens:
		return ToolShort
	case s.Tools:
		return ToolLong
	case s.Tokens < ShortTokens:
		return ReplyShort
	}
	return ReplyLong
}

// Fitness is what the evidence says of a member for a class.
type Fitness int

const (
	Unknown Fitness = iota // no evidence for the class
	Fit
	Unfit
)

// MemberEvidence is what the Cookbook holds on one Pool member: whether a passing Exam covers it, and its saved
// Auditions, fresh ones only.
type MemberEvidence struct {
	Exam       bool
	Auditions  []audition.Body
	ExamWhy    string
	Candidates []string
}

// Of is the member's Fitness for class: a passing Exam makes it fit for every class; otherwise a saved Audition with at
// least min judged pairs in the class's group says fit when it tied or won SaveMinPct of them, unfit when it did not.
// The reason is a sentence for a record.
func (e MemberEvidence) Of(class Class, min int) (Fitness, string) {
	if e.Exam {
		return Fit, e.ExamWhy
	}
	best := Unknown
	why := "no saved Audition with " + fmt.Sprint(min) + " judged pairs in " + string(class)
	for _, b := range e.Auditions {
		t, ok := b.Groups[string(class)]
		if !ok || t.N < min {
			continue
		}
		wins := t.Win + t.Tie
		if 100*wins >= audition.SaveMinPct*t.N {
			return Fit, fmt.Sprintf("Audition: %d of %d pairs won or tied in %s", wins, t.N, class)
		}
		best, why = Unfit, fmt.Sprintf("Audition: %d of %d pairs won or tied in %s", wins, t.N, class)
	}
	return best, why
}

// StepDecision is what the step Strategy did to one request.
type StepDecision struct {
	Class   Class
	Dropped []string // the members it dropped, or in shadow would drop, in Pool order
	Shadow  bool
	NoneFit bool // it would have dropped every member, so it kept them all
}

// Step applies the step Strategy of pool to a request of Shape sh. members names the Pool's members as they are to be
// kept or dropped, with their evidence, in order; it returns which to keep (a slice of the same length) and the
// decision. In shadow it keeps all. It never keeps none.
func Step(pool cookbook.Pool, members []string, ev map[string]MemberEvidence, sh Shape) (keep []bool, d StepDecision) {
	_, shadow := pool.Step()
	d = StepDecision{Class: Classify(sh), Shadow: shadow}
	keep = make([]bool, len(members))
	drop := make([]bool, len(members))
	left := 0
	for i, m := range members {
		f, _ := ev[m].Of(d.Class, pool.MinVerdictsOrDefault())
		drop[i] = f == Unfit || f == Unknown && pool.Unknown == cookbook.UnknownDrop
		if !drop[i] {
			left++
		}
	}
	if left == 0 && len(members) > 0 {
		d.NoneFit = true
		for i := range drop {
			drop[i] = false
		}
	}
	for i, m := range members {
		keep[i] = !drop[i] || shadow
		if drop[i] {
			d.Dropped = append(d.Dropped, m)
		}
	}
	return keep, d
}

// StepEvidence reads the evidence for every member of the Pool called name from the Cookbook at cookbookDir, by the
// member's String: saved Auditions of the Roles the Pool serves, and a passing Exam of those Roles. A Role is one a
// Harness's roles.json points at the Pool, or the Pool's own name.
func StepEvidence(cat *cookbook.Catalog, cookbookDir, name string) map[string]MemberEvidence {
	pool := cat.Pools[name]
	type hr struct{ h, role string }
	var served []hr
	for h, rs := range cat.Roles {
		for role, p := range rs {
			if p == name {
				served = append(served, hr{h, role})
			}
		}
	}
	slices.SortFunc(served, func(a, b hr) int { return strings.Compare(a.h+"/"+a.role, b.h+"/"+b.role) })
	exams := map[string]string{} // member -> why, for those a passing Exam covers
	for _, s := range served {
		x := Examine(cat, cookbookDir, s.h, s.role, "")
		if x == nil {
			continue
		}
		for _, m := range x.Members {
			if m.InPool && (m.Status == ExamPassed || m.Status == ExamReference) {
				exams[m.Member] = fmt.Sprintf("Exam %s: %s", x.Exam, m.Why)
			}
		}
	}
	roleNames := []string{name}
	for _, s := range served {
		if !slices.Contains(roleNames, s.role) {
			roleNames = append(roleNames, s.role)
		}
	}
	out := map[string]MemberEvidence{}
	for _, m := range pool.Members {
		cand := inHarness("omp", m, cat.Plans)
		ev := MemberEvidence{Candidates: []string{cand}}
		ev.ExamWhy, ev.Exam = exams[m.String()]
		for _, role := range roleNames {
			if b, ok := readAudition(cookbookDir, role, cand); ok {
				ev.Auditions = append(ev.Auditions, b)
			}
		}
		out[m.String()] = ev
	}
	return out
}

// readAudition reads the saved Audition of candidate for role; ok is false when there is none, it cannot be read or
// it is stale.
func readAudition(cookbookDir, role, candidate string) (audition.Body, bool) {
	raw, err := os.ReadFile(filepath.Join(cookbookDir, filepath.FromSlash((audition.Body{Role: role, Candidate: candidate}).Path())))
	if err != nil {
		return audition.Body{}, false
	}
	var b audition.Body
	if json.Unmarshal(raw, &b) != nil || b.Stale {
		return audition.Body{}, false
	}
	return b, true
}

// StepRequest asks DecideStep to apply the step Strategy to a step of Shape, with the evidence read from CookbookDir.
type StepRequest struct {
	Shape       Shape
	CookbookDir string
	Evidence    func(pool string) map[string]MemberEvidence // nil reads CookbookDir
}

// apply runs Step over every member of pool and returns why each dropped member is dropped, by member.
func (r *StepRequest) apply(cat *cookbook.Catalog, name string, pool cookbook.Pool) (map[string]string, StepDecision) {
	var ev map[string]MemberEvidence
	switch {
	case r.Evidence != nil:
		ev = r.Evidence(name)
	case r.CookbookDir != "":
		ev = StepEvidence(cat, r.CookbookDir, name)
	}
	members := make([]string, len(pool.Members))
	for i, m := range pool.Members {
		members[i] = m.String()
	}
	// Step in shadow keeps everything; the drops it would make are what the reasons need.
	p := pool
	p.Strategies = []string{cookbook.StrategyStep}
	keep, d := Step(p, members, ev, r.Shape)
	why := map[string]string{}
	for i, m := range members {
		if !keep[i] {
			_, w := ev[m].Of(d.Class, pool.MinVerdictsOrDefault())
			why[m] = "step Strategy: unfit for " + string(d.Class) + " (" + w + ")"
		}
	}
	_, d.Shadow = pool.Step()
	return why, d
}

// Classes lists the Classes in the order reports show them.
var Classes = []Class{ToolShort, ToolLong, ReplyShort, ReplyLong}

// StepOrder is the order the evidence favours for the members of pool: the members fit for the most classes first, the
// Pool's own order among equals, and a member unfit for a class after those that are not. It returns the order, and a
// sentence for what moves ("" when the Pool's order already is it, or no member has evidence). It advises; it edits
// nothing.
func StepOrder(pool cookbook.Pool, name string, ev map[string]MemberEvidence) ([]string, string) {
	type scored struct {
		name       string
		fit, unfit int
		pos        int
	}
	ms := make([]scored, len(pool.Members))
	evidence := false
	for i, m := range pool.Members {
		ms[i] = scored{name: m.String(), pos: i}
		for _, c := range Classes {
			switch f, _ := ev[ms[i].name].Of(c, pool.MinVerdictsOrDefault()); f {
			case Fit:
				ms[i].fit++
				evidence = true
			case Unfit:
				ms[i].unfit++
				evidence = true
			}
		}
	}
	order := make([]string, len(ms))
	for i, m := range ms {
		order[i] = m.name
	}
	if !evidence {
		return order, ""
	}
	slices.SortStableFunc(ms, func(a, b scored) int {
		if a.unfit != b.unfit {
			return a.unfit - b.unfit
		}
		return b.fit - a.fit
	})
	for i, m := range ms {
		order[i] = m.name
	}
	cur := make([]string, len(pool.Members))
	for i, m := range pool.Members {
		cur[i] = m.String()
	}
	if slices.Equal(cur, order) {
		return order, ""
	}
	var parts []string
	for _, m := range ms {
		parts = append(parts, fmt.Sprintf("%s (fit for %d of %d classes, unfit for %d)", m.name, m.fit, len(Classes), m.unfit))
	}
	return order, fmt.Sprintf("saved Auditions and Exams favour this order for pool %s: %s", name, strings.Join(parts, "; "))
}
