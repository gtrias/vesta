package cookbook

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// nativeProfileJSON is a native engine profile in the shape the Cookbook's Basalt profiles use.
const nativeProfileJSON = `{
  "id": "basalt-tpl",
  "kind": "host",
  "engine": "basalt",
  "backend": "nvidia",
  "about": "test template",
  "install": "file:///opt/basalt#sha256=00",
  "command": ["/opt/basalt", "serve", "--kv", "${kv}", "--max-context", "${pool}", "--parallel", "${seqs}", "${extra}"],
  "env": {"BASALT_KV": "${kv}"},
  "port": 18101,
  "weights": [{"repo": "ccore/Model", "revision": "` + testRev + `", "at": "models", "layout": "dir", "files": ["m.basalt"]}],
  "defaults": {"ctx": 262144, "seqs": 1, "pool": 262144, "kv": "fp8", "vision": true, "extra": "--fit-max-tokens"}
}`

// templateCatalog loads a cookbook with the native engine profile, one Draft on it with set, and the alias and dialect files.
func templateCatalog(t *testing.T, set string) *Catalog {
	t.Helper()
	c, err := Load(writeTree(t, map[string]string{
		"cards/nvidia/rtx-5090-32gb.json": cardJSON,
		"engines/basalt-tpl.json":         nativeProfileJSON,
		"drafts/nvidia/rtx-5090-32gb/m.basalt.256k.json": `{"model":"m","weights":"ccore/Model@` + testRev +
			`","engine":"basalt-tpl@abc","set":` + set + `,"card":"rtx-5090-32gb","proof":[]}`,
		"vesta/aliases.json":  `{"m": "rtx-5090-32gb/m.basalt.256k"}`,
		"vesta/dialects.json": `{"basalt-tpl": "basalt"}`,
	}), "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoadReadsTemplatesAndRecipeNumbers(t *testing.T) {
	c := templateCatalog(t, `{"ctx": 131072, "pool": 131072}`)
	p, ok := c.Profiles["basalt-tpl"]
	if !ok || p.Defaults["kv"] != "fp8" || p.Defaults["ctx"] != json.Number("262144") {
		t.Fatalf("profile = %+v", p)
	}
	if _, ok := c.Launches["basalt-tpl"]; ok {
		t.Fatal("a template was also loaded as a frozen launch")
	}
	r := c.Recipes[0]
	if r.Set["ctx"] != json.Number("131072") {
		t.Fatalf("set numbers must stay json.Number: %#v", r.Set["ctx"])
	}
	if r.Path != "drafts/nvidia/rtx-5090-32gb/m.basalt.256k.json" {
		t.Fatalf("Path = %q", r.Path)
	}
}

func TestEnginesFileWinsOverLaunchesFile(t *testing.T) {
	frozen := strings.Replace(containerLaunchJSON, `"llama.cpp-test"`, `"basalt-tpl"`, 1)
	c, err := Load(writeTree(t, map[string]string{
		"launches/basalt-tpl.json": frozen,
		"engines/basalt-tpl.json":  nativeProfileJSON,
	}), "registry")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Profiles["basalt-tpl"]; !ok || len(c.Launches) != 0 {
		t.Fatalf("profiles %v, launches %v: want the engines/ template only", c.Profiles, c.Launches)
	}
}

func TestMergeCookbookKindReplacesRegistryKind(t *testing.T) {
	reg := &Catalog{Profiles: map[string]Profile{"x": {ID: "x"}}, Launches: map[string]Launch{"y": {ID: "y"}}}
	cook := &Catalog{Launches: map[string]Launch{"x": {ID: "x"}}, Profiles: map[string]Profile{"y": {ID: "y"}}}
	m := Merge(cook, reg)
	if _, ok := m.Launches["x"]; !ok || len(m.Launches) != 1 {
		t.Fatalf("launches = %v, want x only", m.Launches)
	}
	if _, ok := m.Profiles["y"]; !ok || len(m.Profiles) != 1 {
		t.Fatalf("profiles = %v, want y only", m.Profiles)
	}
}

func TestLaunchRendersNativeProfile(t *testing.T) {
	c := templateCatalog(t, `{"ctx": 196608, "seqs": 2, "pool": 393216, "kv": "int8", "extra": "--fit-max-tokens --slot-full-context"}`)
	o, err := c.Offer("m", []string{"rtx-5090-32gb"})
	if err != nil {
		t.Fatal(err)
	}
	l := o.Launch
	want := []string{"/opt/basalt", "serve", "--kv", "int8", "--max-context", "393216", "--parallel", "2",
		"--fit-max-tokens", "--slot-full-context"}
	if !slices.Equal(l.Command, want) {
		t.Fatalf("command = %q, want %q", l.Command, want)
	}
	if l.Kind != "host" || l.ID != "basalt-tpl" || l.Ctx != 196608 || l.Seqs != 2 || !l.Vision || l.Port != 18101 ||
		l.Env["BASALT_KV"] != "int8" || len(l.Weights) != 1 || l.Weights[0].Files[0] != "m.basalt" {
		t.Fatalf("launch = %+v", l)
	}
}

func TestNativeProfileRendersNeeds(t *testing.T) {
	p := Profile{ID: "host-tpl", Kind: "host", Engine: "basalt",
		Command:  []string{"/opt/basalt", "serve", "--max-context", "${pool}"},
		Defaults: map[string]any{"ctx": json.Number("262144"), "seqs": json.Number("1"), "pool": json.Number("262144")},
		Raw:      map[string]any{"needs": map[string]any{"host_ram_gb": "${pool}", "fast_storage": "nvme"}}}
	r := Recipe{Weights: "ccore/Model@" + testRev, Set: map[string]any{"pool": json.Number("131072")}}
	l, err := p.Render(r, Card{})
	if err != nil {
		t.Fatal(err)
	}
	needs, ok := l.Raw["needs"].(map[string]any)
	if !ok {
		t.Fatalf("launch raw = %#v, want a needs map", l.Raw)
	}
	if needs["host_ram_gb"] != json.Number("131072") || needs["fast_storage"] != "nvme" {
		t.Fatalf("needs = %#v", needs)
	}
}

func TestCheckRecipeOnTemplates(t *testing.T) {
	cases := map[string]string{
		`{"threads": 8}`:             `"threads" is not a setting of basalt-tpl`,
		`{"ctx": 262144, "seqs": 2}`: "exceed pool 262144",
		`{"extra": "--x '"}`:         "no closing quotation",
		`{"kv": {"nested": true}}`:   "is not a string, number, boolean or null",
	}
	for set, want := range cases {
		c := templateCatalog(t, set)
		r := c.Recipes[0]
		pin, err := c.PinOf("basalt-tpl")
		if err != nil {
			t.Fatal(err)
		}
		r.Engine = "basalt-tpl@" + pin[:12]
		msgs := c.CheckRecipe(r)
		if !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, want) }) {
			t.Errorf("set %s: messages %q lack %q", set, msgs, want)
		}
	}
	c := templateCatalog(t, `{}`)
	r := c.Recipes[0]
	pin, _ := c.PinOf("basalt-tpl")
	r.Engine = "basalt-tpl@" + pin[:12]
	if msgs := c.CheckRecipe(r); len(msgs) != 0 {
		t.Fatalf("defaults only: %q, want no problems", msgs)
	}
	r.Weights = "ccore/Other@" + testRev
	if msgs := c.CheckRecipe(r); len(msgs) != 1 || !strings.Contains(msgs[0], "are not basalt-tpl's") {
		t.Fatalf("other weights: %q", msgs)
	}
	p := c.Profiles["basalt-tpl"]
	p.Weights = nil
	c.Profiles["basalt-tpl"] = p
	want := "native engine profile basalt-tpl has no weights"
	if msgs := c.CheckRecipe(r); !slices.ContainsFunc(msgs, func(m string) bool { return m == want }) {
		t.Fatalf("no weights: %q lack %q", msgs, want)
	}
}

// adapterTemplateJSON is a llama.cpp container template that takes a LoRA adapter.
const adapterTemplateJSON = `{
  "id": "llama-tpl",
  "engine": "llama.cpp",
  "backend": "nvidia",
  "image": "llama-server:latest@sha256:abcdef",
  "entrypoint": "/app/llama-server",
  "args": ["-m", "/models/w/${gguf}", "-c", "${ctx}", "${extra}"],
  "port": 8080,
  "weights_at": "/models/w",
  "weights_files": ["${gguf}", "${mmproj}"],
  "adapter_at": "/models/adapter",
  "adapter_args": ["--lora", "${adapter}"],
  "defaults": {"ctx": 65536, "seqs": 1, "gguf": "m-IQ4_NL.gguf", "mmproj": "", "extra": ""}
}`

const loraJSON = `{"weights": "org/lora@` + testRev + `", "path": "lora-F16.gguf"}`

// adapterCatalog loads the adapter template, the frozen container launch and the native engine profile, each with a recipe
// whose adapter is adapter ("" for none).
func adapterCatalog(t *testing.T, adapter string) *Catalog {
	t.Helper()
	field := ""
	if adapter != "" {
		field = `"adapter":` + adapter + `,`
	}
	recipe := func(engine string) string {
		return `{"model":"m","weights":"ccore/Model@` + testRev + `",` + field + `"engine":"` + engine +
			`","set":{},"card":"rtx-5090-32gb","proof":[]}`
	}
	c, err := Load(writeTree(t, map[string]string{
		"cards/nvidia/rtx-5090-32gb.json":         cardJSON,
		"engines/llama-tpl.json":                  adapterTemplateJSON,
		"engines/basalt-tpl.json":                 nativeProfileJSON,
		"launches/llama.cpp-test.json":            containerLaunchJSON,
		"drafts/nvidia/rtx-5090-32gb/tpl.json":    recipe("llama-tpl@abcdef"),
		"drafts/nvidia/rtx-5090-32gb/host.json":   recipe("basalt-tpl@x"),
		"drafts/nvidia/rtx-5090-32gb/frozen.json": recipe("llama.cpp-test@abcdef"),
		"vesta/aliases.json":                      `{}`,
		"vesta/dialects.json":                     `{"llama-tpl": "llamacpp-inkling", "llama.cpp-test": "llamacpp-inkling"}`,
	}), "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func recipeByID(t *testing.T, c *Catalog, id string) Recipe {
	t.Helper()
	for _, r := range c.Recipes {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no recipe %s", id)
	return Recipe{}
}

func TestLaunchAppliesAdapter(t *testing.T) {
	c := adapterCatalog(t, loraJSON)
	r := recipeByID(t, c, "rtx-5090-32gb/tpl")
	l, err := c.Launch(r)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-m", "/models/w/m-IQ4_NL.gguf", "-c", "65536", "--lora", "/models/adapter/lora-F16.gguf"}
	if !slices.Equal(l.Args, want) {
		t.Fatalf("args = %q, want %q", l.Args, want)
	}
	if len(l.Weights) != 2 || l.Weights[0].Repo != "ccore/Model" || !slices.Equal(l.Weights[0].Files, OneOrMany{"m-IQ4_NL.gguf"}) {
		t.Fatalf("weights = %+v, want the recipe's, its files from weights_files, then the adapter's", l.Weights)
	}
	a := l.Weights[1]
	if a.Repo != "org/lora" || a.Revision != testRev || a.At != "/models/adapter" || !slices.Equal(a.Files, OneOrMany{"lora-F16.gguf"}) {
		t.Fatalf("adapter weights = %+v", a)
	}
	if msgs := c.CheckRecipe(r); len(msgs) != 0 {
		t.Fatalf("CheckRecipe = %q, want no problems", msgs)
	}

	plain := adapterCatalog(t, "")
	l, err = plain.Launch(recipeByID(t, plain, "rtx-5090-32gb/tpl"))
	if err != nil || len(l.Weights) != 1 || slices.Contains(l.Args, "--lora") {
		t.Fatalf("no adapter: %+v, %v; want the recipe's weights and no adapter_args", l, err)
	}
}

func TestCheckRecipeRefusesAdapters(t *testing.T) {
	cases := []struct{ adapter, id, want string }{
		{`{"weights": "org/lora", "path": "a.gguf"}`, "rtx-5090-32gb/tpl", "is not org/repo@<40 hex>"},
		{`{"weights": "org/lora@` + testRev + `", "path": "../a.gguf"}`, "rtx-5090-32gb/tpl", "inside the adapter's weights"},
		{`{"weights": "org/lora@` + testRev + `", "path": ""}`, "rtx-5090-32gb/tpl", "inside the adapter's weights"},
		{loraJSON, "rtx-5090-32gb/host", noAdapter},
		{loraJSON, "rtx-5090-32gb/frozen", noAdapter},
	}
	for _, tc := range cases {
		c := adapterCatalog(t, tc.adapter)
		r := recipeByID(t, c, tc.id)
		msgs := c.CheckRecipe(r)
		if !slices.ContainsFunc(msgs, func(m string) bool { return strings.Contains(m, tc.want) }) {
			t.Errorf("%s with %s: messages %q lack %q", tc.id, tc.adapter, msgs, tc.want)
		}
		if _, err := c.Launch(r); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s with %s: Launch err = %v, want %q", tc.id, tc.adapter, err, tc.want)
		}
	}
}

// A profile that declares weights_files must keep one: all of them expanding to "" would make the launch ask for the
// whole revision.
func TestRenderRefusesEmptyWeightsFiles(t *testing.T) {
	var p Profile
	var err error
	if p, err = parseProfile([]byte(adapterTemplateJSON)); err != nil {
		t.Fatal(err)
	}
	p.WeightsFiles = []string{"${mmproj}", "${mmproj}"} // mmproj defaults to ""
	r := Recipe{Weights: "ccore/Model@" + testRev}
	if _, err := p.Render(r, Card{}); err == nil || !strings.Contains(err.Error(), "weights_files") {
		t.Fatalf("Render err = %v, want weights_files refused", err)
	}
	r.Set = map[string]any{"mmproj": "mmproj-F16.gguf"}
	l, err := p.Render(r, Card{})
	if err != nil || !slices.Equal(l.Weights[0].Files, OneOrMany{"mmproj-F16.gguf", "mmproj-F16.gguf"}) {
		t.Fatalf("one file left: %+v, %v", l.Weights, err)
	}
	p.WeightsFiles = nil // none declared is the whole revision, on purpose
	if l, err = p.Render(Recipe{Weights: r.Weights}, Card{}); err != nil || len(l.Weights[0].Files) != 0 {
		t.Fatalf("no weights_files: %+v, %v", l.Weights, err)
	}
}

// A native engine profile has no file to write a config to, so a config in it is refused rather than dropped.
func TestRenderRefusesConfigOnNativeProfile(t *testing.T) {
	p, err := parseProfile([]byte(nativeProfileJSON))
	if err != nil {
		t.Fatal(err)
	}
	p.Config = []string{"a = 1"}
	p.ConfigAt = "/etc/x.conf"
	_, err = p.Render(Recipe{Weights: "ccore/Model@" + testRev}, Card{})
	if err == nil || !strings.Contains(err.Error(), "config") {
		t.Fatalf("Render err = %v, want the config refused", err)
	}
}

// A native engine profile that declares a Capability and a ready probe (an engine with no /v1/models) renders a launch
// that carries both, and its Offer serves that Capability, not chat; an unknown Capability fails the check.
func TestProfileCapabilityReachesTheOffer(t *testing.T) {
	for capability, wantErr := range map[string]string{CapabilityTranscribe: "", "speech": `capability "speech"`} {
		profile := strings.Replace(nativeProfileJSON, `"engine": "basalt",`,
			`"engine": "whisper.cpp", "capability": "`+capability+`", "ready": {"health": "/health", "model": "whisper"},`, 1)
		c, err := Load(writeTree(t, map[string]string{
			"cards/nvidia/rtx-5090-32gb.json": cardJSON,
			"engines/basalt-tpl.json":         profile,
			"drafts/nvidia/rtx-5090-32gb/w.whisper.json": `{"model":"w","weights":"ccore/Model@` + testRev +
				`","engine":"basalt-tpl@abc","set":{},"card":"rtx-5090-32gb","proof":[]}`,
			"vesta/aliases.json":  `{"w": "rtx-5090-32gb/w.whisper"}`,
			"vesta/dialects.json": `{"basalt-tpl": "basalt"}`,
		}), "cookbook")
		if err != nil {
			t.Fatal(err)
		}
		msgs := c.CheckRecipe(c.Recipes[0])
		if wantErr != "" {
			if !strings.Contains(strings.Join(msgs, "\n"), wantErr) { // the draft's pin is also off; not what is tested
				t.Errorf("check = %v, want one saying %q", msgs, wantErr)
			}
			continue
		}
		o, err := c.Offer("w", []string{"rtx-5090-32gb"})
		if err != nil {
			t.Fatal(err)
		}
		if o.Capability() != CapabilityTranscribe || o.Chats() || o.Launch.Ready == nil || o.Launch.Ready.Health != "/health" {
			t.Errorf("offer: Capability %q, Chats %v, Ready %+v", o.Capability(), o.Chats(), o.Launch.Ready)
		}
	}
}
