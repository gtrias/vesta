package install

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/fit/fittest"
	"github.com/vestahq/vesta/internal/install/mark"
)

// fakeUV is a uv that records what it is asked to do in $FAKE_LOG, keeps the requirements file it is given beside the
// log, makes a virtual environment with a python that is a script, and fails the step $FAKE_FAIL names.
const fakeUV = `#!/bin/sh
echo "uv $*" >> "$FAKE_LOG"
case "$1" in
venv)
  for last; do :; done
  mkdir -p "$last/bin" && printf '#!/bin/sh\necho "$@" >> "$FAKE_LOG"\n' > "$last/bin/python" && chmod +x "$last/bin/python"
  ;;
pip)
  [ "$FAKE_FAIL" = pip ] && { echo "THESE PACKAGES DO NOT MATCH THE HASHES" >&2; exit 1; }
  while [ $# -gt 0 ]; do [ "$1" = -r ] && cp "$2" "$FAKE_LOG.lock"; shift; done
  ;;
esac
`

// fakePython3 is a python3.12 with no uv: `-m venv DIR` makes DIR with a python that logs `-m pip install ...`.
const fakePython3 = `#!/bin/sh
echo "python3.12 $*" >> "$FAKE_LOG"
[ "$1" = -m ] && [ "$2" = venv ] && {
  mkdir -p "$3/bin" && printf '#!/bin/sh\necho "$@" >> "$FAKE_LOG"\ncase "$*" in *" -r "*) while [ $# -gt 0 ]; do [ "$1" = -r ] && cp "$2" "$FAKE_LOG.lock"; shift; done;; esac\n' > "$3/bin/python" && chmod +x "$3/bin/python"
}
`

const lockLine = "annotated-doc==0.0.7 --hash=sha256:0a30ef8f5322a4173720ae6712dc9a5e58f5a19868f3f167b4b5778db066c2b5"

// pyHost is a Host that installs one Python launch, and a PATH holding the programs of tools by name and nothing else.
func pyHost(t *testing.T, tools map[string]string) (*Installer, *cookbook.Catalog, cookbook.Launch, string) {
	t.Helper()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	bin := t.TempDir()
	for name, body := range tools {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(t.TempDir(), "calls")
	t.Setenv("FAKE_LOG", log)
	// PATH is these tools and the few the fakes use, so a uv or a python3.12 of the machine running the test is never found.
	for _, name := range []string{"sh", "mkdir", "cp", "chmod", "printf"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("no %s: %v", name, err)
		}
		if err := os.Symlink(p, filepath.Join(bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	l := cookbook.Launch{ID: "mlx", Kind: "host", Command: []string{"${engine}/bin/python", "-m", "x"},
		Python: &cookbook.PythonInstall{Version: "3.12", Lock: []string{lockLine},
			Prepare: []string{"sh", "-c", `echo "$0" > env.txt`, "${engine}"}}}
	cat := &cookbook.Catalog{
		Cards:    map[string]cookbook.Card{card: {ID: card}},
		Launches: map[string]cookbook.Launch{"mlx": l},
		Recipes:  []cookbook.Recipe{{ID: card + "/m.mlx.8k", Engine: "mlx@abc", Card: card}},
	}
	h := config.Host{Name: "mac", Cards: []string{card}, Cookbook: t.TempDir(), Store: t.TempDir()}
	i := New(context.Background(), h, cookbook.NewLive(cat), nil)
	i.machine = fittest.Machine{}
	return i, cat, l, log
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, _ := os.ReadFile(path)
	return string(b)
}

// TestInstallPython builds the environment of a launch's lock with uv: the lock goes in whole with --require-hashes and
// nothing resolved or built, the environment lands under the data directory beside no staging leftovers, the
// preparation runs with ${engine} replaced, and Fit says installed until the environment or its lock goes.
func TestInstallPython(t *testing.T) {
	i, cat, l, log := pyHost(t, map[string]string{"uv": fakeUV})
	if st, err := i.Start("m.mlx.8k", false); err != nil || !st.Running() {
		t.Fatalf("start: %+v %v", st, err)
	}
	if st := wait(t, i, "m.mlx.8k"); st.Phase != PhaseDone {
		t.Fatalf("install: %+v", st)
	}
	sha, _ := l.PythonLock()
	env := mark.EngineDir("mlx", sha)
	if !strings.HasPrefix(env, config.DataDir()+"/engines/mlx/") {
		t.Fatalf("environment %s is outside the engines directory", env)
	}
	calls := readLog(t, log)
	for _, want := range []string{"uv venv --python 3.12 ", "uv pip install --python ", "/bin/python --require-hashes --no-deps --no-build -r "} {
		if !strings.Contains(calls, want) {
			t.Errorf("uv was not asked %q:\n%s", want, calls)
		}
	}
	if b := readLog(t, log+".lock"); b != l.Python.LockText() {
		t.Errorf("uv installed from %q, the lock is %q", b, l.Python.LockText())
	}
	if b, err := os.ReadFile(filepath.Join(env, "vesta-lock.txt")); err != nil || string(b) != l.Python.LockText() {
		t.Errorf("the environment keeps no copy of its lock: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(mark.RunDir("mlx"), "env.txt")); err != nil || strings.TrimSpace(string(b)) != env {
		t.Errorf("the preparation ran with %q, not %q (%v)", b, env, err)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(env), ".*")); len(left) != 0 {
		t.Errorf("staging left behind: %v", left)
	}
	if m, ok, err := mark.Read("mlx"); err != nil || !ok || m.Python != sha {
		t.Fatalf("mark: %+v %v %v", m, ok, err)
	}
	r := cat.Recipes[0]
	if v, err := fit.Of(i.host, fittest.Machine{}, cat, nil, r); err != nil || v.Installed() != nil {
		t.Fatalf("not installed after install: %v %v", err, v.Installed())
	}

	// A forced install keeps the environment it has: it was checked when it was built, and a Deployment may run in it.
	before := strings.Count(calls, "uv ")
	if _, err := i.Start("m.mlx.8k", true); err != nil {
		t.Fatal(err)
	}
	wait(t, i, "m.mlx.8k")
	if after := strings.Count(readLog(t, log), "uv "); after != before {
		t.Errorf("a forced install built the environment again (%d uv calls, was %d)", after, before)
	}

	// Another lock is another environment, which is not installed yet; and a lost directory is not installed.
	other := l
	other.Python = &cookbook.PythonInstall{Version: "3.12", Lock: []string{strings.Replace(lockLine, "0.0.7", "0.0.8", 1)}, Prepare: l.Python.Prepare}
	cat.Launches["mlx"] = other
	if v, _ := fit.Of(i.host, fittest.Machine{}, cat, nil, r); v.Installed() == nil {
		t.Error("a mark of another lock counts")
	}
	cat.Launches["mlx"] = l
	if err := os.RemoveAll(env); err != nil {
		t.Fatal(err)
	}
	if v, _ := fit.Of(i.host, fittest.Machine{}, cat, nil, r); v.Installed() == nil {
		t.Error("installed without its environment")
	}
}

// A file that does not match its hash fails the install and leaves no environment and no mark.
func TestInstallPythonThatFailsLeavesNothing(t *testing.T) {
	i, cat, l, _ := pyHost(t, map[string]string{"uv": fakeUV})
	t.Setenv("FAKE_FAIL", "pip")
	if _, err := i.Start("m.mlx.8k", false); err != nil {
		t.Fatal(err)
	}
	st := wait(t, i, "m.mlx.8k")
	if st.Phase != PhaseFailed || !strings.Contains(st.Error, "install the locked files") {
		t.Fatalf("install: %+v", st)
	}
	sha, _ := l.PythonLock()
	env := mark.EngineDir("mlx", sha)
	if _, err := os.Stat(env); err == nil {
		t.Error("an environment of a failed install is there")
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(env), ".*")); len(left) != 0 {
		t.Errorf("staging left behind: %v", left)
	}
	if v, _ := fit.Of(i.host, fittest.Machine{}, cat, nil, cat.Recipes[0]); v.Installed() == nil {
		t.Error("installed after a failure")
	}
	if b, _ := os.ReadFile(filepath.Join(mark.RunDir("mlx"), logFile)); !strings.Contains(string(b), "DO NOT MATCH THE HASHES") {
		t.Errorf("the log lacks uv's complaint: %s", b)
	}
}

// Without uv the python3.<minor> of the lock builds the environment with its own pip, and a Host with neither is told.
func TestInstallPythonWithoutUV(t *testing.T) {
	i, _, l, log := pyHost(t, map[string]string{"python3.12": fakePython3})
	if _, err := i.Start("m.mlx.8k", false); err != nil {
		t.Fatal(err)
	}
	if st := wait(t, i, "m.mlx.8k"); st.Phase != PhaseDone {
		t.Fatalf("install: %+v", st)
	}
	calls := readLog(t, log)
	for _, want := range []string{"python3.12 -m venv ", "-m pip install --disable-pip-version-check --require-hashes --no-deps --only-binary :all: -r "} {
		if !strings.Contains(calls, want) {
			t.Errorf("%q is not in the calls:\n%s", want, calls)
		}
	}
	if b := readLog(t, log+".lock"); b != l.Python.LockText() {
		t.Errorf("pip installed from %q", b)
	}

	i, _, _, _ = pyHost(t, nil)
	t.Setenv("PATH", t.TempDir())
	if _, err := i.Start("m.mlx.8k", false); !errors.Is(err, ErrNoPython) || !strings.Contains(err.Error(), "python3.12") {
		t.Fatalf("a Host with no uv and no python3.12: %v", err)
	}
}
