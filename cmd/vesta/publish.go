package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/gtrias/vesta/internal/prove"
)

func init() {
	commands["publish"] = command{usage: "publish [--dry-run] MODEL", json: true, run: runPublish, flags: func(string) *flag.FlagSet {
		fs := newFlagSet("publish")
		fs.Bool("dry-run", false, "check what would be sent with lab.py check, without forking, pushing or opening the pull request")
		return fs
	}}
}

// runPublish sends a proven Cookbook recipe to the Registry: a fork of it gets the recipe, its frozen launch and its
// card, and a pull request opens from there (ADR 0001). It runs here, not in the daemon: it needs the user's gh
// sign-in and no card. Ctrl-C stops it and removes its scratch worktree.
func runPublish(args []string, out io.Writer) error {
	var model string
	dry := false
	for _, a := range args {
		switch {
		case a == "--dry-run" || a == "-dry-run":
			dry = true
		case model == "" && !strings.HasPrefix(a, "-"):
			model = a
		default:
			return usageErr("publish", "")
		}
	}
	if model == "" {
		return usageErr("publish", "")
	}
	h, _, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	r, err := cat.Resolve(model, slices.Collect(maps.Keys(cat.Cards)))
	if err != nil {
		return err
	}
	l, err := cat.Launch(r)
	if err != nil {
		return fmt.Errorf("%s: %w", r.ID, err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	p := prove.Publisher{Registry: h.Registry, Cookbook: h.Cookbook, GitHub: prove.GH{}, Now: time.Now}
	pub, err := p.Run(ctx, r, l, cat.Cards[r.Card], dry)
	if err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, pub)
	}
	if dry {
		fmt.Fprintf(out, "%s  ready to publish: lab.py check accepts it (dry run: nothing forked, pushed or opened)\n", r.ID)
	} else {
		fmt.Fprintf(out, "%s  published: %s\n", r.ID, pub.URL)
		fmt.Fprintf(out, "  branch %s of your fork\n", pub.Branch)
	}
	for _, f := range slices.Sorted(maps.Keys(pub.Files)) {
		fmt.Fprintf(out, "  %s\n", f)
	}
	return nil
}
