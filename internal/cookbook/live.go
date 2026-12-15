package cookbook

import (
	"sync/atomic"
	"time"
)

// Live is the Catalog vesta serve uses now. The catalog watcher swaps it when the Cookbook or the Registry moves; every
// reader calls Current once per operation and keeps that value to the end, so one request never sees two Catalogs.
// Live also remembers the last Catalog that was refused, until a good one is swapped in.
type Live struct {
	p       atomic.Pointer[Catalog]
	refused atomic.Pointer[Refusal]
	pull    atomic.Pointer[PullProblem]
}

// PullProblem is why the Cookbook's last automatic pull did not bring its upstream in (host.json's pull_cookbook):
// the checkout has commits the upstream lacks (Diverged) or git failed (credentials, network). It is shown by the
// metrics and the web UI until a pull succeeds.
type PullProblem struct {
	Diverged bool      `json:"diverged"`
	Error    string    `json:"error"`
	At       time.Time `json:"at"`
}

// SetPull records the outcome of a pull: a problem, or nil when it succeeded.
func (l *Live) SetPull(p *PullProblem) { l.pull.Store(p) }

// PullProblem returns the last pull's problem, or nil.
func (l *Live) PullProblem() *PullProblem { return l.pull.Load() }

// Refusal is a Catalog serve declined to use: the Cookbook and Registry commits that failed to load or to pass Check,
// and what serve uses instead. The status, the metrics and the web UI show it until a good Catalog is swapped in.
type Refusal struct {
	// Heads are the short commits refused, one per watched directory (the Cookbook, then the Registry); "" for a
	// directory that is not watched.
	Heads []string `json:"heads"`
	// Names are what Heads belong to: "cookbook", then the name of each Registry. Absent from an older Host's.
	Names   []string  `json:"names,omitempty"`
	Error   string    `json:"error"`   // why: the load error or every Check problem
	At      time.Time `json:"at"`      // when it was refused
	Serving string    `json:"serving"` // what serve uses instead, as a sentence
}

// NewLive returns a Live holding c.
func NewLive(c *Catalog) *Live {
	l := &Live{}
	l.p.Store(c)
	return l
}

// Current returns the Catalog in use.
func (l *Live) Current() *Catalog { return l.p.Load() }

// Swap makes c the Catalog in use and clears the Refusal: c is good. Readers that already hold the old one keep it.
func (l *Live) Swap(c *Catalog) {
	l.p.Store(c)
	l.refused.Store(nil)
}

// Refuse records that a Catalog was refused and the one in use stays.
func (l *Live) Refuse(r Refusal) { l.refused.Store(&r) }

// Refusal returns the last Catalog refused since the last good swap, or nil.
func (l *Live) Refusal() *Refusal { return l.refused.Load() }
