package roles

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/exam"
)

func fptr(v float64) *float64 { return &v }

// examCookbook is a Cookbook directory with Exam main (one Exercise) and the given bars.json, returning the Exam.
func examCookbook(t *testing.T, bars string) (string, exam.Exam) {
	t.Helper()
	dir := t.TempDir()
	e, _, err := exam.Save(exam.Path(dir, "main"), "main", []exam.Exercise{{ID: "a", Kind: exam.KindFix, Graded: "tests"}}, warnNow, false)
	if err != nil {
		t.Fatal(err)
	}
	if bars != "" {
		if err := os.WriteFile(filepath.Join(exam.Path(dir, "main"), "bars.json"), []byte(bars), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, e
}

// saveReport writes a report of candidate for Role default, fresh against e unless hash says otherwise.
func saveReport(t *testing.T, cat *cookbook.Catalog, dir string, e exam.Exam, candidate string, hash string, probe bool, m exam.ModeReport, local bool) {
	t.Helper()
	digest, _, err := exam.LaunchDigest(cat, candidate)
	if err != nil {
		t.Fatal(err)
	}
	m.Mode = exam.ModeStrict
	r := exam.Report{Exam: "main", Version: e.Version, Hash: hash, Role: "default", Candidate: candidate, LaunchDigest: digest,
		Local: local, Harness: "omp 1", At: warnNow, Modes: []exam.ModeReport{m},
		Probe: &exam.ProbeSummary{Ran: 20, Passed: 20, Accuracy: 1, Pass: probe}}
	b, err := r.File()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, filepath.FromSlash(r.Path()))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func statuses(x *RoleExam) map[string]string {
	out := map[string]string{}
	for _, m := range x.Members {
		out[m.Candidate] = m.Status
	}
	return out
}

// The Pool default lists opus (the reference: first, Role uses none now), sonnet and the Alias inkling.
func TestExamineStatusPerMember(t *testing.T) {
	cat := warnCatalog(t)
	dir, e := examCookbook(t, `{"roles": {"default": {}}}`)
	ref := exam.ModeReport{CompletionRate: 0.8, CostPerSolvedUSD: fptr(0.5)}
	saveReport(t, cat, dir, e, "anthropic/opus", e.Hash, true, ref, false)
	saveReport(t, cat, dir, e, "anthropic/sonnet", "old-hash", true, exam.ModeReport{CompletionRate: 0.8}, false)
	// inkling has no report; stray is not in the Pool and clears the bar; weak is not in the Pool and fails it.
	saveReport(t, cat, dir, e, "stray", e.Hash, true, exam.ModeReport{CompletionRate: 0.71, CostPerSolvedUSD: fptr(0), GPUPerSolved: fptr(31)}, true)
	saveReport(t, cat, dir, e, "weak", e.Hash, true, exam.ModeReport{CompletionRate: 0.2}, true)

	x := Examine(cat, dir, "omp", "default", "")
	if x == nil || x.Exam != "main" || x.Reference != "anthropic/opus" {
		t.Fatalf("Examine = %+v", x)
	}
	want := map[string]string{"anthropic/opus": ExamReference, "anthropic/sonnet": ExamStale, "inkling": ExamMissing,
		"stray": ExamPassed, "weak": ExamFailed}
	got := statuses(x)
	for c, s := range want {
		if got[c] != s {
			t.Errorf("%s: status %q, want %q (members %+v)", c, got[c], s, x.Members)
		}
	}
	adv := strings.Join(x.Advice, "\n")
	for _, w := range []string{
		"stray solves 71 % against the reference anthropic/opus's 80 %, no quota, 31 GPU-seconds per solved task: add as last member of pool default",
		"weak solves 20 %", "keep it out of pool default",
	} {
		if !strings.Contains(adv, w) {
			t.Errorf("advice lacks %q:\n%s", w, adv)
		}
	}
}

func TestExamineNilWithoutAnExamForTheRole(t *testing.T) {
	cat := warnCatalog(t)
	dir, _ := examCookbook(t, `{"roles": {"task": {}}}`)
	if x := Examine(cat, dir, "omp", "default", ""); x != nil {
		t.Fatalf("Examine = %+v for a Role the Exam's bars do not name and no report covers", x)
	}
	if x := Examine(cat, t.TempDir(), "omp", "default", ""); x != nil {
		t.Fatalf("Examine = %+v on a Cookbook with no Exam", x)
	}
}

func TestExamineReferenceIsWhatTheRoleUsesNow(t *testing.T) {
	cat := warnCatalog(t)
	dir, e := examCookbook(t, `{"roles": {"default": {"completion": 0.9}}}`)
	saveReport(t, cat, dir, e, "anthropic/sonnet", e.Hash, true, exam.ModeReport{CompletionRate: 0.8}, false)
	// the reference is what the Role uses now, even though it is not the Pool's first member
	saveReport(t, cat, dir, e, "inkling", e.Hash, false, exam.ModeReport{CompletionRate: 0.9, SilentRate: 0}, true)
	x := Examine(cat, dir, "omp", "default", "vesta/inkling:auto")
	if x.Reference != "inkling" {
		t.Fatalf("reference = %q, want inkling (vesta/ and :selector stripped)", x.Reference)
	}
	st := statuses(x)
	if st["inkling"] != ExamReference || st["anthropic/sonnet"] != ExamFailed || st["anthropic/opus"] != ExamMissing {
		t.Fatalf("statuses = %v", st)
	}
	for _, m := range x.Members {
		if m.Candidate == "anthropic/sonnet" && !strings.Contains(m.Why, "completes 80 % against the reference's 90 %") {
			t.Errorf("why = %q", m.Why)
		}
	}
}

func TestExamineNoReferenceReportMeansMissing(t *testing.T) {
	cat := warnCatalog(t)
	dir, e := examCookbook(t, `{"roles": {"default": {}}}`)
	saveReport(t, cat, dir, e, "anthropic/sonnet", e.Hash, true, exam.ModeReport{CompletionRate: 0.8}, false)
	x := Examine(cat, dir, "omp", "default", "")
	for _, m := range x.Members {
		if m.Candidate == "anthropic/sonnet" && (m.Status != ExamMissing || !strings.Contains(m.Why, "reference anthropic/opus has no saved report")) {
			t.Fatalf("sonnet: %+v", m)
		}
	}
}

func TestExamineAdvisesTheCheapestFirst(t *testing.T) {
	cat := warnCatalog(t)
	dir, e := examCookbook(t, `{"roles": {"default": {}}}`)
	saveReport(t, cat, dir, e, "anthropic/opus", e.Hash, true, exam.ModeReport{CompletionRate: 0.8, CostPerSolvedUSD: fptr(0.5)}, false)
	saveReport(t, cat, dir, e, "inkling", e.Hash, true, exam.ModeReport{CompletionRate: 0.75, CostPerSolvedUSD: fptr(0), GPUPerSolved: fptr(40)}, true)
	x := Examine(cat, dir, "omp", "default", "")
	adv := strings.Join(x.Advice, "\n")
	if !strings.Contains(adv, "list inkling ahead of anthropic/opus in pool default: it solves a task at no quota, 40 GPU-seconds per solved task, against $0.50 per solved task") {
		t.Fatalf("no order advice:\n%s", adv)
	}
	// the reference already cheapest: no advice to reorder
	saveReport(t, cat, dir, e, "inkling", e.Hash, true, exam.ModeReport{CompletionRate: 0.75, CostPerSolvedUSD: fptr(2)}, false)
	if adv := strings.Join(Examine(cat, dir, "omp", "default", "").Advice, "\n"); strings.Contains(adv, "list ") {
		t.Fatalf("order advice when the first is cheapest:\n%s", adv)
	}
}

// An Exam that covers a Role replaces the Audition warning for it; a Role it does not cover keeps the old one.
func TestWarningsExamReplacesAuditionWarning(t *testing.T) {
	cat := warnCatalog(t)
	dir, e := examCookbook(t, `{"roles": {"default": {}}}`)
	saveReport(t, cat, dir, e, "anthropic/opus", e.Hash, true, exam.ModeReport{CompletionRate: 0.8}, false)
	saveReport(t, cat, dir, e, "anthropic/sonnet", e.Hash, true, exam.ModeReport{CompletionRate: 0.2}, false)
	got := strings.Join(Warnings(cat, allOmp(), nil, dir, warnNow), "\n")
	for _, want := range []string{
		`pool "default" member max:sonnet (omp Role default): exam failed:`,
		`pool "default" member inkling (omp Role default): exam missing: no saved report in Exam main`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("warnings lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Audition") {
		t.Errorf("an Exam covers Role default, yet:\n%s", got)
	}

	// Role task has no Exam: the Audition warning stays.
	c2 := warnCatalog(t)
	c2.Roles["omp"]["task"] = "default"
	got = strings.Join(Warnings(c2, allOmp(), nil, dir, warnNow), "\n")
	if !strings.Contains(got, "(omp Role task): no saved Audition") {
		t.Errorf("Role task has no Exam and keeps the Audition warning:\n%s", got)
	}
}

func TestAttachFillsOnlyCoveredRoles(t *testing.T) {
	cat := warnCatalog(t)
	dir, _ := examCookbook(t, `{"roles": {"default": {}}}`)
	cs := Recommend(cat, nil, nil)
	Attach(cs, cat, dir)
	for _, c := range cs {
		if (c.Role == "default" && c.Harness == "omp") != (c.Exam != nil) {
			t.Errorf("%s/%s: Exam = %v", c.Harness, c.Role, c.Exam)
		}
	}
}
