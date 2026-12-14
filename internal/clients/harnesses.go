package clients

import (
	"slices"
	"strings"
)

type harnessEntry struct {
	name  string
	build func(h Homes, configDir string) Harness
}

// harnessTable is every Harness Vesta writes config for, in the order help and messages name them: its name and how
// to build it from the Harness directories and Vesta's own config directory.
var harnessTable = []harnessEntry{
	{"omp", func(h Homes, _ string) Harness { return Omp(h.Omp) }},
	{"claude-code", func(_ Homes, configDir string) Harness { return ClaudeCode(configDir) }},
	{"opencode", func(h Homes, _ string) Harness { return OpenCode(h.OpenCode) }},
	{"pi", func(h Homes, _ string) Harness { return Pi(h.Pi) }},
	{"codex", func(h Homes, _ string) Harness { return Codex(h.Codex) }},
	{"hermes", func(h Homes, _ string) Harness { return Hermes(h.Hermes) }},
}

// otherHarnesses are the names a Client may carry that have no config file for Vesta to write.
var otherHarnesses = []string{"other", "web", "peer"}

// Harnesses returns the names of the Harnesses Vesta writes config for, in order: omp, claude-code, opencode, pi,
// codex and hermes.
func Harnesses() []string {
	names := make([]string, len(harnessTable))
	for i, h := range harnessTable {
		names[i] = h.name
	}
	return names
}

// isConfigHarness reports whether name is one of Harnesses: the Harnesses whose config Vesta writes, and so the ones
// that may have only one Client.
func isConfigHarness(name string) bool {
	return slices.ContainsFunc(harnessTable, func(h harnessEntry) bool { return h.name == name })
}

// HarnessList writes the Harnesses and then extra as prose, "omp, claude-code, hermes or other".
func HarnessList(extra ...string) string {
	names := append(Harnesses(), extra...)
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}
