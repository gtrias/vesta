package main

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// readmeCommands returns the bullet lines of README's "### Commands" section: the ones that start with a backticked
// usage.
func readmeCommands(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	var bullets []string
	in := false
	for _, line := range strings.Split(string(b), "\n") {
		switch {
		case line == "### Commands":
			in = true
		case in && strings.HasPrefix(line, "#"):
			in = false
		case in && strings.HasPrefix(line, "- `"):
			bullets = append(bullets, line)
		}
	}
	if len(bullets) == 0 {
		t.Fatal("README.md has no \"### Commands\" section with bullets that start with a backticked command")
	}
	return bullets
}

// Every command vesta knows is documented in README's Commands section: a bullet that has a backticked usage starting
// with its name. A command added without its README line fails here.
func TestEveryCommandIsInReadmeCommands(t *testing.T) {
	bullets := readmeCommands(t)
	names := make([]string, 0, len(commands))
	for name := range commands {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		re := regexp.MustCompile("`" + regexp.QuoteMeta(name) + "[ `]")
		found := false
		for _, line := range bullets {
			if re.MatchString(line) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("command %q is missing from README.md's Commands section: add a bullet starting with `%s ...`", name, name)
		}
	}
}
