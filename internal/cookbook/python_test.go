package cookbook

import (
	"path/filepath"
	"strings"
	"testing"
)

const h64 = "0a30ef8f5322a4173720ae6712dc9a5e58f5a19868f3f167b4b5778db066c2b5"

// The mlx-lm engine profile in testdata/apple is a Python launch: a hash-locked environment, a ready probe that does not
// trust GET /v1/models, and the one dialect that reaches mlx_lm.server's chat_template_kwargs.
func TestMLXProfileIsAHashLockedPythonLaunch(t *testing.T) {
	c, err := Load(filepath.Join("testdata", "apple"), "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Check(); len(errs) != 0 {
		t.Fatalf("Check: %v", errs)
	}
	var r Recipe
	for _, x := range c.Recipes {
		if x.LaunchID() == "mlx-lm-metal" {
			r = x
		}
	}
	if r.ID == "" {
		t.Fatal("no recipe on mlx-lm-metal")
	}
	l, err := c.Launch(r)
	if err != nil {
		t.Fatal(err)
	}
	sha, ok := l.PythonLock()
	if !ok || l.Kind != "host" || l.Backend != "metal" || l.Archive != nil || l.Nix != nil {
		t.Fatalf("not a Python host launch: %+v", l)
	}
	if len(sha) != 64 || l.Python.Version != "3.12" || len(l.Python.Lock) < 20 {
		t.Fatalf("python: %q %+v", sha, l.Python)
	}
	if _, manual := l.ManualInstall(); manual {
		t.Error("a Python launch is installed by Vesta, not by a hint")
	}
	if l.Command[0] != "${engine}/bin/python" || l.Env["HF_HUB_CACHE"] != "${engine}/hf-hub" || l.Env["HF_HUB_OFFLINE"] != "1" {
		t.Errorf("command %v env %v: the environment is ${engine}, and the engine never reaches for the hub", l.Command, l.Env)
	}
	// mlx_lm.server listens before its model is loaded and answers /v1/models from the Hugging Face cache, so only the
	// probe the profile names says when it serves.
	if l.Ready == nil || l.Ready.Health != "/health" || l.Ready.Model != "default_model" || !l.Ready.Warm {
		t.Errorf("ready probe: %+v", l.Ready)
	}
	// mlx_lm.server reads enable_thinking from the body's chat_template_kwargs and ignores reasoning_effort, which is
	// what the on/off dialect writes.
	if d, explicit := c.DialectOf("mlx-lm-metal"); d != "tabbyapi" || !explicit {
		t.Errorf("dialect %q explicit %v", d, explicit)
	}
	for _, w := range c.Warnings() {
		if strings.Contains(w, "mlx-lm-metal") {
			t.Errorf("warning: %s", w)
		}
	}
}

func TestCheckRejectsALockPipCouldResolve(t *testing.T) {
	const marker = " ; sys_platform == 'darwin'"
	good := "annotated-doc==0.0.7" + marker + " --hash=sha256:" + h64 + " --hash=sha256:" + h64
	for name, line := range map[string]string{
		"no hash":          "annotated-doc==0.0.7",
		"a range":          "annotated-doc>=0.0.7 --hash=sha256:" + h64,
		"a short hash":     "annotated-doc==0.0.7 --hash=sha256:abc",
		"another digest":   "annotated-doc==0.0.7 --hash=md5:" + h64,
		"an extra":         "uvicorn[standard]==0.1 --hash=sha256:" + h64,
		"an index":         "--index-url https://example.com/simple",
		"an editable":      "-e .",
		"a url":            "annotated-doc @ https://example.com/a.whl --hash=sha256:" + h64,
		"a comment":        "# annotated-doc==0.0.7",
		"a blank":          "",
		"a trailing space": good + " ",
	} {
		l := Launch{ID: "x", Python: &PythonInstall{Version: "3.12", Lock: []string{good, line}}}
		if msgs := checkPython(l); len(msgs) != 1 || !strings.Contains(msgs[0], "line 2") {
			t.Errorf("%s: %v", name, msgs)
		}
		if _, ok := l.PythonLock(); ok {
			t.Errorf("%s: the lock has a sha256", name)
		}
	}
	l := Launch{ID: "x", Python: &PythonInstall{Version: "3.12", Lock: []string{good}}}
	if msgs := checkPython(l); len(msgs) != 0 {
		t.Errorf("a good lock: %v", msgs)
	}
	for name, p := range map[string]*PythonInstall{
		"no version":    {Lock: []string{good}},
		"python 2":      {Version: "2.7", Lock: []string{good}},
		"a patch level": {Version: "3.12.1", Lock: []string{good}},
		"an empty lock": {Version: "3.12"},
	} {
		if msgs := checkPython(Launch{ID: "x", Python: p}); len(msgs) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if msgs := checkPython(Launch{ID: "x", Python: l.Python, Archive: &ArchiveInstall{}}); len(msgs) == 0 {
		t.Error("an archive that is also a Python environment is accepted")
	}
}

func TestAChangedLockIsAnotherPinAndAnotherEnvironment(t *testing.T) {
	raw := func(hash string) map[string]any {
		return map[string]any{"kind": "host", "python": map[string]any{"version": "3.12",
			"lock": []any{"annotated-doc==0.0.7 --hash=sha256:" + hash}}}
	}
	a, err := pinRaw("x", raw(h64))
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := pinRaw("x", raw(strings.Repeat("b", 64))); a == b {
		t.Fatal("another lock, the same pin")
	}
	without := raw(h64)
	delete(without, "python")
	if c, _ := pinRaw("x", without); c == a {
		t.Fatal("the python object is not in the pin")
	}

	lock := func(hash string) Launch {
		return Launch{ID: "x", Python: &PythonInstall{Version: "3.12", Lock: []string{"annotated-doc==0.0.7 --hash=sha256:" + hash}}}
	}
	s1, ok1 := lock(h64).PythonLock()
	s2, ok2 := lock(strings.Repeat("b", 64)).PythonLock()
	if !ok1 || !ok2 || s1 == s2 {
		t.Fatalf("environments of two locks: %q %q", s1, s2)
	}
}

func TestCheckRejectsAReadyProbeThatNamesNothing(t *testing.T) {
	for _, r := range []*ReadyProbe{{Model: "m"}, {Health: "health", Model: "m"}, {Health: "/health"}} {
		if len(checkReady(Launch{ID: "x", Ready: r})) == 0 {
			t.Errorf("%+v accepted", r)
		}
	}
	if msgs := checkReady(Launch{ID: "x", Ready: &ReadyProbe{Health: "/health", Model: "default_model"}}); len(msgs) != 0 {
		t.Errorf("%v", msgs)
	}
}
