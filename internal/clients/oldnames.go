package clients

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// The names this package wrote while Vesta was called llamOS (kata pm3z). Sync removes the sections, profiles and
// extension that carry them, and Check warns about the lines a user wrote that still name the old provider. This file
// goes with `vesta migrate` once every Host has moved.
const (
	oldProvider  = "llamos"
	oldExtension = "llamos.ts"
)

// isOldProvider reports whether name is the old provider, or the old name of a peer's provider.
func isOldProvider(name string) bool {
	return name == oldProvider || strings.HasPrefix(name, oldProvider+"-")
}

// isOldProfile reports whether a file name in $CODEX_HOME is a profile written under the old name.
func isOldProfile(name string) bool {
	return name == oldProvider+codexSuffix ||
		strings.HasPrefix(name, oldProvider+"-") && strings.HasSuffix(name, codexSuffix)
}

// removeOldExtension deletes omp's extension written under the old name and reports whether there was one.
func (o omp) removeOldExtension() (bool, error) {
	err := os.Remove(filepath.Join(filepath.Dir(o.extensionPath()), oldExtension))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// oldRoleRef matches a model reference in omp's config.yml that names the old provider, llamos/x or llamos-host/x, at
// the start of a YAML value: after "key:", after a sequence's "- ", or inside a flow sequence.
var oldRoleRef = regexp.MustCompile(`(?m)((?::\s*|-\s+|[\[,]\s*)["']?)` + oldProvider + `((?:-[A-Za-z0-9_.]+)?/)`)

// RenameRoles rewrites every model reference in omp's config.yml under home that names the old provider to the new
// one, after copying the file to config.yml.<stamp>.bak beside it. It returns how many references it rewrote; with
// none it leaves the file alone. The file is the user's: Sync never calls this, `vesta clients rename-roles` does.
func RenameRoles(home string) (int, error) {
	path := omp{home: home}.configPath()
	target, err := configTarget(path) // a symlinked config.yml (shared between Hosts) stays a link
	if err != nil {
		return 0, err
	}
	data, err := os.ReadFile(target)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := len(oldRoleRef.FindAllIndex(data, -1))
	if n == 0 {
		return 0, nil
	}
	fi, err := os.Stat(target)
	if err != nil {
		return 0, err
	}
	backup := fmt.Sprintf("%s.%s.bak", target, time.Now().Format("20060102-150405"))
	if err := atomicfile.Write(backup, data, fi.Mode().Perm()); err != nil {
		return 0, err
	}
	out := oldRoleRef.ReplaceAll(data, []byte("${1}"+providerKey+"${2}"))
	if bytes.Equal(out, data) {
		return 0, nil
	}
	return n, atomicfile.Write(target, out, fi.Mode().Perm())
}
