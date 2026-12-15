package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/vestahq/vesta/internal/service"
)

func init() {
	commands["service"] = command{
		usage: "service install [--dry-run] [--no-start]\n" + "service uninstall [--dry-run]\n" + "service status",
		run:   runService,
		flags: func(sub string) *flag.FlagSet {
			switch sub {
			case "install":
				fs, _, _ := serviceInstallFlags()
				return fs
			case "uninstall":
				fs, _ := serviceUninstallFlags()
				return fs
			}
			return nil
		},
	}
}

// serviceSpec is the machine's service Spec and serviceRunner how its commands run; tests replace them.
var (
	serviceSpec   = service.Local
	serviceRunner = service.Runner(service.ExecRunner)
)

func serviceInstallFlags() (fs *flag.FlagSet, dry, noStart *bool) {
	fs = newFlagSet("service install")
	dry = fs.Bool("dry-run", false, "print the file it would write and the commands it would run, and change nothing")
	noStart = fs.Bool("no-start", false, "write the file and enable the service, but do not start it now")
	return fs, dry, noStart
}

func serviceUninstallFlags() (fs *flag.FlagSet, dry *bool) {
	fs = newFlagSet("service uninstall")
	dry = fs.Bool("dry-run", false, "print what it would stop and remove, and change nothing")
	return fs, dry
}

// runService is `vesta service install|uninstall|status`: the user service (a systemd user unit, or a LaunchAgent on a
// Mac) that runs `vesta serve`, from the unit and plist this binary embeds.
func runService(args []string, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("service", "")
	}
	sub, rest := args[0], args[1:]
	spec, err := serviceSpec()
	if err != nil {
		return err
	}
	ctx := context.Background()
	switch sub {
	case "install":
		fs, dry, noStart := serviceInstallFlags()
		if err := fs.Parse(rest); err != nil {
			return usageWhy("service", sub, err.Error())
		}
		if fs.NArg() != 0 {
			return usageWhy("service", sub, fmt.Sprintf("unexpected %q", fs.Arg(0)))
		}
		plan, err := spec.Install(!*noStart)
		if err != nil {
			return err
		}
		return applyPlan(ctx, out, plan, *dry)
	case "uninstall":
		fs, dry := serviceUninstallFlags()
		if err := fs.Parse(rest); err != nil {
			return usageWhy("service", sub, err.Error())
		}
		if fs.NArg() != 0 {
			return usageWhy("service", sub, fmt.Sprintf("unexpected %q", fs.Arg(0)))
		}
		return applyPlan(ctx, out, spec.Uninstall(), *dry)
	case "status":
		if len(rest) != 0 {
			return usageWhy("service", sub, fmt.Sprintf("unexpected %q", rest[0]))
		}
		return printServiceStatus(out, spec.Status(ctx, serviceRunner))
	}
	return usageWhy("service", "", fmt.Sprintf("unknown subcommand %q", sub))
}

// applyPlan prints p (dry) or runs it, one line per step; a step that is optional and fails says why on a line of its own.
func applyPlan(ctx context.Context, out io.Writer, p service.Plan, dry bool) error {
	if dry {
		for _, d := range p.Descs() {
			fmt.Fprintln(out, "would "+d)
		}
		return nil
	}
	if err := service.Apply(ctx, p, serviceRunner, func(msg string) { fmt.Fprintln(out, "note: "+msg) }); err != nil {
		return err
	}
	for _, d := range p.Descs() {
		fmt.Fprintln(out, d)
	}
	return nil
}

func printServiceStatus(out io.Writer, st service.Status) error {
	if !st.Installed {
		fmt.Fprintf(out, "not installed (no %s); vesta service install writes it\n", st.Path)
		return nil
	}
	state := st.Active
	if st.Enabled != "" {
		state = st.Active + ", " + st.Enabled
	}
	fmt.Fprintf(out, "installed at %s: %s\n", st.Path, state)
	if !st.Current {
		fmt.Fprintln(out, "the file differs from the one this vesta would write; vesta service install replaces it")
	}
	return nil
}
