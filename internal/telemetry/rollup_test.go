package telemetry

import (
	"testing"
	"time"
)

func TestRollupBeforeAveragesWholeMinutes(t *testing.T) {
	st := openTestStore(t)
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	rows := []Sample{
		{At: base, GPU: 0, VRAMUsed: 10, DeploymentVRAM: 100, RAMUsed: 5, RAMTotal: 64},
		{At: base.Add(20 * time.Second), GPU: 0, VRAMUsed: 20, DeploymentVRAM: 300, RAMUsed: 9, RAMTotal: 64},
		{At: base.Add(40 * time.Second), GPU: 0, VRAMUsed: 30, DeploymentVRAM: 200, RAMUsed: 7, RAMTotal: 64},
		{At: base.Add(5 * time.Second), GPU: 1, VRAMUsed: 50, DeploymentVRAM: 0, RAMUsed: 5, RAMTotal: 64},
		{At: base.Add(time.Minute + 10*time.Second), GPU: 0, VRAMUsed: 40, RAMTotal: 64},
		// Newer than the cutoff: must stay a 1 s row.
		{At: base.Add(2*time.Minute + 10*time.Second), GPU: 0, VRAMUsed: 60, RAMTotal: 64},
	}
	for _, r := range rows {
		r.Host, r.Deployment = "alpaca", "coder-3d"
		if err := st.AddSample(r); err != nil {
			t.Fatal(err)
		}
	}

	// The cutoff falls inside minute 2, so minutes 0 and 1 are whole and old enough; minute 2 is left alone.
	if err := st.rollupBefore(base.Add(2*time.Minute+30*time.Second), time.Time{}); err != nil {
		t.Fatal(err)
	}

	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m'`); n != 3 {
		t.Fatalf("1m rows = %d, want 3 (minute 0 gpu 0, minute 0 gpu 1, minute 1 gpu 0)", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s'`); n != 1 {
		t.Fatalf("1s rows = %d, want 1 (the sample in minute 2)", n)
	}
	var vramUsed, deploymentVRAM, ramUsed uint64
	err := st.db.QueryRow(`SELECT vram_used, deployment_vram, ram_used FROM samples
		WHERE resolution = '1m' AND gpu = 0 AND at = ?`, base.UnixMilli()).Scan(&vramUsed, &deploymentVRAM, &ramUsed)
	if err != nil {
		t.Fatal(err)
	}
	// vram_used is averaged (10, 20, 30); the peak columns keep the maximum (300 and 9).
	if vramUsed != 20 || deploymentVRAM != 300 || ramUsed != 9 {
		t.Fatalf("minute 0 gpu 0: vram_used=%d deployment_vram=%d ram_used=%d, want 20 300 9", vramUsed, deploymentVRAM, ramUsed)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m' AND gpu = 0 AND at = ?`, base.Add(time.Minute).UnixMilli()); n != 1 {
		t.Fatalf("minute 1 gpu 0 rows = %d, want 1", n)
	}
}

func TestRollupAppliesAge(t *testing.T) {
	st := openTestStore(t)
	now := time.Now()
	for _, at := range []time.Time{now.Add(-30 * time.Hour), now.Add(-23 * time.Hour)} {
		if err := st.AddSample(Sample{At: at, Host: "alpaca", Deployment: "coder-3d"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Rollup(rollupAge); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m'`); n != 1 {
		t.Fatalf("1m rows = %d, want 1 (the 30 h old sample)", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s'`); n != 1 {
		t.Fatalf("1s rows = %d, want 1 (the 23 h old sample)", n)
	}
}

func TestRollupReleasesFreedPages(t *testing.T) {
	st := openTestStore(t)
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Minute)
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20000; i++ {
		if _, err := tx.Exec(`INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total,
			deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total)
			VALUES (?, '1s', 'alpaca', 'coder-3d', 0, 1, 2, 3, 4, 5, 6, 7, 8)`, old.Add(time.Duration(i)*time.Second).UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	pages := count(t, st, `PRAGMA page_count`)
	if err := st.Rollup(rollupAge); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `PRAGMA freelist_count`); n != 0 {
		t.Fatalf("freelist_count = %d after rollup, want 0", n)
	}
	if after := count(t, st, `PRAGMA page_count`); after >= pages/2 {
		t.Fatalf("page_count = %d after rollup, want under half of %d", after, pages)
	}
}

func TestRollupPrunesOldMinutesKeepingPeaks(t *testing.T) {
	st := openTestStore(t)
	now := time.Now()
	old := now.Add(-100 * 24 * time.Hour).Truncate(time.Minute)
	fresh := now.Add(-80 * 24 * time.Hour).Truncate(time.Minute)
	insert := func(at time.Time, deployment string, vram, ram uint64) {
		t.Helper()
		_, err := st.db.Exec(`INSERT INTO samples (at, resolution, host, deployment, gpu, vram_used, vram_total,
			deployment_vram, util_pct, power_w, temp_c, ram_used, ram_total)
			VALUES (?, '1m', 'alpaca', ?, 0, 1, 2, ?, 4, 5, 6, ?, 8)`, at.UnixMilli(), deployment, vram, ram)
		if err != nil {
			t.Fatal(err)
		}
	}
	// coder-3d: the VRAM peak and the RAM peak are two different old rows; the rest of its old rows go.
	insert(old, "coder-3d", 10, 90)
	insert(old.Add(time.Minute), "coder-3d", 30, 20)
	insert(old.Add(2*time.Minute), "coder-3d", 20, 50)
	insert(old.Add(3*time.Minute), "coder-3d", 30, 20) // ties the VRAM peak: only one of the two stays
	// An idle sample names no Deployment and has no peak to keep.
	insert(old, "", 0, 70)
	// Younger than 90 days: untouched.
	insert(fresh, "coder-3d", 5, 5)

	if err := st.Rollup(rollupAge); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m' AND at < ?`, now.Add(-minuteKeep).UnixMilli()); n != 2 {
		t.Fatalf("1m rows older than 90 days = %d, want 2 (the RAM peak and the VRAM peak)", n)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE at = ?`, fresh.UnixMilli()); n != 1 {
		t.Fatalf("row 80 days old = %d, want 1", n)
	}
	var vram, ram uint64
	if err := st.db.QueryRow(`SELECT MAX(deployment_vram), MAX(ram_used) FROM samples WHERE deployment = 'coder-3d'`).Scan(&vram, &ram); err != nil {
		t.Fatal(err)
	}
	if vram != 30 || ram != 90 {
		t.Fatalf("coder-3d peaks after prune = %d vram, %d ram, want 30 and 90", vram, ram)
	}
	// A second pass changes nothing.
	if err := st.Rollup(rollupAge); err != nil {
		t.Fatal(err)
	}
	if n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1m'`); n != 3 {
		t.Fatalf("1m rows after the second pass = %d, want 3", n)
	}
}

// A switch inside a minute rolls up to two 1 m rows with the same at; the bucket is named for the Deployment that
// ran last, not the one that sorts first.
func TestSeriesNamesTheNewestDeploymentAfterRollup(t *testing.T) {
	st := openTestStore(t)
	base := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	for i, dep := range []string{"a-old", "b-new"} { // a-old sorts first, b-new ran last
		if err := st.AddSample(Sample{At: base.Add(time.Duration(10+20*i) * time.Second), Host: "alpaca",
			Deployment: dep, GPU: 0, VRAMUsed: 1, VRAMTotal: 2}); err != nil {
			t.Fatal(err)
		}
	}
	names := func() []string {
		t.Helper()
		got, err := st.Series("alpaca", base, base.Add(5*time.Minute), 5*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return got.Deployment
	}
	before := names()
	if err := st.rollupBefore(base.Add(time.Hour), time.Time{}); err != nil {
		t.Fatal(err)
	}
	if after := names(); len(after) == 0 || len(before) == 0 || after[0] != "b-new" || before[0] != "b-new" {
		t.Fatalf("deployment before rollup %v, after %v, want b-new in both", before, after)
	}
}
