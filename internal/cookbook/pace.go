package cookbook

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/vestahq/vesta/internal/duration"
)

// Pace is vesta/pace.json: the thresholds Pace is judged by. Every field is optional; an unset one keeps the default
// of the Plans and Pace design (internal/quota.Default), so a Cookbook without the file changes nothing.
type Pace struct {
	Margin         *float64           `json:"margin,omitempty"`          // points either side of the share of the window passed that count as on Pace; 0 to 50
	StaleAfter     *duration.Duration `json:"stale_after,omitempty"`     // a reading older than this moves nothing; over 0
	Ceiling        *float64           `json:"ceiling,omitempty"`         // used share at which a ceiling window takes the Plan's models out; 0.5 to 1
	Reserve        *float64           `json:"reserve,omitempty"`         // share of the quota kept for the main session, outside the Surplus; 0 to 0.5
	ReserveRelease *duration.Duration `json:"reserve_release,omitempty"` // the reserve counts as Surplus this close to the reset; over 0
}

// checkPace reports each value of pace.json outside its range: the ones Load refused, and any in Pace itself.
func (c *Catalog) checkPace() []error {
	return append(slices.Clone(c.PaceRefused), c.Pace.problems()...)
}

// refusePace is what Load does with the Pace it read: a file with a value out of range is not applied. The defaults
// stay, the problems are kept for Check and logged, so a typo cannot make Pace give every Plan's models away.
func (c *Catalog) refusePace() {
	errs := c.Pace.problems()
	if len(errs) == 0 {
		return
	}
	c.PaceRefused = errs
	c.Pace = Pace{}
	slog.Warn("vesta/pace.json refused; Pace keeps its defaults", "err", errors.Join(errs...))
}

// problems lists each value of p outside its range. Check and Load share it.
func (p Pace) problems() []error {
	var errs []error
	bad := func(field, rule string, v any) {
		errs = append(errs, fmt.Errorf("pace (vesta/pace.json) %s is %v; it must be %s", field, v, rule))
	}
	if p.Margin != nil && (*p.Margin < 0 || *p.Margin > 50) {
		bad("margin", "0 to 50", *p.Margin)
	}
	if p.Ceiling != nil && (*p.Ceiling < 0.5 || *p.Ceiling > 1) {
		bad("ceiling", "0.5 to 1", *p.Ceiling)
	}
	if p.Reserve != nil && (*p.Reserve < 0 || *p.Reserve > 0.5) {
		bad("reserve", "0 to 0.5", *p.Reserve)
	}
	if p.StaleAfter != nil && p.StaleAfter.D() <= 0 {
		bad("stale_after", "longer than 0", p.StaleAfter.D())
	}
	if p.ReserveRelease != nil && p.ReserveRelease.D() <= 0 {
		bad("reserve_release", "longer than 0", p.ReserveRelease.D())
	}
	return errs
}
