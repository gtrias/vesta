package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
)

// initHome points HOME and XDG_CONFIG_HOME at a temp dir, gives git an identity, and returns the dir.
func initHome(t *testing.T, hostJSON string) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_AUTHOR_NAME", "t")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "t")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")
	if hostJSON != "" {
		writeFile(t, config.DefaultPath(), hostJSON)
	}
	return root
}

// On a fresh machine git has no identity: the Cookbook gets one of its own, so its first commit lands, and so does a
// later one (vesta try's alias), which vesta serve needs to see the change.
func TestCookbookInitCommitsWhenGitHasNoIdentity(t *testing.T) {
	root := initHome(t, "")
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		os.Unsetenv(k) // initHome's t.Setenv restores them
	}
	// Git must not guess an address from the host name, as it cannot on a machine whose name has no domain.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.useConfigOnly")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	dir := filepath.Join(root, "vesta-cookbook")
	res, err := createCookbook(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Committed || !strings.Contains(res.Note, "git has no identity on this machine") {
		t.Fatalf("result = %+v; want a commit and a note naming the identity", res)
	}
	var alias aliasResult
	if err := writeCookbookFiles(dir, "Add alias m", []fileWrite{{rel: "vesta/aliases.json", data: []byte(`{"m": "c/m.x"}` + "\n")}}, &alias); err != nil || !alias.Committed {
		t.Fatalf("a later commit = %+v, %v; want it committed", alias, err)
	}
	// With an identity, nothing is set in the Cookbook.
	t.Setenv("GIT_CONFIG_COUNT", "0")
	initHome(t, "")
	other := filepath.Join(t.TempDir(), "cb")
	if res, err := createCookbook(other); err != nil || !res.Committed || res.Note != "" {
		t.Fatalf("with an identity: %+v, %v; want a commit and no note", res, err)
	}
	if b, _ := exec.Command("git", "-C", other, "config", "--local", "user.email").Output(); len(b) != 0 {
		t.Errorf("user.email set to %q in a Cookbook whose git had an identity", b)
	}
}

func TestCookbookInitCreatesACookbookThatChecksAndWiresHostJSON(t *testing.T) {
	root := initHome(t, "{\n  \"name\": \"n\",\n  \"cards\": [\"rtx\"],\n  \"listen\": [\"127.0.0.1:7700\"]\n}\n")
	dir := filepath.Join(root, "src", "my-cookbook")
	var out bytes.Buffer
	if err := runCookbook([]string{"init", dir}, &out); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"README.md", "cards", "engines", "launches", "recipes", "vesta/aliases.json", ".git"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if b, err := exec.Command("git", "-C", dir, "log", "--format=%s").Output(); err != nil || strings.TrimSpace(string(b)) != "Create the Cookbook" {
		t.Errorf("git log = %q, %v", b, err)
	}
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		t.Fatalf("host.json after init: %v", err)
	}
	if h.Cookbook != dir || h.Name != "n" {
		t.Errorf("host.json: cookbook %q name %q, want %q and n", h.Cookbook, h.Name, dir)
	}
	out.Reset()
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("cookbook check: %v\n%s", err, out.String())
	}
	if want := "ok    cookbook: 0 recipes\n"; !strings.HasPrefix(out.String(), want) {
		t.Errorf("check output %q, want prefix %q", out.String(), want)
	}
}

func TestCookbookInitRefusesANonEmptyDir(t *testing.T) {
	root := initHome(t, "")
	dir := filepath.Join(root, "cb")
	writeFile(t, filepath.Join(dir, "mine.txt"), "keep")
	err := cookbookInit(&bytes.Buffer{}, dir)
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("err = %v, want a refusal", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("dir holds %d entries after the refusal, want the 1 it had", len(entries))
	}
}

func TestCookbookInitPrintsTheLineWhenHostJSONCannotTakeIt(t *testing.T) {
	for name, host := range map[string]string{
		"no host.json":  "",
		"names another": `{"name":"n","cards":["rtx"],"cookbook":"/elsewhere","listen":["127.0.0.1:7700"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := initHome(t, host)
			dir := filepath.Join(root, "cb")
			var out bytes.Buffer
			if err := cookbookInit(&out, dir); err != nil {
				t.Fatal(err)
			}
			if want := `"cookbook": "` + dir + `"`; !strings.Contains(out.String(), want) {
				t.Errorf("output lacks %s:\n%s", want, out.String())
			}
			if host != "" {
				if b, _ := os.ReadFile(config.DefaultPath()); string(b) != host {
					t.Errorf("host.json changed to %s", b)
				}
			} else if _, err := os.Stat(config.DefaultPath()); err == nil {
				t.Error("host.json was created")
			}
		})
	}
}

func TestWireCookbookIntoAnEmptyObject(t *testing.T) {
	p := filepath.Join(t.TempDir(), "host.json")
	writeFile(t, p, "{}\n")
	set, _, err := wireCookbook(p, `"cookbook": "/cb"`)
	if err != nil || !set {
		t.Fatalf("set = %v, err = %v", set, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "{\n  \"cookbook\": \"/cb\"\n}\n" {
		t.Errorf("got %q", b)
	}
}

func TestCookbookInitOnAMacSeedsTheAppleCardsAndMetalProfile(t *testing.T) {
	seedApple = true
	t.Cleanup(func() { seedApple = runtime.GOOS == "darwin" })
	root := initHome(t, "{\n  \"name\": \"n\",\n  \"cards\": [\"apple-m1-16gb\"],\n  \"listen\": [\"127.0.0.1:7700\"]\n}\n")
	dir := filepath.Join(root, "cb")
	var out bytes.Buffer
	if err := runCookbook([]string{"init", dir}, &out); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"cards/apple/apple-m1-16gb.json", "engines/llama-cpp-metal.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	out.Reset()
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("cookbook check: %v\n%s", err, out.String())
	}
}
