package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func openCodeBaseURL(t *testing.T, path string) string {
	t.Helper()
	view, err := strictView([]byte(readFile(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Provider map[string]struct {
			Options struct {
				BaseURL string `json:"baseURL"`
			} `json:"options"`
		} `json:"provider"`
	}
	if err := json.Unmarshal(view, &f); err != nil {
		t.Fatal(err)
	}
	return f.Provider["vesta"].Options.BaseURL
}

// OpenCode merges config.json, opencode.json, then opencode.jsonc, so opencode.jsonc wins
// (packages/opencode/src/config/config.ts in v1.19.3: the three loadFile calls on Global.Path.config). Sync must edit
// the file that wins, and Check must say when a lower file still holds a vesta provider.
func TestOpenCodeSyncEditsTheFileThatWins(t *testing.T) {
	dir := t.TempDir()
	stale := `{"provider": {"vesta": {"options": {"baseURL": "http://old-host:7700/v1"}}}}` + "\n"
	writeFile(t, filepath.Join(dir, "opencode.jsonc"), stale)
	writeFile(t, filepath.Join(dir, "opencode.json"), `{"model": "ninfer/x"}`+"\n")
	baseURL, keyPath := ompTestServer(t)
	s := testSection(baseURL, keyPath)
	h := OpenCode(dir)
	if changed, err := h.Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	if got := openCodeBaseURL(t, filepath.Join(dir, "opencode.jsonc")); got != baseURL {
		t.Fatalf("opencode.jsonc baseURL = %q, want %q", got, baseURL)
	}
	if got := readFile(t, filepath.Join(dir, "opencode.json")); got != `{"model": "ninfer/x"}`+"\n" {
		t.Fatalf("opencode.json changed:\n%s", got)
	}
	fs, err := h.Check(s)
	if err != nil || !hasFinding(fs, "ok", "vesta matches the host config") || hasFinding(fs, "warn", "also in") {
		t.Fatalf("Check = %+v, %v", fs, err)
	}

	// A vesta block in the lower file is merged with the winner's: warn.
	writeFile(t, filepath.Join(dir, "opencode.json"), stale)
	fs, err = h.Check(s)
	if err != nil || !hasFinding(fs, "warn", "provider vesta also in opencode.json") {
		t.Fatalf("Check with a vesta block in opencode.json = %+v, %v", fs, err)
	}
}

func TestYAMLSyncRefusesMoreThanOneDocument(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	in := "providers:\n  vesta:\n    baseUrl: http://old\n---\nsecond: document\n"
	writeFile(t, path, in)
	_, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/k/omp.key"))
	if err == nil || !strings.Contains(err.Error(), "more than one YAML document") {
		t.Fatalf("Sync err = %v, want a refusal", err)
	}
	if got := readFile(t, path); got != in {
		t.Fatalf("file changed:\n%s", got)
	}
}

// A `...` line ends the document: Vesta's block goes above it, and the next Sync finds it there and writes nothing.
func TestYAMLSyncKeepsTheBlockInsideTheDocumentEndMarker(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	writeFile(t, path, "providers:\n  mine:\n    baseUrl: http://mine\n...\n")
	s := testSection("http://127.0.0.1:7700/v1", "/k/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v", changed, err)
	}
	first := readFile(t, path)
	if !strings.HasSuffix(first, "...\n") || strings.Index(first, "vesta:") > strings.Index(first, "...") {
		t.Fatalf("block is not above the document end marker:\n%s", first)
	}
	if changed, err := Omp(home).Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want unchanged", changed, err)
	}
	if got := readFile(t, path); got != first {
		t.Fatalf("file grew:\n%s", got)
	}
}

// yaml.v3 counts U+0085, U+2028 and U+2029 as line breaks, so a node's Line must be read with the same splitting: a
// quoted scalar that holds one used to shift the cut by a line.
func TestYAMLSyncWithLineSeparatorsInAScalar(t *testing.T) {
	for _, sep := range []string{"\u2028", "\u2029", "\u0085", "\r"} {
		home := t.TempDir()
		path := filepath.Join(home, "models.yml")
		in := "providers:\n  mine:\n    note: \"a" + sep + "b\"\n    keep: me\n  vesta:\n    baseUrl: http://old\n"
		writeFile(t, path, in)
		if _, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/k/omp.key")); err != nil {
			t.Fatalf("%q: Sync: %v", sep, err)
		}
		out := readFile(t, path)
		var doc struct {
			Providers map[string]map[string]any `yaml:"providers"`
		}
		if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%q: result is not valid YAML: %v\n%s", sep, err, out)
		}
		if doc.Providers["mine"]["keep"] != "me" || !strings.Contains(out, "note: \"a"+sep+"b\"\n    keep: me\n") {
			t.Fatalf("%q: provider mine = %v\n%s", sep, doc.Providers["mine"], out)
		}
		if strings.Count(out, "vesta:") != 1 || doc.Providers["vesta"]["baseUrl"] != "http://127.0.0.1:7700/v1" {
			t.Fatalf("%q: vesta = %v\n%s", sep, doc.Providers["vesta"], out)
		}
	}
}

// The blank lines after a `|+` scalar are its value: inserting vesta after it must not take them.
func TestYAMLSyncKeepsKeepChompedScalar(t *testing.T) {
	for _, header := range []string{"|+", ">+", "|2+", "|+ # keep"} {
		home := t.TempDir()
		path := filepath.Join(home, "models.yml")
		writeFile(t, path, "providers:\n  mine:\n    note: "+header+"\n      keep\n\n\n")
		if _, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/k/omp.key")); err != nil {
			t.Fatalf("%s: Sync: %v", header, err)
		}
		out := readFile(t, path)
		var doc struct {
			Providers map[string]map[string]any `yaml:"providers"`
		}
		if err := yaml.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		if got := doc.Providers["mine"]["note"]; got != "keep\n\n\n" {
			t.Fatalf("%s: note = %q, want it unchanged\n%s", header, got, out)
		}
		if doc.Providers["vesta"] == nil {
			t.Fatalf("%s: vesta missing\n%s", header, out)
		}
	}
}

func TestJSONDeleteKeepsCommentsOfAnObjectWithOneMember(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.jsonc")
	writeFile(t, path, "{\n  \"provider\": {\n    // MY NOTE\n    \"vesta-kely\": {\"npm\": \"x\"}\n  }\n}\n")
	if _, err := OpenCode(dir).Sync(testSection("http://127.0.0.1:7700/v1", "/k/opencode.key")); err != nil {
		t.Fatal(err)
	}
	out := readFile(t, path)
	if !strings.Contains(out, "// MY NOTE") || strings.Contains(out, "vesta-kely") {
		t.Fatalf("result:\n%s", out)
	}
	if _, err := strictView([]byte(out)); err != nil {
		t.Fatalf("result is not JSONC: %v\n%s", err, out)
	}
}

// Sync rewrites the whole Claude Code settings file, so a key it does not write is drift, not a match.
func TestClaudeCheckCallsAnExtraKeyDrift(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	writeFile(t, keyPath, "vesta_test\n")
	s := testSection("http://127.0.0.1:1/v1", keyPath)
	h := ClaudeCode(dir)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "claude-code.settings.json")
	raw := readFile(t, path)
	writeFile(t, path, strings.Replace(raw, "{", `{"permissions": {"allow": []},`, 1))
	fs, err := h.Check(s)
	if err != nil || !hasFinding(fs, "error", "differs from the host config") || hasFinding(fs, "ok", "settings match") {
		t.Fatalf("Check = %+v, %v", fs, err)
	}
	if changed, err := h.Sync(s); err != nil || !changed {
		t.Fatalf("Sync after the edit = %v, %v; want it to rewrite", changed, err)
	}
	if fs, _ := h.Check(s); !hasFinding(fs, "ok", "settings match") {
		t.Fatalf("Check after Sync = %+v", fs)
	}
}

// symlinked puts content in a file in a second directory and links name to it from dir.
func symlinked(t *testing.T, dir, name, content string) (link, target string) {
	t.Helper()
	target = filepath.Join(t.TempDir(), name)
	writeFile(t, target, content)
	link = filepath.Join(dir, name)
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	return link, target
}

func assertStillLink(t *testing.T, link string) {
	t.Helper()
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("%s is no longer a symlink (%v, %v)", link, fi, err)
	}
}

// Every file a writer owns keeps a symlink: the target is rewritten, and the backups sit beside the link.
func TestSyncKeepsSymlinksOfEveryHarnessFile(t *testing.T) {
	t.Run("claude-code", func(t *testing.T) {
		dir := t.TempDir()
		keyPath := filepath.Join(dir, "claude.key")
		writeFile(t, keyPath, "vesta_test\n")
		link, target := symlinked(t, dir, "claude-code.settings.json", "{}\n")
		if changed, err := ClaudeCode(dir).Sync(testSection("http://127.0.0.1:7700/v1", keyPath)); err != nil || !changed {
			t.Fatalf("Sync = %v, %v", changed, err)
		}
		assertStillLink(t, link)
		if !strings.Contains(readFile(t, target), "ANTHROPIC_AUTH_TOKEN") {
			t.Fatalf("target not updated:\n%s", readFile(t, target))
		}
		if baks, _ := filepath.Glob(link + ".*.bak"); len(baks) != 1 {
			t.Fatalf("backups beside the link = %v, want one", baks)
		}
	})
	t.Run("codex", func(t *testing.T) {
		dir := t.TempDir()
		link, target := symlinked(t, dir, "vesta-inkling.config.toml", "old\n")
		if changed, err := Codex(dir).Sync(testSection("http://127.0.0.1:7700/v1", "/k/codex.key")); err != nil || !changed {
			t.Fatalf("Sync = %v, %v", changed, err)
		}
		assertStillLink(t, link)
		if got := readFile(t, target); got != wantInklingProfile {
			t.Fatalf("target = %q", got)
		}
	})
	t.Run("omp extension", func(t *testing.T) {
		home := t.TempDir()
		s := testSection("http://127.0.0.1:7700/v1", "/k/omp.key")
		h := Omp(home).(omp)
		if err := os.MkdirAll(filepath.Dir(h.extensionPath()), 0o755); err != nil {
			t.Fatal(err)
		}
		link, target := symlinked(t, filepath.Dir(h.extensionPath()), "vesta.ts", "// old\n")
		if changed, err := h.Sync(s); err != nil || !changed {
			t.Fatalf("Sync = %v, %v", changed, err)
		}
		assertStillLink(t, link)
		if got := readFile(t, target); got != string(extensionFor(s)) {
			t.Fatalf("target = %q", got)
		}
	})
}
