package exam

import (
	"cmp"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Rule says when an Exam report passed and when the Steps made on its candidate online were poor.
type Rule struct {
	// PassCompletion is the completion rate, in the better of the report's Harness modes, a passing report reaches. The
	// Probe must have passed as well.
	PassCompletion float64 `json:"pass_completion"`
	// MinSteps is how many Steps a member needs online before its share says anything.
	MinSteps int `json:"min_steps"`
	// KeptFloor is the share of Steps the owner kept below which a member is poor online.
	KeptFloor float64 `json:"kept_floor"`
}

// DefaultRule passes a report at half its Attempts solved and judges a member from 20 Steps: poor online is fewer than
// 60 % of them kept (not overridden, not cancelled, not retried).
var DefaultRule = Rule{PassCompletion: 0.5, MinSteps: 20, KeptFloor: 0.6}

// Usage is how many Steps a Pool member got as one Role used it, and how many of them the owner kept.
type Usage struct {
	Role, Member string
	Steps, Kept  int
}

// Subject is a saved Exam report with its staleness, the empty string when it is fresh. When the Exam's bars.json holds
// a Bar for the report's Role and the report of the model it was measured against (Report.Reference) is saved too, the
// report passes by that Bar; else by the Rule.
type Subject struct {
	Report    Report
	Stale     string
	Bar       *Bar
	Reference *Report
}

// Calibration statuses.
const (
	StatusConfirmed   = "confirmed"   // the Exam passed and the member holds up online
	StatusContested   = "contested"   // the Exam passed, online poor: re-run the Exam and look at its Exercises
	StatusUnconfirmed = "unconfirmed" // the Exam passed, too few Steps online to tell
	StatusFailed      = "failed"      // the Exam did not pass
	StatusStale       = "stale"       // the report no longer describes the Exam or the candidate
)

// Calibration compares one Exam report with what the member did online over a window.
type Calibration struct {
	Exam      string `json:"exam"`
	Role      string `json:"role"`
	Candidate string `json:"candidate"`
	Status    string `json:"status"`
	// Passed says whether the report passed the Rule. Stale is why the report is stale, "" when it is fresh.
	Passed     bool    `json:"passed"`
	Stale      string  `json:"stale,omitempty"`
	Completion float64 `json:"completion_rate"` // of the better Harness mode
	Steps      int     `json:"steps"`
	Kept       int     `json:"kept"`
	Share      float64 `json:"kept_share"`
	// Look lists the Exercises the candidate did not solve in every Attempt, worst first: where to look first.
	Look []string `json:"look,omitempty"`
	// Next is the step to take for a contested report.
	Next string `json:"next,omitempty"`
}

// bestMode is the Harness mode of r with the highest completion rate.
func bestMode(r Report) (ModeReport, bool) {
	if len(r.Modes) == 0 {
		return ModeReport{}, false
	}
	return slices.MaxFunc(r.Modes, func(a, b ModeReport) int { return cmp.Compare(a.CompletionRate, b.CompletionRate) }), true
}

// Passed says whether r passed rule: its Probe passed, when it ran one, and its better mode completed enough.
func (rule Rule) Passed(r Report) bool {
	m, ok := bestMode(r)
	return ok && (r.Probe == nil || r.Probe.Pass) && m.CompletionRate >= rule.PassCompletion
}

// memberMatches says whether the Pool member names the model a report's candidate is: the same alias or model name,
// or a Plan member "plan:model" of that model ("anthropic/claude-x" is "anthropic:claude-x").
func memberMatches(member, candidate string) bool {
	if member == candidate {
		return true
	}
	if plan, model, ok := strings.Cut(candidate, "/"); ok {
		return member == plan+":"+model
	}
	return false
}

// Calibrate sets each report beside the Steps the owner made on its candidate as the report's Role: Steps of every
// member that names the candidate are added. A stale report is not judged. The result keeps the reports' order.
func Calibrate(rule Rule, subjects []Subject, usage []Usage) []Calibration {
	out := make([]Calibration, 0, len(subjects))
	for _, s := range subjects {
		r := s.Report
		c := Calibration{Exam: r.Exam, Role: r.Role, Candidate: r.Candidate, Stale: s.Stale, Passed: rule.Passed(r)}
		m, ok := bestMode(r)
		if s.Bar != nil && s.Reference != nil {
			v := Evaluate(r, *s.Reference, *s.Bar)
			c.Passed = v.Pass
			m, ok = r.Mode(v.Mode)
		}
		if ok {
			c.Completion = m.CompletionRate
			for _, e := range slices.SortedStableFunc(slices.Values(m.Exercises), func(a, b ExerciseResult) int {
				return cmp.Compare(a.Solved/float64(max(a.Attempts, 1)), b.Solved/float64(max(b.Attempts, 1)))
			}) {
				if e.Solved < float64(e.Attempts) && len(c.Look) < 5 {
					c.Look = append(c.Look, e.Exercise)
				}
			}
		}
		for _, u := range usage {
			if u.Role == r.Role && memberMatches(u.Member, r.Candidate) {
				c.Steps += u.Steps
				c.Kept += u.Kept
			}
		}
		if c.Steps > 0 {
			c.Share = float64(c.Kept) / float64(c.Steps)
		}
		switch {
		case c.Stale != "":
			c.Status = StatusStale
		case !c.Passed:
			c.Status = StatusFailed
		case c.Steps < rule.MinSteps:
			c.Status = StatusUnconfirmed
		case c.Share < rule.KeptFloor:
			c.Status = StatusContested
			c.Next = fmt.Sprintf("re-run the Exam: vesta exam attempt --candidate %s --exam %s, then exam grade and exam report --role %s --save",
				r.Candidate, r.Exam, r.Role)
		default:
			c.Status = StatusConfirmed
		}
		if c.Status != StatusContested {
			c.Look = nil
		}
		out = append(out, c)
	}
	return out
}

// Struggle is a Step of a known session that went wrong.
type Struggle struct {
	At      time.Time
	Session string
	Cwd     string
	Model   string
	Signals []string
}

// Proposal is an omp session that struggled in the repo of an Exam: the owner overrode, cancelled or retried its calls,
// or they failed. Its task, the commit it started at and the owner's own fix make an Exercise (`vesta exam add EXAM
// --session ID`), so the Exam follows what went wrong.
type Proposal struct {
	Exam    string         `json:"exam"`
	Repo    Repo           `json:"repo"`
	Session string         `json:"session"`
	Cwd     string         `json:"cwd"`
	Last    time.Time      `json:"last"`
	Signals map[string]int `json:"signals"`
	Models  []string       `json:"models"`
}

// within says whether dir is the repo's directory or inside it, by the path as given or with its symlinks resolved (a
// repo's Path is its top level as git prints it, which has none).
func within(dir string, repo Repo) bool {
	in := func(d string) bool {
		return repo.Path != "" && (d == repo.Path || strings.HasPrefix(d, strings.TrimSuffix(repo.Path, "/")+"/"))
	}
	if in(dir) {
		return true
	}
	real, err := filepath.EvalSymlinks(dir)
	return err == nil && in(real)
}

// Propose groups the struggles by session and keeps the sessions that ran inside one of repos, the repos of Exam name.
// Newest first.
func Propose(name string, repos []Repo, struggles []Struggle) []Proposal {
	var out []Proposal
	for _, s := range struggles {
		i := slices.IndexFunc(repos, func(r Repo) bool { return within(s.Cwd, r) })
		if i < 0 {
			continue
		}
		j := slices.IndexFunc(out, func(p Proposal) bool { return p.Session == s.Session })
		if j < 0 {
			out = append(out, Proposal{Exam: name, Repo: repos[i], Session: s.Session, Cwd: s.Cwd, Signals: map[string]int{}})
			j = len(out) - 1
		}
		p := &out[j]
		if s.At.After(p.Last) {
			p.Last = s.At
		}
		for _, sig := range s.Signals {
			p.Signals[sig]++
		}
		if s.Model != "" && !slices.Contains(p.Models, s.Model) {
			p.Models = append(p.Models, s.Model)
		}
	}
	slices.SortStableFunc(out, func(a, b Proposal) int { return b.Last.Compare(a.Last) })
	return out
}
