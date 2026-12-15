package exam

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/vestahq/vesta/internal/strictjson"
)

// Defaults of a Role's bar: the share of the reference's completion rate a candidate must reach, and the most silent
// stops it may make. The Probe's own floor (90 % accurate, no silent stop) is the report's Probe.Pass.
const (
	DefaultBarCompletion  = 0.85
	DefaultBarSilentRate  = 0.05
	barsFile              = "bars.json"
	maxBarCompletionShare = 2.0
)

// Bar is what a candidate's Exam report must show to join a Role's Pool: its Probe passed, its completion rate at
// least Completion of the reference's, its silent-stop rate at most SilentStops. Cost per solved task is not part of
// it: it orders the members that pass, it never excludes one (Genar's decision 3). A field left out takes its default.
type Bar struct {
	Completion  *float64 `json:"completion,omitempty"`   // share of the reference's completion rate, 0 to 2
	SilentStops *float64 `json:"silent_stops,omitempty"` // the most silent stops per turn, 0 to 1
}

// MinCompletion is the share of the reference's completion rate the bar asks for.
func (b Bar) MinCompletion() float64 {
	if b.Completion == nil {
		return DefaultBarCompletion
	}
	return *b.Completion
}

// MaxSilentRate is the silent-stop rate the bar allows.
func (b Bar) MaxSilentRate() float64 {
	if b.SilentStops == nil {
		return DefaultBarSilentRate
	}
	return *b.SilentStops
}

// Bars is an Exam's bars.json: the Roles the Exam is the evidence for, each with its bar. A Role listed with an empty
// bar takes the defaults.
type Bars struct {
	Roles map[string]Bar `json:"roles"`
}

// Validate checks the numbers and the Role names of b.
func (b Bars) Validate() error {
	for role, bar := range b.Roles {
		if !ValidName(role) {
			return fmt.Errorf("role %q is not a valid Role name", role)
		}
		if c := bar.Completion; c != nil && (math.IsNaN(*c) || *c < 0 || *c > maxBarCompletionShare) {
			return fmt.Errorf("role %s: completion %v is not a share of the reference's rate between 0 and %v", role, *c, maxBarCompletionShare)
		}
		if s := bar.SilentStops; s != nil && (math.IsNaN(*s) || *s < 0 || *s > 1) {
			return fmt.Errorf("role %s: silent_stops %v is not a rate between 0 and 1", role, *s)
		}
	}
	return nil
}

// LoadBars reads bars.json of the Exam at dir; an Exam with none has no Roles of its own (nil, no error).
func LoadBars(dir string) (Bars, error) {
	path := filepath.Join(dir, barsFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Bars{}, nil
	}
	if err != nil {
		return Bars{}, err
	}
	var bars Bars
	if err := strictjson.Decode(b, &bars); err != nil {
		return Bars{}, fmt.Errorf("%s: %w", path, err)
	}
	if err := bars.Validate(); err != nil {
		return Bars{}, fmt.Errorf("%s: %w", path, err)
	}
	return bars, nil
}

// Names lists the Exams of the Cookbook at cookbookDir, sorted; a Cookbook with none lists none.
func Names(cookbookDir string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(cookbookDir, "vesta", "exams"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() && ValidName(e.Name()) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// Covers reports whether the Exam at dir is the evidence for Role role: bars.json names it, or the Exam holds a saved
// report for it.
func Covers(dir, role string, bars Bars) bool {
	if _, ok := bars.Roles[role]; ok {
		return true
	}
	m, _ := filepath.Glob(filepath.Join(dir, "reports", role, "*.json"))
	return len(m) > 0
}

// BarResult is how a candidate's report stands against a bar.
type BarResult struct {
	Pass bool
	Mode string // the Harness mode judged: strict when the report has it
	// Why lists, when Pass is false, each bar missed, in words.
	Why []string
	// ForgivingOnly is set when the report fails in strict mode and would pass in forgiving mode: the model is
	// badly parsed rather than poor, a Dialect or template fix.
	ForgivingOnly bool
}

// ModeOf picks the Harness mode the bar is judged on: strict, the Harness as it is, else the first the report has.
func (r Report) ModeOf() (ModeReport, bool) {
	if i := slices.IndexFunc(r.Modes, func(m ModeReport) bool { return m.Mode == ModeStrict }); i >= 0 {
		return r.Modes[i], true
	}
	if len(r.Modes) > 0 {
		return r.Modes[0], true
	}
	return ModeReport{}, false
}

// Mode returns the report's ModeReport for mode.
func (r Report) Mode(mode string) (ModeReport, bool) {
	i := slices.IndexFunc(r.Modes, func(m ModeReport) bool { return m.Mode == mode })
	if i < 0 {
		return ModeReport{}, false
	}
	return r.Modes[i], true
}

// Evaluate judges candidate against bar, with reference's report of the same Exam to compare completion with. The
// numbers are the strict mode's, as the Harness runs; a report that fails there and passes in forgiving mode says so.
func Evaluate(candidate, reference Report, bar Bar) BarResult {
	m, ok := candidate.ModeOf()
	if !ok {
		return BarResult{Why: []string{"the report holds no Harness mode"}}
	}
	ref, _ := reference.Mode(m.Mode)
	v := BarResult{Mode: m.Mode, Why: judge(candidate.Probe, m, ref, bar)}
	v.Pass = len(v.Why) == 0
	if !v.Pass && m.Mode == ModeStrict {
		if f, ok := candidate.Mode(ModeForgiving); ok {
			rf, _ := reference.Mode(ModeForgiving)
			v.ForgivingOnly = len(judge(candidate.Probe, f, rf, bar)) == 0
		}
	}
	return v
}

func judge(p *ProbeSummary, m, ref ModeReport, bar Bar) []string {
	var why []string
	switch {
	case p == nil:
		why = append(why, "the report has no Probe result")
	case !p.Pass:
		why = append(why, fmt.Sprintf("the Probe failed (%.0f %% of calls right, %d silent stops)", p.Accuracy*100, p.Silent))
	}
	if m.SilentRate > bar.MaxSilentRate() {
		why = append(why, fmt.Sprintf("silent stops on %.1f %% of turns, over the bar's %.1f %%", m.SilentRate*100, bar.MaxSilentRate()*100))
	}
	if floor := bar.MinCompletion() * ref.CompletionRate; m.CompletionRate < floor {
		why = append(why, fmt.Sprintf("completes %.0f %% against the reference's %.0f %%, under the bar's %.0f %% of it",
			m.CompletionRate*100, ref.CompletionRate*100, bar.MinCompletion()*100))
	}
	return why
}

// CostRank orders the reports of members that passed: the cheapest per solved task first, by quota or API-equivalent
// dollars (a local model costs none), then GPU-seconds, then the higher completion. Nothing solved is infinite.
func CostRank(a, b ModeReport) int {
	return cmp.Or(
		cmpCost(a.CostPerSolvedUSD, b.CostPerSolvedUSD),
		cmpCost(a.GPUPerSolved, b.GPUPerSolved),
		cmp.Compare(b.CompletionRate, a.CompletionRate),
	)
}

// cmpCost compares two costs per solved task; nil is infinite.
func cmpCost(a, b *float64) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1
	case b == nil:
		return -1
	}
	return cmp.Compare(*a, *b)
}
