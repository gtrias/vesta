package clients

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func testSection(baseURL, keyPath string) Section {
	return Section{
		Host:    "alpaca",
		BaseURL: baseURL,
		KeyPath: keyPath,
		Models: []ModelEntry{
			{ID: "inkling", Name: "inkling-2-mini · basalt · 262k", Reasoning: true,
				Efforts: []string{"minimal", "low", "medium", "high", "xhigh", "max"}, DefaultEffort: "medium",
				ContextWindow: 262144, MaxTokens: 32768},
			{ID: "coder-3d", Name: "coder-3d · llama.cpp · 64k", Reasoning: false, Vision: true,
				Efforts: []string{"minimal", "low", "medium"}, DefaultEffort: "medium",
				ContextWindow: 65536, MaxTokens: 32768},
		},
		Served: map[string]bool{"inkling": true, "coder-3d": true},
	}
}

// ompBackupRE matches the backups Sync writes. Other models.yml.*.bak files belong to the user and are never pruned.
var ompBackupRE = regexp.MustCompile(`^models\.yml\.\d{8}-\d{6}\.\d{9}(-\d+)?\.bak$`)

func ompBackups(t *testing.T, dir string) []string {
	t.Helper()
	all, err := filepath.Glob(filepath.Join(dir, "models.yml.*.bak"))
	if err != nil {
		t.Fatal(err)
	}
	var ours []string
	for _, p := range all {
		if ompBackupRE.MatchString(filepath.Base(p)) {
			ours = append(ours, p)
		}
	}
	return ours
}

func ompMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// ompTestServer answers /models only to the bearer token in the returned key file, so the endpoint check is ok.
func ompTestServer(t *testing.T) (baseURL, keyPath string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer vesta_test" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	keyPath = filepath.Join(t.TempDir(), "omp.key")
	if err := os.WriteFile(keyPath, []byte("vesta_test\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv.URL + "/v1", keyPath
}

// ompTypedProvider decodes providers.<name> from the file at path into the typed provider.
func ompTypedProvider(t *testing.T, path, name string) ompProvider {
	t.Helper()
	var f struct {
		Providers map[string]ompProvider `yaml:"providers"`
	}
	if err := yaml.Unmarshal([]byte(ompRead(t, path)), &f); err != nil {
		t.Fatal(err)
	}
	p, ok := f.Providers[name]
	if !ok {
		t.Fatalf("provider %s missing", name)
	}
	return p
}

// ompLevels splits findings into the warn and error messages.
func ompLevels(fs []Finding) (warns, errs []string) {
	for _, f := range fs {
		switch f.Level {
		case "warn":
			warns = append(warns, f.Message)
		case "error":
			errs = append(errs, f.Message)
		}
	}
	return warns, errs
}

func TestOmpSyncCreatesProviderAndIsIdempotent(t *testing.T) {
	home := t.TempDir()
	h := Omp(home)
	s := testSection("http://100.64.0.1:7700/v1", "/tmp/x/keys/omp.key")
	changed, err := h.Sync(s)
	if err != nil || !changed {
		t.Fatalf("first Sync = %v, %v", changed, err)
	}
	changed, err = h.Sync(s)
	if err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
	p := ompTypedProvider(t, filepath.Join(home, "models.yml"), "vesta")
	// The "!" value must come back unchanged: yaml.v3 quotes it, so it is not read as a tag.
	if p.APIKey != "!cat /tmp/x/keys/omp.key" || p.API != "openai-completions" || p.BaseURL != s.BaseURL {
		t.Fatalf("provider = %+v", p)
	}
	if len(p.Models) != 2 || p.Models[0].Thinking == nil || p.Models[1].Thinking != nil {
		t.Fatalf("models = %+v", p.Models)
	}
	if p.Models[1].Input[1] != "image" {
		t.Fatalf("vision model input = %v", p.Models[1].Input)
	}
}

func TestOmpSyncKeepsOtherProvidersAndComments(t *testing.T) {
	home := t.TempDir()
	existing := `# my models
providers:
  # local llama
  llama-server:
    baseUrl: http://127.0.0.1:11434/v1
    api: openai-completions
    auth: none
    models:
      - id: qwen38-27b
        name: Qwen
`
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/tmp/x/omp.key")); err != nil {
		t.Fatal(err)
	}
	out := ompRead(t, path)
	for _, want := range []string{"# my models", "# local llama", "llama-server:", "vesta:"} {
		if !strings.Contains(out, want) {
			t.Errorf("models.yml lost %q:\n%s", want, out)
		}
	}
	providers, err := readProviders(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := providers["llama-server"]; !ok {
		t.Fatal("llama-server provider lost")
	}
	baks := ompBackups(t, home)
	if len(baks) != 1 {
		t.Fatalf("backups = %v, want one", baks)
	}
	if ompRead(t, baks[0]) != existing {
		t.Fatal("backup does not hold the previous file")
	}
}

func TestOmpCheckWarnsOnlyForMissingModelsInDefinedProviders(t *testing.T) {
	base, keyPath := ompTestServer(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.yml"), []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	// anthropic and openai-codex are built in and not in models.yml: no warning. llama-server/qwen38-27b:auto is
	// defined with a selector: no warning. llama-server/missing-model is named twice: one warning.
	config := `modelRoles:
  default: anthropic/claude-sonnet-4
  smol: llama-server/qwen38-27b:auto
  plan: llama-server/missing-model
  slow: llama-server/missing-model
modelTags:
  fast: openai-codex/gpt-5.6-luna
  quick: vesta/inkling
`
	if err := os.WriteFile(filepath.Join(home, "config.yml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	s := testSection(base, keyPath)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	findings, err := h.Check(s)
	if err != nil {
		t.Fatal(err)
	}
	warns, errs := ompLevels(findings)
	if len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if len(warns) != 1 || !strings.Contains(warns[0], "llama-server/missing-model") {
		t.Fatalf("warns = %v, want one for llama-server/missing-model", warns)
	}
}

func TestOmpCheckWarnsForAVestaModelNothingServesButNotForAPlanModel(t *testing.T) {
	base, keyPath := ompTestServer(t)
	home := t.TempDir()
	config := `modelRoles:
  default: anthropic/claude-sonnet-5-5
  plan: vesta/removed-alias
  smol: vesta/inkling
`
	if err := os.WriteFile(filepath.Join(home, "config.yml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	s := testSection(base, keyPath)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	findings, err := h.Check(s)
	if err != nil {
		t.Fatal(err)
	}
	warns, errs := ompLevels(findings)
	if len(errs) != 0 || len(warns) != 1 || warns[0] != "config.yml uses vesta/removed-alias, which vesta does not serve" {
		t.Fatalf("warns = %v, errors = %v; want one warning for vesta/removed-alias only", warns, errs)
	}
}

func TestOmpCheckFlagsDrift(t *testing.T) {
	base, keyPath := ompTestServer(t)
	home := t.TempDir()
	h := Omp(home)
	s := testSection(base, keyPath)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	// The provider on disk lists two models; the section wants one, so the check reports drift.
	drift := testSection(base, keyPath)
	drift.Models = drift.Models[:1]
	findings, err := h.Check(drift)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(findings, "error", "differs from the host config") {
		t.Fatalf("drift not reported: %+v", findings)
	}
}

func TestOmpCheckSurvivesOffSchemaProvider(t *testing.T) {
	base, keyPath := ompTestServer(t)
	home := t.TempDir()
	// contextWindow: 128k is not a number; a user provider like this must not make Check fail.
	models := realModelsYML + `  pc-llm:
    baseUrl: http://127.0.0.1:9/v1
    models:
      - id: scratch
        contextWindow: 128k
`
	if err := os.WriteFile(filepath.Join(home, "models.yml"), []byte(models), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	s := testSection(base, keyPath)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	findings, err := h.Check(s)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if _, errs := ompLevels(findings); len(errs) != 0 {
		t.Fatalf("unexpected errors: %v", errs)
	}
	if !hasFinding(findings, "ok", "vesta matches the host config") {
		t.Fatalf("vesta not reported as matching: %+v", findings)
	}
}

func TestOmpCheckReportsHandEditedVestaBlock(t *testing.T) {
	base, keyPath := ompTestServer(t)
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	s := testSection(base, keyPath)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	raw := ompRead(t, path)
	edited := strings.Replace(raw, "  vesta:\n", "  vesta:\n    headers: {X-Extra: \"1\"}\n", 1)
	if edited == raw {
		t.Fatal("fixture: vesta key line not found")
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	findings, err := h.Check(s)
	if err != nil {
		t.Fatal(err)
	}
	if !hasFinding(findings, "error", "differs from the host config") {
		t.Fatalf("hand-added field not reported: %+v", findings)
	}
}

func hasFinding(fs []Finding, level, substr string) bool {
	for _, f := range fs {
		if f.Level == level && strings.Contains(f.Message, substr) {
			return true
		}
	}
	return false
}

// realModelsYML is shaped like the user's ~/.omp/agent/models.yml: a header comment, providers with comments
// inside them, flow sequences, a quoted "none", and blank lines between providers. Keys are redacted: the real
// file holds no apiKey, both providers use auth: none. A stale vesta sits between them, so Sync has
// to replace it in place.
const realModelsYML = `# my models
providers:
  llama-server:
    baseUrl: http://127.0.0.1:11434/v1
    api: openai-completions
    auth: none
    models:
      - id: qwen38-27b
        name: Qwen 3.8 27B · NInfer · MTP3 · vision
        reasoning: false
        input: [text, image]
        contextWindow: 131072
        maxTokens: 32768
        compat:
          supportsDeveloperRole: true
          maxTokensField: max_tokens
      - id: swift-qwen38-27b
        name: Swift 1.5 Qwen3.8 27B · NInfer · MTP · vision
        reasoning: true
        thinking:
          mode: effort
          efforts: [low, medium, xhigh]
          defaultLevel: low
          requiresEffort: true
        input: [text, image]
        contextWindow: 131072
        maxTokens: 32768
        compat:
          supportsDeveloperRole: true
          supportsReasoningEffort: true
          thinkingFormat: openai
          maxTokensField: max_tokens
      # RVN Heretic (abliterated Qwen3.8-27B), llama.cpp b12651. Wire checked
      # 2026-11-23: top-level reasoning_effort low/medium/xhigh reaches the
      # template; "none" turns thinking off (llama.cpp maps it to
      # enable_thinking=false), so ` + "`minimal`" + ` maps to it.
      - id: qwen38-27b-heretic
        name: Qwen 3.8 27B Heretic · llama.cpp · MTP3 · vision
        reasoning: true
        thinking:
          mode: effort
          efforts: [minimal, low, medium, xhigh]
          defaultLevel: low
          requiresEffort: false
        input: [text, image]
        contextWindow: 131072
        maxTokens: 32768
        compat:
          supportsDeveloperRole: true
          supportsReasoningEffort: true
          thinkingFormat: openai
          reasoningEffortMap:
            minimal: "none"
          maxTokensField: max_tokens

  vesta:
    baseUrl: http://127.0.0.1:7700/v1
    api: openai-completions
    apiKey: "!cat /home/user/.config/vesta/keys/stale.key"
    models:
      - id: inkling
        name: stale
        reasoning: false
        input: [text]
        contextWindow: 1024
        maxTokens: 512
        compat:
          supportsDeveloperRole: true
          maxTokensField: max_tokens

  # second box, over Tailscale
  llama-server-pc:
    baseUrl: http://100.64.0.1:11434/v1
    api: openai-completions
    auth: none
    models:
      - id: qwen38-27b
        name: Qwen 3.8 27B · NInfer · MTP3 · vision
        reasoning: false
        input: [text, image]
        contextWindow: 131072
        maxTokens: 32768
        compat:
          supportsDeveloperRole: true
          maxTokensField: max_tokens
`

// staleBlock is the vesta block of realModelsYML, from its key line through its last content line.
const staleBlock = `  vesta:
    baseUrl: http://127.0.0.1:7700/v1
    api: openai-completions
    apiKey: "!cat /home/user/.config/vesta/keys/stale.key"
    models:
      - id: inkling
        name: stale
        reasoning: false
        input: [text]
        contextWindow: 1024
        maxTokens: 512
        compat:
          supportsDeveloperRole: true
          maxTokensField: max_tokens
`

// fourSpaceYML is a providers file indented with four spaces, with a stale vesta block in the middle.
const fourSpaceYML = `providers:
    llama-server:
        baseUrl: http://127.0.0.1:11434/v1
        api: openai-completions
        auth: none
        models:
            - id: qwen38-27b
              name: Qwen

    vesta:
        baseUrl: http://127.0.0.1:7700/v1
        api: openai-completions
        apiKey: "!cat /old.key"
        models: []

    # second box, over Tailscale
    llama-server-pc:
        baseUrl: http://100.64.0.1:11434/v1
        api: openai-completions
        auth: none
        models: []
`

const fourSpaceBlock = `    vesta:
        baseUrl: http://127.0.0.1:7700/v1
        api: openai-completions
        apiKey: "!cat /old.key"
        models: []
`

func ompRead(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// ompAroundBlock splits raw around block, which must occur exactly once in it.
func ompAroundBlock(t *testing.T, raw, block string) (string, string) {
	t.Helper()
	if n := strings.Count(raw, block); n != 1 {
		t.Fatalf("block occurs %d times, want once", n)
	}
	i := strings.Index(raw, block)
	return raw[:i], raw[i+len(block):]
}

// ompAssertSpliced checks that out is before, then a new vesta block indented by indent, then after; and that
// the vesta provider decodes to s.
func ompAssertSpliced(t *testing.T, out, before, after, indent string, s Section) {
	t.Helper()
	if len(out) < len(before)+len(after) || !strings.HasPrefix(out, before) || !strings.HasSuffix(out, after) {
		t.Fatalf("bytes outside vesta changed:\n%s", out)
	}
	middle := out[len(before) : len(out)-len(after)]
	if !strings.HasPrefix(middle, indent+"vesta:") {
		t.Fatalf("new block not at indent %q:\n%s", indent, middle)
	}
	var f struct {
		Providers map[string]ompProvider `yaml:"providers"`
	}
	if err := yaml.Unmarshal([]byte(out), &f); err != nil {
		t.Fatal(err)
	}
	if p := f.Providers["vesta"]; !reflect.DeepEqual(p, providerFor(s)) {
		t.Fatalf("vesta = %+v", p)
	}
}

// decodeOutside decodes models.yml and returns its providers without vesta.
func decodeOutside(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var f struct {
		Providers map[string]any `yaml:"providers"`
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	delete(f.Providers, "vesta")
	return f.Providers
}

// TestOmpSyncSplicesOnlyTheVestaBlock runs Sync on a models.yml shaped like the user's. The bytes before and
// after the stale vesta block must be unchanged, blank lines and comments included. A second Sync changes nothing.
func TestOmpSyncSplicesOnlyTheVestaBlock(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	out := ompRead(t, path)
	before, after := ompAroundBlock(t, realModelsYML, staleBlock)
	ompAssertSpliced(t, out, before, after, "  ", s)
	for _, c := range []string{"# my models", "# RVN Heretic", "# second box, over Tailscale", `minimal: "none"`} {
		if !strings.Contains(out, c) {
			t.Errorf("comment or quoting %q lost:\n%s", c, out)
		}
	}
	if !reflect.DeepEqual(decodeOutside(t, []byte(realModelsYML)), decodeOutside(t, []byte(out))) {
		t.Fatal("values outside vesta changed")
	}

	changed, err := Omp(home).Sync(s)
	if err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
	if ompRead(t, path) != out {
		t.Fatal("second Sync changed the file")
	}
}

func TestOmpSyncSplicesFourSpaceFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte(fourSpaceYML), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	out := ompRead(t, path)
	before, after := ompAroundBlock(t, fourSpaceYML, fourSpaceBlock)
	ompAssertSpliced(t, out, before, after, "    ", s)

	if changed, err := Omp(home).Sync(s); err != nil || changed {
		t.Fatalf("second Sync = %v, %v; want no change", changed, err)
	}
}

func TestOmpSyncInsertsMissingProvider(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	original := strings.Replace(realModelsYML, staleBlock, "", 1)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	ompAssertSpliced(t, ompRead(t, path), original, "", "  ", s)
}

func TestOmpSyncAddsProvidersWhenMissing(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte("other: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	ompAssertSpliced(t, ompRead(t, path), "other: 1\nproviders:\n", "", "  ", s)
}

// TestOmpSyncReplacesEmptyProviders: an empty providers key (null or {}) becomes a block mapping holding only the
// vesta provider. The other bytes of the file stay as they were.
func TestOmpSyncReplacesEmptyProviders(t *testing.T) {
	for _, empty := range []string{"providers:\n", "providers: {}\n", "providers: null\n"} {
		t.Run(strings.TrimSpace(empty), func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, "models.yml")
			if err := os.WriteFile(path, []byte("# top\n"+empty+"other: 1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
			if changed, err := Omp(home).Sync(s); err != nil || !changed {
				t.Fatalf("Sync = %v, %v; want change", changed, err)
			}
			ompAssertSpliced(t, ompRead(t, path), "# top\nproviders:\n", "other: 1\n", "  ", s)
		})
	}
}

// TestOmpSyncKeepsCRLF: a CRLF file gets a CRLF block, so the file never mixes line endings.
func TestOmpSyncKeepsCRLF(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	crlf := strings.ReplaceAll(realModelsYML, "\n", "\r\n")
	if err := os.WriteFile(path, []byte(crlf), 0o600); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	out := ompRead(t, path)
	before, after := ompAroundBlock(t, crlf, strings.ReplaceAll(staleBlock, "\n", "\r\n"))
	ompAssertSpliced(t, out, before, after, "  ", s)
	if n := strings.Count(out, "\n") - strings.Count(out, "\r\n"); n != 0 {
		t.Fatalf("%d bare LF line(s) in a CRLF file", n)
	}
}

func TestOmpSyncFollowsSymlink(t *testing.T) {
	home := t.TempDir()
	shared := t.TempDir()
	target := filepath.Join(shared, "models.yml")
	if err := os.WriteFile(target, []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "models.yml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	s := testSection("http://100.64.0.1:7700/v1", "/home/user/.config/vesta/keys/omp.key")
	if changed, err := Omp(home).Sync(s); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	fi, err := os.Lstat(link)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("models.yml is no longer a symlink (%v, %v)", fi, err)
	}
	before, after := ompAroundBlock(t, realModelsYML, staleBlock)
	ompAssertSpliced(t, ompRead(t, target), before, after, "  ", s)
	// The backup sits beside the link, on this Host: a target in a synced folder would send it to every Host.
	if n := len(ompBackups(t, home)); n != 1 {
		t.Fatalf("backups beside the link = %d, want 1", n)
	}
	if n := len(ompBackups(t, shared)); n != 0 {
		t.Fatalf("backups beside the target = %d, want 0", n)
	}
	if _, err := os.Stat(filepath.Join(shared, "models.yml"+originalSuffix)); err == nil {
		t.Fatal("models.yml.orig written beside the target")
	}
	if _, err := os.Stat(filepath.Join(home, "models.yml"+originalSuffix)); err != nil {
		t.Fatalf("models.yml.orig not beside the link: %v", err)
	}
}

// TestOmpSyncKeepsOriginalAcrossBackToBackChanges: two changing Syncs in a row must both keep a backup, so the
// original file survives the second one.
func TestOmpSyncKeepsOriginalAcrossBackToBackChanges(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.yml"), []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	base := "http://100.64.0.1:7700/v1"
	if changed, err := h.Sync(testSection(base, "/k/a.key")); err != nil || !changed {
		t.Fatalf("first Sync = %v, %v", changed, err)
	}
	if changed, err := h.Sync(testSection(base, "/k/b.key")); err != nil || !changed {
		t.Fatalf("second Sync = %v, %v", changed, err)
	}
	baks := ompBackups(t, home)
	if len(baks) != 2 {
		t.Fatalf("backups = %v, want two", baks)
	}
	kept := false
	for _, b := range baks {
		if ompRead(t, b) == realModelsYML {
			kept = true
		}
	}
	if !kept {
		t.Fatal("the original models.yml is not among the backups")
	}
}

// TestOmpSyncKeepsFiveNewestBackups: older Sync backups are pruned, the user's own models.yml.*.bak files are not.
func TestOmpSyncKeepsFiveNewestBackups(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.yml"), []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	manual := filepath.Join(home, "models.yml.manual.bak")
	if err := os.WriteFile(manual, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := Omp(home)
	for i := range 8 {
		s := testSection("http://100.64.0.1:7700/v1", fmt.Sprintf("/k/%d.key", i))
		if changed, err := h.Sync(s); err != nil || !changed {
			t.Fatalf("Sync %d = %v, %v", i, changed, err)
		}
	}
	if n := len(ompBackups(t, home)); n != 5 {
		t.Fatalf("backups = %d, want 5", n)
	}
	if ompRead(t, manual) != "mine" {
		t.Fatal("pruning touched a backup the user wrote")
	}
}

func TestOmpSyncKeepsFileModeInBackup(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte(realModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/k/omp.key")); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	if m := ompMode(t, path); m != 0o644 {
		t.Fatalf("models.yml mode = %o, want 644", m)
	}
	baks := ompBackups(t, home)
	if len(baks) != 1 {
		t.Fatalf("backups = %v, want one", baks)
	}
	if m := ompMode(t, baks[0]); m != 0o644 {
		t.Fatalf("backup mode = %o, want 644", m)
	}
}

func TestOmpSyncCreatesFileWith0600(t *testing.T) {
	home := t.TempDir()
	if changed, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/k/omp.key")); err != nil || !changed {
		t.Fatalf("Sync = %v, %v; want change", changed, err)
	}
	if m := ompMode(t, filepath.Join(home, "models.yml")); m != 0o600 {
		t.Fatalf("new models.yml mode = %o, want 600", m)
	}
}

func TestOmpSyncRejectsInvalidYAMLWithoutWriting(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	bad := "providers: [\n"
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/tmp/x/omp.key"))
	if err == nil || changed {
		t.Fatalf("Sync = %v, %v; want error and no change", changed, err)
	}
	if ompRead(t, path) != bad {
		t.Fatal("invalid file was rewritten")
	}
	if baks := ompBackups(t, home); len(baks) != 0 {
		t.Fatalf("backups written for a failed Sync: %v", baks)
	}
}

func TestOmpReasoningOffSendsNone(t *testing.T) {
	home := t.TempDir()
	s := testSection("http://127.0.0.1:7700/v1", "/tmp/x/keys/omp.key")
	s.Models[0].Efforts = []string{"low", "medium", "high", "xhigh"} // as BuildSection gives: no minimal
	if _, err := Omp(home).Sync(s); err != nil {
		t.Fatal(err)
	}
	var f struct {
		Providers map[string]struct {
			Models []struct {
				Thinking *struct {
					Efforts        []string `yaml:"efforts"`
					RequiresEffort bool     `yaml:"requiresEffort"`
				} `yaml:"thinking"`
				Compat struct {
					ReasoningEffortMap map[string]string `yaml:"reasoningEffortMap"`
				} `yaml:"compat"`
			} `yaml:"models"`
		} `yaml:"providers"`
	}
	if err := yaml.Unmarshal([]byte(ompRead(t, filepath.Join(home, "models.yml"))), &f); err != nil {
		t.Fatal(err)
	}
	models := f.Providers["vesta"].Models
	if len(models) != 2 || models[0].Thinking == nil {
		t.Fatalf("models = %+v", models)
	}
	th := models[0].Thinking
	if want := []string{"minimal", "low", "medium", "high", "xhigh"}; !reflect.DeepEqual(th.Efforts, want) {
		t.Fatalf("efforts = %v, want %v", th.Efforts, want)
	}
	if th.RequiresEffort {
		t.Fatal("requiresEffort true; thinking off must be sendable")
	}
	if got := models[0].Compat.ReasoningEffortMap; !reflect.DeepEqual(got, map[string]string{"minimal": "none"}) {
		t.Fatalf("reasoningEffortMap = %v, want minimal: none", got)
	}
	if models[1].Thinking != nil || models[1].Compat.ReasoningEffortMap != nil {
		t.Fatalf("non-reasoning model has thinking or effort map: %+v", models[1])
	}
}

// staleModelsYML holds two providers an older Vesta (or a hand) wrote, one with a comment above it, around a foreign
// provider with its own comment.
const staleModelsYML = `providers:
  # vicuna's Vesta, written by hand
  vesta-vicuna:
    baseUrl: http://100.64.0.2:7700/v1
    models:
      - id: qwen
  # local llama
  llama-server:
    baseUrl: http://127.0.0.1:11434/v1
    models:
      - id: x
  vesta-alpaca:
    baseUrl: http://100.64.0.1:7700/v1
    models:
      - id: inkling
`

func TestSyncRemovesOtherVestaProviders(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "models.yml")
	if err := os.WriteFile(path, []byte(staleModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Omp(home).Sync(testSection("http://127.0.0.1:7700/v1", "/tmp/x/omp.key")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := string(raw)
	for _, gone := range []string{"vesta-vicuna", "vesta-alpaca", "written by hand"} {
		if strings.Contains(out, gone) {
			t.Errorf("%q survived the sync:\n%s", gone, out)
		}
	}
	const foreign = "  # local llama\n  llama-server:\n    baseUrl: http://127.0.0.1:11434/v1\n    models:\n      - id: x\n"
	if !strings.Contains(out, foreign) {
		t.Errorf("the foreign provider changed:\n%s", out)
	}
	if p := ompTypedProvider(t, path, "vesta"); p.BaseURL != "http://127.0.0.1:7700/v1" {
		t.Errorf("vesta = %+v", p)
	}
}

func TestCheckWarnsAboutLeftoverVestaProviders(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "models.yml"), []byte(staleModelsYML), 0o600); err != nil {
		t.Fatal(err)
	}
	findings, err := Omp(home).Check(testSection("http://127.0.0.1:1/v1", "/tmp/x/omp.key"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vesta-vicuna", "vesta-alpaca"} {
		if !hasFinding(findings, "warn", name) {
			t.Errorf("no warning about %s: %+v", name, findings)
		}
	}
	if !hasFinding(findings, "error", "vesta missing from models.yml") {
		t.Errorf("no error about the missing vesta provider: %+v", findings)
	}
}

func TestOmpSyncWritesTheExtensionAndCheckSeesDrift(t *testing.T) {
	home := t.TempDir()
	h := Omp(home)
	s := testSection("http://100.64.0.1:7700/v1", `/tmp/x "keys"/omp.key`)
	if _, err := h.Sync(s); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "extensions", "vesta.ts")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`const BASE_URL = "http://100.64.0.1:7700/v1";`,
		`const KEY_FILE = "/tmp/x \"keys\"/omp.key";`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("extension lacks %s", want)
		}
	}
	if strings.Contains(string(src), "__VESTA_") {
		t.Error("a placeholder is left in the extension")
	}
	finding := func() string {
		fs, err := h.Check(s)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			if strings.Contains(f.Message, "vesta.ts") {
				return f.Level
			}
		}
		return ""
	}
	if got := finding(); got != "ok" {
		t.Fatalf("after sync: %q, want ok", got)
	}
	if err := os.WriteFile(path, append(src, "// hand edit\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := finding(); got != "error" {
		t.Fatalf("after a hand edit: %q, want error", got)
	}
	if changed, err := h.Sync(s); err != nil || !changed {
		t.Fatalf("Sync after a hand edit = %v, %v; want a rewrite", changed, err)
	}
}
