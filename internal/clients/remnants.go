package clients

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/vestahq/vesta/internal/fleet"
)

// The files below are what each Harness's Sync writes. Removing a Client deletes its key and leaves them as they
// are, so they are where a removed Client's key can still be named.

// fileLister is implemented by every Harness Vesta writes: the files that can name a Client's key.
type fileLister interface{ files() []string }

func (o omp) files() []string        { return []string{o.modelsPath(), o.extensionPath()} }
func (c claudeCode) files() []string { return []string{c.path()} }
func (p pi) files() []string         { return []string{p.path()} }
func (h hermes) files() []string     { return []string{h.path()} }

// files lists opencode.json and opencode.jsonc, whichever exist: Sync edits one, and the other can still hold an
// older reference.
func (o openCode) files() []string {
	return []string{filepath.Join(o.dir, "opencode.json"), filepath.Join(o.dir, "opencode.jsonc")}
}

// files lists the Vesta profiles in $CODEX_HOME, those written under the old name included.
func (c codex) files() []string {
	ents, err := os.ReadDir(c.dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() && (isVestaProfile(e.Name()) || isOldProfile(e.Name())) {
			out = append(out, filepath.Join(c.dir, e.Name()))
		}
	}
	return out
}

// filesNaming returns the files of hr that exist and contain any of needles.
func filesNaming(hr Harness, needles ...string) []string {
	fl, ok := hr.(fileLister)
	if !ok {
		return nil
	}
	var out []string
	for _, f := range fl.files() {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, n := range needles {
			if n != "" && bytes.Contains(data, []byte(n)) {
				out = append(out, f)
				break
			}
		}
	}
	return out
}

// Naming returns the Harness files that name Client name's key: the path of its key file, or for Claude Code its
// token. Call it before the Client is removed, since removing deletes the key file. A Client with no Harness file to
// write, or one that is unknown, names nothing.
func (s *Syncer) Naming(name string) []string {
	for _, c := range s.Keys.List() {
		if c.Name != name {
			continue
		}
		hr, ok := harnessFor(c, s.Homes, s.ConfigDir)
		if !ok {
			return nil
		}
		keyPath := s.Keys.KeyPath(name)
		token, _ := fleet.ReadKey(keyPath)
		return filesNaming(hr, keyPath, token)
	}
	return nil
}

// orphanFindings warns about each Harness that has no Client while its files still name a Client key (Vesta's key
// directory) or, for Claude Code, still hold the settings file Vesta wrote: the Client was removed and nothing
// rewrote the files.
func orphanFindings(keys *Keys, homes Homes, configDir string) []Finding {
	has := map[string]bool{}
	for _, c := range keys.List() {
		has[c.Harness] = true
	}
	keyDir := filepath.Dir(keys.KeyPath("x")) + string(filepath.Separator)
	var out []Finding
	for _, name := range Harnesses() {
		if has[name] {
			continue
		}
		hr, _ := harnessFor(Client{Harness: name}, homes, configDir)
		needles := []string{keyDir}
		if name == "claude-code" {
			needles = []string{`"ANTHROPIC_AUTH_TOKEN"`}
		}
		if found := filesNaming(hr, needles...); len(found) > 0 {
			out = append(out, Finding{Level: LevelWarn, Harness: name,
				Message: strings.Join(found, ", ") + " still names a removed Client's key; add a Client (vesta clients add NAME --harness " +
					name + ") and sync, or remove Vesta's entry from the file"})
		}
	}
	return out
}
