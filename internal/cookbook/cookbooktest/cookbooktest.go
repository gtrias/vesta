// Package cookbooktest writes a small Cookbook for tests: a git checkout with a bare origin, one card, one host
// template profile and one Draft on it that an alias points at.
package cookbooktest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

const (
	Card    = "rtx-5090-32gb"
	Profile = "fake-tpl"
	Weights = "org/m@" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	BaseID  = Card + "/m.fake.256k"
	Alias   = "m"
)

const cardJSON = `{"id": "` + Card + `", "name": "RTX 5090", "vendor": "nvidia", "backend": "nvidia", "vram_gb": 32}`

// profileJSON is a native engine profile: ${pool} total context over ${seqs} slots, a KV type, and extra arguments.
const profileJSON = `{
  "id": "` + Profile + `",
  "kind": "host",
  "engine": "fake",
  "backend": "nvidia",
  "command": ["/bin/fake", "serve", "--max-context", "${pool}", "--parallel", "${seqs}", "--kv", "${kv}", "${extra}"],
  "env": {"FAKE_KV": "${kv}"},
  "port": 18101,
  "weights": [{"repo": "org/m", "revision": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "at": "models", "layout": "dir", "files": []}],
  "defaults": {"ctx": 262144, "seqs": 1, "pool": 262144, "kv": "fp8", "vision": false, "extra": "--fit"}
}
`

// Fixture is a written Cookbook.
type Fixture struct {
	Dir    string // the checkout
	Remote string // its bare origin
}

// New writes the Cookbook, commits it with a local identity (no signing) and pushes it to a fresh bare origin with
// upstream tracking, so a plain `git push` from Dir works. It skips the test when git is not installed.
func New(t testing.TB) Fixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	f := Fixture{Dir: filepath.Join(root, "cookbook"), Remote: filepath.Join(root, "origin.git")}
	write(t, f.Dir, "cards/nvidia/"+Card+".json", cardJSON)
	write(t, f.Dir, "engines/"+Profile+".json", profileJSON)
	cat, err := cookbook.Load(f.Dir, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	pin, err := cat.PinOf(Profile)
	if err != nil {
		t.Fatal(err)
	}
	write(t, f.Dir, "drafts/nvidia/"+Card+"/m.fake.256k.json", `{"model": "m", "weights": "`+Weights+
		`", "engine": "`+Profile+"@"+pin[:12]+`", "set": {}, "card": "`+Card+`", "proof": []}`+"\n")
	write(t, f.Dir, "vesta/aliases.json", `{"`+Alias+`": "`+BaseID+`"}`+"\n")
	write(t, f.Dir, "vesta/dialects.json", `{"`+Profile+`": "basalt"}`+"\n")
	f.Git(t, "init", "-q")
	f.Git(t, "config", "user.name", "cookbooktest")
	f.Git(t, "config", "user.email", "cookbooktest@localhost")
	f.Git(t, "config", "commit.gpgsign", "false")
	f.Git(t, "add", "-A")
	f.Git(t, "commit", "-q", "-m", "fixture")
	if out, err := exec.Command("git", "init", "-q", "--bare", f.Remote).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare: %v\n%s", err, out)
	}
	f.Git(t, "remote", "add", "origin", f.Remote)
	f.Git(t, "push", "-q", "-u", "origin", "HEAD")
	return f
}

// Catalog loads the fixture as the Cookbook, with no Registry.
func (f Fixture) Catalog(t testing.TB) *cookbook.Catalog {
	t.Helper()
	c, err := cookbook.Load(f.Dir, "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Git runs git in the checkout and returns its trimmed output.
func (f Fixture) Git(t testing.TB, args ...string) string {
	t.Helper()
	return run(t, append([]string{"-C", f.Dir}, args...)...)
}

// RemoteGit runs git in the bare origin and returns its trimmed output.
func (f Fixture) RemoteGit(t testing.TB, args ...string) string {
	t.Helper()
	return run(t, append([]string{"--git-dir", f.Remote}, args...)...)
}

func run(t testing.TB, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t testing.TB, dir, rel, body string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Pools builds Pools of Alias members, each list in order.
func Pools(aliases map[string][]string) map[string]cookbook.Pool {
	out := make(map[string]cookbook.Pool, len(aliases))
	for name, as := range aliases {
		p := cookbook.Pool{Members: []cookbook.PoolMember{}}
		for _, a := range as {
			p.Members = append(p.Members, cookbook.PoolMember{Alias: a})
		}
		out[name] = p
	}
	return out
}
