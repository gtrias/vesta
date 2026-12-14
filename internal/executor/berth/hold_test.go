package berth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

func TestHoldGrantedThenReleasedByHangUp(t *testing.T) {
	released := make(chan struct{})
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		if err := json.NewDecoder(c).Decode(&req); err != nil {
			t.Errorf("decode: %v", err)
			return
		}
		if req.Op != opAcquire || req.Engine != holdEngine || req.Group != "hold" ||
			req.Priority != "hold" || !req.Pinned || req.Wait != holdWait {
			t.Errorf("acquire = %+v", req)
		}
		enc := json.NewEncoder(c)
		_ = enc.Encode(msg{Op: opWaiting, Reason: "card busy"})
		_ = enc.Encode(msg{Op: opGranted, Engine: holdEngine})
		_, _ = io.Copy(io.Discard, c) // returns when the client hangs up
		close(released)
	})
	e := New(config.BerthConfig{Socket: sock})
	release, err := e.Hold(context.Background(), "steam")
	if err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("the server never saw the hang-up that gives the card back")
	}
}

func TestHoldRefusedIsError(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "card is cordoned"})
	})
	_, err := New(config.BerthConfig{Socket: sock}).Hold(context.Background(), "steam")
	if err == nil || !strings.Contains(err.Error(), "card is cordoned") {
		t.Errorf("err = %v; want the refusal reason", err)
	}
}

// After the grant the hold outlives callTimeout and the ctx passed to Hold: ctx bounds only the wait for the grant.
func TestHoldSurvivesCallTimeoutAfterGrant(t *testing.T) {
	old := callTimeout
	callTimeout = 100 * time.Millisecond
	t.Cleanup(func() { callTimeout = old })
	released := make(chan struct{})
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opGranted, Engine: holdEngine})
		_, _ = io.Copy(io.Discard, c)
		close(released)
	})
	ctx, cancel := context.WithCancel(context.Background())
	release, err := New(config.BerthConfig{Socket: sock}).Hold(ctx, "steam")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	time.Sleep(3 * callTimeout)
	select {
	case <-released:
		t.Fatal("the hold ended after the grant")
	default:
	}
	// Release is idempotent and safe to call concurrently.
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := release(); err != nil {
				t.Errorf("release: %v", err)
			}
		}()
	}
	wg.Wait()
	select {
	case <-released:
	case <-time.After(2 * time.Second):
		t.Fatal("the server never saw the hang-up that gives the card back")
	}
}

// A ctx that ends while the acquire waits refuses the hold.
func TestHoldCancelWhileWaitingRefuses(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opWaiting, Reason: "card busy"})
		_, _ = io.Copy(io.Discard, c)
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	_, err := New(config.BerthConfig{Socket: sock}).Hold(ctx, "steam")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v; want context.Canceled", err)
	}
}

// HoldWithLoss closes its channel when Berth drops the connection after the grant, and not before.
func TestHoldWithLossSignalsAHangUpFromBerth(t *testing.T) {
	drop := make(chan struct{})
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opGranted, Engine: holdEngine})
		<-drop
	})
	release, lost, err := New(config.BerthConfig{Socket: sock}).HoldWithLoss(context.Background(), "steam")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	select {
	case <-lost:
		t.Fatal("lost closed while Berth still held the connection")
	case <-time.After(50 * time.Millisecond):
	}
	close(drop)
	select {
	case <-lost:
	case <-time.After(2 * time.Second):
		t.Fatal("lost never closed after Berth hung up")
	}
}
