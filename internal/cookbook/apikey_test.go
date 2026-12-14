package cookbook

import (
	"slices"
	"strings"
	"testing"
)

func TestAPIKeyCheck(t *testing.T) {
	file := []string{"--api-key-file", KeyFilePlaceholder}
	cases := []struct {
		name string
		kind string
		key  *APIKey
		want string // "" is valid; else a part of the error
	}{
		{"none", "host", nil, ""},
		{"host file", "host", &APIKey{Args: file}, ""},
		{"host env", "host", &APIKey{Env: []string{"STRATA_API_KEY"}}, ""},
		{"container file", "", &APIKey{Args: file, FileAt: "/run/vesta/api.key"}, ""},
		{"container env", "", &APIKey{Env: []string{"VLLM_API_KEY"}}, ""},
		{"empty", "host", &APIKey{}, "neither args nor env"},
		{"key itself in an argument", "host", &APIKey{Args: []string{"--api-key", "${key}"}}, "only ${key_file}"},
		{"other placeholder", "", &APIKey{Args: []string{"${kv}"}, FileAt: "/k"}, "only ${key_file}"},
		{"bad variable name", "", &APIKey{Env: []string{"A=B"}}, "not a variable name"},
		{"container file without file_at", "", &APIKey{Args: file}, "file_at"},
		{"container file_at relative", "", &APIKey{Args: file, FileAt: "key"}, "file_at"},
		{"host file_at", "host", &APIKey{Args: file, FileAt: "/k"}, "file_at"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.key.Check(tc.kind)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Check = %v, want %q", err, tc.want)
			}
		})
	}
}

// A profile's api_key reaches the launch unexpanded, on a native profile; a bad one is refused when the recipe renders.
func TestProfileRenderCarriesAPIKey(t *testing.T) {
	p, err := parseProfile([]byte(strings.Replace(nativeProfileJSON, `"port": 18101,`,
		`"port": 18101, "api_key": {"args": ["--api-key-file", "${key_file}"], "env": ["BASALT_KEY"]},`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	r := Recipe{ID: "rtx-5090-32gb/m.basalt.256k", Weights: "ccore/Model@" + testRev, Card: "rtx-5090-32gb"}
	l, err := p.Render(r, Card{})
	if err != nil {
		t.Fatal(err)
	}
	if l.APIKey == nil || !slices.Equal(l.APIKey.Args, []string{"--api-key-file", KeyFilePlaceholder}) ||
		!slices.Equal(l.APIKey.Env, []string{"BASALT_KEY"}) {
		t.Fatalf("APIKey = %+v", l.APIKey)
	}
	if slices.Contains(l.Command, KeyFilePlaceholder) {
		t.Fatalf("Command %v holds the key args: launch.Render adds them", l.Command)
	}

	p.APIKey.Args = []string{"--api-key", "${key}"}
	if _, err := p.Render(r, Card{}); err == nil || !strings.Contains(err.Error(), "api_key") {
		t.Fatalf("err = %v, want the api_key refusal", err)
	}
}

// A profile that says nothing about a key starts its engine open, and its launch still pins the same.
func TestProfileWithoutAPIKeyHasNone(t *testing.T) {
	p, err := parseProfile([]byte(nativeProfileJSON))
	if err != nil {
		t.Fatal(err)
	}
	l, err := p.Render(Recipe{ID: "rtx-5090-32gb/m.basalt.256k", Weights: "ccore/Model@" + testRev}, Card{})
	if err != nil || l.APIKey != nil {
		t.Fatalf("APIKey = %+v, err %v; want none", l.APIKey, err)
	}
}
