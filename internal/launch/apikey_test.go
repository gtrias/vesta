package launch

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

func keyOf(t *testing.T, file string) string {
	t.Helper()
	body, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(body), "\n")
}

func perm(t *testing.T, file string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// A host launch with an api_key: the key file is 0600 in the run directory and ${key_file} in the args is its path, the
// env names carry the key to the engine, and Spec.APIKey is the key the endpoint will send.
func TestRenderHostAPIKey(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{ID: "basalt-k", Kind: "host", Command: []string{"/bin/basalt", "serve"}, Port: 18101,
		Env: map[string]string{"A": "1"},
		APIKey: &cookbook.APIKey{Args: []string{"--api-key-file", cookbook.KeyFilePlaceholder},
			Env: []string{"STRATA_API_KEY"}}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	r := cookbook.Recipe{ID: "rtx-5090-32gb/m.basalt.256k", Engine: "basalt-k@0"}

	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(spec.Dir, "api.key")
	if want := []string{"/bin/basalt", "serve", "--api-key-file", file}; !slices.Equal(spec.Argv, want) {
		t.Fatalf("Argv = %q, want %q", spec.Argv, want)
	}
	if len(spec.APIKey) != 64 || keyOf(t, file) != spec.APIKey {
		t.Fatalf("Spec.APIKey = %q, file holds %q", spec.APIKey, keyOf(t, file))
	}
	if got := perm(t, file); got != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", got)
	}
	if want := []string{"A=1", "STRATA_API_KEY=" + spec.APIKey}; !slices.Equal(spec.Env, want) {
		t.Fatalf("Env = %q, want %q", spec.Env, want)
	}
	if slices.ContainsFunc(spec.Argv, func(a string) bool { return strings.Contains(a, spec.APIKey) }) {
		t.Fatalf("the key is on the command line: %q", spec.Argv)
	}

	// Every start gets its own key, and the file follows it.
	again, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	if again.APIKey == spec.APIKey || keyOf(t, file) != again.APIKey {
		t.Fatalf("second key %q, first %q, file %q: want a new key in the file", again.APIKey, spec.APIKey, keyOf(t, file))
	}
}

// A container launch: the key file is mounted read-only at file_at, the env names come from a 0600 env file, and no
// argument holds the key.
func TestRenderContainerAPIKey(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{ID: "llama-k", Image: "img@sha256:ab", Port: 8080, Args: []string{"-m", "x"},
		APIKey: &cookbook.APIKey{Args: []string{"--api-key-file", cookbook.KeyFilePlaceholder},
			Env: []string{"LLAMA_API_KEY", "VLLM_API_KEY"}, FileAt: "/run/vesta/api.key"}}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}

	spec, _, err := Render(h, c, cookbook.Recipe{ID: "r/x", Engine: "llama-k@ab"})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(config.StateDir(), "run", spec.Container)
	if len(spec.APIKey) != 64 || keyOf(t, filepath.Join(dir, "api.key")) != spec.APIKey {
		t.Fatalf("Spec.APIKey = %q, file holds %q", spec.APIKey, keyOf(t, filepath.Join(dir, "api.key")))
	}
	if got := perm(t, filepath.Join(dir, "api.key")); got != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", got)
	}
	envFile := filepath.Join(dir, "api.env")
	if got, want := perm(t, envFile), os.FileMode(0o600); got != want {
		t.Fatalf("env file mode = %v, want 0600", got)
	}
	if body, want := keyOf(t, envFile), "LLAMA_API_KEY="+spec.APIKey+"\nVLLM_API_KEY="+spec.APIKey; body != want {
		t.Fatalf("env file = %q, want %q", body, want)
	}
	for _, want := range [][]string{
		{"-v", filepath.Join(dir, "api.key") + ":/run/vesta/api.key:ro"},
		{"--env-file", envFile},
	} {
		if i := slices.Index(spec.Argv, want[0]); i < 0 || !slices.Contains(spec.Argv[i:], want[1]) {
			t.Fatalf("argv %q lacks %q", spec.Argv, want)
		}
	}
	// The engine's arguments end with the key's, after the image.
	tail := []string{"-m", "x", "--api-key-file", "/run/vesta/api.key"}
	if !slices.Equal(spec.Argv[len(spec.Argv)-len(tail):], tail) {
		t.Fatalf("argv %q does not end with %q", spec.Argv, tail)
	}
	if slices.ContainsFunc(spec.Argv, func(a string) bool { return strings.Contains(a, spec.APIKey) }) {
		t.Fatalf("the key is on the command line: %q", spec.Argv)
	}
}

// A launch without api_key writes no key file and has no key; one whose api_key is unusable does not render.
func TestRenderWithoutAPIKey(t *testing.T) {
	h := setup(t)
	l := cookbook.Launch{ID: "plain", Image: "img@sha256:ab", Port: 8080}
	c := &cookbook.Catalog{Launches: map[string]cookbook.Launch{l.ID: l}}
	r := cookbook.Recipe{ID: "r/x", Engine: "plain@ab"}
	spec, _, err := Render(h, c, r)
	if err != nil {
		t.Fatal(err)
	}
	if spec.APIKey != "" || slices.Contains(spec.Argv, "--env-file") {
		t.Fatalf("spec = %+v, want no key", spec)
	}
	if _, err := os.Stat(filepath.Join(config.StateDir(), "run", spec.Container)); !os.IsNotExist(err) {
		t.Fatalf("run dir created without a key or config: %v", err)
	}

	l.APIKey = &cookbook.APIKey{Args: []string{"--api-key", "${key}"}}
	c.Launches[l.ID] = l
	if _, _, err := Render(h, c, r); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("err = %v, want the api_key refusal", err)
	}
	l.APIKey = &cookbook.APIKey{Env: []string{"K"}}
	l.Env = map[string]string{"K": "v"}
	c.Launches[l.ID] = l
	if _, _, err := Render(h, c, r); err == nil || !strings.Contains(err.Error(), "also set in env") {
		t.Fatalf("err = %v, want the env clash refused", err)
	}
}
