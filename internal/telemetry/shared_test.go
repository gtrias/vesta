package telemetry

import (
	"context"
	"testing"
	"time"
)

func TestSharedAnswersAreTheirOwnSeries(t *testing.T) {
	st := openTestStore(t)
	const r = "rtx-5090-32gb/a.basalt.256k"
	t0 := time.Now().Add(-time.Hour)
	add := func(i int, decode float64, shared bool) {
		q := Request{At: t0.Add(time.Duration(i) * time.Minute), Host: "alpaca", Recipe: r, API: "chat", Status: 200, Outcome: "ok",
			OutputTokens: 200, DecodeTPS: decode, Shared: shared}
		if err := st.AddRequest(q); err != nil {
			t.Fatal(err)
		}
	}
	add(0, 100, false)
	add(1, 120, false)
	add(2, 40, true)
	add(3, 50, true)
	sp, err := st.RecipeSpeeds("alpaca", t0.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := sp[r]
	if got.Runs != 2 || got.DecodeTPS != 110 || got.SharedRuns != 2 || got.SharedDecodeTPS != 45 {
		t.Fatalf("speed = %+v, want 2 solo runs at 110 and 2 shared at 45", got)
	}
	reqs, err := st.Requests("alpaca", 10, 0)
	if err != nil || len(reqs) != 4 || !reqs[0].Shared || reqs[3].Shared {
		t.Fatalf("Requests = %+v, %v: shared did not round-trip", reqs, err)
	}
}

func TestPeakLeavesOutSamplesOfASharedCard(t *testing.T) {
	st := openTestStore(t)
	const r = "rtx-5090-32gb/a.basalt.256k"
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	if err := st.AddEvent(Event{At: t0, Host: "alpaca", Deployment: "a", Recipe: r, Kind: KindRequested, Cause: "cli"}); err != nil {
		t.Fatal(err)
	}
	for i, s := range []Sample{
		{Deployment: "a", DeploymentVRAM: 10 << 30, Holders: 1},
		{Deployment: "a", DeploymentVRAM: 30 << 30, Holders: 2, Holdings: map[string]uint64{"a": 30 << 30, "b": 2 << 30}},
	} {
		s.At, s.Host, s.GPU = t0.Add(time.Duration(i)*time.Second), "alpaca", 0
		if err := st.AddSample(s); err != nil {
			t.Fatal(err)
		}
		if err := st.AddHoldings(s.At, s.Host, s.Holdings); err != nil {
			t.Fatal(err)
		}
	}
	p, ok, err := st.PeakFor(r)
	if err != nil || !ok || p.VRAM != 10<<30 {
		t.Fatalf("PeakFor = %+v %v %v, want the solo 10 GiB, not the shared 30", p, ok, err)
	}
	h, err := st.Holdings("alpaca", t0.Add(time.Second))
	if err != nil || h["a"] != 30<<30 || h["b"] != 2<<30 || len(h) != 2 {
		t.Fatalf("Holdings = %v, %v", h, err)
	}
}

func TestTickRecordsEachHolderOfASharedCard(t *testing.T) {
	st := openTestStore(t)
	at := time.UnixMilli(1_800_000_000_000)
	held := map[string]uint64{"coder": 8 << 30, "inkling": 12 << 30}
	s := NewSampler(st, "alpaca", fixedUsage(held), func() string { return "inkling" })
	s.queryGPU = fixedGPU("0, 0000:03:00.0, 31618, 32607, 99, 450.86, 66.91\n")
	s.readMeminfo = fixedMeminfo
	s.now = func() time.Time { return at }
	if _, err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	x, ok, err := st.LatestSample("alpaca", at.Add(-time.Second))
	if err != nil || !ok {
		t.Fatalf("LatestSample = %v %v", ok, err)
	}
	if x.Holders != 2 || x.Deployment != "inkling" || x.DeploymentVRAM != 12<<30 || x.Holdings["coder"] != 8<<30 || len(x.Holdings) != 2 {
		t.Fatalf("sample = %+v: want two holders, inkling primary, each one's own share", x)
	}
	// The card holds 31618 MiB: 20 GiB are the Deployments', the rest is other processes'; the coder is not one of them.
	other, err := st.LeastOther("alpaca", at.Add(-time.Second))
	if err != nil || other != 31618<<20-20<<30 {
		t.Fatalf("LeastOther = %d, %v; want the usage less both holders (%d)", other, err, uint64(31618<<20-20<<30))
	}
}

func TestSeriesAndNewestSampleCarryEachHoldersShare(t *testing.T) {
	st := openTestStore(t)
	t0 := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	for i := range 2 {
		at := t0.Add(time.Duration(i) * time.Second)
		s := Sample{At: at, Host: "alpaca", Deployment: "a", DeploymentVRAM: 3 << 30, VRAMUsed: 8 << 30, VRAMTotal: 32 << 30}
		if i == 1 {
			s.Holders = 2
		}
		if err := st.AddSample(s); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := st.AddHoldings(at, "alpaca", map[string]uint64{"a": 3 << 30, "b": 2 << 30}); err != nil {
				t.Fatal(err)
			}
		}
	}
	ser, err := st.Series("alpaca", t0, t0.Add(time.Minute), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(ser.Holdings) != 2 || ser.Holdings[0] != nil || ser.Holdings[1]["b"] != 2<<30 || ser.Holdings[1]["a"] != 3<<30 {
		t.Fatalf("Holdings = %v: want only the shared second to carry them", ser.Holdings)
	}
	x, ok, err := st.NewestSample("alpaca")
	if err != nil || !ok || x.Holders != 2 || x.Holdings["b"] != 2<<30 {
		t.Fatalf("NewestSample = %+v %v %v", x, ok, err)
	}
}
