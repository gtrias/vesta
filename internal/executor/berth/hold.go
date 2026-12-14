package berth

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

// holdEngine is the lease name for vesta's hold on the cards (Berth lists it as "hold:vesta").
const holdEngine = "hold:vesta"

// holdWait is how long the acquire waits for the card before Berth refuses it (seconds).
const holdWait = 600

// Hold takes every card for vesta: a pinned acquire under the hold priority, kept open until the returned func
// closes it. Berth releases a lease when its connection closes, so closing the connection gives the cards back.
// ctx bounds only the wait for the grant: once granted the hold survives ctx. reason names the caller in errors
// only. The hold is on the Host's first card (Berth's default card name).
func (e *Executor) Hold(ctx context.Context, reason string) (func() error, error) {
	release, _, err := e.HoldWithLoss(ctx, reason)
	return release, err
}

// HoldWithLoss is Hold that also returns a channel closed when the hold's connection ends: Berth went away or hung up,
// and with it the lease. The release func closes it too, so a closed channel does not tell loss from release by itself.
func (e *Executor) HoldWithLoss(ctx context.Context, reason string) (func() error, <-chan struct{}, error) {
	conn, err := e.dial(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("hold for %s: %w", reason, err)
	}
	// The wait is bounded by Berth's own wait plus callTimeout, so a silent peer cannot hang Hold.
	_ = conn.SetDeadline(time.Now().Add(holdWait*time.Second + callTimeout))
	// A cancelled ctx while the acquire waits closes the connection, which refuses the hold.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	fail := func(err error) (func() error, <-chan struct{}, error) {
		stop()
		_ = conn.Close()
		return nil, nil, fmt.Errorf("hold for %s: %w", reason, ioErr(ctx, "berth acquire", err))
	}
	req := msg{Op: opAcquire, Engine: holdEngine, Group: "hold", Priority: "hold", Pinned: true, Wait: holdWait}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return fail(err)
	}
	dec := json.NewDecoder(conn)
	for {
		var m msg
		if err := dec.Decode(&m); err != nil {
			return fail(err)
		}
		switch m.Op {
		case opGranted:
			if !stop() {
				// ctx ended as the grant arrived; its AfterFunc already closed the connection.
				_ = conn.Close()
				return nil, nil, fmt.Errorf("hold for %s: %w", reason, ctx.Err())
			}
			// Granted: the hold stays open until released, so no deadline applies any more.
			_ = conn.SetDeadline(time.Time{})
			lost := make(chan struct{})
			go func() {
				defer close(lost)
				for dec.Decode(&msg{}) == nil {
					// Berth sends nothing more on a granted hold; reading only notices the connection ending.
				}
			}()
			return releaser(conn), lost, nil
		case opRefused:
			stop()
			_ = conn.Close()
			return nil, nil, fmt.Errorf("hold for %s refused: %s", reason, m.Reason)
		}
		// opWaiting: keep reading until the card is granted or refused.
	}
}

// releaser returns the func that gives a hold back by closing its connection. It is idempotent and safe to call
// concurrently: only the first call closes, and every call after it returns nil.
func releaser(conn net.Conn) func() error {
	var once sync.Once
	return func() error {
		var err error
		once.Do(func() { err = conn.Close() })
		return err
	}
}
