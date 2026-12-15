package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/install"
)

func init() {
	commands["install"] = command{usage: "install [--force|--cancel] [--source hf|http|peers|torrent] MODEL", json: true, host: true, run: runInstall, flags: func(string) *flag.FlagSet {
		fs := newFlagSet("install")
		fs.Bool("force", false, "install again what is installed")
		fs.Bool("cancel", false, "stop the install that is running (not with --force)")
		fs.String("source", "", "fetch the weights from this `SOURCE` alone: hf, http, peers or torrent (default: host.json's sources)")
		return fs
	}}
}

// installPoll is how often vesta install asks the daemon for the install's log; tests shorten it.
var installPoll = time.Second

// runInstall asks the daemon to install MODEL's engine (a Nix launch) and follows its log until it ends. Ctrl-C stops
// following, not the install; --cancel stops it. --force installs again what is installed.
func runInstall(args []string, out io.Writer) error {
	var model string
	force, cancel := false, false
	source := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--source" || a == "-source":
			if i++; i >= len(args) {
				return usageErr("install", "")
			}
			source = args[i]
		case strings.HasPrefix(a, "--source="):
			source = strings.TrimPrefix(a, "--source=")
		case a == "--force" || a == "-force":
			force = true
		case a == "--cancel" || a == "-cancel":
			cancel = true
		case model == "" && !strings.HasPrefix(a, "-"):
			model = a
		default:
			return usageErr("install", "")
		}
	}
	if model == "" || force && cancel || cancel && source != "" {
		return usageErr("install", "")
	}
	q := "/install?model=" + url.QueryEscape(model)
	var st install.Status
	if cancel {
		if err := call("DELETE", q, nil, &st); err != nil {
			return withHint(err, model)
		}
		if jsonOut {
			return printJSON(out, st)
		}
		_, err := fmt.Fprintf(out, "%s: %s\n", model, describeInstall(st))
		return err
	}
	if err := call("POST", "/install", map[string]any{"model": model, "force": force, "source": source}, &st); err != nil {
		return withHint(err, model)
	}
	if st.Already {
		if jsonOut {
			return printJSON(out, st)
		}
		_, err := fmt.Fprintf(out, "%s is already installed (vesta install%s --force %s installs it again)\n", model+onHost(), hostArg(), model)
		return err
	}
	return followInstall(model, q, out)
}

// followInstall prints the install's log as it grows until the install ends. Ctrl-C leaves it running. A status of
// PhaseNone while following means the daemon restarted mid-install: that is an error, not "installed".
func followInstall(model, q string, out io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var offset int64
	for {
		var r struct {
			install.Status
			Log    string `json:"log"`
			Offset int64  `json:"offset"`
		}
		err := call("GET", fmt.Sprintf("%s&log=1&offset=%d", q, offset), nil, &r)
		if ctx.Err() != nil {
			_, err := fmt.Fprintf(out, "\nstill installing: vesta install%s %s follows it, vesta install%s --cancel %s stops it\n",
				hostArg(), model, hostArg(), model)
			return err
		}
		if err != nil {
			return err
		}
		if !jsonOut {
			if _, err := io.WriteString(out, r.Log); err != nil {
				return err
			}
		}
		offset = r.Offset
		if !r.Running() {
			if r.Phase == install.PhaseNone {
				// The daemon had this install running a moment ago, so it restarted and forgot it.
				return fmt.Errorf("the vesta daemon restarted while %s was installing; run vesta install%s %s again, it resumes",
					model, hostArg(), model)
			}
			if jsonOut {
				return printJSON(out, r.Status)
			}
			if r.Phase == install.PhaseFailed {
				return fmt.Errorf("install %s: %s", model, r.Error)
			}
			_, err := fmt.Fprintf(out, "installed %s%s\n", model, onHost())
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(installPoll):
		}
	}
}

// describeInstall is a status in words.
func describeInstall(st install.Status) string {
	switch st.Phase {
	case install.PhaseFailed:
		return "failed: " + st.Error
	case install.PhaseDone:
		return "installed"
	case install.PhaseNone:
		return "not installed"
	default:
		return string(st.Phase)
	}
}
