package cookbook

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSubstituteFollowsStringTemplate(t *testing.T) {
	values := map[string]string{"ctx": "65536", "name": "Model-4f0da7ac", "a_1": "x"}
	ok := map[string]string{
		"--ctx=${ctx}":       "--ctx=65536",
		"/models/$name/w":    "/models/Model-4f0da7ac/w",
		"$$5 and $${ctx}":    "$5 and ${ctx}",
		"${a_1}${CTX}":       "x65536",
		"no placeholders":    "no placeholders",
		"${ctx}${ctx}-$a_1.": "6553665536-x.",
	}
	values["CTX"] = values["ctx"]
	for in, want := range ok {
		got, err := substitute(in, values)
		if err != nil || got != want {
			t.Errorf("substitute(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"${nope}", "$nope", "cost $", "${ctx", "$ 5"} {
		if got, err := substitute(bad, values); err == nil {
			t.Errorf("substitute(%q) = %q, want an error", bad, got)
		}
	}
}

func TestShellSplitFollowsShlex(t *testing.T) {
	cases := map[string][]string{
		"":                                  nil,
		"  \t ":                             nil,
		"--max-num-seqs 8  --enforce-eager": {"--max-num-seqs", "8", "--enforce-eager"},
		`--override '{"max_new_tokens": null}' --x`: {"--override", `{"max_new_tokens": null}`, "--x"},
		`--kw "{\"a\": \"b c\"}"`:                   {"--kw", `{"a": "b c"}`},
		`a\ b c`:                                    {"a b", "c"},
		`''`:                                        {""},
		`"x\$y\\z"`:                                 {`x\$y\z`},
		`pre'quoted part'post`:                      {"prequoted partpost"},
	}
	for in, want := range cases {
		got, err := shellSplit(in)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("shellSplit(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{`'open`, `"open`, `trailing\`} {
		if got, err := shellSplit(bad); err == nil {
			t.Errorf("shellSplit(%q) = %q, want an error", bad, got)
		}
	}
}

func TestExpandArgsSplitsOnlyWholeSettings(t *testing.T) {
	values := map[string]string{"extra": `--a 1 --b 'c d'`, "name": "x y", "empty": ""}
	got, err := expandArgs([]string{"--m", "${extra}", "/models/${name}", "${empty}", "--z"}, values)
	want := []string{"--m", "--a", "1", "--b", "c d", "/models/x y", "--z"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("expandArgs = %q, %v; want %q", got, err, want)
	}
}

func TestTemplateValuesAddLabPyValues(t *testing.T) {
	weights := "org/Qwen3.8-27B@" + strings.Repeat("ab", 20)
	s := map[string]any{"ctx": json.Number("65536"), "seqs": json.Number("2"), "vision": true, "tools": nil,
		"draft": "mtp", "pool": json.Number("0"), "mem": json.Number("0.92")}
	v, err := templateValues(s, weights)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"ctx": "65536", "seqs": "2", "vision": "true", "tools": "None", "mem": "0.92",
		"name": "Qwen3.8-27B-abababab", "cache_tokens": "133120", "draft_block": "{draft_mode: mtp}"}
	for k, w := range want {
		if v[k] != w {
			t.Errorf("%s = %q, want %q", k, v[k], w)
		}
	}
	s["pool"], s["draft"] = json.Number("200000"), "none"
	if v, err = templateValues(s, weights); err != nil || v["cache_tokens"] != "200000" || v["draft_block"] != "{}" {
		t.Errorf("with a pool: cache_tokens %q, draft_block %q, %v", v["cache_tokens"], v["draft_block"], err)
	}
	if _, err := templateValues(map[string]any{"seqs": json.Number("1")}, weights); err == nil {
		t.Error("no ctx: want an error")
	}
}
