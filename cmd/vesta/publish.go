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

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/prove"
)

func init() {
	commands["publish"] = command{usage: "publish [--dry-run] [--to NAME] MODEL", json: true, run: runPublish, flags: func(string) *flag.FlagSet {
		fs := newFlagSet("publish")
		fs.String("to", "", "the Registry of host.json's registry to publish to, by `NAME` (needed when it lists more than one)")
		fs.Bool("dry-run", false, "check what would be sent with lab.py check, without forking, pushing or opening the pull request")
		return fs
	}}
}

// runPublish sends a proven Cookbook recipe to a Registry (--to names it; host.json's only one when it lists one): a
// fork of it gets the recipe, its frozen launch and its card, and a pull request opens from there (ADR 0001). A
// Registry the Host marks as its own gets a branch of its own repository instead of a fork. It runs here, not in the daemon: it needs the user's gh
// sign-in and no card. Ctrl-C stops it and removes its scratch worktree.
func runPublish(args []string, out io.Writer) error {
	var model, to string
	dry := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--dry-run" || a == "-dry-run":
			dry = true
		case a == "--to" || a == "-to":
			if i++; i >= len(args) {
				return usageErr("publish", "")
			}
			to = args[i]
		case strings.HasPrefix(a, "--to="):
			to = strings.TrimPrefix(a, "--to=")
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
	target, err := publishTarget(h, to)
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
	p := prove.Publisher{Registry: target.Path, Direct: target.Own(), Cookbook: h.Cookbook, GitHub: prove.GH{}, Now: time.Now}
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
		where := "your fork"
		if target.Own() {
			where = "the " + target.Name + " Registry"
		}
		fmt.Fprintf(out, "  branch %s of %s\n", pub.Branch, where)
	}
	for _, f := range slices.Sorted(maps.Keys(pub.Files)) {
		fmt.Fprintf(out, "  %s\n", f)
	}
	return nil
}

// publishTarget is the Registry to publish to: the one named to, or the only one host.json lists.
func publishTarget(h config.Host, to string) (config.Registry, error) {
	names := make([]string, len(h.Registry))
	for i, r := range h.Registry {
		names[i] = r.Name
	}
	if to == "" {
		if len(h.Registry) == 1 {
			return h.Registry[0], nil
		}
		return config.Registry{}, fmt.Errorf("host.json lists %d Registries (%s): name the one to publish to with --to", len(names), strings.Join(names, ", "))
	}
	r, ok := h.RegistryNamed(to)
	if !ok {
		return config.Registry{}, fmt.Errorf("host.json has no Registry named %q (it has %s)", to, strings.Join(names, ", "))
	}
	return r, nil
}
