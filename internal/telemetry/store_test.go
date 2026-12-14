package telemetry

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// openTestStore opens a fresh database in a temp directory and closes it when the test ends.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "telemetry.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// count runs a query that returns one integer.
func count(t *testing.T, st *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitFor polls ok until it returns true, failing the test after five seconds.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestOpenCreatesSchemaAndWAL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "telemetry.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	var mode string
	if err := st.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	var timeout int
	if err := st.db.QueryRow(`PRAGMA busy_timeout`).Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if timeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", timeout)
	}
	for _, table := range []string{"events", "requests", "samples", "transcripts"} {
		if n := count(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table); n != 1 {
			t.Fatalf("table %s missing", table)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopening an existing file keeps working: the schema is idempotent.
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAddEventWritesRow(t *testing.T) {
	st := openTestStore(t)
	err := st.AddEvent(Event{
		At:         time.UnixMilli(1_800_000_000_000),
		Host:       "alpaca",
		Deployment: "inkling-2-mini-3d-coder.llama.cpp.64k",
		Recipe:     "rtx-5090-32gb/inkling-2-mini-3d-coder.llama.cpp.64k",
		Kind:       KindReady,
		Cause:      "client:omp",
		VRAM:       28 << 30,
		LoadMS:     41000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM events WHERE kind = 'ready' AND cause = 'client:omp' AND load_ms = 41000 AND vram = ?`, uint64(28<<30)); n != 1 {
		t.Fatalf("ready event rows = %d, want 1", n)
	}
}

func TestAddRequestStoresMeasurements(t *testing.T) {
	st := openTestStore(t)
	err := st.AddRequest(Request{
		At:            time.UnixMilli(1_800_000_000_000),
		Host:          "alpaca",
		Deployment:    "coder-3d",
		Recipe:        "rtx-5090-32gb/inkling-2-mini-3d-coder.llama.cpp.64k",
		Client:        "omp",
		API:           "chat",
		Status:        200,
		Outcome:       "ok",
		PromptTokens:  1200,
		CachedTokens:  800,
		OutputTokens:  300,
		TTFTMS:        412,
		DurationMS:    9000,
		PrefillTPS:    1313.5,
		DecodeTPS:     55.6,
		DraftOffered:  3,
		DraftAccepted: 2,
		Effort:        "high",
	})
	if err != nil {
		t.Fatal(err)
	}
	var outcome, effort string
	var ttft int64
	var decode float64
	if err := st.db.QueryRow(`SELECT outcome, effort, ttft_ms, decode_tps FROM requests`).Scan(&outcome, &effort, &ttft, &decode); err != nil {
		t.Fatal(err)
	}
	if outcome != "ok" || effort != "high" || ttft != 412 || decode != 55.6 {
		t.Fatalf("stored outcome=%q effort=%q ttft=%d decode=%v", outcome, effort, ttft, decode)
	}
}

func TestAddSampleWritesOneSecondRow(t *testing.T) {
	st := openTestStore(t)
	at := time.UnixMilli(1_800_000_000_000)
	err := st.AddSample(Sample{
		At:             at,
		Host:           "alpaca",
		Deployment:     "coder-3d",
		GPU:            0,
		VRAMUsed:       31618 << 20,
		VRAMTotal:      32607 << 20,
		DeploymentVRAM: 20 << 30,
		UtilPct:        99,
		PowerW:         450.86,
		TempC:          66.91,
		RAMUsed:        25 << 30,
		RAMTotal:       64 << 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	var resolution string
	var deploymentVRAM uint64
	var power float64
	if err := st.db.QueryRow(`SELECT resolution, deployment_vram, power_w FROM samples WHERE at = ?`, at.UnixMilli()).Scan(&resolution, &deploymentVRAM, &power); err != nil {
		t.Fatal(err)
	}
	if resolution != "1s" || deploymentVRAM != 20<<30 || power != 450.86 {
		t.Fatalf("stored resolution=%q deployment_vram=%d power=%v", resolution, deploymentVRAM, power)
	}
}

func TestLatestSampleReadsNewestOneSecondRowOfHost(t *testing.T) {
	st := openTestStore(t)
	base := time.UnixMilli(1_800_000_000_000)
	add := func(host string, at time.Time, used uint64) {
		t.Helper()
		if err := st.AddSample(Sample{At: at, Host: host, Deployment: "coder-3d", VRAMUsed: used, VRAMTotal: 32 << 30, DeploymentVRAM: 20 << 30}); err != nil {
			t.Fatal(err)
		}
	}
	add("alpaca", base, 1<<30)
	add("alpaca", base.Add(time.Second), 2<<30)
	add("other", base.Add(3*time.Second), 9<<30)
	// A minute rollup of the same host, newer than both alpaca rows: LatestSample must not read it.
	if _, err := st.db.Exec(`INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total, deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total)
		VALUES (?, '1m', 'alpaca', 'coder-3d', 0, ?, ?, 0, 0, 0, 0, 0, 0)`,
		base.Add(4*time.Second).UnixMilli(), uint64(5<<30), uint64(32<<30)); err != nil {
		t.Fatal(err)
	}

	got, ok, err := st.LatestSample("alpaca", base.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !ok || !got.At.Equal(base.Add(time.Second)) || got.VRAMUsed != 2<<30 || got.Deployment != "coder-3d" || got.DeploymentVRAM != 20<<30 {
		t.Fatalf("LatestSample = %+v, %v; want the 1 s alpaca sample at %v", got, ok, base.Add(time.Second))
	}
	if _, ok, err := st.LatestSample("alpaca", base.Add(2*time.Second)); err != nil || ok {
		t.Fatalf("sample before since: ok=%v err=%v, want none", ok, err)
	}
	if _, ok, err := st.LatestSample("nobody", base.Add(-time.Hour)); err != nil || ok {
		t.Fatalf("unknown host: ok=%v err=%v, want none", ok, err)
	}
}

func TestOpenMigratesAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.db")
	// A database as an earlier vesta made it: no auto_vacuum, and the index that covered every row's Deployment.
	old, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	old.SetMaxOpenConns(1)
	for _, stmt := range schema {
		if _, err := old.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Exec(`CREATE INDEX samples_deployment ON samples (deployment)`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total,
		deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total) VALUES (1000, '1s', 'alpaca', 'coder-3d', 0, 11, 2, 3, 4, 5, 6, 7, 8)`); err != nil {
		t.Fatal(err)
	}
	var mode int
	if err := old.QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil || mode != 0 {
		t.Fatalf("test database auto_vacuum = %d, err %v; want 0", mode, err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ { // the second Open finds nothing left to migrate
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if n := count(t, st, `PRAGMA auto_vacuum`); n != incrementalVacuum {
			t.Fatalf("Open %d: auto_vacuum = %d, want %d", i, n, incrementalVacuum)
		}
		if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE vram_used = 11`); n != 1 {
			t.Fatalf("Open %d: the sample did not survive the migration", i)
		}
		if n := count(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'samples_deployment'`); n != 0 {
			t.Fatalf("Open %d: samples_deployment still exists", i)
		}
		for _, name := range []string{"samples_host_at", "samples_deployment_named"} {
			if n := count(t, st, `SELECT COUNT(*) FROM sqlite_master WHERE name = ?`, name); n != 1 {
				t.Fatalf("Open %d: index %s missing", i, name)
			}
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenCreatesIncrementalVacuumDatabase(t *testing.T) {
	st := openTestStore(t)
	if n := count(t, st, `PRAGMA auto_vacuum`); n != incrementalVacuum {
		t.Fatalf("auto_vacuum = %d, want %d", n, incrementalVacuum)
	}
}

// NewestSample runs on every stream tick of every open UI tab, so it must not scan the samples table.
func TestNewestSampleUsesTheHostIndex(t *testing.T) {
	st := openTestStore(t)
	rows, err := st.db.Query(`EXPLAIN QUERY PLAN SELECT at FROM samples WHERE host = ? AND gpu = 0 ORDER BY at DESC, id DESC LIMIT 1`, "alpaca")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "\n"
	}
	if !strings.Contains(plan, "samples_host_at") || strings.Contains(plan, "TEMP B-TREE") || strings.Contains(plan, "SCAN") {
		t.Fatalf("plan:\n%s\nwant a search of samples_host_at with no sort", plan)
	}
}

// A read that stays open must not delay the writes: the Sampler writes every second and a request records itself
// before its reply ends. The read holds an open transaction on every connection of the read pool.
func TestLongReadsDoNotDelayWrites(t *testing.T) {
	st := openTestStore(t)
	if err := st.AddSample(Sample{At: time.UnixMilli(1_800_000_000_000), Host: "alpaca"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < readConns; i++ {
		tx, err := st.read.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		rows, err := tx.Query(`SELECT at FROM samples`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		if !rows.Next() {
			t.Fatal("no sample to hold the read open")
		}
	}
	done := make(chan error, 1)
	var worst time.Duration
	go func() {
		for i := 0; i < 20; i++ {
			t0 := time.Now()
			err := st.AddSample(Sample{At: time.UnixMilli(1_800_000_001_000 + int64(i)), Host: "alpaca"})
			if err == nil {
				err = st.AddRequest(Request{At: time.UnixMilli(1_800_000_001_000 + int64(i)), Host: "alpaca", Outcome: "ok"})
			}
			if d := time.Since(t0); d > worst {
				worst = d
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("writes are stuck behind the open reads")
	}
	if worst > 500*time.Millisecond {
		t.Fatalf("slowest write took %v with reads open", worst)
	}
}

// A row the writer committed is visible to the next read, which is what the UI and the tests rely on after a record().
func TestReadSeesCommittedWrites(t *testing.T) {
	st := openTestStore(t)
	at := time.UnixMilli(1_800_000_000_000)
	if err := st.AddRequest(Request{At: at, Host: "alpaca", Outcome: "ok"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.Requests("alpaca", 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("Requests after AddRequest = %d rows, want 1", len(got))
	}
	if err := st.AddSample(Sample{At: at, Host: "alpaca", VRAMUsed: 7}); err != nil {
		t.Fatal(err)
	}
	s, ok, err := st.LatestSample("alpaca", at.Add(-time.Second))
	if err != nil || !ok || s.VRAMUsed != 7 {
		t.Fatalf("LatestSample after AddSample = %+v, %v, %v", s, ok, err)
	}
}

// The read pool cannot write, so a read path that grows an INSERT fails here instead of racing the writer.
func TestReadPoolIsReadOnly(t *testing.T) {
	st := openTestStore(t)
	if _, err := st.read.Exec(`INSERT INTO events (at, host, kind) VALUES (1, 'h', 'ready')`); err == nil {
		t.Fatal("the read pool accepted a write")
	}
}

func TestRequestIDIsStoredAndAnOlderDatabaseGainsTheColumn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telemetry.db")
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(schema[2]); err != nil { // the requests table as it was before request ids
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO requests (at, host, deployment, recipe, client, api, status, outcome, prompt_tokens,
		cached_tokens, output_tokens, ttft_ms, duration_ms, prefill_tps, decode_tps, draft_offered, draft_accepted, effort)
		VALUES (1, 'h', 'd', 'r', 'c', 'chat', 200, 'ok', 0, 0, 0, 0, 0, 0, 0, 0, 0, '')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for range 2 { // a second Open finds the column and its index there
		st, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		st.Close()
	}
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddRequest(Request{At: time.UnixMilli(2), Host: "h", API: "chat", Status: 200, Outcome: "ok", RequestID: "req_0123456789ab"}); err != nil {
		t.Fatal(err)
	}
	for name, read := range map[string]func() ([]StoredRequest, error){
		"Requests":      func() ([]StoredRequest, error) { return st.Requests("h", 10, 0) },
		"RequestsSince": func() ([]StoredRequest, error) { return st.RequestsSince("h", time.UnixMilli(0), 10) },
		"RequestsAfter": func() ([]StoredRequest, error) { return st.RequestsAfter("h", 0) },
	} {
		rs, err := read()
		if err != nil || len(rs) != 2 {
			t.Fatalf("%s: %d rows, err %v, want 2", name, len(rs), err)
		}
		byID := map[int64]string{rs[0].ID: rs[0].RequestID, rs[1].ID: rs[1].RequestID}
		if byID[1] != "" || byID[2] != "req_0123456789ab" {
			t.Fatalf("%s: request ids %v, want the old row empty and the new row's stored", name, byID)
		}
	}
}
