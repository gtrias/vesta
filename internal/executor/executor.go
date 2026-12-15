// Package executor is the seam between vesta and whatever arbitrates the cards on a Host (ADR 0002). Nothing outside an
// implementation package may depend on that implementation's own configuration, API or timing: what an adapter
// promises is written here, and executortest checks it.
package executor

import (
	"context"
	"time"
)

// EventLag is the longest an event may trail the engine exit it explains. An engine the executor takes back (for a
// claim, or for a reason of its own) may exit, and its Proc.Wait return, before the EvDraining, EvFreed or
// EvClaimStarted that says why; an adapter delivers that event within EventLag of the exit.
const EventLag = 5 * time.Second

// Proc is a started Deployment.
type Proc interface {
	PID() int // the process that holds the card for the engine; signalling it reaches the engine
	// ID tells this start apart from every other start under the same Deployment name (Berth's lease ID). Events
	// about this start carry it as Event.ID. It is "" when the executor cannot tell starts apart.
	ID() string
	Wait() error // returns once the engine has exited, whether by Stop, by the executor taking it back, or on its own
}

const (
	EvGranted      = "granted"       // Name was granted its card
	EvDraining     = "draining"      // the executor is taking Name's card back
	EvFreed        = "freed"         // Name no longer holds its card
	EvClaimStarted = "claim.started" // Name is a claim rule that has started taking the cards (a game, say)
	EvClaimEnded   = "claim.ended"   // claim rule Name has ended
	EvStray        = "stray"         // a process the executor did not start holds card memory; Detail names it
	// EvReattached says Name's engine runs on under a new ID after the arbiter restarted and forgot its leases: ID is
	// the new one, which every later event about the engine carries instead of the Proc.ID Start returned.
	EvReattached = "reattached"
)

// Event is one executor event. Kind is one of the Ev* constants.
type Event struct {
	At   time.Time
	Kind string
	Name string // Deployment name, or claim rule name for claim events
	// ID is the Proc.ID of the start an EvGranted, EvDraining or EvFreed is about (the new one, for EvReattached), so a late event about an earlier
	// start under Name is not taken for the current one. It is "" for other kinds, or when the executor cannot tell.
	ID     string
	Detail string
}

// HoldWatcher is an Executor that can tell when a hold it granted ends without a release: the arbiter restarted and
// dropped its leases.
type HoldWatcher interface {
	// HoldWithLoss is Hold plus a channel that closes once the hold is over, because it was lost or released.
	HoldWithLoss(ctx context.Context, reason string) (release func() error, lost <-chan struct{}, err error)
}

// Executor starts, stops and watches Deployments on one Host. It is safe for concurrent use.
type Executor interface {
	// Start runs s and returns once its engine holds the card and has started. ctx bounds only that wait: if ctx ends
	// first, Start ends the waiting engine and returns an error. Once Start returns, the engine runs until Stop, until
	// the executor takes it back, or until it exits on its own, whatever ctx does. An engine that fails right after
	// the grant shows up through Proc.Wait, not as a Start error.
	Start(ctx context.Context, s Spec) (Proc, error)

	// Stop drains the engine running under name and returns once nothing runs under it, a container labelled
	// ContainerLabel=name included. It returns nil when nothing was running, so stopping twice, or stopping an engine
	// that already exited, is not an error. An error means the engine may still run.
	Stop(ctx context.Context, name string) error

	// Hold takes every card for vesta and returns once they are held. ctx bounds only the wait. Calling the returned
	// func gives the cards back; calling it again does nothing and returns nil.
	Hold(ctx context.Context, reason string) (func() error, error)

	// Usage returns the card bytes held per Deployment name, for every Deployment the executor runs or is starting,
	// including ones this process did not start. Holds and claims are not Deployments and are left out. It is cheap:
	// telemetry reads it every second.
	Usage(ctx context.Context) (map[string]uint64, error)

	// Unleased returns the names of the Deployments whose engine runs without the executor holding a card for it: a
	// container labelled ContainerLabel=name that outlived its lease. Nothing says what such an engine holds.
	Unleased(ctx context.Context) ([]string, error)

	// Events streams events until ctx ends, then closes the channel. The first subscription must succeed; after that
	// the adapter reconnects on its own, so the channel never closes while ctx lives. Events about one name arrive in
	// order; see EventLag for how they relate to Proc.Wait.
	Events(ctx context.Context) (<-chan Event, error)
}

// Daemon is implemented by an executor that depends on a daemon of its own (Berth's berthd), so the Host can say when
// it is down and bring it back.
type Daemon interface {
	// Down is why the daemon cannot be reached, "" when it answers. It is cheap enough to call every second.
	Down(ctx context.Context) string
	// StartDaemon starts the daemon and returns once it answers; it does nothing when it already does.
	StartDaemon(ctx context.Context) error
}
