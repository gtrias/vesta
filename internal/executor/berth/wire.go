// Package berth implements executor.Executor on Berth v0.6.1: the Berth socket for status, stop, acquire and
// events, and the `berth run` wrapper for each Deployment's lease. Nothing outside this package depends on Berth.
package berth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

// Wire ops: the subset of berth internal/proto/proto.go that vesta speaks (Msg at :146, Event at :289, Lease at :613,
// Status at :396). Messages are newline-delimited JSON.
const (
	opStatus  = "status"
	opStop    = "stop"
	opAcquire = "acquire"
	opEvents  = "events"
	opGranted = "granted"
	opWaiting = "waiting"
	opRefused = "refused"
	opEvent   = "event"
)

// noSince asks Berth for live events only: no event has a higher Seq than MaxUint64.
const noSince = math.MaxUint64

// callTimeout bounds a call whose context has no deadline, so a silent peer cannot hang it.
var callTimeout = 5 * time.Second

// msg is Berth's Msg, restricted to the fields vesta sends or reads.
type msg struct {
	Op       string   `json:"op"`
	Engine   string   `json:"engine,omitempty"`
	Group    string   `json:"group,omitempty"`
	Priority string   `json:"priority,omitempty"`
	Card     string   `json:"card,omitempty"`
	Wait     float64  `json:"wait,omitempty"`
	Pinned   bool     `json:"pinned,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Leases   []string `json:"leases,omitempty"`
	Status   *status  `json:"status,omitempty"`
	Since    uint64   `json:"since,omitempty"`
	Watch    bool     `json:"watch,omitempty"`
	Event    *event   `json:"event,omitempty"`
}

// status is Berth's Status, restricted to the leases.
type status struct {
	Leases []lease `json:"leases"`
}

// lease is Berth's Lease, restricted to what usage and stop need.
type lease struct {
	ID     string `json:"id"`
	Engine string `json:"engine"`
	State  string `json:"state"`
	PID    int    `json:"pid,omitempty"` // the attached engine's process; 0 until Berth has one
	Used   uint64 `json:"used"`
}

// event is Berth's Event, restricted to what vesta maps.
type event struct {
	Seq    uint64    `json:"seq"`
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"`
	Lease  string    `json:"lease,omitempty"`
	Engine string    `json:"engine,omitempty"`
	Bytes  uint64    `json:"bytes,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// holdPrefix marks vesta's own holds in Berth's engine names; they are not Deployments.
const holdPrefix = "hold:"

// claimPrefix marks Berth's claim engine names: "claim:<rule name>".
const claimPrefix = "claim:"

// isHold reports whether an engine name is vesta's own hold, which is not a Deployment.
func isHold(engine string) bool {
	return strings.HasPrefix(engine, holdPrefix)
}

// isClaim reports whether an engine name is a Berth claim, which is not a Deployment.
func isClaim(engine string) bool {
	return strings.HasPrefix(engine, claimPrefix)
}

// ruleName drops Berth's "claim:" prefix from an engine name; other names are unchanged.
func ruleName(engine string) string {
	return strings.TrimPrefix(engine, claimPrefix)
}

// SocketPath is where Berth listens: the configured path, else $BERTH_SOCKET, else $XDG_RUNTIME_DIR/berth.sock.
func SocketPath(cfg config.BerthConfig) string {
	if cfg.Socket != "" {
		return cfg.Socket
	}
	if s := os.Getenv("BERTH_SOCKET"); s != "" {
		return s
	}
	return filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "berth.sock")
}

// dial opens a connection to the Berth socket.
func (e *Executor) dial(ctx context.Context) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", e.sock)
}

// call sends one request and reads one reply. A refused reply is an error carrying Berth's reason. The exchange ends
// when ctx ends, or after callTimeout when ctx has no deadline.
func (e *Executor) call(ctx context.Context, req msg) (msg, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, callTimeout)
		defer cancel()
	}
	what := "berth " + req.Op
	conn, err := e.dial(ctx)
	if err != nil {
		return msg{}, ioErr(ctx, what, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	dl, _ := ctx.Deadline()
	_ = conn.SetDeadline(dl)
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return msg{}, ioErr(ctx, what, err)
	}
	var reply msg
	if err := json.NewDecoder(conn).Decode(&reply); err != nil {
		return msg{}, ioErr(ctx, what, err)
	}
	if reply.Op == opRefused {
		return msg{}, &refusedError{op: req.Op, reason: reply.Reason}
	}
	return reply, nil
}

// refusedError is Berth's refusal of a request. The reason is Berth's explanation.
type refusedError struct{ op, reason string }

func (e *refusedError) Error() string {
	return fmt.Sprintf("berth %s refused: %s", e.op, e.reason)
}

// notRunning reports whether Berth refused a stop because no engine runs under a lease with that name.
func notRunning(err error) bool {
	var r *refusedError
	return errors.As(err, &r) && strings.HasPrefix(r.reason, "no running engine ")
}

// isRefused reports whether Berth refused the request, as opposed to the exchange failing.
func isRefused(err error) bool {
	var r *refusedError
	return errors.As(err, &r)
}

// ioErr names a failed exchange. When ctx ended, or the deadline set from it passed, it reports the context's error:
// that is why the exchange stopped.
func ioErr(ctx context.Context, what string, err error) error {
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case errors.Is(err, os.ErrDeadlineExceeded):
		err = context.DeadlineExceeded
	}
	return fmt.Errorf("%s: %w", what, err)
}

// status returns Berth's current leases.
func (e *Executor) status(ctx context.Context) ([]lease, error) {
	reply, err := e.call(ctx, msg{Op: opStatus})
	if err != nil {
		return nil, err
	}
	if reply.Status == nil {
		return nil, fmt.Errorf("berth status: reply has no status")
	}
	return reply.Status.Leases, nil
}
