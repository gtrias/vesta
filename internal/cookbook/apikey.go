package cookbook

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
)

// KeyFilePlaceholder is the one placeholder an APIKey's Args may hold: the path of the file that holds the key.
const KeyFilePlaceholder = "${key_file}"

// APIKey is Vesta's own extension of a profile or launch: how its engine is told to require a key. Vesta makes a
// random key at every start and gives it to the engine the way the profile says, so Vesta itself knows no engine's
// flags. A profile without it starts its engine open, as before.
//
//   - Args are appended to the engine's arguments (a container's args, a host launch's command). "${key_file}" in
//     them is the path of a 0600 file holding the key and a newline: on a host launch a file in the run directory, on
//     a container launch FileAt, where the file is mounted read-only.
//   - Env names the environment variables that get the key. A host launch's engine inherits them; a container's
//     docker run reads them from a 0600 env file (docker run --env-file), so the key is on no command line.
//   - FileAt is where a container launch mounts the key file; required when Args use ${key_file} there, and not
//     allowed on a host launch.
//
// The key is not part of a launch's pin: it is a runtime value, like the host port.
type APIKey struct {
	Args   []string `json:"args"`
	Env    []string `json:"env"`
	FileAt string   `json:"file_at"`
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// UsesFile reports whether the key file is needed: some argument names ${key_file}.
func (a *APIKey) UsesFile() bool {
	if a == nil {
		return false
	}
	for _, arg := range a.Args {
		if strings.Contains(arg, KeyFilePlaceholder) {
			return true
		}
	}
	return false
}

// Check reports what makes a unusable on a launch of this kind ("host" or "" for a container).
func (a *APIKey) Check(kind string) error {
	if a == nil {
		return nil
	}
	if len(a.Args) == 0 && len(a.Env) == 0 {
		return errors.New("api_key names neither args nor env, so the engine would not be told to require a key")
	}
	for _, arg := range a.Args {
		if rest := strings.ReplaceAll(arg, KeyFilePlaceholder, ""); strings.Contains(rest, "${") {
			return fmt.Errorf("api_key args: %q: only %s may be a placeholder (the key itself never goes in an argument)", arg, KeyFilePlaceholder)
		}
	}
	for _, name := range a.Env {
		if !envName.MatchString(name) {
			return fmt.Errorf("api_key env: %q is not a variable name", name)
		}
	}
	switch {
	case kind == "host" && a.FileAt != "":
		return errors.New("api_key file_at: a host launch reads the key file from its run directory")
	case kind != "host" && a.UsesFile() && !path.IsAbs(a.FileAt):
		return fmt.Errorf("api_key file_at %q: want an absolute path inside the container, for ${key_file}", a.FileAt)
	}
	return nil
}
