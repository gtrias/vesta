package main

import (
	"fmt"
	"io"
	"runtime/debug"
)

// Version is what this binary reports everywhere: vesta version, the hello and hosts answers, host ls. The build sets
// it with -ldflags "-X main.Version=<v>"; main then resolves a "dev" one from the build information Go stamps into the
// binary (see setVersion), once, so no reader has to ask version again.
var Version = "dev"

// setVersion makes Version what version reports; read is debug.ReadBuildInfo. Call it once at startup.
func setVersion(read func() (*debug.BuildInfo, bool)) {
	Version = version(Version, read)
}

func init() {
	commands["version"] = command{usage: "version", json: true, run: runVersion}
}

func runVersion(args []string, out io.Writer) error {
	if len(args) > 0 {
		return usageErr("version", "")
	}
	if jsonOut {
		return printJSON(out, map[string]string{"version": Version})
	}
	_, err := fmt.Fprintf(out, "vesta %s\n", Version)
	return err
}

// version is the version to report: ldflags when the build set it, else the commit the module was built from (12 hex
// digits, "+dirty" for a tree with changes), else the module version of `go install pkg@version`, else "dev".
func version(ldflags string, read func() (*debug.BuildInfo, bool)) string {
	if ldflags != "dev" {
		return ldflags
	}
	info, ok := read()
	if !ok {
		return ldflags
	}
	var rev string
	dirty := false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev != "" {
		rev = rev[:min(12, len(rev))]
		if dirty {
			rev += "+dirty"
		}
		return rev
	}
	if v := info.Main.Version; v != "" && v != "(devel)" {
		return v
	}
	return ldflags
}
