package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// aliasFixture is fixture with the Cookbook a git repo whose first commit holds everything in it.
func aliasFixture(t *testing.T) string {
	t.Helper()
	cook := fixture(t, `{}`)
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "t@example.com"}, {"config", "user.name", "T"},
		{"add", "-A"}, {"commit", "-q", "-m", "start"}} {
		if b, err := exec.Command("git", append([]string{"-C", cook}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, b)
		}
	}
	return cook
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(b))
}

func readJSON(t *testing.T, p string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return m
}

// The first alias is named after the model, becomes the default, and both files go into one commit; the Cookbook still
// passes its check.
func TestAliasAddNamesTheAliasAfterTheModelAndSetsTheDefault(t *testing.T) {
	cook := aliasFixture(t)
	var out bytes.Buffer
	if err := runAlias([]string{"add", "rtx/m.l"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := readJSON(t, filepath.Join(cook, "vesta/aliases.json")); len(got) != 1 || got["m"] != "rtx/m.l" {
		t.Fatalf("aliases.json = %v", got)
	}
	if got := readJSON(t, filepath.Join(cook, "vesta/default.json")); got["alias"] != "m" {
		t.Fatalf("default.json = %v", got)
	}
	if subject := gitOut(t, cook, "log", "-1", "--format=%s"); subject != "Alias m for rtx/m.l" {
		t.Fatalf("commit subject = %q", subject)
	}
	if files := gitOut(t, cook, "show", "--name-only", "--format=", "HEAD"); files != "vesta/aliases.json\nvesta/default.json" {
		t.Fatalf("the commit holds %q", files)
	}
	if status := gitOut(t, cook, "status", "--porcelain"); status != "" {
		t.Fatalf("uncommitted: %q", status)
	}
	if !strings.Contains(out.String(), "m means rtx/m.l") || !strings.Contains(out.String(), "default alias") {
		t.Fatalf("output %q", out.String())
	}
	out.Reset()
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("the Cookbook fails its check after alias add: %v\n%s", err, out.String())
	}
}

func TestAliasAddKeepsTheDefaultAndRefusesToRebind(t *testing.T) {
	cook := aliasFixture(t)
	var out bytes.Buffer
	if err := runAlias([]string{"add", "rtx/m.l"}, &out); err != nil {
		t.Fatal(err)
	}
	if err := runAlias([]string{"add", "again", "rtx/m.l"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := readJSON(t, filepath.Join(cook, "vesta/default.json")); got["alias"] != "m" {
		t.Fatalf("a second alias moved the default: %v", got)
	}
	head := gitOut(t, cook, "rev-parse", "HEAD")
	out.Reset()
	if err := runAlias([]string{"add", "again", "rtx/m.l"}, &out); err != nil || !strings.Contains(out.String(), "already means") {
		t.Fatalf("repeating an alias: %v, %q", err, out.String())
	}
	if gitOut(t, cook, "rev-parse", "HEAD") != head {
		t.Fatal("repeating an alias committed again")
	}
	// A name for another recipe is refused: the Cookbook's names do not move silently.
	writeFile(t, filepath.Join(cook, "drafts/nvidia/rtx/n.l.json"), `{"model":"n","weights":"org/repo@`+strings.Repeat("a", 40)+
		`","engine":"l@abc123","set":{},"card":"rtx","proof":[]}`)
	err := runAlias([]string{"add", "m", "rtx/n.l"}, &out)
	if err == nil || !strings.Contains(err.Error(), "already means rtx/m.l") {
		t.Fatalf("rebinding m: %v", err)
	}
	for _, bad := range []string{"a b", "-x", "m/n", ""} {
		if err := runAlias([]string{"add", bad, "rtx/n.l"}, &out); err == nil {
			t.Errorf("alias name %q accepted", bad)
		}
	}
	if err := runAlias([]string{"add", "nope.recipe"}, &out); err == nil || !strings.Contains(err.Error(), "no recipe") {
		t.Fatalf("an unknown recipe: %v", err)
	}
}

func TestAliasRmEmptiesTheDefaultItWas(t *testing.T) {
	cook := aliasFixture(t)
	var out bytes.Buffer
	if err := runAlias([]string{"add", "rtx/m.l"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAlias([]string{"rm", "m"}, &out); err != nil {
		t.Fatal(err)
	}
	if got := readJSON(t, filepath.Join(cook, "vesta/aliases.json")); len(got) != 0 {
		t.Fatalf("aliases.json = %v", got)
	}
	if got := readJSON(t, filepath.Join(cook, "vesta/default.json")); len(got) != 0 {
		t.Fatalf("default.json = %v", got)
	}
	if err := runAlias([]string{"rm", "m"}, &out); err == nil || !strings.Contains(err.Error(), "no alias") {
		t.Fatalf("removing twice: %v", err)
	}
	out.Reset()
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("check after rm: %v\n%s", err, out.String())
	}
}

func TestAliasRmRefusesAPoolMember(t *testing.T) {
	cook := aliasFixture(t)
	var out bytes.Buffer
	if err := runAlias([]string{"add", "rtx/m.l"}, &out); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(cook, "vesta/pools.json"), `{"chat": ["m"]}`)
	if err := runAlias([]string{"rm", "m"}, &out); err == nil || !strings.Contains(err.Error(), "Pool chat") {
		t.Fatalf("rm of a Pool member: %v", err)
	}
}

func TestAliasLs(t *testing.T) {
	aliasFixture(t)
	var out bytes.Buffer
	if err := runAlias([]string{"ls"}, &out); err != nil || !strings.HasPrefix(out.String(), "no aliases: vesta alias add") {
		t.Fatalf("empty: %v, %q", err, out.String())
	}
	if err := runAlias([]string{"add", "rtx/m.l"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAlias([]string{"ls"}, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || strings.Join(strings.Fields(lines[1]), " ") != "m rtx/m.l default" {
		t.Fatalf("output %q", out.String())
	}
	t.Cleanup(func() { jsonOut = false })
	jsonOut = true
	out.Reset()
	if err := runAlias([]string{"ls"}, &out); err != nil {
		t.Fatal(err)
	}
	var rows []aliasRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0] != (aliasRow{"m", "rtx/m.l", true, "rtx", "m"}) {
		t.Fatalf("json %q: %v %+v", out.String(), err, rows)
	}
}

// A Cookbook that is not a git repository gets the files and a note, not a failure.
func TestAliasAddWithoutGit(t *testing.T) {
	cook := fixture(t, `{}`)
	var out bytes.Buffer
	if err := runAlias([]string{"add", "rtx/m.l"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cook, "vesta/aliases.json")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "not a git repository") {
		t.Fatalf("output %q", out.String())
	}
}

func TestAliasUsage(t *testing.T) {
	for _, args := range [][]string{{}, {"add"}, {"rm"}, {"ls", "x"}, {"nope"}, {"add", "a", "b", "c"}} {
		if err := runAlias(args, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("alias %v: err = %v, want a usage error", args, err)
		}
	}
}
