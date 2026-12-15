package main

import (
	"fmt"
	"io"

	"github.com/vestahq/vesta/internal/clients"
)

// The three check commands (clients check, doctor, cookbook check) end the same way: one summary line, and on
// any error a failure that names the command and counts its errors.

// tally counts findings by level.
type tally struct{ ok, warn, errs int }

// add counts one finding of the given level; a level other than ok, warn or error counts nowhere.
func (t *tally) add(level string) {
	switch level {
	case clients.LevelOK:
		t.ok++
	case clients.LevelWarn:
		t.warn++
	case clients.LevelError:
		t.errs++
	}
}

// summary is the line every check command ends its text output with.
func (t tally) summary() string {
	return fmt.Sprintf("%d ok, %d warn, %d error", t.ok, t.warn, t.errs)
}

// failure is the error of a check command that found errors, or nil when it found none.
// doctor and host check call an error a blocking finding, as their own summary does.
func (t tally) failure(command string) error {
	if t.errs == 0 {
		return nil
	}
	if command == "doctor" || command == "host check" {
		return fmt.Errorf("%s: %d blocking", command, t.errs)
	}
	return fmt.Errorf("%s: %s", command, plural(t.errs, "error"))
}

// finishCheck ends a check command that found findings (doctor's, cookbook check's and clients check's): with
// --json it prints {ok, findings}, or what report builds from ok (a nil report is that document), otherwise it runs
// text with the tally of the findings (a nil text prints one line per finding, then the summary). It returns the
// failure that names the command when any finding is an error. level reads a finding's level.
func finishCheck[F any](out io.Writer, command string, findings []F, level func(F) string,
	report func(ok bool) any, text func(io.Writer, tally)) error {
	var t tally
	for _, f := range findings {
		t.add(level(f))
	}
	switch {
	case jsonOut:
		var doc any
		if report != nil {
			doc = report(t.errs == 0)
		} else {
			if findings == nil {
				findings = []F{}
			}
			doc = struct {
				OK       bool `json:"ok"`
				Findings []F  `json:"findings"`
			}{t.errs == 0, findings}
		}
		if err := printJSON(out, doc); err != nil {
			return err
		}
	case text != nil:
		text(out, t)
	default:
		for _, f := range findings {
			fmt.Fprintln(out, f)
		}
		fmt.Fprintln(out, t.summary())
	}
	return t.failure(command)
}

// plural is "1 error", "2 errors": n and the noun, with an s unless n is 1.
func plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
