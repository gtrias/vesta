package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/discover"
)

func yes() *bool { b := true; return &b }
func no() *bool  { b := false; return &b }

func modelsReply() control.ModelsReply {
	return control.ModelsReply{
		Hosts: []discover.Host{
			{Name: "alpaca", Local: true, Status: "ok"},
			{Name: "vicuna", Status: "ok"},
			{Name: "guanaco", Status: "unreachable"},
			{Name: "oldbox", Status: "ok"},
		},
		Models: []discover.Model{
			{ID: "qwen4", Recipes: []discover.Recipe{
				{Name: "qwen4-35b-a3b.llama.cpp", Card: "rtx-5090-32gb", Host: "alpaca", Local: true, Alias: "qwen4",
					Aliases: []string{"qwen4", "q4"}, State: "ready", Installed: yes()},
				{Name: "qwen4-35b-a3b.llama.cpp", Card: "rtx-3090-24gb", Host: "vicuna", Alias: "qwen4-3090",
					Aliases: []string{"qwen4-3090"}, Installed: no(), Short: "not installed on vicuna: run vesta install qwen4-35b-a3b.llama.cpp"},
				{Name: "qwen4-35b-a3b.llama.cpp", Card: "rtx-4060-laptop-8gb", Host: "guanaco", Alias: "qwen4-4060", Installed: yes()},
				{Name: "qwen4-35b-a3b.llama.cpp", Card: "rtx-2060-6gb", Host: "oldbox", Alias: "qwen4-2060"}, // sent no state
			}},
			{ID: "big", Recipes: []discover.Recipe{
				// A RAM shortfall does not hide that it is installed.
				{Name: "big.sglang.256k", Card: "rtx-5090-32gb", Host: "alpaca", Local: true, Installed: yes(),
					Short: "needs 55 GiB RAM; alpaca has 31.3 GiB", State: "stopped"},
				{Name: "big.vllm.64k", Card: "rtx-5090-32gb", Host: "alpaca", Local: true, Installed: yes()},
			}},
		},
	}
}

func TestModelRowsInstalledAndRunning(t *testing.T) {
	rows := modelRows(modelsReply(), false, "")
	got := make([]string, len(rows))
	for i, r := range rows {
		got[i] = strings.Join([]string{r.Host, cmpOrDash(strings.Join(r.Aliases, ",")), r.Recipe, r.Installed, cmpOrDash(r.Running), r.Note}, "|")
	}
	want := []string{
		"alpaca|qwen4,q4|qwen4-35b-a3b.llama.cpp|yes|ready|",
		"alpaca|-|big.sglang.256k|yes|-|needs 55 GiB RAM; alpaca has 31.3 GiB",
		"alpaca|-|big.vllm.64k|yes|-|",
		"vicuna|qwen4-3090|qwen4-35b-a3b.llama.cpp|no|-|not installed on vicuna: run vesta install --host vicuna qwen4-35b-a3b.llama.cpp",
		"guanaco|qwen4-4060|qwen4-35b-a3b.llama.cpp|unknown|-|host unreachable",
		"oldbox|qwen4-2060|qwen4-35b-a3b.llama.cpp|unknown|-|",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func cmpOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func TestModelRowsHereAndPattern(t *testing.T) {
	if rows := modelRows(modelsReply(), true, ""); len(rows) != 3 {
		t.Fatalf("--here gave %d rows, want 3", len(rows))
	}
	rows := modelRows(modelsReply(), false, "3090")
	if len(rows) != 1 || rows[0].Host != "vicuna" {
		t.Fatalf("pattern 3090 = %+v, want the vicuna row", rows)
	}
}

func TestRunModelsPrintsTableAndJSON(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /models": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(modelsReply()) },
	})
	var out bytes.Buffer
	if err := runModels([]string{"--here"}, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	// Four lines: the header, the running row, and the RAM-short row with its note under it, then the plain row.
	if len(lines) != 5 || strings.Fields(lines[0])[0] != "ALIASES" || !strings.Contains(lines[1], "qwen4") ||
		!strings.Contains(lines[1], "qwen4,q4") || !strings.Contains(lines[1], "ready") ||
		strings.TrimSpace(lines[3]) != "needs 55 GiB RAM; alpaca has 31.3 GiB" {
		t.Fatalf("models --here =\n%s", out.String())
	}

	jsonOut = true
	t.Cleanup(func() { jsonOut = false })
	out.Reset()
	if err := runModels([]string{"--here"}, &out); err != nil {
		t.Fatal(err)
	}
	var rows []modelRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 3 {
		t.Fatalf("models --json = %q (%v), want 3 rows", out.String(), err)
	}
}

func TestModelRowsAliasesAreNeverNil(t *testing.T) {
	for _, r := range modelRows(modelsReply(), false, "big.vllm") {
		if r.Aliases == nil {
			t.Fatalf("%s has nil Aliases, --json would print null", r.Recipe)
		}
	}
}

func TestRunModelsRejectsExtraArgs(t *testing.T) {
	for _, args := range [][]string{{"a", "b"}, {"--bogus"}} {
		if err := runModels(args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Fatalf("runModels(%v) = %v, want errUsage", args, err)
		}
	}
}

func TestSuggest(t *testing.T) {
	names := []string{"caveling", "inkling", "inkling-pi", "qwen4", "qwen3.8-27b.vllm.150k", "qwen3.8-27b.vllm.256k", "oculus", "q4"}
	for _, tc := range []struct {
		typed string
		want  []string
	}{
		{"qwen", []string{"qwen4", "qwen3.8-27b.vllm.150k", "qwen3.8-27b.vllm.256k"}}, // prefix; the shortest first
		{"inklng", []string{"inkling"}},                                               // a typo; a prefix of none
		{"ocullus", []string{"oculus"}},
		{"q5", []string{"q4"}},                           // a second alias of a recipe is suggested as well
		{"vllm.150k", []string{"qwen3.8-27b.vllm.150k"}}, // contained
		{"zzzzzz", nil},
		{"qwen4", nil}, // the name itself is not a suggestion, and nothing else is close
	} {
		if got := suggest(tc.typed, names); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("suggest(%q) = %v, want %v", tc.typed, got, tc.want)
		}
	}
}

func TestWithHintAddsSuggestionsToUnknownName(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /models": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(modelsReply()) },
	})
	err := withHint(errors.New(`no recipe "qwen"`), "qwen")
	if err == nil || err.Error() != `no recipe "qwen"; did you mean qwen4, qwen4-35b-a3b.llama.cpp?` {
		t.Fatalf("withHint = %v", err)
	}
	other := errors.New(`no recipe: "qwen" runs on card rtx-3090-24gb, not on this host`)
	if got := withHint(other, "qwen"); got != other {
		t.Fatalf("withHint changed a different error: %v", got)
	}
}

// A row's note goes under it, and the usual not-installed note, which INSTALLED = no already says, once under the table.
func TestPrintModelsPutsNotesUnderRowsAndExplainsNotInstalledOnce(t *testing.T) {
	var out bytes.Buffer
	if err := printModels(&out, modelRows(modelsReply(), false, "")); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if n := strings.Count(got, "not installed on"); n != 0 {
		t.Errorf("the not-installed note is repeated %d times:\n%s", n, got)
	}
	for _, want := range []string{"needs 55 GiB RAM; alpaca has 31.3 GiB", "host unreachable", "INSTALLED no: fetch it with vesta install RECIPE"} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	for _, l := range strings.Split(got, "\n") {
		if l != strings.TrimRight(l, " ") || len([]rune(l)) > maxCols {
			t.Errorf("line %q has trailing blanks or passes %d columns", l, maxCols)
		}
	}
}
