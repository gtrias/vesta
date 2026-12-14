package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/quota"
)

// auditionRunFixture sets up a Cookbook whose Plan "max" pays for Sonnet, the daemon's /plans answering with effect,
// a store holding one Sample of Role default and a fake omp that answers every call.
func auditionRunFixture(t *testing.T, effect string) *audition.Store {
	t.Helper()
	cook := fixture(t, `{"l": "basalt"}`)
	writeFile(t, filepath.Join(cook, "vesta/plans.json"),
		`{"max": {"provider": "anthropic", "kind": "subscription", "models": ["claude-sonnet-5-5"], "harnesses": ["omp"]}}`)
	writeFile(t, filepath.Join(cook, "vesta/aliases.json"), `{"inkling": "m.l"}`)
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /plans": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(control.PlansReply{
				Plans: []quota.PlanState{{Name: "max", Provider: "anthropic", Effect: effect, Why: "ahead of Pace"}}})
		},
	})
	store := &audition.Store{Dir: t.TempDir()}
	prev := auditionStore
	auditionStore = func() *audition.Store { return store }
	t.Cleanup(func() { auditionStore = prev })
	if err := store.PutSample(audition.Sample{ID: "abc1234567", Role: audition.RoleDefault, Group: "tool-short",
		Transcript: "## User\nhi", Reference: audition.Answer{Model: "anthropic/claude-opus-5-5", CostUSD: 1.25}}); err != nil {
		t.Fatal(err)
	}
	omp := filepath.Join(t.TempDir(), "omp")
	script := "#!/bin/sh\n" + `echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}],"usage":{"cost":{"total":0.5}},"duration":2000}}'` + "\n"
	if err := os.WriteFile(omp, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	prevOmp := ompBinary
	ompBinary = omp
	t.Cleanup(func() { ompBinary = prevOmp })
	return store
}

func TestAuditionRunRefusesAPlanAheadOfPaceUnlessForced(t *testing.T) {
	for _, effect := range []string{quota.EffectGiveWay, quota.EffectOut} {
		store := auditionRunFixture(t, effect)
		var out bytes.Buffer
		err := runAudition([]string{"run", "--role", "default", "--candidate", "anthropic/claude-sonnet-5-5"}, &out)
		if err == nil || !strings.Contains(err.Error(), "plan max: "+effect) || !strings.Contains(err.Error(), "--force") {
			t.Fatalf("%s: err = %v, want a refusal naming the Plan and --force", effect, err)
		}
		if !strings.Contains(out.String(), "1 samples to answer, estimated cost $1.25") {
			t.Fatalf("the estimate is printed before the refusal:\n%s", out.String())
		}
		if store.HasAnswer("abc1234567", "anthropic/claude-sonnet-5-5") {
			t.Fatal("a refused run asked the candidate")
		}
		out.Reset()
		err = runAudition([]string{"run", "--role", "default", "--candidate", "anthropic/claude-sonnet-5-5", "--force"}, &out)
		if err != nil || !store.HasAnswer("abc1234567", "anthropic/claude-sonnet-5-5") ||
			!strings.Contains(out.String(), "1 answered, 0 failed, $0.50") {
			t.Fatalf("%s forced: err = %v, output:\n%s", effect, err, out.String())
		}
	}
}

func TestAuditionRunRefusesACandidateAnotherRunIsAnswering(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectNone)
	unlock, err := store.LockCandidate("vesta/inkling")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out)
	if !errors.Is(err, audition.ErrCandidateBusy) || out.Len() != 0 || store.HasAnswer("abc1234567", "vesta/inkling") {
		t.Fatalf("err = %v, output %q, answered %v; want ErrCandidateBusy and no answer", err, out.String(),
			store.HasAnswer("abc1234567", "vesta/inkling"))
	}
	// Another candidate is free, and the lock is gone once its holder lets go.
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "anthropic/claude-sonnet-5-5", "--force"}, &out); err != nil {
		t.Fatalf("another candidate: %v", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out); err != nil {
		t.Fatalf("after unlock: %v", err)
	}
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out); err != nil {
		t.Fatalf("a finished run left its lock: %v", err)
	}
}

// putSamples adds n more Samples of Role default to store.
func putSamples(t *testing.T, store *audition.Store, n int) {
	t.Helper()
	for i := range n {
		if err := store.PutSample(audition.Sample{ID: fmt.Sprintf("bcd%07d", i), Role: audition.RoleDefault, Group: "tool-short",
			Transcript: "## User\nhi", Reference: audition.Answer{Model: "anthropic/claude-opus-5-5", CostUSD: 1}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAuditionRunStopsAfterThreeFailuresInARow(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectNone)
	putSamples(t, store, 5)
	omp := filepath.Join(t.TempDir(), "omp")
	if err := os.WriteFile(omp, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ompBinary = omp
	var out bytes.Buffer
	err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out)
	if err == nil || !strings.Contains(err.Error(), "stopped after 3 failures in a row, 3 samples left") {
		t.Fatalf("err = %v, want a stop after 3 failures with 3 left", err)
	}
	if got := strings.Count(out.String(), " error: "); got != 3 {
		t.Fatalf("%d samples were asked, want 3:\n%s", got, out.String())
	}
}

func TestAuditionRunCountsFailuresInARowNotInTotal(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectNone)
	putSamples(t, store, 5) // six Samples: fail, ok, fail, ok, fail, ok
	counter := filepath.Join(t.TempDir(), "n")
	omp := filepath.Join(t.TempDir(), "omp")
	script := "#!/bin/sh\necho x >> " + counter + "\nif [ $(( $(wc -l < " + counter + ") % 2 )) = 1 ]; then exit 1; fi\n" +
		`echo '{"type":"message_end","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}],"usage":{"cost":{"total":0.5}},"duration":2000}}'` + "\n"
	if err := os.WriteFile(omp, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ompBinary = omp
	var out bytes.Buffer
	err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out)
	if err == nil || !strings.Contains(err.Error(), "3 samples failed; run again") || strings.Contains(err.Error(), "stopped") {
		t.Fatalf("err = %v, want every Sample asked and 3 failed", err)
	}
	if !strings.Contains(out.String(), "3 answered, 3 failed") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestAuditionRunRechecksPaceAndStopsWhenThePlanFallsBehind(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectNone)
	putSamples(t, store, 6) // seven Samples
	var asked atomic.Int32
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /plans": func(w http.ResponseWriter, _ *http.Request) {
			effect := quota.EffectNone
			if asked.Add(1) > 1 { // the first look lets the run start; the next one is after five answers
				effect = quota.EffectGiveWay
			}
			_ = json.NewEncoder(w).Encode(control.PlansReply{
				Plans: []quota.PlanState{{Name: "max", Provider: "anthropic", Effect: effect, Why: "ahead of Pace"}}})
		},
	})
	var out bytes.Buffer
	err := runAudition([]string{"run", "--role", "default", "--candidate", "anthropic/claude-sonnet-5-5"}, &out)
	if err == nil || !strings.Contains(err.Error(), "stopped after 5 answers, 2 left: plan max: give-way") {
		t.Fatalf("err = %v, want a stop after 5 answers", err)
	}
	if got := asked.Load(); got != 2 {
		t.Fatalf("/plans asked %d times, want 2 (start, then after 5 answers)", got)
	}
	if !strings.Contains(out.String(), "5 answered, 0 failed") {
		t.Fatalf("the totals so far are printed:\n%s", out.String())
	}
	// --force never looks again.
	asked.Store(0)
	out.Reset()
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "anthropic/claude-sonnet-5-5", "--force"}, &out); err != nil {
		t.Fatalf("forced: %v", err)
	}
	if asked.Load() != 0 {
		t.Fatalf("--force asked /plans %d times", asked.Load())
	}
}

func TestAuditionRunHasNoCheckForAModelNoPlanPays(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectOut)
	var out bytes.Buffer
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out); err != nil {
		t.Fatal(err)
	}
	if !store.HasAnswer("abc1234567", "vesta/inkling") {
		t.Fatal("a Fleet model was not asked")
	}
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out); err != nil ||
		!strings.Contains(out.String(), "nothing to run") {
		t.Fatalf("second run: %v\n%s", err, out.String())
	}
}

func TestAuditionUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"run"}, {"run", "--role", "default"}, {"save", "default"}, {"import"}, {"sample"}} {
		if err := runAudition(args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("audition %v: err = %v, want a usage error", args, err)
		}
	}
}

func TestAuditionRunRefusesAnEmptyRole(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectNone)
	var out bytes.Buffer
	err := runAudition([]string{"run", "--role", "nosuch", "--candidate", "a/b"}, &out)
	want := "no samples for Role nosuch: vesta audition sample --role nosuch picks some (Roles are default and task)"
	if err == nil || err.Error() != want || out.Len() != 0 {
		t.Fatalf("err = %v, output %q; want %q and no output", err, out.String(), want)
	}
	// A Role that has Samples, all answered, is another message.
	if err := store.PutAnswer("abc1234567", audition.Answer{Model: "vesta/inkling"}); err != nil {
		t.Fatal(err)
	}
	if err := runAudition([]string{"run", "--role", "default", "--candidate", "vesta/inkling"}, &out); err != nil {
		t.Fatal(err)
	}
	want = "nothing to run: vesta/inkling has answered every sample of Role default\nnext: open the Roles view on this Host's web UI\n"
	if out.String() != want {
		t.Fatalf("output %q, want %q", out.String(), want)
	}
}

func TestAuditionRunRefusesAnUnknownCandidate(t *testing.T) {
	store := auditionRunFixture(t, quota.EffectNone)
	for _, tc := range []struct{ candidate, want string }{
		{"a/b", "candidate a/b is neither a model of a Plan in plans.json nor vesta/<alias or Pool>; " +
			"valid ones: anthropic/claude-sonnet-5-5, vesta/inkling"},
		{"anthropic/claude-sonnet-9", "candidate anthropic/claude-sonnet-9 is neither a model of a Plan in plans.json nor " +
			"vesta/<alias or Pool>; valid ones: anthropic/claude-sonnet-5-5"},
		{"vesta/nosuch", "candidate vesta/nosuch is neither a model of a Plan in plans.json nor vesta/<alias or Pool>; " +
			"valid ones: vesta/inkling"},
	} {
		var out bytes.Buffer
		err := runAudition([]string{"run", "--role", "default", "--candidate", tc.candidate, "--force"}, &out)
		if err == nil || err.Error() != tc.want || out.Len() != 0 {
			t.Errorf("%s: err = %v, output %q; want %q and no output", tc.candidate, err, out.String(), tc.want)
		}
	}
	if store.HasAnswer("abc1234567", "a/b") {
		t.Fatal("a refused candidate was asked")
	}
}

func TestAuditionRunAcceptsAPoolAndNamesAtMostEightCandidates(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	var models []string
	for i := range 6 {
		models = append(models, fmt.Sprintf("%q", fmt.Sprintf("m%d", i)))
	}
	writeFile(t, filepath.Join(cook, "vesta/plans.json"),
		`{"max": {"provider": "anthropic", "kind": "subscription", "models": [`+strings.Join(models, ",")+`]}}`)
	writeFile(t, filepath.Join(cook, "vesta/aliases.json"), `{"a1": "m.l", "a2": "m.l", "a3": "m.l"}`)
	writeFile(t, filepath.Join(cook, "vesta/pools.json"), `{"auto": ["a1", "a2"]}`)
	store := &audition.Store{Dir: t.TempDir()}
	prev := auditionStore
	auditionStore = func() *audition.Store { return store }
	t.Cleanup(func() { auditionStore = prev })
	if err := store.PutSample(audition.Sample{ID: "abc1234567", Role: audition.RoleDefault}); err != nil {
		t.Fatal(err)
	}
	err := runAudition([]string{"run", "--role", "default", "--candidate", "x/y"}, &bytes.Buffer{})
	want := "candidate x/y is neither a model of a Plan in plans.json nor vesta/<alias or Pool>; valid ones: " +
		"anthropic/m0, anthropic/m1, anthropic/m2, anthropic/m3, anthropic/m4, anthropic/m5, vesta/a1, vesta/a2, and 2 more"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	// vesta/auto is a Pool, not an Alias; it is accepted, so the run goes on to its estimate and the quota check.
	var out bytes.Buffer
	omp := filepath.Join(t.TempDir(), "omp")
	if err := os.WriteFile(omp, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	prevOmp := ompBinary
	ompBinary = omp
	t.Cleanup(func() { ompBinary = prevOmp })
	_ = runAudition([]string{"run", "--role", "default", "--candidate", "vesta/auto"}, &out)
	if !strings.HasPrefix(out.String(), "1 samples to answer") {
		t.Fatalf("a Pool was refused:\n%s", out.String())
	}
}

func TestAuditionLsGolden(t *testing.T) {
	reply := control.AuditionsReply{Pending: 2, Auditions: []audition.Summary{
		{Body: audition.Body{Role: "default", Candidate: "openai-codex/gpt-6.2-sol", Reference: "anthropic/claude-opus-5-5",
			Tally: audition.Tally{N: 30, Win: 14, Tie: 2, Loss: 14},
			Groups: map[string]audition.Tally{
				"reply-short": {N: 6, Loss: 6}, "tool-short": {N: 12, Win: 8, Tie: 1, Loss: 3},
				"tool-long": {N: 12, Win: 6, Tie: 1, Loss: 5}, "after-switch": {N: 2, Loss: 2}},
			MedianS: audition.Both{Candidate: 10, Reference: 9}, CostUSD: audition.Both{Candidate: 0.9, Reference: 2.7},
			Unpriced: 1}, Left: 2},
		{Body: audition.Body{Role: "default", Candidate: "vesta/inkling", Reference: "anthropic/claude-opus-5-5",
			Tally:   audition.Tally{N: 18, Win: 7, Tie: 2, Loss: 9},
			Groups:  map[string]audition.Tally{"reply-long": {N: 3, Win: 1, Loss: 2}, "tool-short": {N: 15, Win: 6, Tie: 2, Loss: 7}},
			MedianS: audition.Both{Candidate: 10, Reference: 9}, CostUSD: audition.Both{Reference: 1.68}, Stale: true}},
		{Body: audition.Body{Role: "task", Candidate: "vesta/qwen", Reference: "anthropic/claude-haiku-5-5",
			Tally:   audition.Tally{N: 2, Win: 1, Tie: 1},
			Groups:  map[string]audition.Tally{"tool-short": {N: 2, Win: 1, Tie: 1}},
			MedianS: audition.Both{Candidate: 40, Reference: 5}, CostUSD: audition.Both{Reference: 0.03}}, Saved: true},
		{Body: audition.Body{Role: "task", Candidate: "anthropic/claude-sonnet-5-5", Reference: "anthropic/claude-haiku-5-5",
			Tally:   audition.Tally{N: 11, Win: 5, Tie: 4, Loss: 2},
			Groups:  map[string]audition.Tally{"tool-short": {N: 11, Win: 5, Tie: 4, Loss: 2}},
			MedianS: audition.Both{Candidate: 6, Reference: 5}, CostUSD: audition.Both{Candidate: 0.4, Reference: 0.2}}},
		{Body: audition.Body{Role: "task", Candidate: "vesta/caveling", Reference: "anthropic/claude-haiku-5-5",
			Tally:   audition.Tally{N: 10, Win: 3, Tie: 3, Loss: 4},
			Groups:  map[string]audition.Tally{"tool-short": {N: 10, Win: 3, Tie: 3, Loss: 4}},
			MedianS: audition.Both{Candidate: 9, Reference: 5}, CostUSD: audition.Both{Reference: 0.2}}},
	}}
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /auditions": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(reply) },
	})
	var out bytes.Buffer
	if err := runAudition([]string{"ls"}, &out); err != nil {
		t.Fatal(err)
	}
	want := `default  openai-codex/gpt-6.2-sol         vs anthropic/claude-opus-5-5
         30 judged: 14 win, 2 tie, 14 loss (53% tie or win), median 10 s vs 9 s, $0.90 vs $2.70
         worst reply-short 0/0/6 (W/T/L)
         2 pairs left to judge; 1 steps unpriced: the candidate's cost is omp's real one there
         next: open the Roles view on this Host's web UI
default  vesta/inkling                    vs anthropic/claude-opus-5-5
         18 judged: 7 win, 2 tie, 9 loss (50% tie or win), median 10 s vs 9 s, $0.00 vs $1.68
         worst reply-long 1/0/2 (W/T/L)
         stale: the reference is no longer what the Role uses
task     vesta/qwen                       vs anthropic/claude-haiku-5-5
         2 judged: 1 win, 1 tie, 0 loss (100% tie or win), median 40 s vs 5 s, $0.00 vs $0.03
         saved in the Cookbook
task     anthropic/claude-sonnet-5-5      vs anthropic/claude-haiku-5-5
         11 judged: 5 win, 4 tie, 2 loss (82% tie or win), median 6 s vs 5 s, $0.40 vs $0.20
         worst tool-short 5/4/2 (W/T/L)
         next: vesta audition save task anthropic/claude-sonnet-5-5
task     vesta/caveling                   vs anthropic/claude-haiku-5-5
         10 judged: 3 win, 3 tie, 4 loss (60% tie or win), median 9 s vs 5 s, $0.00 vs $0.20
         worst tool-short 3/3/4 (W/T/L)
         next: nothing to save: under 70% tie or win
`
	if out.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestAuditionLsEmptyNamesTheFlagsRunNeeds(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /auditions": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(control.AuditionsReply{}) },
	})
	store := &audition.Store{Dir: t.TempDir()}
	prev := auditionStore
	auditionStore = func() *audition.Store { return store }
	t.Cleanup(func() { auditionStore = prev })
	var out bytes.Buffer
	if err := runAudition([]string{"ls"}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "no Auditions\nnext: vesta audition sample --role default\n"; out.String() != want {
		t.Fatalf("no samples: got %q, want %q", out.String(), want)
	}
	if err := store.PutSample(audition.Sample{ID: "abc1234567", Role: audition.RoleTask}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAudition([]string{"ls"}, &out); err != nil {
		t.Fatal(err)
	}
	if want := "no Auditions\nnext: vesta audition run --role task --candidate provider/model\n"; out.String() != want {
		t.Fatalf("samples: got %q, want %q", out.String(), want)
	}
}

func TestAuditionSampleEndsWithTheNextCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", home)
	store := &audition.Store{Dir: t.TempDir()}
	prev := auditionStore
	auditionStore = func() *audition.Store { return store }
	t.Cleanup(func() { auditionStore = prev })
	last := func() string {
		var out bytes.Buffer
		if err := runAudition([]string{"sample", "--role", "default", "--reference", "anthropic/claude-opus-5-5"}, &out); err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		return lines[len(lines)-1]
	}
	if got, want := last(), "next: vesta audition sample --role default --days 28"; got != want {
		t.Fatalf("no sessions: last line %q, want %q", got, want)
	}
	reply := `{"type":"message","id":"a1","parentId":"u1","message":{"role":"assistant","provider":"anthropic","model":"claude-opus-5-5",` +
		`"stopReason":"stop","content":[{"type":"text","text":"done"}],"usage":{"input":5000,"cost":{"total":0.5}},"duration":4200}}`
	userMsg := `{"type":"message","id":"u1","parentId":"","message":{"role":"user","content":[{"type":"text","text":"hi"}]}}`
	dir := filepath.Join(home, "sessions", "-proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2026-12-01_main.jsonl"),
		[]byte(`{"type":"session","id":"s0"}`+"\n"+userMsg+"\n"+reply+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := last(), "next: vesta audition run --role default --candidate provider/model"; got != want {
		t.Fatalf("with a step: last line %q, want %q", got, want)
	}
}
