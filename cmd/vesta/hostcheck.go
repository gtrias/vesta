package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/preflight"
)

// hostCheckEnv is the machine the checks ask; tests replace it.
var hostCheckEnv = preflight.Real

// hostCheck preflights this Host without the daemon: it reads host.json and the Cookbook and Registry the way
// `cookbook check` does, prints one line per check and a summary (or the JSON report) and fails when any check is an error.
func hostCheck(out io.Writer) error {
	findings := checkHost(hostCheckEnv())
	return finishCheck(out, "host check", findings, func(f preflight.Finding) string { return f.Level }, nil, nil)
}

// checkHost loads host.json and the Catalog. A file that does not load is one error finding, and the checks that
// need the Catalog are left out.
func checkHost(env preflight.Env) []preflight.Finding {
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		return []preflight.Finding{{Level: preflight.Error, Check: "host.json", Message: err.Error(),
			Fix: "fix " + config.DefaultPath()}}
	}
	_, cat, err := loadMerged(h)
	if err != nil {
		// Without the Catalog the checks that need no Catalog still run.
		return append([]preflight.Finding{{Level: preflight.Error, Check: "cookbook", Message: err.Error(),
			Fix: "fix the file named; `vesta cookbook check` then checks the rest"}},
			preflight.Run(context.Background(), h, nil, env)...)
	}
	findings := preflight.Run(context.Background(), h, cat, env)
	if errs := cat.Check(); len(errs) > 0 {
		findings = append(findings, preflight.Finding{Level: preflight.Error, Check: "cookbook", Message: fmt.Sprintf("%s, the first: %v", plural(len(errs), "problem"), errs[0]),
			Fix: "run `vesta cookbook check` for all of them; vesta serve refuses to start with them"})
	}
	return findings
}

// logPreflight logs every finding that is not ok. vesta serve starts regardless: what it refuses is decided before.
func logPreflight(findings []preflight.Finding) {
	for _, f := range findings {
		switch f.Level {
		case preflight.Warn:
			slog.Warn("host check", "check", f.Check, "message", f.Message, "fix", f.Fix)
		case preflight.Error:
			slog.Error("host check", "check", f.Check, "message", f.Message, "fix", f.Fix)
		}
	}
}
