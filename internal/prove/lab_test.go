package prove

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

// fakeLabPy stands in for the Registry's lab/lab.py: it checks the frozen launch and the card are where lab.py reads
// them, refuses weights named "refuse", and writes a run record under lab/runs/ that says whether the key came in
// LAB_API_KEY.
const fakeLabPy = `import glob, json, os, sys
a = sys.argv[1:]
assert a[0] == "try", a
weights = a[1]
opt = {a[i]: a[i + 1] for i in range(2, len(a) - 1) if a[i].startswith("--") and not a[i + 1].startswith("--")}
root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if not os.path.exists(os.path.join(root, "registry", "launches", opt["--engine"] + ".json")):
    sys.exit("no launch " + opt["--engine"])
if not glob.glob(os.path.join(root, "registry", "cards", "*", opt["--card"] + ".json")):
    sys.exit("unknown card " + opt["--card"])
if "refuse" in weights:
    sys.exit("262144 KV tokens on 32 GB: below the KV floor")
if "--dry-run" in a:
    print("{}")
    sys.exit(0)
ok = os.environ.get("LAB_API_KEY") == "engine-key"
run = {"passed": ok, "proof": {"at": "2026-12-09", "on": "owner", "gpu": opt.get("--gpu"), "gates": "load chat" if ok else "load",
       "tps": 42.0, "prefill": None, "served": "m"}, "evidence": {"ok": {"load": True, "chat": ok}}}
os.makedirs(os.path.join(root, "lab", "runs"), exist_ok=True)
with open(os.path.join(root, "lab", "runs", opt["--card"] + ".m.20261209T090000.json"), "w") as f:
    f.write(json.dumps(run, indent=1) + "\n")
print("[lab] gates done", file=sys.stderr)
sys.exit(0 if ok else 1)
`

// newClone writes a Registry clone with labPy as its lab and no card files, commits it, and returns its root.
func newClone(t *testing.T, labPy string) string {
	t.Helper()
	for _, bin := range []string{"git", "python3"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skip(bin + " is not installed")
		}
	}
	root := filepath.Join(t.TempDir(), "local-ai-registry")
	for rel, body := range map[string]string{"lab/lab.py": labPy, "registry/models.json": "{}\n"} {
		if err := writeFile(filepath.Join(root, rel), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.name", "t"}, {"config", "user.email", "t@localhost"},
		{"config", "commit.gpgsign", "false"}, {"add", "-A"}, {"commit", "-q", "-m", "registry"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return root
}

func fakeRecipe(weights string) (cookbook.Recipe, cookbook.Launch) {
	return cookbook.Recipe{ID: cookbooktest.BaseID, Model: "m", Weights: weights, Card: cookbooktest.Card},
		cookbook.Launch{ID: cookbooktest.Profile, Kind: "host", Command: []string{"/bin/fake", "serve"}, Port: 18101, Ctx: 262144, Seqs: 1}
}

func gitOut(t *testing.T, root string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// The lab runs in a scratch worktree: it gets the frozen launch, the Cookbook's card and the engine's key, and nothing
// it writes reaches the clone vesta reads; Close removes the worktree.
func TestRegistryLabRunsInAScratchWorktree(t *testing.T) {
	root := newClone(t, fakeLabPy)
	f := cookbooktest.New(t)
	g := Registry{Dir: filepath.Join(root, "registry"), Cookbook: f.Dir}
	r, l := fakeRecipe(cookbooktest.Weights)
	s, err := g.Open(context.Background(), r, l)
	if err != nil {
		t.Fatal(err)
	}
	o, err := s.Run(context.Background(), "http://127.0.0.1:18101", "engine-key")
	if err != nil {
		t.Fatal(err)
	}
	if !o.Passed || o.Gates != "load chat" || o.TPS != 42 || o.RecordName != cookbooktest.Card+".m.20261209T090000.json" ||
		!strings.Contains(string(o.Proof), `"gpu":"`+cookbooktest.Card+`"`) || !strings.Contains(string(o.Proof), `"log":"sha256:`) {
		t.Fatalf("Outcome = %+v, proof %s", o, o.Proof)
	}
	if st := gitOut(t, root, "status", "--porcelain"); st != "" {
		t.Fatalf("the clone vesta reads changed:\n%s", st)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if list := gitOut(t, root, "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Fatalf("worktrees left after Close:\n%s", list)
	}
}

// A run without the engine's key fails its gates: an Outcome, not an error.
func TestRegistryLabFailedGatesAreAnOutcome(t *testing.T) {
	root := newClone(t, fakeLabPy)
	g := Registry{Dir: filepath.Join(root, "registry"), Cookbook: cookbooktest.New(t).Dir}
	r, l := fakeRecipe(cookbooktest.Weights)
	s, err := g.Open(context.Background(), r, l)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	o, err := s.Run(context.Background(), "http://127.0.0.1:18101", "")
	if err != nil {
		t.Fatal(err)
	}
	if o.Passed || o.Failed != "chat" {
		t.Fatalf("Outcome = %+v, want chat failed", o)
	}
}

// The lab's --dry-run refusal is Open's error, with the lab's reason, and leaves no worktree behind.
func TestRegistryLabRefusalLeavesNothing(t *testing.T) {
	root := newClone(t, fakeLabPy)
	g := Registry{Dir: filepath.Join(root, "registry"), Cookbook: cookbooktest.New(t).Dir}
	r, l := fakeRecipe("org/refuse@" + strings.Repeat("a", 40))
	if _, err := g.Open(context.Background(), r, l); err == nil || !strings.Contains(err.Error(), "below the KV floor") {
		t.Fatalf("Open error = %v, want the lab's refusal", err)
	}
	if list := gitOut(t, root, "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Fatalf("worktrees left after a refusal:\n%s", list)
	}
}

func TestRegistryLabNeedsTheWholeClone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "registry")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r, l := fakeRecipe(cookbooktest.Weights)
	if _, err := (Registry{Dir: dir}).Open(context.Background(), r, l); err == nil || !strings.Contains(err.Error(), "no lab/lab.py") ||
		!strings.Contains(err.Error(), "python3") {
		t.Fatalf("Open error = %v, want the missing lab named with python3 as the other need", err)
	}
}

// Without the interpreter prove says so, naming python3 and the lab/ it also needs, instead of exec's bare "not found".
func TestRegistryLabNeedsPython(t *testing.T) {
	root := newClone(t, fakeLabPy)
	g := Registry{Dir: filepath.Join(root, "registry"), Cookbook: cookbooktest.New(t).Dir, Python: "vesta-no-such-python3"}
	r, l := fakeRecipe(cookbooktest.Weights)
	_, err := g.Open(context.Background(), r, l)
	if err == nil {
		t.Fatal("Open succeeded without an interpreter")
	}
	for _, want := range []string{"vesta-no-such-python3 is not on the PATH", "python3", "lab/", "install Python 3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Open error = %q, want %q in it", err, want)
		}
	}
	if list := gitOut(t, root, "worktree", "list"); strings.Count(list, "\n") != 0 {
		t.Fatalf("worktrees left after the refusal:\n%s", list)
	}
}
