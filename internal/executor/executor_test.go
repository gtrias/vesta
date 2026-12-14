package executor

import (
	"context"
	"testing"
)

type fakeExecutor struct{}

func (fakeExecutor) Start(context.Context, Spec) (Proc, error) { return nil, nil }
func (fakeExecutor) Stop(context.Context, string) error        { return nil }
func (fakeExecutor) Hold(context.Context, string) (func() error, error) {
	return func() error { return nil }, nil
}
func (fakeExecutor) Usage(context.Context) (map[string]uint64, error) { return nil, nil }
func (fakeExecutor) Unleased(context.Context) ([]string, error)       { return nil, nil }
func (fakeExecutor) Events(context.Context) (<-chan Event, error)     { return nil, nil }

var _ Executor = fakeExecutor{}

func TestEventKindStrings(t *testing.T) {
	got := []string{EvGranted, EvDraining, EvFreed, EvClaimStarted, EvClaimEnded, EvStray, EvReattached}
	want := []string{"granted", "draining", "freed", "claim.started", "claim.ended", "stray", "reattached"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("kind %d = %q, want %q", i, got[i], want[i])
		}
	}
}
