//go:build live

package telemetry

import (
	"context"
	"testing"
)

// TestLiveSampler takes one real sample: nvidia-smi and /proc/meminfo on this machine, into a temp database.
// Run on a Host with an NVIDIA card:
//
//	go test -tags live -run TestLiveSampler -v ./internal/telemetry/
func TestLiveSampler(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "live", func(context.Context) (map[string]uint64, error) { return nil, nil }, func() string { return "live" })
	if _, err := s.tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := count(t, st, `SELECT COUNT(*) FROM samples WHERE resolution = '1s'`)
	if n == 0 {
		t.Fatal("no samples written")
	}
	t.Logf("wrote %d samples", n)
}
