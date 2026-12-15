package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/migrate"
)

func init() {
	commands["migrate"] = command{usage: "migrate [--dry-run] [--reverse]", run: runMigrate, hidden: true,
		about: "Moves this Host's directories and service from the names of an earlier release to Vesta's. Stop the old service first; --reverse undoes it from the journal.",
		flags: func(string) *flag.FlagSet { fs, _, _ := migrateFlags(); return fs }}
}

func migrateFlags() (fs *flag.FlagSet, dryRun, reverse *bool) {
	fs = flag.NewFlagSet("vesta migrate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	dryRun = fs.Bool("dry-run", false, "print the steps and change nothing")
	reverse = fs.Bool("reverse", false, "undo a migration from its journal, putting the earlier directories back")
	return fs, dryRun, reverse
}

// runMigrate moves this Host's files from an earlier release's names to Vesta's: `vesta migrate`. The daemon must be stopped.
func runMigrate(args []string, out io.Writer) error {
	fs, dryRun, reverse := migrateFlags()
	if err := fs.Parse(args); err != nil {
		return usageWhy("migrate", "", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("migrate", "", fmt.Sprintf("unexpected %q", fs.Arg(0)))
	}
	d := migrate.Dirs{Config: config.ConfigDir(), Data: config.DataDir(), State: config.StateDir()}
	if *reverse {
		if *dryRun {
			return usageWhy("migrate", "", "--dry-run and --reverse do not go together")
		}
		if err := migrate.Reverse(d); err != nil {
			return err
		}
		fmt.Fprintln(out, "the earlier directories are back; start the earlier service")
		return nil
	}
	store, err := oldStore(filepath.Join(filepath.Dir(d.Config), migrate.OldName, "host.json"))
	if err != nil {
		return err
	}
	d.Store = store
	steps, err := migrate.Plan(d)
	if err != nil {
		return err
	}
	for _, s := range steps {
		fmt.Fprintln(out, s)
	}
	if *dryRun {
		fmt.Fprintf(out, "%d steps; nothing changed\n", len(steps))
		return nil
	}
	if err := migrate.Apply(d, steps); err != nil {
		return fmt.Errorf("%w (vesta migrate --reverse undoes the steps done)", err)
	}
	fmt.Fprintf(out, "%d steps done; journal in %s\n", len(steps), filepath.Join(d.State, migrate.JournalFile))
	return nil
}

// oldStore is the store the llamos host.json at path names, "" when it names none or the file is missing.
func oldStore(path string) (string, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var h struct {
		Store string `json:"store"`
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return h.Store, nil
}
