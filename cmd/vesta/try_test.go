package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/install"
)

// starterFixture is fixture with one proven recipe of 4 GiB on the card, a launch that says so, and an installable
// container image (docker present). It returns the Cookbook's directory.
func starterFixture(t *testing.T, tps float64) string {
	t.Helper()
	cook := aliasFixture(t)
	prev := starterEnv
	starterEnv = func() (bool, bool) { return true, false }
	t.Cleanup(func() { starterEnv = prev })
	l := `{"id":"l","engine":"llama.cpp","image":"img:latest@sha256:abc123","entrypoint":"/app/llama-server","port":8080,"ctx":1,"seqs":1,` +
		`"vision":false,"backend":"nvidia","needs":{"host_ram_gb":1,"disk_gb":4},"weights":[{"repo":"org/repo","revision":"` +
		strings.Repeat("a", 40) + `","at":"/m","layout":"dir","files":""}]}`
	writeFile(t, filepath.Join(cook, "launches/l.json"), l)
	proof, _ := json.Marshal([]map[string]any{{"at": "2026-12-01", "on": "owner", "gates": "load chat tools", "tps": tps}})
	writeFile(t, filepath.Join(cook, "recipes/nvidia/rtx/m.l.json"),
		`{"model":"m","weights":"org/repo@`+strings.Repeat("a", 40)+`","engine":"l@abc123","set":{},"card":"rtx","proof":`+string(proof)+`}`)
	writeFile(t, filepath.Join(cook, "vesta/dialects.json"), `{"l":"basalt"}`)
	return cook
}

func TestSuggestListsTheProvenRecipe(t *testing.T) {
	starterFixture(t, 55)
	var out bytes.Buffer
	if err := runSuggest(nil, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"rtx/m.l", "55", "4.0 GiB", "vesta try"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in\n%s", want, out.String())
		}
	}
}

func TestSuggestSaysWhyNothingQualifies(t *testing.T) {
	starterFixture(t, 12) // under 20 tok/s
	var out bytes.Buffer
	if err := runSuggest([]string{"--all"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"No recipe qualifies", "closest: rtx/m.l", "under 20 tok/s"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runSuggest([]string{"--max-download", "nonsense"}, &out); err == nil {
		t.Fatal("a bad --max-download was accepted")
	}
}

func TestSuggestStarterJSONGoesFirst(t *testing.T) {
	cook := starterFixture(t, 55)
	writeFile(t, filepath.Join(cook, "vesta/starter.json"), `["m"]`)
	jsonOut = true
	t.Cleanup(func() { jsonOut = false })
	var out bytes.Buffer
	if err := runSuggest(nil, &out); err != nil {
		t.Fatal(err)
	}
	var got suggestion
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Picks) != 1 || !got.Picks[0].Pinned {
		t.Fatalf("%v: %s", err, out.String())
	}
	writeFile(t, filepath.Join(cook, "vesta/starter.json"), `{"m":1}`)
	if err := runSuggest(nil, &out); err == nil || !strings.Contains(err.Error(), "list of model names") {
		t.Fatalf("a starter.json that is not a list: %v", err)
	}
}

// try with no argument takes the suggestion: it installs, makes the alias, starts it and sends one request.
func TestTryRunsTheWholeFirstRun(t *testing.T) {
	cook := starterFixture(t, 55)
	ep := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sekret" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "m" {
			http.NotFound(w, r)
			return
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":" Hello, I run here. "}}],"usage":{"completion_tokens":50}}`))
	}))
	defer ep.Close()
	writeFile(t, filepath.Join(config.ConfigDir(), "host.json"), strings.Replace(mustRead(t, config.DefaultPath()),
		`"127.0.0.1:7700"`, `"`+strings.TrimPrefix(ep.URL, "http://")+`"`, 1))
	writeFile(t, clients.KeyPath(config.ConfigDir(), "try"), "sekret\n")

	var posted, upped atomic.Value
	prev := installPoll
	installPoll = time.Millisecond
	t.Cleanup(func() { installPoll = prev })
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /install": func(w http.ResponseWriter, r *http.Request) {
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			posted.Store(m["model"])
			_ = json.NewEncoder(w).Encode(install.Status{Phase: install.PhaseBuilding})
		},
		"GET /install": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"phase": install.PhaseDone, "log": "pulled\n", "offset": 7})
		},
		"POST /up": func(w http.ResponseWriter, r *http.Request) {
			var m map[string]any
			_ = json.NewDecoder(r.Body).Decode(&m)
			upped.Store(m["model"])
			_ = json.NewEncoder(w).Encode(deploy.Status{Name: "rtx/m.l", URL: "http://x", Served: "m"})
		},
	})
	var out bytes.Buffer
	if err := runTry(nil, &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if posted.Load() != "rtx/m.l" || upped.Load() != "rtx/m.l" {
		t.Fatalf("installed %v, started %v", posted.Load(), upped.Load())
	}
	for _, want := range []string{"trying rtx/m.l", "Hello, I run here.", "50 tokens", "tok/s", "as m"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in\n%s", want, out.String())
		}
	}
	if b, err := os.ReadFile(filepath.Join(cook, "vesta/aliases.json")); err != nil || !strings.Contains(string(b), `"m": "rtx/m.l"`) {
		t.Fatalf("alias not written: %v %s", err, b)
	}
}

func TestTryWithNothingToTrySaysWhy(t *testing.T) {
	starterFixture(t, 5)
	err := runTry(nil, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no recipe qualifies") || !strings.Contains(err.Error(), "closest: rtx/m.l") {
		t.Fatalf("err = %v", err)
	}
}

func TestAskRetriesWhileTheAliasIsUnknown(t *testing.T) {
	var n atomic.Int32
	ep := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) < 2 {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"","reasoning_content":"thinking out loud"}}],"usage":{"completion_tokens":4}}`))
	}))
	defer ep.Close()
	rep, err := askWithRetry(ep.URL+"/v1", "k", "m", 5*time.Second)
	if err != nil || rep.Answer != "thinking out loud" || n.Load() != 2 {
		t.Fatalf("%+v %v after %d asks", rep, err, n.Load())
	}
	if _, err := askWithRetry(ep.URL+"/v1", "k", "m", 0); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
