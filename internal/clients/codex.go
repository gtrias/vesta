package clients

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// codex writes Codex profiles in $CODEX_HOME: vesta.config.toml for the primary model and vesta-<alias>.config.toml
// for every model, each defining the vesta provider (Codex's custom providers speak only the Responses API). These
// files are Vesta's entirely; config.toml and every other file there are never touched. Codex's model catalog is an
// internal schema Vesta cannot fill, so the profiles carry the context window and effort instead.
type codex struct{ dir string }

// Codex is the Codex harness; dir is Codex's home (Homes.Codex).
func Codex(dir string) Harness { return codex{dir: dir} }

func (codex) Name() string { return "codex" }

// codexProfile is the profile name prefix Vesta owns in $CODEX_HOME, and codexSuffix the suffix Codex reads profiles by.
const (
	codexProfile = "vesta"
	codexSuffix  = ".config.toml"
)

// isVestaProfile reports whether a file name in $CODEX_HOME is a profile Vesta owns.
func isVestaProfile(name string) bool {
	return name == codexProfile+codexSuffix ||
		strings.HasPrefix(name, codexProfile+"-") && strings.HasSuffix(name, codexSuffix)
}

// codexProfiles returns the profiles the section asks for, by file name: the primary model's under vesta.config.toml,
// and every model's under vesta-<alias>.config.toml.
func codexProfiles(s Section) (map[string]string, error) {
	out := make(map[string]string, len(s.Models)+1)
	if len(s.Models) == 0 {
		return out, nil
	}
	out[codexProfile+codexSuffix] = codexProfileFor(s, s.Primary())
	for _, m := range s.Models {
		if m.ID == "" || strings.ContainsAny(m.ID, `/\`) || m.ID == "." || m.ID == ".." {
			return nil, fmt.Errorf("alias %q cannot name a Codex profile file", m.ID)
		}
		out[codexProfile+"-"+m.ID+codexSuffix] = codexProfileFor(s, m)
	}
	return out, nil
}

// codexProfileFor is the profile for model m. A model without reasoning sets no effort. ChatGPT connectors (apps) are
// off: their tools are ~60k tokens of descriptions, and Codex appends a plugin note to them once its plugin catalog has
// loaded, so the second turn's prompt differs from the first right after the system prompt and no engine can reuse the
// first turn's cache.
func codexProfileFor(s Section, m ModelEntry) string {
	var b strings.Builder
	b.WriteString("# Written by Vesta (vesta clients sync); edits are overwritten.\n")
	fmt.Fprintf(&b, "model_provider = %s\n", tomlString(providerKey))
	fmt.Fprintf(&b, "model = %s\n", tomlString(m.ID))
	fmt.Fprintf(&b, "model_context_window = %d\n", m.ContextWindow)
	if m.Reasoning {
		fmt.Fprintf(&b, "model_reasoning_effort = %s\n", tomlString(m.DefaultEffort))
	}
	fmt.Fprintf(&b, "\n[model_providers.%s]\n", providerKey)
	fmt.Fprintf(&b, "name = %s\n", tomlString("Vesta"))
	fmt.Fprintf(&b, "base_url = %s\n", tomlString(s.BaseURL))
	fmt.Fprintf(&b, "wire_api = %s\n", tomlString("responses"))
	fmt.Fprintf(&b, "\n[model_providers.%s.auth]\n", providerKey)
	fmt.Fprintf(&b, "command = %s\n", tomlString("cat"))
	fmt.Fprintf(&b, "args = [%s]\n", tomlString(s.KeyPath))
	b.WriteString("\n[features]\napps = false\n")
	return b.String()
}

// tomlString encodes s as a TOML basic string: quote and backslash escaped, control characters as \uXXXX.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Sync writes every profile whose content changed (mode 0600, atomically) and deletes the Vesta profiles the section
// no longer asks for, each after copying it to <name>.<stamp>.bak beside it (the newest 5 are kept: see writeConfig).
// $CODEX_HOME is created 0700 when absent.
func (c codex) Sync(s Section) (bool, error) {
	want, err := codexProfiles(s)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return false, err
	}
	changed := false
	for _, name := range slices.Sorted(maps.Keys(want)) {
		path := filepath.Join(c.dir, name)
		old, err := os.ReadFile(path)
		if err == nil && string(old) == want[name] {
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return changed, err
		}
		target, err := configTarget(path) // a symlinked profile stays a link; its target is rewritten
		if err != nil {
			return changed, err
		}
		if err := atomicfile.Write(target, []byte(want[name]), 0o600); err != nil {
			return changed, err
		}
		changed = true
	}
	stale, err := c.stale(want)
	if err != nil {
		return changed, err
	}
	for _, name := range stale {
		if err := removeConfig(filepath.Join(c.dir, name)); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// stale returns the Vesta profiles in $CODEX_HOME that want does not hold, sorted.
func (c codex) stale(want map[string]string) ([]string, error) {
	ents, err := os.ReadDir(c.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if _, ok := want[e.Name()]; !ok && !e.IsDir() && (isVestaProfile(e.Name()) || isOldProfile(e.Name())) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// Check reports each profile that is missing or differs, the profiles that match, every leftover Vesta profile, and
// the endpoint.
func (c codex) Check(s Section) ([]Finding, error) {
	want, err := codexProfiles(s)
	if err != nil {
		return nil, err
	}
	var out []Finding
	bad := 0
	for _, name := range slices.Sorted(maps.Keys(want)) {
		got, err := os.ReadFile(filepath.Join(c.dir, name))
		switch {
		case errors.Is(err, os.ErrNotExist):
			out = append(out, Finding{Level: LevelError, Harness: c.Name(), Message: "profile " + name + " missing; run vesta clients sync"})
			bad++
		case err != nil:
			return nil, err
		case string(got) != want[name]:
			out = append(out, Finding{Level: LevelError, Harness: c.Name(), Message: "profile " + name + " differs from the host config; run vesta clients sync"})
			bad++
		}
	}
	if bad == 0 {
		out = append(out, Finding{Level: LevelOK, Harness: c.Name(), Message: fmt.Sprintf("%d profiles match the host config", len(want))})
	}
	stale, err := c.stale(want)
	if err != nil {
		return nil, err
	}
	for _, name := range stale {
		out = append(out, Finding{Level: LevelWarn, Harness: c.Name(), Message: "leftover profile " + name + "; run vesta clients sync"})
	}
	return append(out, reachFinding(c.Name(), s)), nil
}
