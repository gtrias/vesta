package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/install"
)

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fixture builds a one-recipe cookbook under a temp dir with the given dialects file body, points
// XDG_CONFIG_HOME at a host.json that uses it, and returns the cookbook directory.
func fixture(t *testing.T, dialects string) string {
	t.Helper()
	root := t.TempDir()
	cook := filepath.Join(root, "cookbook")
	reg := filepath.Join(root, "registry")
	if err := os.MkdirAll(reg, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(cook, "cards/nvidia/rtx.json"),
		`{"id":"rtx","name":"RTX","vendor":"nvidia","backend":"nvidia","vram_gb":32}`)
	writeFile(t, filepath.Join(cook, "launches/l.json"),
		`{"id":"l","engine":"llama.cpp","image":"img:latest@sha256:abc123","entrypoint":"/app/llama-server","port":8080,"ctx":1,"seqs":1,"vision":false,"backend":"nvidia"}`)
	writeFile(t, filepath.Join(cook, "drafts/nvidia/rtx/m.l.json"),
		`{"model":"m","weights":"org/repo@`+strings.Repeat("a", 40)+`","engine":"l@abc123","set":{},"card":"rtx","proof":[]}`)
	writeFile(t, filepath.Join(cook, "vesta/dialects.json"), dialects)
	host := `{"name":"n","executor":"berth","cards":["rtx"],"cookbook":"` + cook + `","registry":"` + reg +
		`","store":"` + root + `","listen":["127.0.0.1:7700"]}`
	writeFile(t, filepath.Join(root, "config", "vesta", "host.json"), host)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("HOME", root) // no omp data of the real home
	return cook
}

func TestCookbookCheckOK(t *testing.T) {
	fixture(t, `{"l": "basalt"}`)
	var out bytes.Buffer
	if err := cookbookCheck(&out); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "ok    cookbook: 1 recipe\n1 ok, 0 warn, 0 error\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A launch with no entry in dialects.json and no built-in default is a warning, not an error: it answers, untranslated.
func TestCookbookCheckWarnsOfALaunchWithoutADialect(t *testing.T) {
	fixture(t, `{}`)
	var out bytes.Buffer
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("a missing dialect fails the check: %v", err)
	}
	want := "ok    cookbook: 1 recipe\nwarn  dialect: launch l (rtx/m.l): reasoning effort is not translated, " +
		"requests go to the engine as sent; add the launch to vesta/dialects.json to translate it\n1 ok, 1 warn, 0 error\n"
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

func TestCookbookCheckReportsProblems(t *testing.T) {
	fixture(t, `{"l": "nope"}`)
	var out bytes.Buffer
	err := cookbookCheck(&out)
	if err == nil {
		t.Fatal("unknown dialect: want error")
	}
	if !strings.HasPrefix(out.String(), "error cookbook: ") || !strings.Contains(out.String(), "unknown dialect") || !strings.HasSuffix(out.String(), "\n0 ok, 0 warn, 1 error\n") {
		t.Fatalf("output lacks the problem or the summary: %q", out.String())
	}
	if err.Error() != "cookbook check: 1 error" {
		t.Fatalf("err = %v, want %q", err, "cookbook check: 1 error")
	}
}

func TestCookbookCheckHonorsJSON(t *testing.T) {
	t.Cleanup(func() { jsonOut = false })
	fixture(t, `{"l": "basalt"}`)
	var out, errb bytes.Buffer
	if err := run([]string{"cookbook", "check", "--json"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	// The shape host check and clients check share: {ok, findings: [{level, check, message}]}, plus the recipe count.
	type finding struct{ Level, Check, Message string }
	var ok struct {
		OK       bool
		Recipes  int
		Findings []finding
	}
	if err := json.Unmarshal(out.Bytes(), &ok); err != nil || !ok.OK || ok.Recipes != 1 ||
		!slices.Equal(ok.Findings, []finding{{"ok", "cookbook", "1 recipe"}}) {
		t.Fatalf("output %q: %+v, %v; want ok with 1 recipe and its ok finding", out.String(), ok, err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &keys); err != nil || len(keys) != 3 {
		t.Fatalf("output %q has keys %v, want exactly ok, recipes and findings", out.String(), keys)
	}

	fixture(t, `{"l": "nope"}`)
	out.Reset()
	err := run([]string{"--json", "cookbook", "check"}, &out, &errb)
	if err == nil || errors.Is(err, errUsage) {
		t.Fatalf("err = %v, want a failure that is not a usage error", err)
	}
	var bad struct {
		OK       bool
		Findings []finding
	}
	if err := json.Unmarshal(out.Bytes(), &bad); err != nil || bad.OK || len(bad.Findings) != 1 ||
		bad.Findings[0].Level != "error" || bad.Findings[0].Check != "cookbook" || !strings.Contains(bad.Findings[0].Message, "unknown dialect") {
		t.Fatalf("output %q: %+v, %v; want the problem as an error finding", out.String(), bad, err)
	}
}

func TestCookbookCheckReportsUnknownDialect(t *testing.T) {
	fixture(t, `{"l": "nope"}`)
	var out bytes.Buffer
	if err := cookbookCheck(&out); err == nil || !strings.Contains(out.String(), "unknown dialect") {
		t.Fatalf("err = %v, output %q; want unknown dialect reported", err, out.String())
	}
}

func TestCookbookRenderTemplate(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	writeFile(t, filepath.Join(cook, "engines/tpl.json"), `{"id":"tpl","engine":"vllm","image":"vllm@sha256:feed",`+
		`"entrypoint":"vllm","args":["serve","--max-model-len","${ctx}","${extra}"],"port":8000,`+
		`"weights_at":"/models/${name}","defaults":{"ctx":4096,"seqs":1,"extra":""}}`)
	writeFile(t, filepath.Join(cook, "drafts/nvidia/rtx/m.vllm.8k.json"), `{"model":"m","weights":"org/repo@`+
		strings.Repeat("a", 40)+`","engine":"tpl@feed","set":{"ctx":8192,"extra":"--enforce-eager"},"card":"rtx","proof":[]}`)
	var out bytes.Buffer
	if err := runCookbook([]string{"render", "rtx/m.vllm.8k"}, &out); err != nil {
		t.Fatal(err)
	}
	var l cookbook.Launch
	if err := json.Unmarshal(out.Bytes(), &l); err != nil {
		t.Fatalf("%v in %s", err, out.String())
	}
	want := []string{"serve", "--max-model-len", "8192", "--enforce-eager"}
	if !slices.Equal(l.Args, want) || l.Ctx != 8192 || len(l.Weights) != 1 || l.Weights[0].At != "/models/repo-aaaaaaaa" {
		t.Fatalf("rendered %s", out.String())
	}
}

func TestCookbookPin(t *testing.T) {
	fixture(t, `{"l": "basalt"}`)
	var out bytes.Buffer
	if err := runCookbook([]string{"pin", "l"}, &out); err != nil || out.String() != "abc123\n" {
		t.Fatalf("pin l = %q, %v; want the image digest", out.String(), err)
	}
	if err := runCookbook([]string{"pin", "nope"}, &out); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("pin nope: err = %v", err)
	}
}

// evalNix evaluates every package to out; available false is a Host without Nix.
type evalNix struct {
	out       string
	available bool
}

func (f evalNix) Available(context.Context) error {
	if !f.available {
		return install.ErrNoNix
	}
	return nil
}
func (evalNix) Build(context.Context, string, string, string, io.Writer) (string, error) {
	return "", errors.New("no build in a test")
}
func (f evalNix) Eval(context.Context, string, string) (string, error) { return f.out, nil }

func TestCookbookNixPinAndCheck(t *testing.T) {
	cook := fixture(t, `{"l": "basalt", "s": "vllm-qwen3"}`)
	const old, built = "/nix/store/aaaa-strata", "/nix/store/bbbb-strata"
	launch := filepath.Join(cook, "launches/strata.json")
	writeFile(t, launch, "{\n  \"id\": \"s\",\n  \"kind\": \"host\",\n  \"command\": [\"${nix}/bin/x\"],\n"+
		"  \"install\": \"nix:"+old+"\",\n  \"nix\": {\"package\": \"strata\"},\n  \"port\": 8080\n}\n")
	setNix := func(f evalNix) {
		prev := cookbookNix
		cookbookNix = f
		t.Cleanup(func() { cookbookNix = prev })
	}

	var out bytes.Buffer
	setNix(evalNix{out: built, available: true})
	if err := cookbookCheck(&out); err == nil || !strings.Contains(out.String(), "launch s: package strata is "+built) {
		t.Fatalf("check = %v, %q", err, out.String())
	}
	out.Reset()
	setNix(evalNix{out: built, available: false})
	if err := cookbookCheck(&out); err != nil || !strings.Contains(out.String(), "warn  nix: Nix launches not checked") || !strings.HasSuffix(out.String(), "1 ok, 1 warn, 0 error\n") {
		t.Fatalf("check without Nix = %v, %q", err, out.String())
	}

	setNix(evalNix{out: built, available: true})
	out.Reset()
	if err := runCookbook([]string{"pin", "s"}, &out); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(launch)
	if !strings.Contains(string(b), `"install": "nix:`+built+`",`+"\n  \"nix\"") {
		t.Fatalf("launch file after pin:\n%s", b)
	}
	_, _, cat, err := mergedCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if pin, _ := cat.PinOf("s"); out.String() != pin+"\n" {
		t.Fatalf("pin printed %q, the launch pins %q", out.String(), pin)
	}
	out.Reset()
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("check after pin = %v, %q", err, out.String())
	}
}

// omp's data on the Host: a model cache that lacks a Plan's model, and no usage readings.
func writeOmpModelsDB(t *testing.T, home string) {
	t.Helper()
	p := filepath.Join(home, ".omp", "agent", "models.db")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE model_cache (provider_id TEXT NOT NULL, materialization_policy TEXT NOT NULL DEFAULT '', models TEXT NOT NULL,
			PRIMARY KEY (provider_id, materialization_policy))`,
		`INSERT INTO model_cache (provider_id, models) VALUES ('anthropic', '[{"id":"claude-opus-5-5"}]')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCookbookCheckWarnsAboutWhatOmpCannotResolve(t *testing.T) {
	t.Cleanup(func() { jsonOut = false })
	cook := fixture(t, `{"l": "basalt"}`)
	writeFile(t, filepath.Join(cook, "vesta/plans.json"),
		`{"max":{"provider":"anthropic","kind":"subscription","models":["claude-opus-5-5","claude-ghost-9"],"harnesses":["omp"]}}`)
	writeFile(t, filepath.Join(cook, "vesta/pools.json"),
		`{"default":[{"plan":"max","model":"claude-opus-5-5"},{"plan":"max","model":"claude-ghost-9"}]}`)
	writeFile(t, filepath.Join(cook, "vesta/roles.json"), `{"omp":{"default":"default"}}`)

	// Without omp on the Host nothing is warned about, and the check passes.
	var out bytes.Buffer
	if err := cookbookCheck(&out); err != nil || strings.Contains(out.String(), "warn ") {
		t.Fatalf("no omp: err %v, output %q", err, out.String())
	}

	writeOmpModelsDB(t, filepath.Dir(cook))
	out.Reset()
	if err := cookbookCheck(&out); err != nil {
		t.Fatalf("warnings failed the check: %v\n%s", err, out.String())
	}
	for _, want := range []string{
		"warn  omp: plan \"max\": model anthropic/claude-ghost-9 is not in omp's model cache",
		"warn  omp: pool \"default\" member max:claude-ghost-9 (omp Role default): no saved Audition",
		"ok    cookbook: 1 recipe\n",
		"\n1 ok, 2 warn, 0 error\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "max:claude-opus-5-5") {
		t.Errorf("the Pool's first member needs no Audition:\n%s", out.String())
	}

	out.Reset()
	if err := run([]string{"cookbook", "check", "--json"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var rep struct {
		OK       bool
		Findings []struct{ Level, Check string }
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || !rep.OK || len(rep.Findings) != 3 {
		t.Fatalf("output %q: %+v, %v; want ok with the ok finding and two warnings", out.String(), rep, err)
	}
	for _, f := range rep.Findings[1:] {
		if f.Level != "warn" || f.Check != "omp" {
			t.Errorf("finding %+v, want a warn of check omp", f)
		}
	}
}
