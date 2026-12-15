package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/vestahq/vesta/internal/cookbook"
)

// ErrNoPython: a Python launch is to be built and the Host has neither uv nor the interpreter its lock is for.
var ErrNoPython = errors.New("no way to build a Python environment on this Host")

// pythonTool is the program that builds the environment of p: uv when it is on PATH (it fetches an interpreter the
// Host lacks), else the python3.<minor> of p.Version, which brings its own pip.
func pythonTool(p cookbook.PythonInstall) (tool string, viaUV bool, err error) {
	if uv, err := exec.LookPath("uv"); err == nil {
		return uv, true, nil
	}
	py := "python" + p.Version
	if path, err := exec.LookPath(py); err == nil {
		return path, false, nil
	}
	return "", false, fmt.Errorf("%w: install uv (https://docs.astral.sh/uv/), or put %s on PATH", ErrNoPython, py)
}

// buildEnv builds the environment of p at dir: a virtual environment of p.Version, into which exactly the lock's
// files go, each checked against its sha256 by pip or uv (--require-hashes), none resolved or built (--no-deps,
// --no-build, --only-binary). It builds in a staging directory beside dir and renames it, so dir is there whole or not
// at all, and the one thing it leaves of its own is vesta-lock.txt, a copy of the lock.
func buildEnv(ctx context.Context, p cookbook.PythonInstall, dir string, log io.Writer) error {
	tool, viaUV, err := pythonTool(p)
	if err != nil {
		return err
	}
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".env-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	lockFile, err := os.CreateTemp(parent, ".lock-*.txt")
	if err != nil {
		return err
	}
	defer os.Remove(lockFile.Name())
	_, err = lockFile.WriteString(p.LockText())
	if cerr := lockFile.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}

	python := filepath.Join(stage, "bin", "python")
	var create, install []string
	if viaUV {
		create = []string{tool, "venv", "--python", p.Version, stage}
		install = []string{tool, "pip", "install", "--python", python, "--require-hashes", "--no-deps", "--no-build", "-r", lockFile.Name()}
	} else {
		create = []string{tool, "-m", "venv", stage}
		install = []string{python, "-m", "pip", "install", "--disable-pip-version-check", "--require-hashes", "--no-deps", "--only-binary", ":all:", "-r", lockFile.Name()}
	}
	fmt.Fprintf(log, "vesta install: building a Python %s environment (%d locked files) in %s\n", p.Version, len(p.Lock), dir)
	// uv refuses a directory that exists, pip's venv takes an empty one: start from nothing either way.
	if err := os.Remove(stage); err != nil {
		return err
	}
	if err := runCmd(ctx, parent, "create the environment", create, log); err != nil {
		return err
	}
	if err := runCmd(ctx, parent, "install the locked files", install, log); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "vesta-lock.txt"), []byte(p.LockText()), 0o644); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(stage, dir)
}
