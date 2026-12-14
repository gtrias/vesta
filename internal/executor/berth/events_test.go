package berth

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/executor"
)

func TestEventsMapFiltersAndReconnects(t *testing.T) {
	quickPolls(t)
	var conns atomic.Int32
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		n := conns.Add(1)
		var req msg
		if err := json.NewDecoder(c).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		// The first subscription is live-only; a reconnect resumes after the last Seq the stream delivered.
		wantSince := uint64(math.MaxUint64)
		if n > 1 {
			wantSince = 7
		}
		if req.Op != opEvents || !req.Watch || req.Since != wantSince {
			t.Errorf("subscribe %d = %+v; want since %d", n, req, wantSince)
		}
		enc := json.NewEncoder(c)
		if n == 1 {
			_ = enc.Encode(msg{Op: opEvent, Event: &event{Seq: 5, Kind: "lease.granted", Engine: "basalt", Bytes: 9}})
			_ = enc.Encode(msg{Op: opEvent, Event: &event{Seq: 6, Kind: "lease.granted", Engine: "hold:vesta"}})
			_ = enc.Encode(msg{Op: opEvent, Event: &event{Seq: 7, Kind: "lease.draining", Lease: "lease-3", Engine: "basalt"}})
			return // closing the stream makes the executor reconnect
		}
		_ = enc.Encode(msg{Op: opEvent, Event: &event{Seq: 8, Kind: "claim.started", Engine: "claim:steam-game"}})
		_, _ = io.Copy(io.Discard, c) // until the client hangs up
	})

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := New(config.BerthConfig{Socket: sock}).Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Wait for follow to return (closing ch) so no goroutine reads the backoff vars after this test.
	t.Cleanup(func() {
		cancel()
		for range ch {
		}
	})
	want := []struct{ kind, name, id string }{
		{executor.EvGranted, "basalt", ""},
		{executor.EvDraining, "basalt", "lease-3"},
		{executor.EvClaimStarted, "steam-game", ""},
	}
	for _, w := range want {
		select {
		case ev := <-ch:
			if ev.Kind != w.kind || ev.Name != w.name || ev.ID != w.id {
				t.Errorf("event = %+v; want %s %s", ev, w.kind, w.name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s %s", w.kind, w.name)
		}
	}
}

func TestEventsFirstSubscribeMustSucceed(t *testing.T) {
	_, err := New(config.BerthConfig{Socket: "/nonexistent/berth.sock"}).Events(context.Background())
	if err == nil {
		t.Fatal("Events on a missing socket: got no error")
	}
}

func TestEventsCloseWhenContextEnds(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		_, _ = io.Copy(io.Discard, c)
	})
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := New(config.BerthConfig{Socket: sock}).Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("got an event; want the channel closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel not closed after ctx ended")
	}
}

func TestMapEventDropsClaimHoldLeases(t *testing.T) {
	for _, kind := range []string{"lease.granted", "lease.draining", "lease.freed"} {
		if ev, ok := mapEvent(event{Kind: kind, Engine: "claim:steam-game"}); ok {
			t.Errorf("%s on a claim hold mapped to %+v; want dropped", kind, ev)
		}
	}
	ev, ok := mapEvent(event{Kind: "claim.started", Engine: "claim:steam-game"})
	if !ok || ev.Kind != executor.EvClaimStarted || ev.Name != "steam-game" {
		t.Errorf("claim.started = %+v, %v; want EvClaimStarted steam-game", ev, ok)
	}
}

// A stream that breaks before it saw any event has no Seq to resume after. The resubscription asks for the whole
// backlog, so an event emitted while the stream was down arrives, and drops the events from before the first
// subscription, which the live-only subscription skipped on purpose.
func TestEventsGapBeforeTheFirstEventIsNotLost(t *testing.T) {
	quickPolls(t)
	var conns atomic.Int32
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		n := conns.Add(1)
		var req msg
		if err := json.NewDecoder(c).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		if n == 1 {
			if req.Since != math.MaxUint64 {
				t.Errorf("first subscription since = %d; want live events only", req.Since)
			}
			return // breaks before any event
		}
		if req.Since != 0 {
			t.Errorf("resubscription since = %d; want the whole backlog (0)", req.Since)
		}
		enc := json.NewEncoder(c)
		_ = enc.Encode(msg{Op: opEvent, Event: &event{Seq: 1, At: time.Now().Add(-time.Hour), Kind: "claim.started", Engine: "claim:before-vesta"}})
		_ = enc.Encode(msg{Op: opEvent, Event: &event{Seq: 2, At: time.Now(), Kind: "claim.started", Engine: "claim:in-the-gap"}})
		_, _ = io.Copy(io.Discard, c)
	})
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := New(config.BerthConfig{Socket: sock}).Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		for range ch {
		}
	})
	select {
	case ev := <-ch:
		if ev.Kind != executor.EvClaimStarted || ev.Name != "in-the-gap" {
			t.Fatalf("event = %+v; want claim.started in-the-gap (the one before vesta started is old news)", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the claim that started in the gap never arrived")
	}
	select {
	case ev := <-ch:
		t.Fatalf("extra event %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}
}

// berthd's lease.reattached carries the engine's new lease ID, which deploy needs to keep matching its drains.
func TestMapEventReattached(t *testing.T) {
	ev, ok := mapEvent(event{Kind: "lease.reattached", Lease: "lease-9", Engine: "basalt"})
	if !ok || ev.Kind != executor.EvReattached || ev.Name != "basalt" || ev.ID != "lease-9" {
		t.Errorf("lease.reattached = %+v, %v; want EvReattached basalt lease-9", ev, ok)
	}
}

// A stream that stays up for stableAfter without delivering an event still resets the backoff: the next reconnect
// waits reconnectMin again, not the doubled delay.
func TestEventsBackoffResetsAfterStableStream(t *testing.T) {
	oldMin, oldMax, oldStable := reconnectMin, reconnectMax, stableAfter
	reconnectMin, reconnectMax, stableAfter = 200*time.Millisecond, 5*time.Second, 200*time.Millisecond
	t.Cleanup(func() { reconnectMin, reconnectMax, stableAfter = oldMin, oldMax, oldStable })

	var mu sync.Mutex
	var accepts []time.Time
	third := make(chan struct{})
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		mu.Lock()
		accepts = append(accepts, time.Now())
		n := len(accepts)
		mu.Unlock()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		switch n {
		case 1:
			return // breaks at once: backoff grows
		case 2:
			time.Sleep(250 * time.Millisecond) // stays up past stableAfter with no event
		case 3:
			close(third)
			_, _ = io.Copy(io.Discard, c)
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := New(config.BerthConfig{Socket: sock}).Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// follow reads the backoff vars, so wait for it to return (closing ch) before the restore above runs.
	t.Cleanup(func() {
		cancel()
		for range ch {
		}
	})
	select {
	case <-third:
	case <-time.After(5 * time.Second):
		t.Fatal("no third subscription")
	}
	mu.Lock()
	defer mu.Unlock()
	// Reset: 250ms stream + 200ms wait = 450ms. No reset: 250ms + 400ms = 650ms.
	if gap := accepts[2].Sub(accepts[1]); gap > 550*time.Millisecond {
		t.Errorf("reconnect after a stable stream waited %v; want the backoff reset to reconnectMin", gap)
	}
}
