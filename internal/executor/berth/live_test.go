//go:build live

package berth

import (
	"context"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

// TestLiveStartStopUsageEvents runs against the real berthd on this Host. Nothing here uses VRAM: the engine is sleep.
func TestLiveStartStopUsageEvents(t *testing.T) {
	e := New(config.BerthConfig{})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	events, err := e.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	p, err := e.Start(ctx, executor.Spec{Name: "vesta-live", Argv: []string{"sleep", "300"}})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	granted := false
	deadline := time.After(30 * time.Second)
	for !granted {
		select {
		case ev := <-events:
			granted = ev.Kind == executor.EvGranted && ev.Name == "vesta-live"
		case <-deadline:
			t.Fatal("no granted event for vesta-live within 30s")
		}
	}
	usage, err := e.Usage(ctx)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	if _, ok := usage["vesta-live"]; !ok {
		t.Errorf("usage = %v; want a key for vesta-live", usage)
	}
	if err := e.Stop(ctx, "vesta-live"); err != nil {
		t.Fatalf("stop: %v", err)
	}
	// The wrapper exits after the engine; its exit status is Berth's business, so only completion is checked.
	waited := make(chan struct{})
	go func() { _ = p.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(30 * time.Second):
		t.Fatal("wrapper still running 30s after stop")
	}
}
