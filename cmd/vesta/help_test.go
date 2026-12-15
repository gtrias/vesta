package main

import (
	"bytes"
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"
	"time"
)

func helpOf(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if err := run(args, &out, &errb); err != nil || errb.Len() != 0 {
		t.Fatalf("%v: err %v, stderr %q", args, err, errb.String())
	}
	return out.String()
}

// -h lists each flag with the unit of its value, and the default where it has one.
func TestHelpDescribesFlagsWithUnits(t *testing.T) {
	sample := helpOf(t, "audition", "sample", "-h")
	for _, want := range []string{
		"usage: vesta audition sample --role default|task",
		"flags:\n",
		"--seed SEED",
		"a context below this many TOKENS is short (default 100000)",
		"(default 1)",
		"--max-context TOKENS",
		"--days DAYS",
	} {
		if !strings.Contains(sample, want) {
			t.Errorf("audition sample -h lacks %q:\n%s", want, sample)
		}
	}
	if strings.Contains(sample, "audition run") {
		t.Errorf("audition sample -h shows another subcommand:\n%s", sample)
	}
	if got := helpOf(t, "audition", "run", "--help"); !strings.Contains(got, "one answer may take this many SECONDS (default 900)") {
		t.Errorf("audition run --help lacks the timeout in seconds:\n%s", got)
	}
	// The whole command shows every subcommand's flags under its own heading.
	if got := helpOf(t, "audition", "-h"); !strings.Contains(got, "audition sample flags:\n") || !strings.Contains(got, "audition run flags:\n") {
		t.Errorf("audition -h lacks per-subcommand flag headings:\n%s", got)
	}
	// host add and host rm take the same flag, so they share one heading.
	if got := helpOf(t, "host", "-h"); strings.Count(got, "where vesta is on the other Host") != 1 || !strings.Contains(got, "host add, host rm flags:") {
		t.Errorf("host -h should describe --remote-vesta once:\n%s", got)
	}
}

// The default window of pools is the daemon's 30 days, which its usage must say rather than a example value.
func TestPoolsHelpGivesTheDefaultWindow(t *testing.T) {
	got := helpOf(t, "pools", "-h")
	if !strings.HasPrefix(got, "usage: vesta pools [--since 30d]\n") || !strings.Contains(got, "(default 30d)") {
		t.Errorf("pools -h = %q, want the 30d default", got)
	}
}

// A flag mistake says what was wrong, then the usage and the flags with their units, and exits 2.
func TestFlagErrorsGiveTheReasonAndTheFlags(t *testing.T) {
	cases := []struct {
		args   []string
		reason string
		flag   string
	}{
		{[]string{"pools", "--bogus"}, "flag provided but not defined: -bogus", "--since WINDOW"},
		{[]string{"free", "--nope"}, "flag provided but not defined: -nope", "--release"},
		{[]string{"audition", "sample", "--role", "task", "--seed", "x"}, `invalid value "x" for flag -seed: parse error`, "--seed SEED"},
		{[]string{"audition", "sample"}, "--role is required", "--max-context TOKENS"},
		{[]string{"audition", "run", "--role", "task"}, "--role and --candidate are required", "--timeout SECONDS"},
		{[]string{"clients", "add", "x", "--harness", "vim"}, `unknown harness "vim"`, "--harness HARNESS"},
		{[]string{"host", "add", "t", "--remote-vesta"}, "flag needs an argument: -remote-vesta", "--remote-vesta PATH"},
		{[]string{"pools", "extra"}, `unexpected arguments ["extra"]`, "--since WINDOW"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		err := run(c.args, &out, &errb)
		if !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v, want a usage error", c.args, err)
			continue
		}
		var shown bytes.Buffer
		if code := exitCode(err, &shown); code != 2 {
			t.Errorf("%v: exit %d, want 2", c.args, code)
		}
		msg := shown.String()
		if !strings.HasPrefix(msg, "vesta: "+c.reason+"\nusage: vesta ") || !strings.Contains(msg, "\nflags:\n") || !strings.Contains(msg, c.flag) {
			t.Errorf("%v: stderr = %q, want the reason %q, the usage and %q", c.args, msg, c.reason, c.flag)
		}
	}
}

// Every flag a command describes is in its usage line, every description says what the value is, and no help line is
// wider than a terminal.
func TestHelpFlagsMatchUsageAndFit(t *testing.T) {
	for name, c := range commands {
		for _, g := range flagGroups(name, "", true) {
			g.fs.VisitAll(func(f *flag.Flag) {
				if !strings.Contains(c.usage, "--"+f.Name) {
					t.Errorf("%s: flag --%s is not in the usage %q", name, f.Name, c.usage)
				}
				if f.Usage == "" {
					t.Errorf("%s: flag --%s has no description", name, f.Name)
				}
			})
		}
		help := helpOf(t, name, "-h")
		for _, l := range strings.Split(help, "\n") {
			if len(l) > helpWidth {
				t.Errorf("%s -h: line of %d columns: %q", name, len(l), l)
			}
		}
	}
	var out, errb bytes.Buffer
	if err := run([]string{"-h"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(out.String(), "\n") {
		if len(l) > helpWidth {
			t.Errorf("vesta -h: line of %d columns: %q", len(l), l)
		}
	}
}

func TestWrapKeepsBracketedFlagsWhole(t *testing.T) {
	got := wrap("cmd [--aa 1] [--bb 2] [--cc 3]", "", "    ", 20)
	want := "cmd [--aa 1]\n    [--bb 2]\n    [--cc 3]"
	if got != want {
		t.Errorf("wrap = %q, want %q", got, want)
	}
	if got := wrap("a b", "  ", "  ", 80); got != "  a b" {
		t.Errorf("a short line is %q, want it unchanged", got)
	}
	if !slices.Equal(strings.Fields(wrap(strings.Repeat("word ", 40), "", "", 30)), strings.Fields(strings.Repeat("word ", 40))) {
		t.Error("wrap lost or reordered words")
	}
}

// A peer that is off must not hold host ls for 3 s: the probe gives up after hostProbeTimeout.
func TestHostProbeTimeoutIsShort(t *testing.T) {
	if hostProbeTimeout > 1500*time.Millisecond {
		t.Errorf("hostProbeTimeout = %v, want about a second", hostProbeTimeout)
	}
}

// Go's flag package takes the first back-quoted word of a flag's usage as the name of its value. A flag that takes no
// value shows none, and one that takes a value names it by what it is, never by the type's name.
func TestHelpValueNames(t *testing.T) {
	for name := range commands {
		for _, g := range flagGroups(name, "", true) {
			g.fs.VisitAll(func(f *flag.Flag) {
				word, _ := flag.UnquoteUsage(f)
				if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() && word != "" {
					t.Errorf("%s --%s takes no value but its help shows %q", name, f.Name, word)
				}
				if word == "string" || word == "int" || word == "duration" || word == "value" {
					t.Errorf("%s --%s: its help names the value by its type %q; back-quote what it is in the usage", name, f.Name, word)
				}
			})
		}
	}
}

// try and fit say what they do: their usage line alone does not.
func TestHelpOfTryAndFitSaysWhatTheyDo(t *testing.T) {
	if got := strings.Join(strings.Fields(helpOf(t, "try", "-h")), " "); !strings.Contains(got, "sends one request through the endpoint") || !strings.Contains(got, "usage: vesta try [RECIPE]") {
		t.Errorf("try -h = %q", got)
	}
	if got := helpOf(t, "fit", "-h"); !strings.Contains(got, "whether MODEL fits this Host's card") {
		t.Errorf("fit -h = %q", got)
	}
}
