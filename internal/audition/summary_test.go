package audition

import (
	"slices"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/telemetry"
)

// The values below come from the prototype's Python (hashlib.sha1 on the same strings, which name the provider by its old
// name, llamos): the hashing must not move, or every imported Verdict changes its meaning.
func TestCandidateIsAMatchesThePrototype(t *testing.T) {
	const sonnet, inkling, gpt = "anthropic/claude-sonnet-5-5", "llamos/inkling", "openai-codex/gpt-6.2-sol"
	for _, c := range []struct {
		sample, model string
		want          bool
	}{
		{"0d78c2c788", sonnet, false}, {"0d78c2c788", inkling, false}, {"0d78c2c788", gpt, true},
		{"19638fbc94", sonnet, false}, {"19638fbc94", inkling, true}, {"19638fbc94", gpt, true},
		{"196e6dd430", sonnet, true}, {"196e6dd430", inkling, true}, {"196e6dd430", gpt, false},
		{"563248ce40", inkling, true}, {"06f4ea0ee7", sonnet, true}, {"06f4ea0ee7", inkling, false},
	} {
		if got := CandidateIsA(c.sample, c.model); got != c.want {
			t.Errorf("CandidateIsA(%s, %s) = %v, want %v", c.sample, c.model, got, c.want)
		}
	}
}

func TestPairOrderMatchesThePrototype(t *testing.T) {
	var keys []telemetry.VerdictKey
	for _, s := range []string{"0d78c2c788", "19638fbc94", "196e6dd430"} {
		for _, m := range []string{"anthropic/claude-sonnet-5-5", "llamos/inkling"} {
			keys = append(keys, telemetry.VerdictKey{Sample: s, Model: m})
		}
	}
	pairOrder(keys)
	want := []telemetry.VerdictKey{
		{Sample: "0d78c2c788", Model: "anthropic/claude-sonnet-5-5"}, {Sample: "19638fbc94", Model: "llamos/inkling"}, {Sample: "196e6dd430", Model: "llamos/inkling"},
		{Sample: "19638fbc94", Model: "anthropic/claude-sonnet-5-5"}, {Sample: "196e6dd430", Model: "anthropic/claude-sonnet-5-5"}, {Sample: "0d78c2c788", Model: "llamos/inkling"},
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("order = %v, want %v", keys, want)
	}
}

func TestJudgeReadsAPickThroughTheSide(t *testing.T) {
	// 196e6dd430 with sonnet: the candidate is A.
	for pick, want := range map[string]string{"A": VerdictCandidate, "B": VerdictReference, "tie": VerdictTie} {
		if got, err := Judge("196e6dd430", "anthropic/claude-sonnet-5-5", pick); err != nil || got != want {
			t.Errorf("pick %s = %q, %v; want %q", pick, got, err, want)
		}
	}
	// 0d78c2c788 with sonnet: the candidate is B.
	if got, _ := Judge("0d78c2c788", "anthropic/claude-sonnet-5-5", "A"); got != VerdictReference {
		t.Errorf("A on a pair whose candidate is B = %q, want reference", got)
	}
	if _, err := Judge("x", "m", "skip"); err == nil {
		t.Error("a pick that is neither A, B nor tie was taken")
	}
}

func TestSummarizeTalliesTheLastVerdictOfEachPair(t *testing.T) {
	const cand = "anthropic/claude-sonnet-5-5"
	mk := func(id, role, group, ref string, dur int64, cost float64) Sample {
		return Sample{ID: id, Role: role, Group: group, Reference: Answer{Model: ref, DurationMS: dur, CostUSD: cost}}
	}
	samples := []Sample{
		mk("s1", RoleDefault, "tool-short", opus, 2000, 1.0),
		mk("s2", RoleDefault, "tool-short", opus, 4000, 1.0),
		mk("s3", RoleDefault, "reply-long", opus, 6000, 1.0),
		mk("s4", RoleDefault, "reply-long", opus, 8000, 1.0), // answered, not judged
		mk("s5", RoleTask, "tool-short", "anthropic/claude-haiku-5-5", 1000, 0.1),
		mk("s6", RoleDefault, "tool-short", opus, 0, 0), // judged, but the candidate has no answer
	}
	key := func(s, m string) telemetry.VerdictKey { return telemetry.VerdictKey{Sample: s, Model: m} }
	answers := map[telemetry.VerdictKey]Answer{
		key("s1", cand):   {Model: cand, DurationMS: 1000, CostUSD: 0.5},
		key("s2", cand):   {Model: cand, DurationMS: 3000, CostUSD: 0.5},
		key("s3", cand):   {Model: cand, DurationMS: 5000, CostUSD: 0.5},
		key("s4", cand):   {Model: cand, DurationMS: 7000, CostUSD: 0.5},
		key("s5", cand):   {Model: cand, DurationMS: 1000, CostUSD: 0.05},
		key("gone", cand): {Model: cand},
	}
	at := time.Now()
	// Verdicts as telemetry.Verdicts returns them: the last per pair.
	verdicts := map[telemetry.VerdictKey]telemetry.Verdict{
		key("s1", cand): {At: at, Verdict: VerdictCandidate},
		key("s2", cand): {At: at, Verdict: VerdictReference},
		key("s3", cand): {At: at, Verdict: VerdictTie},
		key("s5", cand): {At: at, Verdict: VerdictCandidate},
		key("s6", cand): {At: at, Verdict: VerdictCandidate},
	}
	sums := Summarize(samples, answers, verdicts, nil, func(role, ref string) bool { return role == RoleDefault })
	if len(sums) != 2 {
		t.Fatalf("%d audition(s), want 2 (default and task): %+v", len(sums), sums)
	}
	d, task := sums[0], sums[1]
	if d.Role != RoleDefault || d.Candidate != cand || d.Reference != opus || d.N != 3 || d.Win != 1 || d.Tie != 1 || d.Loss != 1 ||
		d.Left != 1 || d.Stale {
		t.Fatalf("default = %+v", d)
	}
	if d.Groups["tool-short"] != (Tally{N: 2, Win: 1, Loss: 1}) || d.Groups["reply-long"] != (Tally{N: 1, Tie: 1}) || len(d.Groups) != 2 {
		t.Fatalf("groups = %+v", d.Groups)
	}
	if d.MedianS != (Both{Candidate: 3, Reference: 4}) || d.CostUSD != (Both{Candidate: 1.5, Reference: 3}) {
		t.Fatalf("median %+v cost %+v: over the three judged pairs", d.MedianS, d.CostUSD)
	}
	if task.Role != RoleTask || task.Reference != "anthropic/claude-haiku-5-5" || task.N != 1 || task.Win != 1 || !task.Stale {
		t.Fatalf("task = %+v; its reference is not in use, so it is stale", task)
	}
	if got := d.Path(); got != "vesta/auditions/default/anthropic_claude-sonnet-5-5.json" {
		t.Fatalf("path = %s", got)
	}
}

func TestNextIsBlindAndFollowsThePairOrder(t *testing.T) {
	const cand = "anthropic/claude-sonnet-5-5"
	store := &Store{Dir: t.TempDir()}
	for _, id := range []string{"0d78c2c788", "196e6dd430"} {
		x := Sample{ID: id, Role: RoleDefault, Group: "tool-short", Transcript: "secret transcript", Start: "start",
			Reference: Answer{Model: opus, Text: "REFERENCE " + id}}
		if err := store.PutSample(x); err != nil {
			t.Fatal(err)
		}
		if err := store.PutAnswer(id, Answer{Model: cand, Text: "CANDIDATE " + id}); err != nil {
			t.Fatal(err)
		}
	}
	// By the prototype's hashed order 0d78c2c788 comes first, and its candidate is B.
	n, err := store.Next(nil, "", cand)
	if err != nil || n == nil {
		t.Fatalf("next = %v, %v", n, err)
	}
	if n.Sample.ID != "0d78c2c788" || n.A != "REFERENCE 0d78c2c788" || n.B != "CANDIDATE 0d78c2c788" || n.Candidate != cand ||
		n.Done != 0 || n.Total != 2 {
		t.Fatalf("next = %+v", n)
	}
	if n.Sample.Transcript != "" || n.Sample.Reference.Text != "" || n.Sample.Start != "start" {
		t.Fatalf("the page gets the sample without its transcript and the reference's text: %+v", n.Sample)
	}
	judged := map[telemetry.VerdictKey]telemetry.Verdict{{Sample: "0d78c2c788", Model: cand}: {Verdict: VerdictTie}}
	n, err = store.Next(judged, RoleDefault, "")
	if err != nil || n == nil || n.Sample.ID != "196e6dd430" || n.A != "CANDIDATE 196e6dd430" || n.Done != 1 || n.Total != 2 {
		t.Fatalf("next after a verdict = %+v, %v", n, err)
	}
	if n, err = store.Next(judged, RoleTask, ""); n != nil || err != nil {
		t.Fatalf("next for a Role with no pairs = %+v, %v; want none", n, err)
	}
}

func TestRefusalStopsAPlanAheadOfPaceOrOut(t *testing.T) {
	plans := map[string]cookbook.Plan{
		"max":        {Provider: "anthropic", Models: []string{"claude-opus-5-5", "claude-sonnet-5-5"}},
		"codex-plus": {Provider: "openai-codex", Models: []string{"gpt-6.2-sol"}},
	}
	state := func(name, effect string) quota.PlanState {
		return quota.PlanState{Name: name, Effect: effect, Why: "why " + effect}
	}
	for _, c := range []struct {
		candidate string
		states    []quota.PlanState
		refused   bool
	}{
		{"anthropic/claude-sonnet-5-5", []quota.PlanState{state("max", quota.EffectGiveWay)}, true},
		{"anthropic/claude-sonnet-5-5", []quota.PlanState{state("max", quota.EffectOut)}, true},
		{"anthropic/claude-sonnet-5-5", []quota.PlanState{state("max", quota.EffectFirst)}, false},
		{"anthropic/claude-sonnet-5-5", []quota.PlanState{state("max", quota.EffectNone)}, false},
		{"anthropic/claude-sonnet-5-5", []quota.PlanState{state("codex-plus", quota.EffectOut)}, false}, // another Plan's state
		{"openai-codex/gpt-6.2-sol", []quota.PlanState{state("codex-plus", quota.EffectGiveWay)}, true},
		{"anthropic/claude-haiku-5-5", []quota.PlanState{state("max", quota.EffectOut)}, false}, // no Plan pays for it
		{"vesta/inkling", []quota.PlanState{state("max", quota.EffectOut)}, false},              // a Fleet model: no check
	} {
		if got := Refusal(plans, c.states, c.candidate); (got != "") != c.refused {
			t.Errorf("Refusal(%s, %+v) = %q, refused %v want %v", c.candidate, c.states, got, got != "", c.refused)
		}
	}
}

func TestWorstNeedsThreeJudgedPairsAndPrefersTheLowestShare(t *testing.T) {
	b := Body{Groups: map[string]Tally{
		"reply-short":  {N: 6, Loss: 6},
		"tool-short":   {N: 12, Win: 8, Tie: 1, Loss: 3},
		"after-switch": {N: 2, Loss: 2}, // too few pairs to name
	}}
	g, tl, ok := b.Worst()
	if !ok || g != "reply-short" || tl != (Tally{N: 6, Loss: 6}) {
		t.Fatalf("worst = %q %+v %v, want reply-short 0/0/6", g, tl, ok)
	}
	// Equal shares: the group with more pairs, then the first by name.
	b = Body{Groups: map[string]Tally{"b": {N: 4, Win: 2, Loss: 2}, "a": {N: 4, Win: 2, Loss: 2}, "c": {N: 6, Win: 3, Loss: 3}}}
	if g, _, _ := b.Worst(); g != "c" {
		t.Fatalf("worst of equal shares = %q, want c (more pairs)", g)
	}
	delete(b.Groups, "c")
	if g, _, _ := b.Worst(); g != "a" {
		t.Fatalf("worst of equal shares and sizes = %q, want a", g)
	}
	if _, _, ok := (Body{Groups: map[string]Tally{"x": {N: 2, Loss: 2}}}).Worst(); ok {
		t.Fatal("a group of 2 pairs was named")
	}
}

func TestWorthSavingIsTheTieOrWinShareAtTheThreshold(t *testing.T) {
	for _, c := range []struct {
		name string
		t    Tally
		want bool
	}{
		{"none judged", Tally{}, false},
		{"approved Sonnet at 82 %", Tally{N: 11, Win: 5, Tie: 4, Loss: 2}, true},
		{"rejected GPT at 53 %", Tally{N: 30, Win: 14, Tie: 2, Loss: 14}, false},
		{"exactly at the threshold", Tally{N: 10, Win: 4, Tie: 3, Loss: 3}, true},
		{"just below", Tally{N: 13, Win: 5, Tie: 4, Loss: 4}, false},
	} {
		if got := (Body{Tally: c.t}).WorthSaving(); got != c.want {
			t.Errorf("%s: WorthSaving = %v, want %v", c.name, got, c.want)
		}
	}
}

// omp's sessions from before the rename name the Fleet's models llamos/x: they stay free, as vesta/x are.
func TestIsLocalKnowsTheFleetByBothNames(t *testing.T) {
	for model, want := range map[string]bool{
		"vesta/inkling": true, "vesta-vicuna/qwen": true, "llamos/inkling": true, "llamos-vicuna/qwen": true,
		"anthropic/claude-sonnet-5-5": false, "vestas/x": false, "llamosish/x": false, "inkling": false,
	} {
		if got := IsLocal(model); got != want {
			t.Errorf("IsLocal(%s) = %v, want %v", model, got, want)
		}
	}
}
