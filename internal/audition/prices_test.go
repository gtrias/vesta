package audition

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// use is omp's usage for tokens and per-category costs, its total the sum of the categories.
func use(in, out, cr, cw int, cin, cout, ccr, ccw float64) Usage {
	u := Usage{Input: in, Output: out, CacheRead: cr, CacheWrite: cw}
	u.Cost.Input, u.Cost.Output, u.Cost.CacheRead, u.Cost.CacheWrite = cin, cout, ccr, ccw
	u.Cost.Total = cin + cout + ccr + ccw
	return u
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// usageOf turns a Usage into the map omp writes in a session message.
func usageMap(u Usage) map[string]any {
	var m map[string]any
	b, _ := json.Marshal(u)
	_ = json.Unmarshal(b, &m)
	return m
}

func withUsage(e map[string]any, u Usage) map[string]any {
	e["message"].(map[string]any)["usage"] = usageMap(u)
	return e
}

func TestSampleSessionsLearnsPricesFromEveryAssistantMessage(t *testing.T) {
	root := t.TempDir()
	const sonnet = "anthropic/claude-sonnet-5-5"
	// Opus: 1000 input tokens at $15/M over two messages; 400 output tokens at $75/M; cache reads at $1.5/M. No cache writes.
	sessionFile(t, filepath.Join(root, "-proj", "2026-12-01_main.jsonl"),
		user("u1", "", "go"),
		withUsage(step("a1", "u1", opus, 5000, "toolUse", call("read", json.RawMessage(`{}`))), use(400, 100, 10_000, 0, 0.006, 0.0075, 0.015, 0)),
		withUsage(step("a2", "a1", opus, 5000, "stop", text("done")), use(600, 300, 20_000, 0, 0.009, 0.0225, 0.03, 0)),
	)
	// A subagent's transcript counts too, whatever the sampled Role: Sonnet's cache writes at $3.75/M, a category
	// with no tokens (cache read) stays unknown.
	sessionFile(t, filepath.Join(root, "-proj", "2026-12-01_main", "0-Worker.jsonl"),
		user("su1", "", "assignment"),
		withUsage(step("sa1", "su1", sonnet, 5000, "stop", text("ok")), use(2, 50, 0, 8000, 0.000006, 0.00075, 0, 0.03)),
	)
	// A message older than --days is left out: its file is stale.
	old := filepath.Join(root, "-proj", "2026-01-01_old.jsonl")
	sessionFile(t, old, user("o1", "", "x"),
		withUsage(step("o2", "o1", opus, 5000, "stop", text("old")), use(1_000_000, 0, 0, 0, 999, 0, 0, 0)))
	past := time.Now().AddDate(0, 0, -60)
	if err := osChtimes(old, past); err != nil {
		t.Fatal(err)
	}
	store := &Store{Dir: t.TempDir()}
	if _, err := store.SampleSessions(sampleOpts(root, RoleDefault)); err != nil {
		t.Fatal(err)
	}
	p, err := store.Prices()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		model, cat string
		want       float64
	}{
		{opus, CatInput, 15}, {opus, CatOutput, 75}, {opus, CatCacheRead, 1.5},
		{sonnet, CatInput, 3}, {sonnet, CatOutput, 15}, {sonnet, CatCacheWrite, 3.75},
	} {
		if got, ok := p.Price(c.model, c.cat); !ok || !near(got, c.want) {
			t.Errorf("%s %s = %v, %v; want %v", c.model, c.cat, got, ok, c.want)
		}
	}
	if _, ok := p.Price(opus, CatCacheWrite); ok {
		t.Error("opus wrote no cache tokens, its cache-write price must stay unknown")
	}
	if _, ok := p.Price(sonnet, CatCacheRead); ok {
		t.Error("sonnet read no cache tokens, its cache-read price must stay unknown")
	}

	// A later scan that sees no cache-read tokens keeps the price learned before.
	store2 := &Store{Dir: t.TempDir()}
	if err := store2.SavePrices(NewLearner()); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if err := os.WriteFile(store2.pricesPath(), b, 0o644); err != nil {
		t.Fatal(err)
	}
	store = store2
	sessionFile(t, filepath.Join(root, "-proj", "2026-12-01_main.jsonl"), user("u1", "", "go"),
		withUsage(step("a1", "u1", opus, 5000, "stop", text("x")), use(100, 10, 0, 0, 0.002, 0.001, 0, 0)))
	if _, err := store.SampleSessions(sampleOpts(root, RoleDefault)); err != nil {
		t.Fatal(err)
	}
	p, _ = store.Prices()
	if got, ok := p.Price(opus, CatCacheRead); !ok || !near(got, 1.5) {
		t.Errorf("opus cache-read after a scan without cache reads = %v, %v; want the earlier 1.5", got, ok)
	}
	if got, _ := p.Price(opus, CatInput); !near(got, 20) {
		t.Errorf("opus input = %v, want the latest scan's 20", got)
	}
}

func TestSummarizeCostsTheCandidateOnTheReferencesFooting(t *testing.T) {
	const cand = "anthropic/claude-sonnet-5-5"
	prices := Prices{cand: {CatInput: 3, CatOutput: 15, CatCacheRead: 0.3, CatCacheWrite: 3.75}}
	ref := Answer{Model: opus, CostUSD: 0.2, Usage: use(100, 500, 200_000, 10_000, 0, 0, 0, 0)}
	samples := []Sample{{ID: "s1", Role: RoleDefault, Group: "g", Reference: ref}}
	key := telemetry.VerdictKey{Sample: "s1", Model: cand}
	// The replay wrote 210k tokens to the cache, so omp's real cost is $0.9; the candidate wrote 400 tokens.
	answers := map[telemetry.VerdictKey]Answer{key: {Model: cand, CostUSD: 0.9, Usage: use(5, 400, 0, 210_100, 0, 0, 0, 0)}}
	verdicts := map[telemetry.VerdictKey]telemetry.Verdict{key: {Verdict: VerdictTie}}
	got := Summarize(samples, answers, verdicts, prices, nil)
	// 100 in at 3 + 200k read at 0.3 + 10k written at 3.75 + 400 out at 15, per million.
	want := 100*3.0/1e6 + 200_000*0.3/1e6 + 10_000*3.75/1e6 + 400*15.0/1e6
	if len(got) != 1 || !near(got[0].CostUSD.Candidate, round(want, 4)) || got[0].CostUSD.Reference != 0.2 || got[0].Unpriced != 0 {
		t.Fatalf("summary = %+v, want candidate $%.4f, reference $0.20, none unpriced", got, want)
	}
}

func TestSummarizeFallsBackToTheRealCostAndCountsUnpricedSteps(t *testing.T) {
	const cand = "anthropic/claude-sonnet-5-5"
	// No cache-read price for the candidate: s1 needs it (the reference read cache), s2 does not.
	prices := Prices{cand: {CatInput: 3, CatOutput: 15, CatCacheWrite: 3.75}}
	samples := []Sample{
		{ID: "s1", Role: RoleDefault, Group: "g", Reference: Answer{Model: opus, CostUSD: 0.2, Usage: use(100, 5, 1000, 500, 0, 0, 0, 0)}},
		{ID: "s2", Role: RoleDefault, Group: "g", Reference: Answer{Model: opus, CostUSD: 0.2, Usage: use(100, 5, 0, 500, 0, 0, 0, 0)}},
		{ID: "s3", Role: RoleDefault, Group: "g", Reference: Answer{Model: opus, CostUSD: 0.2}},                                          // no usage kept
		{ID: "s4", Role: RoleDefault, Group: "g", Reference: Answer{Model: opus, CostUSD: 0.2, Usage: use(100, 5, 1000, 0, 0, 0, 0, 0)}}, // the answer has none
	}
	answers := map[telemetry.VerdictKey]Answer{}
	verdicts := map[telemetry.VerdictKey]telemetry.Verdict{}
	for _, id := range []string{"s1", "s2", "s3", "s4"} {
		k := telemetry.VerdictKey{Sample: id, Model: cand}
		answers[k] = Answer{Model: cand, CostUSD: 1, Usage: use(1, 10, 0, 1600, 0, 0, 0, 0)}
		verdicts[k] = telemetry.Verdict{Verdict: VerdictTie}
	}
	answers[telemetry.VerdictKey{Sample: "s4", Model: cand}] = Answer{Model: cand, CostUSD: 1}
	got := Summarize(samples, answers, verdicts, prices, nil)
	// s2 is priced: 100*3 + 500*3.75 + 10*15 per million. The other three keep the real $1.
	want := (100*3.0+500*3.75+10*15.0)/1e6 + 3
	if len(got) != 1 || got[0].Unpriced != 3 || !near(got[0].CostUSD.Candidate, round(want, 4)) {
		t.Fatalf("summary = %+v, want $%.4f with 3 unpriced", got, want)
	}
}

func TestSummarizePricesCacheWritesAsInputWhenTheCandidateHasNoCacheWritePrice(t *testing.T) {
	const cand = "openai-codex/gpt-6.2-sol"
	ref := Answer{Model: opus, CostUSD: 0.2, Usage: use(100, 5, 1000, 500, 0, 0, 0, 0)}
	samples := []Sample{{ID: "s1", Role: RoleDefault, Group: "g", Reference: ref}}
	k := telemetry.VerdictKey{Sample: "s1", Model: cand}
	answers := map[telemetry.VerdictKey]Answer{k: {Model: cand, CostUSD: 1, Usage: use(1, 10, 0, 0, 0, 0, 0, 0)}}
	verdicts := map[telemetry.VerdictKey]telemetry.Verdict{k: {Verdict: VerdictTie}}
	got := Summarize(samples, answers, verdicts, Prices{cand: {CatInput: 2, CatOutput: 10, CatCacheRead: 0.1}}, nil)
	want := (100*2.0 + 500*2.0 + 1000*0.1 + 10*10.0) / 1e6
	if len(got) != 1 || got[0].Unpriced != 0 || !near(got[0].CostUSD.Candidate, round(want, 4)) {
		t.Fatalf("summary = %+v, want $%.4f priced: 500 cache-write tokens at the input price", got, want)
	}
	// Without an input price either, the step keeps the real cost and counts.
	got = Summarize(samples, answers, verdicts, Prices{cand: {CatOutput: 10, CatCacheRead: 0.1}}, nil)
	if got[0].Unpriced != 1 || got[0].CostUSD.Candidate != 1 {
		t.Fatalf("summary = %+v, want the real $1 and 1 unpriced", got)
	}
}

func TestSummarizeCostsLocalModelsNothing(t *testing.T) {
	const local = "vesta/inkling"
	// omp put a price on the Local candidate, and recorded one for a Local reference.
	samples := []Sample{
		{ID: "s1", Role: RoleDefault, Group: "g", Reference: Answer{Model: opus, CostUSD: 0.2, Usage: use(100, 5, 1000, 0, 0, 0, 0, 0)}},
		{ID: "s2", Role: RoleTask, Group: "g", Reference: Answer{Model: "vesta-alpaca/inkling", CostUSD: 0.3, Usage: use(100, 5, 1000, 0, 0, 0, 0, 0)}},
	}
	answers, verdicts := map[telemetry.VerdictKey]Answer{}, map[telemetry.VerdictKey]telemetry.Verdict{}
	for _, id := range []string{"s1", "s2"} {
		k := telemetry.VerdictKey{Sample: id, Model: local}
		answers[k] = Answer{Model: local, CostUSD: 0.5, Usage: use(1, 10, 0, 0, 0, 0, 0, 0)} // no prices learned: still not unpriced
		verdicts[k] = telemetry.Verdict{Verdict: VerdictTie}
	}
	got := Summarize(samples, answers, verdicts, Prices{local: {CatInput: 1, CatOutput: 4, CatCacheRead: 0.17}}, nil)
	if len(got) != 2 || got[0].CostUSD != (Both{0, 0.2}) || got[1].CostUSD != (Both{0, 0}) || got[0].Unpriced != 0 || got[1].Unpriced != 0 {
		t.Fatalf("summaries = %+v, want $0 for the Local candidate and for the Local reference, none unpriced", got)
	}
}

func TestSummaryBodyCarriesUnpriced(t *testing.T) {
	b, err := (Body{Role: RoleDefault, Candidate: "a/b", Unpriced: 2}).File()
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m["unpriced"] != float64(2) {
		t.Fatalf("saved file %s lacks unpriced: %v", b, err)
	}
}

func osChtimes(path string, t time.Time) error { return os.Chtimes(path, t, t) }

func TestLearnerCountsAStepOnceWhereverItIsOffered(t *testing.T) {
	l := NewLearner()
	u := use(1000, 0, 0, 0, 0.003, 0, 0, 0)
	l.AddStep("/s/a.jsonl", "e1", opus, u)
	l.AddStep("/s/a.jsonl", "e1", opus, u) // the same step as a Sample's reference
	l.AddStep("/s/a.jsonl", "e2", opus, use(1000, 0, 0, 0, 0.005, 0, 0, 0))
	if got := l.Prices()[opus][CatInput]; !near(got, 4) {
		t.Fatalf("input price = %v, want 4 $/M over two steps, the first counted once", got)
	}
}
