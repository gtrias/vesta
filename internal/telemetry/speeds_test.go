package telemetry

import (
	"testing"
	"time"
)

func TestRecipeSpeeds(t *testing.T) {
	st := openTestStore(t)
	const a, b = "rtx-5090-32gb/a.basalt.256k", "rtx-3090-24gb/b.vllm.150k"
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	ok := func(at time.Time, recipe string, decode, prefill float64, prompt, cached, out int, ttft, dur int64) Request {
		return Request{At: at, Host: "alpaca", Recipe: recipe, API: "chat", Status: 200, Outcome: "ok",
			PromptTokens: prompt, CachedTokens: cached, OutputTokens: out, TTFTMS: ttft, DurationMS: dur,
			PrefillTPS: prefill, DecodeTPS: decode}
	}
	reqs := []Request{
		// a: three counted answers (decode median 200, ttft median 300), two of them with long uncached prompts.
		ok(t0, a, 100, 5000, 3000, 0, 200, 100, 2100),
		ok(t0.Add(time.Minute), a, 200, 7000, 4000, 500, 300, 300, 1800),
		ok(t0.Add(2*time.Minute), a, 300, 900, 500, 0, 400, 500, 1800),
		// Not counted: too short, an error, embeddings, before since, another Host.
		ok(t0.Add(3*time.Minute), a, 999, 0, 10, 0, 10, 1, 2),
		func() Request { r := ok(t0, a, 999, 0, 10, 0, 500, 1, 2); r.Outcome = "error"; return r }(),
		func() Request { r := ok(t0, a, 999, 0, 10, 0, 500, 1, 2); r.API = "embeddings"; return r }(),
		ok(t0.Add(-48*time.Hour), a, 999, 0, 10, 0, 500, 1, 2),
		func() Request { r := ok(t0, a, 999, 0, 10, 0, 500, 1, 2); r.Host = "vicuna"; return r }(),
		// b: vLLM reports no decode speed; 300 tokens in 2 s of generation and 100 tokens in 1 s give 150 and 100.
		ok(t0, b, 0, 0, 100, 0, 300, 1000, 3000),
		ok(t0.Add(time.Minute), b, 0, 0, 100, 0, 100, 500, 1500),
	}
	reqs[len(reqs)-1].API = "responses"
	for _, r := range reqs {
		if err := st.AddRequest(r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.RecipeSpeeds("alpaca", t0.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sa := got[a]
	if sa.Runs != 3 || sa.DecodeTPS != 200 || sa.TTFTMS != 300 || sa.PrefillTPS != 6000 || !sa.Last.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("a = %+v", sa)
	}
	sb := got[b]
	if sb.Runs != 2 || sb.DecodeTPS != 125 || sb.PrefillTPS != 0 || sb.TTFTMS != 750 {
		t.Fatalf("b = %+v", sb)
	}
	if len(got) != 2 {
		t.Fatalf("recipes = %v", got)
	}
	none, err := st.RecipeSpeeds("nobody", t0)
	if err != nil || len(none) != 0 {
		t.Fatalf("unknown host: %v, %v", none, err)
	}
}

// A TTFT of 0 means unknown (an answer that was not streamed), not instant: it stays out of the TTFT median, and it
// does not turn the whole duration, prefill included, into generation time for an engine with no decode speed.
func TestRecipeSpeedsUnknownTTFT(t *testing.T) {
	st := openTestStore(t)
	const a, b = "rtx-5090-32gb/a.basalt.256k", "rtx-3090-24gb/b.vllm.150k"
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	add := func(at time.Time, recipe string, decode float64, ttft, dur int64) {
		t.Helper()
		if err := st.AddRequest(Request{At: at, Host: "alpaca", Recipe: recipe, API: "chat", Status: 200, Outcome: "ok",
			OutputTokens: 100, TTFTMS: ttft, DurationMS: dur, DecodeTPS: decode}); err != nil {
			t.Fatal(err)
		}
	}
	// a: two streamed answers (ttft 900 and 1100) and two that were not (ttft 0), all with a decode speed.
	add(t0, a, 100, 900, 2000)
	add(t0.Add(time.Minute), a, 100, 1100, 2000)
	add(t0.Add(2*time.Minute), a, 100, 0, 2000)
	add(t0.Add(3*time.Minute), a, 100, 0, 2000)
	// b: no decode speed; the answer without a TTFT cannot be told apart from prefill and does not count.
	add(t0, b, 0, 1000, 3000)
	add(t0.Add(time.Minute), b, 0, 0, 3000)
	got, err := st.RecipeSpeeds("alpaca", t0.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if sa := got[a]; sa.Runs != 4 || sa.TTFTMS != 1000 {
		t.Fatalf("a = %+v, want 4 runs and the median of 900 and 1100", sa)
	}
	if sb := got[b]; sb.Runs != 1 || sb.DecodeTPS != 50 {
		t.Fatalf("b = %+v, want 1 run at 50 tok/s", sb)
	}
}
