package telemetry

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// readBase is a whole minute, so minute buckets line up with it.
var readBase = time.UnixMilli(1_800_000_000_000)

func seedEvent(t *testing.T, st *Store, host string, at time.Time, kind string) {
	t.Helper()
	if err := st.AddEvent(Event{At: at, Host: host, Deployment: "coder-3d", Recipe: "coder-3d", Kind: kind, Cause: "cli"}); err != nil {
		t.Fatal(err)
	}
}

func seedRequest(t *testing.T, st *Store, host string, at time.Time) {
	t.Helper()
	if err := st.AddRequest(Request{At: at, Host: host, Deployment: "coder-3d", Recipe: "coder-3d", Client: "omp", API: "chat", Status: 200, Outcome: "ok"}); err != nil {
		t.Fatal(err)
	}
}

// seedMinuteSample writes a '1m' row for alpaca, as Rollup does.
func seedMinuteSample(t *testing.T, st *Store, at time.Time, deployment string, vramUsed uint64) {
	t.Helper()
	if _, err := st.db.Exec(`INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total, deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total)
		VALUES (?, '1m', 'alpaca', ?, 0, ?, 0, 0, 0, 0, 0, 0, 0)`, at.UnixMilli(), deployment, vramUsed); err != nil {
		t.Fatal(err)
	}
}

// show formats a column value for a failure message: nil for a gap.
func show[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func wantU(t *testing.T, what string, got *uint64, want uint64) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s = %v, want %d", what, show(got), want)
	}
}

func wantF(t *testing.T, what string, got *float64, want float64) {
	t.Helper()
	if got == nil || *got != want {
		t.Fatalf("%s = %v, want %v", what, show(got), want)
	}
}

func requestIDs(rs []StoredRequest) []int64 {
	ids := []int64{}
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestSeriesReadsGPUZeroOnly(t *testing.T) {
	st := openTestStore(t)
	for _, x := range []Sample{
		{At: readBase, Host: "alpaca", Deployment: "coder-3d", GPU: 0, VRAMUsed: 10, VRAMTotal: 24, DeploymentVRAM: 5, UtilPct: 10, PowerW: 100, TempC: 50, RAMUsed: 1000, RAMTotal: 2000},
		{At: readBase, Host: "alpaca", GPU: 1, VRAMUsed: 30, VRAMTotal: 24, UtilPct: 30, PowerW: 200, TempC: 60, RAMUsed: 1000, RAMTotal: 2000},
		{At: readBase.Add(time.Second), Host: "alpaca", GPU: 1, VRAMUsed: 99},
	} {
		if err := st.AddSample(x); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.Series("alpaca", readBase, readBase.Add(2*time.Second), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.T, []int64{readBase.Unix()}) {
		t.Fatalf("T = %v, want only the GPU 0 bucket at %d", got.T, readBase.Unix())
	}
	wantU(t, "vram_used", got.VRAMUsed[0], 10)
	wantU(t, "vram_total", got.VRAMTotal[0], 24)
	wantU(t, "deployment_vram", got.DeploymentVRAM[0], 5)
	if got.Deployment[0] != "coder-3d" {
		t.Fatalf("deployment = %q, want coder-3d", got.Deployment[0])
	}
	wantF(t, "power_w", got.PowerW[0], 100)
	wantF(t, "temp_c", got.TempC[0], 50)
	wantF(t, "util_pct", got.UtilPct[0], 10)
	wantU(t, "ram_used", got.RAMUsed[0], 1000)
	wantU(t, "ram_total", got.RAMTotal[0], 2000)
}

func TestSeriesGapGetsOneNilRow(t *testing.T) {
	st := openTestStore(t)
	for _, off := range []int{0, 1, 2, 40} {
		if err := st.AddSample(Sample{At: readBase.Add(time.Duration(off) * time.Second), Host: "alpaca", VRAMUsed: uint64(off + 1)}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.Series("alpaca", readBase, readBase.Add(41*time.Second), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	base := readBase.Unix()
	if want := []int64{base, base + 1, base + 2, base + 3, base + 40}; !slices.Equal(got.T, want) {
		t.Fatalf("T = %v, want %v", got.T, want)
	}
	if got.VRAMUsed[3] != nil {
		t.Fatalf("gap row VRAMUsed = %v, want nil", *got.VRAMUsed[3])
	}
	wantU(t, "vram_used after the gap", got.VRAMUsed[4], 41)
}

func TestSeriesTenSecondIdleSamplesDrawWithoutGaps(t *testing.T) {
	st := openTestStore(t)
	for _, off := range []int{0, 10, 20, 30} {
		if err := st.AddSample(Sample{At: readBase.Add(time.Duration(off) * time.Second), Host: "alpaca", VRAMUsed: uint64(off + 1)}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.Series("alpaca", readBase, readBase.Add(31*time.Second), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	base := readBase.Unix()
	if want := []int64{base, base + 10, base + 20, base + 30}; !slices.Equal(got.T, want) {
		t.Fatalf("T = %v, want %v", got.T, want)
	}
	for i := range got.VRAMUsed {
		if got.VRAMUsed[i] == nil {
			t.Fatalf("row %d is a gap, want a sample", i)
		}
	}
}

func TestSeriesLongerStepUsesMinuteRows(t *testing.T) {
	st := openTestStore(t)
	for i := range 60 {
		if err := st.AddSample(Sample{At: readBase.Add(time.Duration(i) * time.Second), Host: "alpaca", VRAMUsed: uint64(i + 1), PowerW: float64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	seedMinuteSample(t, st, readBase.Add(time.Minute), "coder-3d", 7)

	minute, err := st.Series("alpaca", readBase, readBase.Add(2*time.Minute), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	base := readBase.Unix()
	if !slices.Equal(minute.T, []int64{base, base + 60}) {
		t.Fatalf("T = %v, want [%d %d]", minute.T, base, base+60)
	}
	wantU(t, "minute 0 vram_used", minute.VRAMUsed[0], 60)
	wantF(t, "minute 0 power_w", minute.PowerW[0], 29.5)
	wantU(t, "minute 1 vram_used", minute.VRAMUsed[1], 7)
	if minute.Deployment[1] != "coder-3d" {
		t.Fatalf("minute 1 deployment = %q, want coder-3d", minute.Deployment[1])
	}

	second, err := st.Series("alpaca", readBase, readBase.Add(2*time.Minute), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(second.T); n != 60 {
		t.Fatalf("step 1 s rows = %d, want 60: '1m' rows must not be read at step 1 s", n)
	}
}

func TestEventsBetweenAndAfter(t *testing.T) {
	st := openTestStore(t)
	// Ids 1 to 4, in this order.
	seedEvent(t, st, "alpaca", readBase, KindReady)
	seedEvent(t, st, "alpaca", readBase.Add(time.Second), KindDrained)
	seedEvent(t, st, "alpaca", readBase.Add(2*time.Second), KindStopped)
	seedEvent(t, st, "basalt", readBase.Add(time.Second), KindReady)

	between, err := st.EventsBetween("alpaca", readBase, readBase.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(between) != 2 || between[0].Kind != KindReady || between[1].Kind != KindDrained {
		t.Fatalf("EventsBetween = %+v, want ready then drained (the window excludes its end)", between)
	}

	after, err := st.EventsAfter("alpaca", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 || after[0].ID != 2 || after[1].ID != 3 {
		t.Fatalf("EventsAfter(1) = %+v, want ids 2 and 3", after)
	}
	if after[0].Deployment != "coder-3d" || !after[0].At.Equal(readBase.Add(time.Second)) {
		t.Fatalf("EventsAfter(1)[0] = %+v, want the drained event at %v", after[0], readBase.Add(time.Second))
	}
}

func TestEventsAfterIsCappedAtPage(t *testing.T) {
	st := openTestStore(t)
	for i := range readPage + 10 {
		seedEvent(t, st, "alpaca", readBase.Add(time.Duration(i)*time.Millisecond), KindReady)
	}

	got, err := st.EventsAfter("alpaca", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != readPage || got[0].ID != 1 {
		t.Fatalf("EventsAfter returned %d rows starting at id %d, want %d rows from id 1", len(got), got[0].ID, readPage)
	}
}

func TestEmptyReadsEncodeAsArrays(t *testing.T) {
	st := openTestStore(t)
	from, to := readBase, readBase.Add(time.Minute)

	series, err := st.Series("alpaca", from, to, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if series.T == nil || series.VRAMUsed == nil || series.Deployment == nil {
		t.Fatalf("empty Series has nil columns: %+v", series)
	}
	b, err := json.Marshal(series)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"t":[]`, `"vram_used":[]`, `"deployment":[]`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("empty Series JSON %s lacks %s", b, want)
		}
	}

	events, err := st.EventsBetween("alpaca", from, to)
	if err != nil {
		t.Fatal(err)
	}
	after, err := st.EventsAfter("alpaca", 0)
	if err != nil {
		t.Fatal(err)
	}
	requests, err := st.Requests("alpaca", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	requestsAfter, err := st.RequestsAfter("alpaca", 0)
	if err != nil {
		t.Fatal(err)
	}
	if events == nil || after == nil || requests == nil || requestsAfter == nil {
		t.Fatalf("empty reads returned nil: events %v, after %v, requests %v, requests after %v",
			events == nil, after == nil, requests == nil, requestsAfter == nil)
	}
}

func TestRequestsNewestFirstAndAfter(t *testing.T) {
	st := openTestStore(t)
	// Ids 1 to 4, in this order.
	seedRequest(t, st, "alpaca", readBase)
	seedRequest(t, st, "alpaca", readBase.Add(time.Second))
	seedRequest(t, st, "alpaca", readBase.Add(2*time.Second))
	seedRequest(t, st, "basalt", readBase)

	newest, err := st.Requests("alpaca", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requestIDs(newest), []int64{3, 2}) {
		t.Fatalf("Requests(limit 2, before 0) ids = %v, want [3 2]", requestIDs(newest))
	}

	older, err := st.Requests("alpaca", 10, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requestIDs(older), []int64{2, 1}) {
		t.Fatalf("Requests(before 3) ids = %v, want [2 1]", requestIDs(older))
	}

	after, err := st.RequestsAfter("alpaca", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requestIDs(after), []int64{2, 3}) {
		t.Fatalf("RequestsAfter(1) ids = %v, want [2 3]", requestIDs(after))
	}
}

func TestRequestsSinceKeepsTheWindowNewestFirst(t *testing.T) {
	st := openTestStore(t)
	seedRequest(t, st, "alpaca", readBase.Add(-time.Hour)) // 1: before the window
	seedRequest(t, st, "alpaca", readBase)                 // 2: at its start
	seedRequest(t, st, "alpaca", readBase.Add(time.Minute))
	seedRequest(t, st, "basalt", readBase.Add(time.Minute))
	seedRequest(t, st, "alpaca", readBase.Add(2*time.Minute))
	got, err := st.RequestsSince("alpaca", readBase, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requestIDs(got), []int64{5, 3, 2}) {
		t.Fatalf("RequestsSince ids = %v, want [5 3 2]", requestIDs(got))
	}
	capped, err := st.RequestsSince("alpaca", readBase, 2)
	if err != nil || !slices.Equal(requestIDs(capped), []int64{5, 3}) {
		t.Fatalf("capped ids = %v, %v; want the newest 2", requestIDs(capped), err)
	}
}

func TestLastIDsAndNewestSample(t *testing.T) {
	st := openTestStore(t)
	ev, rq, err := st.LastIDs("alpaca")
	if err != nil {
		t.Fatal(err)
	}
	if ev != 0 || rq != 0 {
		t.Fatalf("LastIDs on an empty store = %d, %d, want 0, 0", ev, rq)
	}
	if _, ok, err := st.NewestSample("alpaca"); err != nil || ok {
		t.Fatalf("NewestSample on an empty store: ok = %v, err = %v; want false, nil", ok, err)
	}

	seedEvent(t, st, "alpaca", readBase, KindReady)
	seedRequest(t, st, "alpaca", readBase)
	seedRequest(t, st, "alpaca", readBase.Add(time.Second))
	ev, rq, err = st.LastIDs("alpaca")
	if err != nil {
		t.Fatal(err)
	}
	if ev != 1 || rq != 2 {
		t.Fatalf("LastIDs = %d, %d, want 1, 2", ev, rq)
	}

	if err := st.AddSample(Sample{At: readBase, Host: "alpaca", Deployment: "coder-3d", VRAMUsed: 5}); err != nil {
		t.Fatal(err)
	}
	seedMinuteSample(t, st, readBase.Add(time.Minute), "coder-3d", 7)
	x, ok, err := st.NewestSample("alpaca")
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !x.At.Equal(readBase.Add(time.Minute)) || x.VRAMUsed != 7 || x.Host != "alpaca" {
		t.Fatalf("NewestSample = %+v, ok %v; want the '1m' row at %v", x, ok, readBase.Add(time.Minute))
	}
}

func TestJSONUsesSnakeCaseTags(t *testing.T) {
	ev, err := json.Marshal(StoredEvent{ID: 7, Event: Event{Deployment: "coder-3d", LoadMS: 41000}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"id":7`, `"deployment":"coder-3d"`, `"load_ms":41000`} {
		if !strings.Contains(string(ev), want) {
			t.Fatalf("event JSON %s lacks %s", ev, want)
		}
	}
	sm, err := json.Marshal(Sample{VRAMUsed: 3, DeploymentVRAM: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"vram_used":3`, `"deployment_vram":2`} {
		if !strings.Contains(string(sm), want) {
			t.Fatalf("sample JSON %s lacks %s", sm, want)
		}
	}
}

func TestRequestReadsCarryThePoolChoice(t *testing.T) {
	st := openTestStore(t)
	err := st.AddRequest(Request{At: readBase, Host: "alpaca", Recipe: "r", Client: "omp", API: "chat", Status: 409,
		Outcome: "error", Pool: "auto", PoolReason: "context", PoolWhy: "5h quota 40%", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	newest, err := st.Requests("alpaca", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	since, err := st.RequestsSince("alpaca", readBase, 1)
	if err != nil {
		t.Fatal(err)
	}
	after, err := st.RequestsAfter("alpaca", 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][]StoredRequest{"Requests": newest, "RequestsSince": since, "RequestsAfter": after} {
		if len(got) != 1 || got[0].Pool != "auto" || got[0].PoolReason != "context" || got[0].PoolWhy != "5h quota 40%" || got[0].Status != 409 {
			t.Errorf("%s = %+v, want the Pool auto, reason context, why and status 409 kept", name, got)
		}
	}
}
