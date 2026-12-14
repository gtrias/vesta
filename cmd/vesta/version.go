package main

import (
	"fmt"
	"io"
	"runtime/debug"
	"strings"
)

// Version is what this binary reports everywhere: vesta version, the hello and hosts answers, host ls. The build sets
// it with -ldflags "-X main.Version=<v>" (scripts/release.sh sets the tag); main then resolves a "dev" one from the
// build information Go stamps into the binary (see setVersion), once, so no reader has to ask version again.
var Version = "dev"

// Commit is the commit the binary was built from, in the form Version has for a commit build (12 hex digits,
// "+dirty" for a tree with changes), or "" when it is not known. The build may set it with -ldflags "-X
// main.Commit=<sha>"; otherwise setVersion reads it from the build information.
var Commit = ""

// setVersion makes Version and Commit what version reports; read is debug.ReadBuildInfo. Call it once at startup.
func setVersion(read func() (*debug.BuildInfo, bool)) {
	if Commit == "" {
		Commit = commit(read)
	} else {
		Commit = shortRev(Commit, false)
	}
	Version = version(Version, read)
}

func init() {
	commands["version"] = command{usage: "version", json: true, run: runVersion}
}

func runVersion(args []string, out io.Writer) error {
	if len(args) > 0 {
		return usageErr("version", "")
	}
	// A build from a commit has the commit as its version (and deploy.sh checks "vesta COMMIT"): the commit is shown
	// next to a version that is something else, a release's tag.
	showCommit := Commit != "" && !sameVersion(Version, Commit)
	if jsonOut {
		reply := map[string]string{"version": Version}
		if showCommit {
			reply["commit"] = Commit
		}
		return printJSON(out, reply)
	}
	if showCommit {
		_, err := fmt.Fprintf(out, "vesta %s (commit %s)\n", Version, Commit)
		return err
	}
	_, err := fmt.Fprintf(out, "vesta %s\n", Version)
	return err
}

// isVersionFlag reports whether arg asks for the version: vesta --version and vesta -v.
func isVersionFlag(arg string) bool {
	return arg == "--version" || arg == "-version" || arg == "-v"
}

// shortRev is rev in the form of a commit version: 12 hex digits, "+dirty" for a tree with changes.
func shortRev(rev string, dirty bool) string {
	rev, was := strings.CutSuffix(rev, "+dirty")
	dirty = dirty || was
	rev = rev[:min(12, len(rev))]
	if dirty {
		rev += "+dirty"
	}
	return rev
}

// commit is the commit the module was built from, as shortRev writes it, or "" when the build information has none.
func commit(read func() (*debug.BuildInfo, bool)) string {
	info, ok := read()
	if !ok {
		return ""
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
	if rev == "" {
		return ""
	}
	return shortRev(rev, dirty)
}

// version is the version to report: ldflags when the build set it, else the commit the module was built from, else
// the module version of `go install pkg@version`, else "dev".
func version(ldflags string, read func() (*debug.BuildInfo, bool)) string {
	if ldflags != "dev" {
		return ldflags
	}
	if c := commit(read); c != "" {
		return c
	}
	if info, ok := read(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return ldflags
}
