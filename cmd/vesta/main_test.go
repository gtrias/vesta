package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestVersionPrints(t *testing.T) {
	var out, errb bytes.Buffer
	if err := run([]string{"version"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "vesta dev\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestUnknownCommandIsUsageError(t *testing.T) {
	var out, errb bytes.Buffer
	err := run([]string{"nope"}, &out, &errb)
	if !errors.Is(err, errUsage) {
		t.Fatalf("got %v, want errUsage", err)
	}
	if !strings.HasPrefix(errb.String(), "vesta: unknown command \"nope\"\n") || !strings.Contains(errb.String(), "vesta help") {
		t.Fatalf("stderr = %q, want the vesta: prefix, the command and where the commands are listed", errb.String())
	}
}

func TestJSONFlagStandsAnywhere(t *testing.T) {
	t.Cleanup(func() { jsonOut = false })
	for _, args := range [][]string{{"--json", "version"}, {"version", "--json"}} {
		var out, errb bytes.Buffer
		if err := run(args, &out, &errb); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var got map[string]string
		if err := json.Unmarshal(out.Bytes(), &got); err != nil || got["version"] == "" {
			t.Errorf("%v: output %q is not the JSON version (%v)", args, out.String(), err)
		}
	}
	// The flag does not leak into the next run.
	var out, errb bytes.Buffer
	if err := run([]string{"version"}, &out, &errb); err != nil || !strings.HasPrefix(out.String(), "vesta ") {
		t.Errorf("after --json: %q, %v; want the text version", out.String(), err)
	}
}

func TestJSONAfterDoubleDashIsNotTheFlag(t *testing.T) {
	args, asJSON := splitFlags([]string{"up", "--json", "--", "--json"})
	if !asJSON || strings.Join(args, " ") != "up -- --json" {
		t.Errorf("got %q, %v", args, asJSON)
	}
}

func TestJSONIsRefusedByCommandsThatIgnoreIt(t *testing.T) {
	t.Cleanup(func() { jsonOut = false })
	for _, args := range [][]string{{"--json", "serve"}, {"berth", "install", "--json"}, {"peer", "join", "--json"}} {
		var out, errb bytes.Buffer
		err := run(args, &out, &errb)
		if !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "does not take --json") {
			t.Errorf("%v: err = %v, want a usage error saying --json is not taken", args, err)
		}
	}
}

func TestHelpGoesToStdoutWithExitZero(t *testing.T) {
	for _, args := range [][]string{
		{"help"}, {"-h"}, {"--help"},
		{"--json", "--help"},
	} {
		var out, errb bytes.Buffer
		err := run(args, &out, &errb)
		if code := exitCode(err, &errb); code != 0 || errb.Len() != 0 {
			t.Errorf("%v: exit %d, stderr %q; want 0 and nothing", args, code, errb.String())
		}
		if !strings.HasPrefix(out.String(), "usage: vesta [--json] [--host NAME] <command>") || !strings.Contains(out.String(), "  metrics [--since 24h]\n") {
			t.Errorf("%v: stdout = %q, want the whole usage", args, out.String())
		}
	}
}

func TestHelpPerCommandPrintsOnlyThatCommand(t *testing.T) {
	for _, args := range [][]string{{"help", "metrics"}, {"metrics", "-h"}, {"metrics", "--help"}, {"metrics", "--since", "7d", "-h"}} {
		var out, errb bytes.Buffer
		err := run(args, &out, &errb)
		if code := exitCode(err, &errb); code != 0 || errb.Len() != 0 {
			t.Errorf("%v: exit %d, stderr %q; want 0 and nothing", args, code, errb.String())
		}
		if got, want := out.String(), "usage: vesta metrics [--since 24h]\nflags:\n"+
			"  --since WINDOW  speeds over the last WINDOW: days as 7d or a duration as 12h (default 24h)\n"; got != want {
			t.Errorf("%v: stdout = %q, want %q", args, got, want)
		}
	}
	var out, errb bytes.Buffer
	if err := run([]string{"audition", "save", "--help"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "usage: vesta audition save ROLE CANDIDATE\n"; got != want {
		t.Errorf("audition save --help: %q, want %q", got, want)
	}
	if err := run([]string{"help", "nope"}, &out, &errb); !errors.Is(err, errUsage) {
		t.Errorf("help nope: err = %v, want a usage error", err)
	}
}

// vesta with no arguments is not an error: it prints the commands of a first run on stdout, and each of them is a
// command vesta has. vesta help is the grouped list of everything.
func TestNoCommandPrintsTheGettingStartedPage(t *testing.T) {
	var out, errb bytes.Buffer
	err := run(nil, &out, &errb)
	if exitCode(err, io.Discard) != 0 || errb.Len() != 0 {
		t.Fatalf("err %v, stderr %q; want success", err, errb.String())
	}
	var steps []string
	for _, l := range strings.Split(out.String(), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "vesta" && f[1] != "puts" {
			steps = append(steps, f[1])
			if _, ok := commands[f[1]]; !ok && f[1] != "help" {
				t.Errorf("the page names vesta %s, which is not a command", f[1])
			}
		}
	}
	if got := strings.Join(steps, " "); !strings.HasPrefix(got, "init try connect") {
		t.Errorf("steps %q; want init, try, connect first", got)
	}
	if strings.Count(out.String(), "\n") > 14 {
		t.Errorf("the page is %d lines; want a short one:\n%s", strings.Count(out.String(), "\n"), out.String())
	}
}

// vesta help groups the commands, and every command that is not hidden is in exactly one group.
func TestHelpListsEveryCommandInOneGroup(t *testing.T) {
	seen := map[string]int{}
	for _, g := range commandGroups {
		for _, name := range g.names {
			seen[name]++
			if _, ok := commands[name]; !ok {
				t.Errorf("group %q names %q, which is not a command", g.title, name)
			}
		}
	}
	for name, c := range commands {
		if c.hidden {
			if seen[name] != 0 {
				t.Errorf("hidden command %q is in a group of commandGroups", name)
			}
			continue
		}
		if seen[name] != 1 {
			t.Errorf("command %q is in %d groups of commandGroups; want exactly one", name, seen[name])
		}
	}
	help := helpOf(t, "help")
	for _, title := range []string{"Set up a Host", "Run models", "Fleet"} {
		if !strings.Contains(help, "\n"+title+"\n") {
			t.Errorf("vesta help lacks the heading %q:\n%s", title, help)
		}
	}
	if !strings.Contains(help, "\n  doctor [--deep]\n") {
		t.Errorf("vesta help lacks doctor's usage:\n%s", help)
	}
}

func TestSubcommandMistakePrintsOnlyItsUsage(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"audition", "save"}, "usage: vesta audition save ROLE CANDIDATE"},
		{[]string{"audition", "ls", "extra"}, "usage: vesta audition ls"},
		{[]string{"clients", "rm"}, "usage: vesta clients rm NAME"},
		{[]string{"clients", "sync", "x"}, "usage: vesta clients sync"},
		{[]string{"cookbook", "check", "x"}, "usage: vesta cookbook check"},
		{[]string{"cookbook", "pin"}, "usage: vesta cookbook pin ID"},
		{[]string{"host", "ls", "x"}, "usage: vesta host ls"},
	}
	for _, c := range cases {
		var out, errb bytes.Buffer
		err := run(c.args, &out, &errb)
		if !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v, want errUsage", c.args, err)
			continue
		}
		var shown bytes.Buffer
		exitCode(err, &shown)
		if got := strings.TrimSpace(strings.TrimPrefix(shown.String(), "vesta: ")); got != c.want {
			t.Errorf("%v: printed %q, want only %q", c.args, got, c.want)
		}
	}
	// Without a subcommand, or with an unknown one, every form is shown, one per line.
	var out, errb bytes.Buffer
	err := run([]string{"clients"}, &out, &errb)
	msg := err.Error()
	for _, form := range []string{"clients add NAME", "clients rm NAME", "clients sync", "clients check"} {
		if !strings.Contains(msg, "vesta "+form) {
			t.Errorf("clients: %q lacks %q", msg, form)
		}
	}
	for _, l := range strings.Split(msg, "\n") {
		if len(l) > 100 {
			t.Errorf("clients usage line is %d characters: %q", len(l), l)
		}
	}
}

func TestEveryCommandHelpIsItsAboutAndItsOwnUsage(t *testing.T) {
	for name, c := range commands {
		var out, errb bytes.Buffer
		if err := run([]string{name, "--help"}, &out, &errb); err != nil {
			t.Errorf("%s --help: %v", name, err)
		}
		if got, want := out.String(), helpAbout(c)+usageMessage(c.usageLines())+flagsText(name, "", true)+"\n"; got != want {
			t.Errorf("%s --help: %q, want %q", name, got, want)
		}
		for _, l := range c.usageLines() {
			if f := strings.Fields(l); f[0] != name {
				t.Errorf("%s: usage line %q does not start with the command's name", name, l)
			}
		}
	}
}

func TestExitCodeReportsWrappedUsageErrors(t *testing.T) {
	var buf bytes.Buffer
	if code := exitCode(fmt.Errorf("usage: vesta up MODEL: %w", errUsage), &buf); code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	if !strings.Contains(buf.String(), "usage: vesta up MODEL") {
		t.Errorf("stderr = %q, want the usage message", buf.String())
	}
	buf.Reset()
	if code := exitCode(errUsage, &buf); code != 2 || buf.Len() != 0 {
		t.Errorf("bare errUsage: code %d stderr %q, want 2 and nothing (usage already printed)", code, buf.String())
	}
	if code := exitCode(errors.New("boom"), &buf); code != 1 {
		t.Errorf("code = %d, want 1", code)
	}
	if code := exitCode(nil, &buf); code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
}

// helpAbout is what `vesta help COMMAND` prints above the usage: the command's about, wrapped, and a blank line.
func helpAbout(c command) string {
	if c.about == "" {
		return ""
	}
	return wrap(c.about, "", "", helpWidth) + "\n\n"
}
