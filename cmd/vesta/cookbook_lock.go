package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/weights"
)

// lockResult is what `cookbook lock` did for one pin.
type lockResult struct {
	Pin     string   `json:"pin"`
	Files   int      `json:"files"`
	Sources []string `json:"sources"`         // "torrent via pirateface", "http mirror.example"
	Notes   []string `json:"notes,omitempty"` // why a catalog's torrent was left out
	Error   string   `json:"error,omitempty"` // the pin could not be locked
	Changed bool     `json:"changed"`         // the lock file changes for it
}

// cookbookLock writes the weights lock of the Cookbook (spec 2026-12-11-alternative-weight-sources): for each pin of
// the named recipe, or of every recipe of the Cookbook with --all, the whole revision's files with their sha256 as the
// hub lists them while it answers, and the torrents the public catalogs list for it whose file hashes agree. A pin
// that is locked keeps its files; its torrents are looked up again. The lock is a file of the Cookbook for its git.
func cookbookLock(out io.Writer, args []string) error {
	all, model := false, ""
	for _, a := range args {
		switch {
		case a == "--all":
			all = true
		case model == "" && !strings.HasPrefix(a, "-"):
			model = a
		default:
			return usageErr("cookbook", "lock")
		}
	}
	if all == (model != "") {
		return usageErr("cookbook", "lock")
	}
	h, cook, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	var pins []string
	if all {
		for _, r := range cook.Recipes {
			pins = append(pins, recipePins(r)...)
		}
	} else {
		r, err := cat.Resolve(model, slices.Collect(maps.Keys(cat.Cards)))
		if err != nil {
			return err
		}
		pins = recipePins(r)
	}
	slices.Sort(pins)
	pins = slices.Compact(pins)
	lock, err := weights.ReadLock(h.Cookbook)
	if err != nil {
		return err
	}
	if lock == nil {
		lock = weights.Lock{}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cats := &weights.Catalogs{}
	var results []lockResult
	failed := 0
	for _, pin := range pins {
		res := lockPin(ctx, cats, lock, pin)
		if res.Error != "" {
			failed++
		}
		results = append(results, res)
		if ctx.Err() != nil {
			break
		}
	}
	if slices.ContainsFunc(results, func(r lockResult) bool { return r.Changed }) {
		if err := weights.WriteLock(h.Cookbook, lock); err != nil {
			return err
		}
	}
	if jsonOut {
		if err := printJSON(out, results); err != nil {
			return err
		}
	} else {
		for _, r := range results {
			printLockResult(out, r)
		}
		fmt.Fprintf(out, "%s locked in %s; commit it with the Cookbook\n", plural(len(results)-failed, "pin"), weights.LockPath(h.Cookbook))
	}
	if failed > 0 {
		return fmt.Errorf("cookbook lock: %s not locked", plural(failed, "pin"))
	}
	return nil
}

// recipePins are the "org/repo@<40 hex>" pins of r: its weights and its adapter's.
func recipePins(r cookbook.Recipe) []string {
	pins := []string{r.Weights}
	if r.Adapter != nil {
		pins = append(pins, r.Adapter.Weights)
	}
	return pins
}

// lockPin locks one pin into lock and says what changed.
func lockPin(ctx context.Context, cats *weights.Catalogs, lock weights.Lock, pin string) lockResult {
	res := lockResult{Pin: pin}
	repo, rev, _ := strings.Cut(pin, "@")
	w := cookbook.Weights{Repo: repo, Revision: rev}
	le, had := lock[pin]
	if !had {
		var err error
		if le, err = weights.BuildLock(ctx, w); err != nil {
			res.Error = err.Error()
			return res
		}
	}
	before := fmt.Sprint(le)
	found, notes, errs := cats.Discover(ctx, w, le.Files)
	res.Notes = notes
	for _, err := range errs {
		res.Notes = append(res.Notes, "not asked: "+err.Error())
	}
	le.Sources = mergeSources(le.Sources, found, len(errs) > 0)
	lock[pin] = le
	res.Files = len(le.Files)
	for _, s := range le.Sources {
		switch s.Type {
		case weights.LockTorrent:
			res.Sources = append(res.Sources, "torrent via "+s.Via)
		default:
			res.Sources = append(res.Sources, s.Type+" "+s.URL)
		}
	}
	res.Changed = !had || fmt.Sprint(le) != before
	return res
}

// mergeSources keeps the http sources a person wrote and the torrents found now. A torrent found before stays when a
// catalog could not be asked (asked is false for a catalog that failed): it may only be down.
func mergeSources(old, found []weights.LockSource, catalogDown bool) []weights.LockSource {
	var out []weights.LockSource
	for _, s := range old {
		switch {
		case s.Type != weights.LockTorrent:
			out = append(out, s)
		case catalogDown && !slices.ContainsFunc(found, func(f weights.LockSource) bool { return f.Via == s.Via }):
			out = append(out, s)
		}
	}
	return append(out, found...)
}

func printLockResult(out io.Writer, r lockResult) {
	if r.Error != "" {
		fmt.Fprintf(out, "error %s: %s\n", r.Pin, r.Error)
		return
	}
	src := "no other source"
	if len(r.Sources) > 0 {
		src = strings.Join(r.Sources, ", ")
	}
	fmt.Fprintf(out, "ok    %s: %s, %s\n", r.Pin, plural(r.Files, "file"), src)
	for _, n := range r.Notes {
		fmt.Fprintf(out, "        %s\n", n)
	}
}
