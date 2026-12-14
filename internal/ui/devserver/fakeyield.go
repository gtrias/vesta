//go:build uidev

package main

import (
	"context"
	"sync"
)

// fakeYielder stands in for systemd for the units the Host lists under yield: idol-demo.service runs in the full and
// single fixtures and is stopped in the empty one. Stop stops a unit and reports whether it was running.
type fakeYielder struct {
	mu     sync.Mutex
	active map[string]bool
}

// newFakeYielder starts the yield units of a fixture: active unless the fixture is empty.
func newFakeYielder(fixture string) *fakeYielder {
	return &fakeYielder{active: map[string]bool{"idol-demo.service": fixture != fixtureEmpty}}
}

func (y *fakeYielder) Active(_ context.Context, unit string) (bool, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	return y.active[unit], nil
}

func (y *fakeYielder) Stop(_ context.Context, unit string) (bool, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	was := y.active[unit]
	y.active[unit] = false
	return was, nil
}
