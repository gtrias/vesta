package berth

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// Reconnect backoff for a broken events stream: it starts at reconnectMin, doubles up to reconnectMax, and starts over
// once a stream delivers an event or stays up for stableAfter. Vars so tests can shorten them.
var (
	reconnectMin = time.Second
	reconnectMax = 30 * time.Second
	stableAfter  = 30 * time.Second
)

// Events streams Berth's live events until ctx ends, then closes the channel. The first subscription must succeed.
// After that a broken stream (berthd restarting, say) is resubscribed with backoff, resuming after the last Seq seen.
// Berth sends every live event whatever its Seq, so a daemon that numbers from 1 again still gets through. Events
// emitted while berthd is down can be lost when its event log is memory-only (`berthd --events ""`): a restart
// numbers from 1 and the gap's events are gone. The default on-disk log keeps them for the backlog replay. A stream
// that broke before it saw any event has no Seq to resume after: it asks for the whole backlog and drops what is older
// than the first subscription, so an event emitted in the gap still arrives.
func (e *Executor) Events(ctx context.Context) (<-chan executor.Event, error) {
	born := time.Now()
	conn, dec, err := e.subscribe(ctx, noSince)
	if err != nil {
		return nil, err
	}
	out := make(chan executor.Event)
	go e.follow(ctx, conn, dec, out, born)
	return out, nil
}

// subscribe opens an events stream: the buffered events after since, then the live ones. The stream is long-lived, so
// it has no deadline; only ctx ending (see follow) closes it.
func (e *Executor) subscribe(ctx context.Context, since uint64) (net.Conn, *json.Decoder, error) {
	conn, err := e.dial(ctx)
	if err != nil {
		return nil, nil, ioErr(ctx, "berth events", err)
	}
	if err := json.NewEncoder(conn).Encode(msg{Op: opEvents, Since: since, Watch: true}); err != nil {
		conn.Close()
		return nil, nil, ioErr(ctx, "berth events", err)
	}
	return conn, json.NewDecoder(conn), nil
}

// follow pumps events from conn to out until ctx ends, resubscribing after every broken stream. born is when the first
// subscription began.
func (e *Executor) follow(ctx context.Context, conn net.Conn, dec *json.Decoder, out chan<- executor.Event, born time.Time) {
	defer close(out)
	since := uint64(noSince)
	var floor time.Time // events older than this are a backlog this stream already missed on purpose; zero: none
	backoff := reconnectMin
	for {
		c := conn
		// ctx ending closes the stream, which unblocks the decoder.
		stop := context.AfterFunc(ctx, func() { _ = c.Close() })
		started := time.Now()
		delivered := pump(ctx, dec, out, &since, floor)
		if delivered || time.Since(started) >= stableAfter {
			backoff = reconnectMin
		}
		stop()
		_ = conn.Close()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(2*backoff, reconnectMax)
			var err error
			req := since
			floor = time.Time{}
			if since == noSince {
				// No event seen yet, so no Seq to resume after: replay the lot and keep what happened since born.
				req, floor = 0, born
			}
			conn, dec, err = e.subscribe(ctx, req)
			if err == nil {
				break
			}
		}
	}
}

// pump sends the events that map to executor events, and advances since past every event it decodes. Events stamped
// before floor (when it is set) are decoded but not sent. It reports whether the stream delivered any event, and
// returns when the stream breaks or ctx ends.
func pump(ctx context.Context, dec *json.Decoder, out chan<- executor.Event, since *uint64, floor time.Time) (delivered bool) {
	for {
		var m msg
		if err := dec.Decode(&m); err != nil {
			return delivered
		}
		if m.Op != opEvent || m.Event == nil {
			continue
		}
		delivered = true
		if m.Event.Seq != 0 {
			*since = m.Event.Seq
		}
		ev, ok := mapEvent(*m.Event)
		if !ok || m.Event.At.Before(floor) {
			continue
		}
		select {
		case out <- ev:
		case <-ctx.Done():
			return delivered
		}
	}
}

// mapEvent turns a Berth event into an executor event. vesta's own holds are dropped, as are lease events on claim holds
// (their engine is "claim:<rule>", not a Deployment), and so are kinds vesta does not use.
// Name is the Deployment name for lease events, the rule name for claim events, and Berth's run name for a stray (may be
// empty; Detail holds the process name).
func mapEvent(ev event) (executor.Event, bool) {
	// Berth's claim watcher holds its card under "claim:<rule>", so lease events on it are not Deployments.
	if isHold(ev.Engine) || (isClaim(ev.Engine) && !strings.HasPrefix(ev.Kind, "claim.")) {
		return executor.Event{}, false
	}
	var kind string
	switch ev.Kind {
	// deploy.Manager does not act on grants: the start path detects them by polling Berth's status (granted in
	// berth.go).
	case "lease.granted":
		kind = executor.EvGranted
	case "lease.reattached":
		// berthd restarted and the wrapper re-leased the running engine under a new ID.
		kind = executor.EvReattached
	case "lease.draining":
		kind = executor.EvDraining
	case "lease.freed":
		kind = executor.EvFreed
	case "claim.started":
		kind = executor.EvClaimStarted
	case "claim.ended":
		kind = executor.EvClaimEnded
	case "squatter.appeared":
		kind = executor.EvStray
	default:
		return executor.Event{}, false
	}
	return executor.Event{At: ev.At, Kind: kind, Name: ruleName(ev.Engine), ID: ev.Lease, Detail: ev.Detail}, true
}
