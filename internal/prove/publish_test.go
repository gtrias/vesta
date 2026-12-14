package prove

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
)

// publishLabPy stands in for lab.py's try --dry-run (the recipe, its engine pinned) and check (a finding about a
// recipe whose proof says "refuse-check", and always one about another recipe, which publish must ignore).
const publishLabPy = `import glob, json, os, sys
a = sys.argv[1:]
root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if a[0] == "check":
    print("registry/recipes/nvidia/other/x.json: the recipe has no proof")
    for f in glob.glob(os.path.join(root, "registry", "recipes", "**", "*.json"), recursive=True):
        if "refuse-check" in open(f).read():
            print(os.path.relpath(f, root) + ": latest proof lacks a gate")
    sys.exit(1)
opt = {a[i]: a[i + 1] for i in range(2, len(a) - 1) if a[i].startswith("--") and not a[i + 1].startswith("--")}
if not os.path.exists(os.path.join(root, "registry", "launches", opt["--engine"] + ".json")):
    sys.exit("no launch " + opt["--engine"])
print(json.dumps({"recipe": {"model": opt["--model"], "weights": a[1], "engine": opt["--engine"] + "@0123456789ab",
                             "set": {}, "card": opt["--card"]}, "launch": {}}))
`

const pubCard = "rtx-5090-32gb"

type fakeGitHub struct {
	calls      []string
	pushedTree string // the files of the commit pushed
	head, base string
}

func (g *fakeGitHub) Repo(context.Context, string) (string, string, error) {
	g.calls = append(g.calls, "repo")
	return "sybil-solutions/local-ai-registry", "main", nil
}

func (g *fakeGitHub) Fork(context.Context, string) (string, error) {
	g.calls = append(g.calls, "fork")
	return "genar/local-ai-registry", nil
}

func (g *fakeGitHub) Push(_ context.Context, dir, fork, branch string) error {
	g.calls = append(g.calls, "push "+fork+" "+branch)
	out, err := exec.Command("git", "-C", dir, "show", "--name-only", "--format=%s", "HEAD").CombinedOutput()
	g.pushedTree = string(out)
	return err
}

func (g *fakeGitHub) PR(_ context.Context, upstream, head, base, _, _ string) (string, error) {
	g.calls = append(g.calls, "pr "+upstream)
	g.head, g.base = head, base
	return "https://github.com/sybil-solutions/local-ai-registry/pull/600", nil
}

// pubWorld is a Registry clone with an origin, and a Cookbook holding a proven Draft and its card.
func pubWorld(t *testing.T, gates string) (Publisher, *fakeGitHub, string, cookbook.Recipe, cookbook.Launch) {
	t.Helper()
	root := newClone(t, publishLabPy)
	origin := filepath.Join(t.TempDir(), "origin.git")
	for _, args := range [][]string{{"init", "-q", "--bare", origin}, {"-C", root, "remote", "add", "origin", origin},
		{"-C", root, "push", "-q", "origin", "HEAD:refs/heads/main"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cb := t.TempDir()
	const rel = "drafts/nvidia/" + pubCard + "/m.llama.cpp.128k.json"
	file := `{"model":"m","weights":"org/m@` + strings.Repeat("a", 40) + `","engine":"llama-tpl@abc","set":{},"card":"` + pubCard +
		`","proof":[{"at":"2026-12-09","on":"owner","gates":"` + gates + `","tps":90},{"at":"2026-12-01","gates":"load"}]}` + "\n"
	for p, body := range map[string]string{rel: file, "cards/nvidia/" + pubCard + ".json": `{"id":"` + pubCard + `","vendor":"nvidia"}`} {
		if err := writeFile(filepath.Join(cb, p), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	r := cookbook.Recipe{ID: pubCard + "/m.llama.cpp.128k", Model: "m", Weights: "org/m@" + strings.Repeat("a", 40), Card: pubCard,
		Source: "cookbook", Draft: true, Path: rel, Proof: []cookbook.Proof{{Gates: gates}}}
	l := cookbook.Launch{ID: "llama-tpl", Engine: "llama.cpp", Backend: "nvidia", Image: "ghcr.io/ggml-org/llama.cpp@sha256:" +
		strings.Repeat("b", 64), Args: []string{"-c", "131072"}, Port: 8080, Ctx: 131072, Seqs: 1,
		APIKey: &cookbook.APIKey{}}
	g := &fakeGitHub{}
	return Publisher{Registry: filepath.Join(root, "registry"), Cookbook: cb, GitHub: g,
		Now: func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) }}, g, root, r, l
}

// A dry run writes what the Registry reads, the engine pinned by the lab and only the newest proof, and touches
// neither GitHub nor the clone vesta reads.
func TestPublishDryRunWritesWhatTheRegistryReads(t *testing.T) {
	p, g, root, r, l := pubWorld(t, "load chat reasoning tools context speed")
	pub, err := p.Run(context.Background(), r, l, cookbook.Card{ID: pubCard, Vendor: "nvidia"}, true)
	if err != nil {
		t.Fatal(err)
	}
	const recipe = "registry/recipes/nvidia/" + pubCard + "/m.llama.cpp.128k.json"
	want := `{"model":"m","weights":"org/m@` + strings.Repeat("a", 40) + `","engine":"m-llama-cpp-128k-` + pubCard +
		`@0123456789ab","set":{},"card":"` + pubCard + `","proof":[{"at":"2026-12-09","on":"owner",` +
		`"gates":"load chat reasoning tools context speed","tps":90}]}` + "\n"
	if pub.Recipe != recipe || pub.Files[recipe] != want {
		t.Fatalf("recipe %s =\n%s\nwant\n%s", pub.Recipe, pub.Files[recipe], want)
	}
	var launch map[string]any
	if err := json.Unmarshal([]byte(pub.Files[pub.Launch]), &launch); err != nil {
		t.Fatal(err)
	}
	if launch["id"] != "m-llama-cpp-128k-"+pubCard || launch["image"] != l.Image || launch["api_key"] != nil {
		t.Fatalf("launch = %v, want the Registry's members only", launch)
	}
	if _, ok := pub.Files["registry/cards/nvidia/"+pubCard+".json"]; !ok {
		t.Fatalf("files %v: want the card the Registry lacks", keys(pub.Files))
	}
	if len(g.calls) != 0 || pub.URL != "" {
		t.Fatalf("GitHub calls %v on a dry run", g.calls)
	}
	if st := gitOut(t, root, "status", "--porcelain"); st != "" || strings.Count(gitOut(t, root, "worktree", "list"), "\n") != 0 {
		t.Fatalf("the clone vesta reads changed: %q", st)
	}
}

// A real run commits the files on the Registry's default branch, pushes them to the fork and opens the PR from it;
// the clone vesta reads gets no branch and no file.
func TestPublishOpensThePullRequestFromTheFork(t *testing.T) {
	p, g, root, r, l := pubWorld(t, "load chat reasoning tools context speed")
	pub, err := p.Run(context.Background(), r, l, cookbook.Card{ID: pubCard, Vendor: "nvidia"}, false)
	if err != nil {
		t.Fatal(err)
	}
	const branch = "vesta-m-llama-cpp-128k-20261209"
	if pub.URL != "https://github.com/sybil-solutions/local-ai-registry/pull/600" || pub.Branch != branch ||
		g.head != "genar:"+branch || g.base != "main" {
		t.Fatalf("Published = %+v, head %s base %s", pub, g.head, g.base)
	}
	for _, f := range []string{pub.Recipe, pub.Launch, "registry/cards/nvidia/" + pubCard + ".json"} {
		if !strings.Contains(g.pushedTree, f) {
			t.Fatalf("pushed commit:\n%s\nlacks %s", g.pushedTree, f)
		}
	}
	if b := gitOut(t, root, "branch", "--list"); strings.Count(b, "\n") != 0 || gitOut(t, root, "status", "--porcelain") != "" {
		t.Fatalf("the clone vesta reads changed: branches %q", b)
	}
}

// What lab.py check says about the recipe refuses the publish; what it says about other recipes does not.
func TestPublishRefusesWhatTheLabCheckRejects(t *testing.T) {
	p, g, _, r, l := pubWorld(t, "refuse-check")
	_, err := p.Run(context.Background(), r, l, cookbook.Card{ID: pubCard, Vendor: "nvidia"}, false)
	if err == nil || !strings.Contains(err.Error(), "latest proof lacks a gate") || strings.Contains(err.Error(), "other/x.json") {
		t.Fatalf("Run error = %v, want only the finding about this recipe", err)
	}
	if strings.Join(g.calls, ",") != "repo" {
		t.Fatalf("GitHub calls %v, want nothing forked or pushed", g.calls)
	}
}

func TestPublishableRefusesWhatCannotRunElsewhere(t *testing.T) {
	ok := cookbook.Recipe{Source: "cookbook", Proof: []cookbook.Proof{{Gates: "x"}}}
	img := cookbook.Launch{Image: "ghcr.io/x@sha256:" + strings.Repeat("c", 64)}
	for name, c := range map[string]struct {
		r    cookbook.Recipe
		l    cookbook.Launch
		want string
	}{
		"registry":    {cookbook.Recipe{Source: "registry", Proof: ok.Proof}, img, "not a Cookbook recipe"},
		"no proof":    {cookbook.Recipe{Source: "cookbook"}, img, "no proof"},
		"withdrawn":   {cookbook.Recipe{Source: "cookbook", Proof: []cookbook.Proof{{Withdrawn: true}}}, img, "no proof"},
		"adapter":     {cookbook.Recipe{Source: "cookbook", Proof: ok.Proof, Adapter: &cookbook.Adapter{}}, img, "LoRA"},
		"file":        {ok, cookbook.Launch{Kind: "host", Install: "file:///home/x/basalt#sha256=1"}, "no other machine"},
		"nix":         {ok, cookbook.Launch{Kind: "host", Install: "nix:/nix/store/x"}, "no other machine"},
		"local":       {ok, cookbook.Launch{Image: "localhost:5055/llama-server:b1@sha256:1"}, "own registry"},
		"config":      {ok, cookbook.Launch{Image: img.Image, Config: &cookbook.LaunchConfig{File: "f.yaml"}}, "not inline"},
		"publishable": {ok, img, ""},
	} {
		err := publishable(c.r, c.l)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: publishable = %v, want %q", name, err, c.want)
		}
	}
	if err := publishable(ok, cookbook.Launch{Image: img.Image, Args: []string{homeDir(t) + "/models"}}); err == nil {
		t.Error("a launch naming a path in the home directory is publishable")
	}
}

func homeDir(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", "/home/prover")
	return "/home/prover"
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A Direct publish is for the owner's own Registry: the branch goes to its repository, no fork is made, and the pull
// request opens there from the owner's own branch.
func TestPublishDirectSkipsTheFork(t *testing.T) {
	p, g, _, r, l := pubWorld(t, "load chat reasoning tools context speed")
	p.Direct = true
	pub, err := p.Run(context.Background(), r, l, cookbook.Card{ID: pubCard, Vendor: "nvidia"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "repo,push sybil-solutions/local-ai-registry " + pub.Branch + ",pr sybil-solutions/local-ai-registry"
	if strings.Join(g.calls, ",") != want || g.head != "sybil-solutions:"+pub.Branch {
		t.Fatalf("GitHub calls %v, head %s; want %s from the repository itself", g.calls, g.head, want)
	}
}
