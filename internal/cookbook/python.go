package cookbook

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

// PythonInstall is a launch whose engine is a Python environment, the install kind of an engine that is a Python
// program (mlx-lm), for a Host that has no Nix. Lock is the whole environment: one requirement per line, every one
// pinned with == and carrying the sha256 of each file it may be installed from, so nothing resolves at install time and
// a changed file is refused by pip and uv. vesta install builds a virtual environment of Version from it under the
// engines directory (an interpreter the Host lacks is fetched by uv), runs Prepare, when set, in the launch's run
// directory ("${engine}" in it, in Command and in Env is the environment's directory) and writes the mark last. The
// lock is part of the launch's pin, so a changed lock changes the pin and the proofs of the old environment stop counting.
//
// A launch that runs in it names ${engine}/bin/python in Command: the environment is built in a staging directory that
// is renamed into place, which leaves the interpreter and `python -m` working but not the scripts pip writes into bin/.
type PythonInstall struct {
	Version string   `json:"version"` // the interpreter, "3.12"
	Lock    []string `json:"lock"`    // `name==version [; marker] --hash=sha256:<hex> ...`, one requirement per line
	Prepare []string `json:"prepare"`
}

// lockLineRE is one line of a lock: a pinned requirement, an optional environment marker, and its hashes. It takes no
// extra, URL, index or other option, so what a lock names is only what its hashes cover.
var lockLineRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*==[A-Za-z0-9][A-Za-z0-9._+!-]*(?: ; [^#]+?)?(?: --hash=sha256:[0-9a-f]{64})+$`)

var pythonVersionRE = regexp.MustCompile(`^3\.[0-9]{1,2}$`)

// LockText is the lock as pip and uv read it: a requirements file.
func (p PythonInstall) LockText() string { return strings.Join(p.Lock, "\n") + "\n" }

// PythonLock is the lowercase hex sha256 of the lock, and whether l is a Python launch whose lock is well formed
// (see checkPython). It names the environment's directory: one per lock, so an environment of another lock never
// overwrites the one a running Deployment uses.
func (l Launch) PythonLock() (sha string, ok bool) {
	if l.Python == nil || len(checkPython(l)) > 0 {
		return "", false
	}
	sum := sha256.Sum256([]byte(l.Python.LockText()))
	return hex.EncodeToString(sum[:]), true
}

// checkPython reports a Python launch that vesta install could not build as pinned: no interpreter version, an empty
// lock, a lock line that is not a hashed pin, or an install that also names an archive or a Nix package.
func checkPython(l Launch) []string {
	var msgs []string
	if !pythonVersionRE.MatchString(l.Python.Version) {
		msgs = append(msgs, fmt.Sprintf("launch %s: python.version %q is not 3.<minor>", l.ID, l.Python.Version))
	}
	if len(l.Python.Lock) == 0 {
		msgs = append(msgs, fmt.Sprintf("launch %s: python.lock is empty", l.ID))
	}
	for i, line := range l.Python.Lock {
		if !lockLineRE.MatchString(line) {
			msgs = append(msgs, fmt.Sprintf("launch %s: python.lock line %d is not `name==version [; marker] --hash=sha256:<64 hex>...`: %q",
				l.ID, i+1, line))
			break
		}
	}
	if l.Nix != nil || l.Archive != nil {
		msgs = append(msgs, fmt.Sprintf("launch %s: python is an install kind of its own; it cannot also be nix or archive", l.ID))
	}
	return msgs
}

// ReadyProbe is how Vesta tells that an engine serves its model, for an engine whose GET /v1/models (what the probe
// reads by default) answers before the model is loaded or names another model than the one requests must carry.
// mlx_lm.server does both: it listens while its model still loads, answers /v1/models from the Hugging Face cache
// and takes any other model name than "default_model" for a model to fetch. The probe waits for Health to answer
// 200, then, when Warm, for one one-token completion to be answered, which a loading engine queues until its model is
// there, and the Deployment serves Model.
type ReadyProbe struct {
	Health string `json:"health"` // GET path that answers 200 while the engine is sound, an absolute path
	Model  string `json:"model"`  // the model name requests to the engine carry
	Warm   bool   `json:"warm"`   // also wait for POST /v1/completions of one token
}

// checkReady reports a probe that names no health path or no model.
func checkReady(l Launch) []string {
	var msgs []string
	if !strings.HasPrefix(l.Ready.Health, "/") {
		msgs = append(msgs, fmt.Sprintf("launch %s: ready.health %q is not an absolute path", l.ID, l.Ready.Health))
	}
	if l.Ready.Model == "" {
		msgs = append(msgs, fmt.Sprintf("launch %s: ready.model is empty", l.ID))
	}
	return msgs
}

// checkPythonReady reports what is wrong with l's Python install and its ready probe, when it has them.
func checkPythonReady(l Launch) []string {
	var msgs []string
	if l.Python != nil {
		msgs = append(msgs, checkPython(l)...)
	}
	if l.Ready != nil {
		msgs = append(msgs, checkReady(l)...)
	}
	return msgs
}
