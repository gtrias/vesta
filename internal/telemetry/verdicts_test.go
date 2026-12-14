package telemetry

import (
	"testing"
	"time"
)

func TestVerdictsLastOnAPairWins(t *testing.T) {
	st := openTestStore(t)
	at := time.UnixMilli(1_700_000_000_000)
	for _, v := range []Verdict{
		{At: at, Sample: "s1", Model: "m", Pick: "A", Verdict: "candidate"},
		{At: at, Sample: "s1", Model: "other", Pick: "tie", Verdict: "tie"},
		{At: at.Add(time.Second), Sample: "s1", Model: "m", Pick: "B", Verdict: "reference", Note: "changed my mind"},
	} {
		if err := st.AddVerdict(v); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.Verdicts()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d pairs, want 2: %+v", len(got), got)
	}
	if v := got[VerdictKey{"s1", "m"}]; v.Verdict != "reference" || v.Note != "changed my mind" || !v.At.Equal(at.Add(time.Second)) {
		t.Fatalf("pair s1/m = %+v, want the later verdict", v)
	}
}

func TestImportVerdictsSkipsWhatAnEarlierImportAdded(t *testing.T) {
	st := openTestStore(t)
	at := time.UnixMilli(1_700_000_000_000)
	vs := []Verdict{
		{At: at, Sample: "s1", Model: "m", Pick: "A", Verdict: "candidate"},
		{At: at.Add(time.Second), Sample: "s2", Model: "m", Pick: "tie", Verdict: "tie"},
	}
	if n, err := st.ImportVerdicts(vs); err != nil || n != 2 {
		t.Fatalf("first import: %d, %v; want 2", n, err)
	}
	if n, err := st.ImportVerdicts(vs); err != nil || n != 0 {
		t.Fatalf("second import: %d, %v; want 0", n, err)
	}
	if c := count(t, st, `SELECT count(*) FROM verdicts`); c != 2 {
		t.Fatalf("%d rows, want 2", c)
	}
}
