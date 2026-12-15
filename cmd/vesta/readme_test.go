package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// tableAfter returns the lines of the first markdown table of md whose header line starts with header.
func tableAfter(t *testing.T, md, header string) []string {
	t.Helper()
	var rows []string
	in := false
	for _, line := range strings.Split(md, "\n") {
		switch {
		case strings.HasPrefix(line, header):
			in = true
			rows = append(rows, line)
		case in && strings.HasPrefix(line, "|"):
			rows = append(rows, line)
		case in:
			return rows
		}
	}
	if len(rows) == 0 {
		t.Fatalf("no table starting with %q", header)
	}
	return rows
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The README says it holds the one statement of what Vesta runs on, and the Quick start page of the docs shows the same
// table: the two must not drift.
func TestReadmeSupportTableIsTheQuickStartTable(t *testing.T) {
	readme := tableAfter(t, readRepoFile(t, "README.md"), "| Host | Status | Needs |")
	quick := tableAfter(t, readRepoFile(t, "docs-site/src/content/docs/start/quick-start.md"), "| Host | Status | Needs |")
	if strings.Join(readme, "\n") != strings.Join(quick, "\n") {
		t.Errorf("README.md's requirements table differs from docs-site/src/content/docs/start/quick-start.md's:\n%s\n---\n%s",
			strings.Join(readme, "\n"), strings.Join(quick, "\n"))
	}
}

// Every `vesta COMMAND` of the README's and the Quick start's shell blocks is a command vesta has, so a renamed command
// breaks the front page here and not for a newcomer.
func TestReadmeCommandsExist(t *testing.T) {
	fence := regexp.MustCompile("(?s)```sh\n(.*?)```")
	word := regexp.MustCompile(`(?:^|&& )vesta (\S+)`)
	for _, file := range []string{"README.md", "docs-site/src/content/docs/start/quick-start.md"} {
		blocks := fence.FindAllStringSubmatch(readRepoFile(t, file), -1)
		if len(blocks) == 0 {
			t.Fatalf("%s has no sh block", file)
		}
		seen := 0
		for _, b := range blocks {
			for _, line := range strings.Split(b[1], "\n") {
				for _, m := range word.FindAllStringSubmatch(line, -1) {
					seen++
					if _, ok := commands[m[1]]; !ok {
						t.Errorf("%s: `vesta %s` is not a command", file, m[1])
					}
				}
			}
		}
		if seen == 0 {
			t.Errorf("%s: no vesta command found in its sh blocks", file)
		}
	}
}
