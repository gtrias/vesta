package exam

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func report(probe *ProbeSummary, modes ...ModeReport) Report {
	return Report{Candidate: "m", Probe: probe, Modes: modes}
}

func TestEvaluateBar(t *testing.T) {
	probeOK := &ProbeSummary{Ran: 20, Passed: 20, Accuracy: 1, Pass: true}
	ref := report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 0.8}, ModeReport{Mode: ModeForgiving, CompletionRate: 0.8})
	for name, c := range map[string]struct {
		cand      Report
		bar       Bar
		pass      bool
		why       string // a part of the first reason
		forgiving bool
	}{
		"clears the default bar": {report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 0.7}), Bar{}, true, "", false},
		"completion under the share of the reference's": {report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 0.6}),
			Bar{}, false, "completes 60 % against the reference's 80 %", false},
		"a lower share is allowed by the bar": {report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 0.6}),
			Bar{Completion: ptr(0.5)}, true, "", false},
		"a failed Probe fails": {report(&ProbeSummary{Accuracy: 0.8, Silent: 2}, ModeReport{Mode: ModeStrict, CompletionRate: 1}),
			Bar{}, false, "the Probe failed (80 % of calls right, 2 silent stops)", false},
		"no Probe result fails": {report(nil, ModeReport{Mode: ModeStrict, CompletionRate: 1}), Bar{}, false, "no Probe result", false},
		"silent stops over the bar": {report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 1, SilentRate: 0.1}),
			Bar{}, false, "silent stops on 10.0 % of turns", false},
		"strict fails, forgiving passes": {report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 0.2},
			ModeReport{Mode: ModeForgiving, CompletionRate: 0.8}), Bar{}, false, "completes 20 %", true},
		"cost never excludes": {report(probeOK, ModeReport{Mode: ModeStrict, CompletionRate: 0.8, CostPerSolvedUSD: ptr(1e6)}),
			Bar{}, true, "", false},
	} {
		v := Evaluate(c.cand, ref, c.bar)
		if v.Pass != c.pass || v.ForgivingOnly != c.forgiving {
			t.Errorf("%s: %+v, want pass %v forgiving-only %v", name, v, c.pass, c.forgiving)
		}
		if c.why != "" && (len(v.Why) == 0 || !strings.Contains(v.Why[0], c.why)) {
			t.Errorf("%s: why = %q, want %q", name, v.Why, c.why)
		}
	}
}

func TestCostRankOrdersByQuotaThenGPUThenCompletion(t *testing.T) {
	local := ModeReport{CostPerSolvedUSD: ptr(0.0), GPUPerSolved: ptr(30.0), CompletionRate: 0.7}
	slowLocal := ModeReport{CostPerSolvedUSD: ptr(0.0), GPUPerSolved: ptr(90.0), CompletionRate: 0.9}
	provider := ModeReport{CostPerSolvedUSD: ptr(0.4), CompletionRate: 0.9}
	none := ModeReport{}
	if CostRank(local, provider) >= 0 || CostRank(local, slowLocal) >= 0 || CostRank(provider, none) >= 0 || CostRank(none, provider) <= 0 {
		t.Fatalf("order wrong: local %d, gpu %d, provider-vs-none %d", CostRank(local, provider), CostRank(local, slowLocal), CostRank(provider, none))
	}
}

func TestLoadBars(t *testing.T) {
	dir := t.TempDir()
	if b, err := LoadBars(dir); err != nil || len(b.Roles) != 0 {
		t.Fatalf("no bars.json: %+v, %v", b, err)
	}
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "bars.json"), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"roles": {"default": {"completion": 0.9}, "task": {}}}`)
	b, err := LoadBars(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.Roles["default"]; got.MinCompletion() != 0.9 || got.MaxSilentRate() != DefaultBarSilentRate {
		t.Fatalf("default bar: %+v", got)
	}
	if got := b.Roles["task"]; got.MinCompletion() != DefaultBarCompletion {
		t.Fatalf("an empty bar takes the defaults: %+v", got)
	}
	for _, bad := range []string{`{"roles": {"default": {"completion": 9}}}`, `{"roles": {"default": {"silent_stops": -1}}}`,
		`{"roles": {"default": {"cost": 1}}}`, `{"roles": {"Bad Name": {}}}`} {
		write(bad)
		if _, err := LoadBars(dir); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}
