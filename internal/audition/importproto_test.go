package audition

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/telemetry"
)

// protoDir writes a tiny prototype directory: three samples (a bare group, default- and task-), their results and
// verdicts, one result with an error and one verdict that is a skip.
func protoDir(t *testing.T, verdictOfA string) string {
	t.Helper()
	dir := t.TempDir()
	w := func(rel, body string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sample := func(id, group, model string) string {
		return `{"id":"` + id + `","project":"-p","session":"/s/` + id + `.jsonl","entry":"e","group":"` + group + `",
"context_tokens":5000,"thinking":null,"tools":"read","task":"t","tail":"tl",
"transcript":"## User\nthe goal\n\n## Assistant\nok\n\n## User\nmore","reference":{"model":"` + model + `","text":"ref ` + id + `",
"cost":0.5,"usage":{"input":10,"output":20,"cacheRead":300,"cacheWrite":40,"totalTokens":370,
"cost":{"input":0.1,"output":0.2,"cacheRead":0.15,"cacheWrite":0.05,"total":0.5},"cttl":{"ephemeral1h":40}},"duration_ms":4200.5,"ttft_ms":null}}`
	}
	w("samples/0d78c2c788.json", sample("0d78c2c788", "tool-short", "anthropic/claude-opus-5-5"))
	w("samples/19638fbc94.json", sample("19638fbc94", "default-after-switch", "anthropic/claude-opus-5-5"))
	w("samples/196e6dd430.json", sample("196e6dd430", "task-reply-long", "anthropic/claude-haiku-5-5"))
	res := func(s, m, body string) {
		w("results/"+s+"__"+Slug(m)+".json", `{"sample":"`+s+`","model":"`+m+`",`+body+`}`)
	}
	res("0d78c2c788", "anthropic/claude-sonnet-5-5", `"text":"cand","usage":{"input":4,"output":50,"cacheRead":0,"cacheWrite":2000,"cost":{"input":0.01,"output":0.25,"cacheRead":0,"cacheWrite":0.49,"total":0.75}},"duration_ms":2000,"ttft_ms":100,"estimated_cost":0.1`)
	res("196e6dd430", "openai-codex/gpt-6.2-sol", `"text":"cand2","usage":null,"duration_ms":3000`)
	res("19638fbc94", "vesta/inkling", `"error":"boom"`)
	// 0d78c2c788 with sonnet: the candidate is B, so pick B is a win; 196e6dd430 with gpt: the candidate is B too.
	w("verdicts.jsonl",
		`{"sample":"0d78c2c788","model":"anthropic/claude-sonnet-5-5","pick":"B","verdict":"`+verdictOfA+`","note":"n","at":1796435018.5615819}`+"\n"+
			`{"sample":"196e6dd430","model":"openai-codex/gpt-6.2-sol","pick":"tie","verdict":"tie","note":"","at":1796435019.0}`+"\n"+
			`{"sample":"196e6dd430","model":"openai-codex/gpt-6.2-sol","pick":"skip","verdict":"","note":"","at":1796435020.0}`+"\n")
	return dir
}

func TestImportPrototypeMapsRolesGroupsAndAnswers(t *testing.T) {
	dir := protoDir(t, "candidate")
	tel, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Close()
	store := &Store{Dir: t.TempDir()}
	rep, err := store.ImportPrototype(dir, tel)
	if err != nil || rep != (ImportReport{Samples: 3, Answers: 2, Verdicts: 2}) {
		t.Fatalf("import = %+v, %v; want 3 samples, 2 answers (the error is no answer), 2 verdicts (a skip is none)", rep, err)
	}
	for id, want := range map[string][2]string{
		"0d78c2c788": {RoleDefault, "tool-short"}, "19638fbc94": {RoleDefault, "after-switch"}, "196e6dd430": {RoleTask, "reply-long"},
	} {
		x, ok, err := store.Sample(id)
		if err != nil || !ok || x.Role != want[0] || x.Group != want[1] {
			t.Errorf("sample %s = role %q group %q (%v, %v), want %v", id, x.Role, x.Group, ok, err, want)
		}
	}
	x, _, _ := store.Sample("0d78c2c788")
	wantRef, wantCand := use(10, 20, 300, 40, 0.1, 0.2, 0.15, 0.05), use(4, 50, 0, 2000, 0.01, 0.25, 0, 0.49)
	wantRef.Cost.Total, wantCand.Cost.Total = 0.5, 0.75 // as the files say, not the sum of the categories
	if x.Reference != (Answer{Model: "anthropic/claude-opus-5-5", Text: "ref 0d78c2c788", CostUSD: 0.5, DurationMS: 4200,
		Usage: wantRef}) ||
		x.Start != "## User\nthe goal" || x.Thinking != "" || x.ContextTokens != 5000 {
		t.Fatalf("sample = %+v", x)
	}
	answers, _ := store.Answers()
	got := answers[telemetry.VerdictKey{Sample: "0d78c2c788", Model: "anthropic/claude-sonnet-5-5"}]
	if got != (Answer{Model: "anthropic/claude-sonnet-5-5", Text: "cand", CostUSD: 0.75, DurationMS: 2000, TTFTMS: 100,
		Usage: wantCand}) {
		t.Fatalf("answer = %+v: cost is omp's usage.cost.total and the usage is kept", got)
	}
	prices, err := store.Prices()
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := prices.Price("anthropic/claude-sonnet-5-5", CatCacheWrite); !ok || math.Abs(p-245) > 1e-9 {
		t.Fatalf("sonnet cache-write price = %v, %v; want 245 $/M learned from the import", p, ok)
	}
	if _, ok := prices.Price("anthropic/claude-sonnet-5-5", CatCacheRead); ok {
		t.Fatal("sonnet has no cache-read tokens in the import, so no cache-read price")
	}
	if p, ok := prices.Price("anthropic/claude-opus-5-5", CatCacheRead); !ok || math.Abs(p-500) > 1e-9 {
		t.Fatalf("opus cache-read price = %v, %v; want 500 $/M learned from the reference's usage", p, ok)
	}
	idx, _ := store.Index()
	vs, _ := tel.Verdicts()
	sums := Summarize(idx, answers, vs, prices, nil)
	if len(sums) != 2 || sums[0].Role != RoleDefault || sums[0].Win != 1 || sums[1].Role != RoleTask || sums[1].Tie != 1 {
		t.Fatalf("summaries = %+v", sums)
	}

	if rep, err = store.ImportPrototype(dir, tel); err != nil || rep != (ImportReport{}) {
		t.Fatalf("second import = %+v, %v; want nothing added", rep, err)
	}
}

func TestImportPrototypeRefusesAVerdictThatDisagreesWithTheHash(t *testing.T) {
	tel, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer tel.Close()
	// Pick B on a pair whose candidate is B is a win; the file claims the reference won.
	_, err = (&Store{Dir: t.TempDir()}).ImportPrototype(protoDir(t, "reference"), tel)
	if err == nil {
		t.Fatal("import took a verdict that contradicts candidate_is_a")
	}
	if vs, _ := tel.Verdicts(); len(vs) != 0 {
		t.Fatalf("%d verdicts written before the import failed", len(vs))
	}
}
