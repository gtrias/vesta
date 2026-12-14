package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/vestahq/vesta/internal/config"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/vestahq/vesta/internal/executor/berth"
)

func init() {
	commands["berth"] = command{
		usage: "berth install [--bin PATH] [--config PATH]",
		run:   runBerth,
		flags: func(sub string) *flag.FlagSet {
			svc, _ := berth.ServiceConfigPath() // only the default shown in help
			fs, _, _ := berthInstallFlags(svc)
			return fs
		},
	}
}

// installBerth is berth.Install; tests replace it to observe the options the command builds.
var installBerth = berth.Install

// berthInstallFlags defines the flags of berth install; svc is the default of --config.
func berthInstallFlags(svc string) (fs *flag.FlagSet, bin, cfg *string) {
	fs = flag.NewFlagSet("vesta berth install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bin = fs.String("bin", "", "put the berth binary at this `PATH` (default ~/.local/bin/berth; set host.json berth.bin to it, which otherwise means berth on PATH)")
	cfg = fs.String("config", svc, "the berth.toml `PATH` the berthd service reads; created when missing; other paths are refused")
	return fs, bin, cfg
}

// runBerth installs the pinned Berth release and its user service: `vesta berth install`. The service runs
// `berth daemon` with no --config, so --config defaults to the file it reads and berth.Install refuses any other.
func runBerth(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "install" {
		return usageErr("berth", "")
	}
	if h, err := config.Load(config.DefaultPath()); err == nil && h.ExecutorKind(runtime.GOOS) == config.ExecutorLocal {
		return fmt.Errorf("this Host runs engines itself (host.json executor %q, ADR 0018), so it has no Berth to install", config.ExecutorLocal)
	}
	svc, err := berth.ServiceConfigPath()
	if err != nil {
		return err
	}
	fs, bin, cfg := berthInstallFlags(svc)
	if err := fs.Parse(args[1:]); err != nil {
		return usageWhy("berth", "install", err.Error())
	}
	if fs.NArg() != 0 {
		return usageWhy("berth", "install", fmt.Sprintf("unexpected %q", fs.Arg(0)))
	}
	if *bin == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		*bin = filepath.Join(home, ".local", "bin", "berth")
	}
	return installBerth(context.Background(), berth.InstallOptions{
		Bin:        *bin,
		ConfigPath: *cfg,
		Service:    true,
		Out:        out,
	})
}
