package draft

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

var cards = []string{cookbooktest.Card}

func num(s string) json.Number { return json.Number(s) }

// shorter asks for two slots of 131072 tokens with an int8 KV cache, keeping vision and extra at their defaults.
func shorter() Request {
	return Request{Base: cookbooktest.BaseID, Values: map[string]any{
		"ctx": num("131072"), "seqs": num("2"), "pool": num("262144.0"), "kv": "int8", "vision": false, "extra": "--fit",
	}}
}

func TestBuildKeepsOnlyChangedSettings(t *testing.T) {
	f := cookbooktest.New(t)
	c := f.Catalog(t)
	p, err := Build(c, cards, shorter())
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != cookbooktest.Card+"/m.fake.128k" || p.Path != "drafts/nvidia/"+cookbooktest.Card+"/m.fake.128k.json" {
		t.Fatalf("id %q, path %q", p.ID, p.Path)
	}
	pin, _ := c.PinOf(cookbooktest.Profile)
	want := `{"model":"m","weights":"` + cookbooktest.Weights + `","engine":"` + cookbooktest.Profile + "@" + pin[:12] +
		`","set":{"ctx":131072,"kv":"int8","seqs":2},"card":"` + cookbooktest.Card + `","proof":[]}` + "\n"
	if string(p.File) != want {
		t.Fatalf("file\n got %s\nwant %s", p.File, want)
	}
	cmd := []string{"/bin/fake", "serve", "--max-context", "262144", "--parallel", "2", "--kv", "int8", "--fit"}
	if !slices.Equal(p.Launch.Command, cmd) || p.Launch.Ctx != 131072 || p.Exists || p.Conflict != "" {
		t.Fatalf("plan = %+v", p)
	}
}

func TestBuildRefuses(t *testing.T) {
	f := cookbooktest.New(t)
	c := f.Catalog(t)
	cases := map[string]Request{
		"unknown setting":     {Base: cookbooktest.BaseID, Values: map[string]any{"threads": num("8")}},
		"bad variant":         {Base: cookbooktest.BaseID, Variant: "Has Spaces"},
		"unknown base":        {Base: "nope"},
		"slots exceed pool":   {Base: cookbooktest.BaseID, Values: map[string]any{"seqs": num("2")}},
		"unparsable argument": {Base: cookbooktest.BaseID, Values: map[string]any{"extra": "--x '"}},
	}
	for name, req := range cases {
		if _, err := Build(c, cards, req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

// TestBuildRefusesFlagsOnANativeCommand: a value that is split into words on a native engine must not move its
// listen address, serve files or override a flag the profile fixes; a legitimate extra flag still goes through.
func TestBuildRefusesFlagsOnANativeCommand(t *testing.T) {
	f := cookbooktest.New(t)
	c := f.Catalog(t)
	build := func(k string, v any) (Plan, error) {
		return Build(c, cards, Request{Base: cookbooktest.BaseID, Values: map[string]any{k: v}})
	}
	p, err := build("extra", "--threads 8")
	if err != nil {
		t.Fatalf("a legitimate extra: %v", err)
	}
	if got := strings.Join(p.Launch.Command[len(p.Launch.Command)-2:], " "); got != "--threads 8" {
		t.Fatalf("command ends %q", got)
	}
	refused := []struct {
		key   string
		value any
		names string
	}{
		{"extra", "--host 0.0.0.0 --image-dir / --cors-origin *", "--host"},
		{"extra", "--host 0.0.0.0 --image-dir / --cors-origin *", "--image-dir"},
		{"extra", "--host 0.0.0.0 --image-dir / --cors-origin *", "--cors-origin"},
		{"extra", "--threads 8 --port=9000", "--port"},
		{"extra", "--api-key-file /x", "--api-key-file"},
		{"extra", "--allowed-hosts evil", "--allowed-hosts"},
		{"extra", "--kv fp8", "--kv"}, // the profile fixes --kv ${kv}
		{"kv", "fp8 --host 0.0.0.0", "--host"},
		{"extra", "--parallel 9", "--parallel"},
		{"extra", "--host=0.0.0.0", "--host"},
		{"extra", "--threads 8 --image-dir=/", "--image-dir"},
		{"extra", "--hos 0.0.0.0", "--hos"},
		{"extra", "--hos=0.0.0.0", "--hos"},
		{"extra", "--image-d /", "--image-d"},
		{"extra", "--ima /", "--ima"},
		{"extra", "--por 9000", "--por"},
		{"extra", "--parall 9", "--parall"}, // abbreviates a flag the profile fixes
		{"extra", "--kv=fp8", "--kv"},
	}
	for _, c := range refused {
		_, err := build(c.key, c.value)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "setting "+c.key+":") ||
			!strings.Contains(err.Error(), c.names+" ") {
			t.Errorf("%s = %q: err = %v, want a refusal of %s", c.key, c.value, err, c.names)
		}
	}
	// a short word is no abbreviation, and the profile's own default extra stays valid
	if _, err := build("extra", "--fit-max-tokens --th 8"); err != nil {
		t.Errorf("--th is below the abbreviation length: %v", err)
	}
	// a flag split over two settings is refused as well
	if _, err := Build(c, cards, Request{Base: cookbooktest.BaseID, Values: map[string]any{"kv": "--host", "extra": "0.0.0.0"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("--host split over kv and extra: err = %v", err)
	}
}

func TestBuildRefusesAValueOfAnotherType(t *testing.T) {
	f := cookbooktest.New(t)
	c := f.Catalog(t)
	for key, v := range map[string]any{"kv": num("8"), "extra": true, "vision": "yes", "seqs": "2", "ctx": false} {
		_, err := Build(c, cards, Request{Base: cookbooktest.BaseID, Values: map[string]any{key: v}})
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "setting "+key+": a ") {
			t.Errorf("%s = %v: err = %v, want a type error naming the setting", key, v, err)
		}
	}
}

func TestBuildSeesExistingAndConflictingIDs(t *testing.T) {
	f := cookbooktest.New(t)
	c := f.Catalog(t)
	same, err := Build(c, cards, Request{Base: cookbooktest.BaseID, Values: map[string]any{"kv": "fp8"}})
	if err != nil || !same.Exists || same.ID != cookbooktest.BaseID {
		t.Fatalf("the base again: %+v, %v; want Exists", same, err)
	}
	other, err := Build(c, cards, Request{Base: cookbooktest.BaseID, Values: map[string]any{"kv": "int8"}})
	if err != nil || other.ID != cookbooktest.BaseID || !strings.Contains(other.Conflict, "a Draft with other settings") {
		t.Fatalf("same id, other settings: %+v, %v; want a conflict", other, err)
	}
}

const (
	loraBase    = cookbooktest.Card + "/m.llama.cpp.64k"
	loraWeights = "org/lora@" + "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// loraFixture adds to the fixture a container template that takes a LoRA adapter, with the Draft loraBase on it.
func loraFixture(t *testing.T) cookbooktest.Fixture {
	t.Helper()
	f := cookbooktest.New(t)
	files := map[string]string{
		"engines/ctr-tpl.json": `{"id": "ctr-tpl", "engine": "llama.cpp", "backend": "nvidia",
  "image": "img@sha256:0123456789abcdef", "entrypoint": "/app/llama-server",
  "args": ["-m", "/models/w/m.gguf", "-c", "${ctx}"], "port": 8080, "weights_at": "/models/w",
  "adapter_at": "/models/adapter", "adapter_args": ["--lora", "${adapter}"], "defaults": {"ctx": 65536, "seqs": 1}}`,
		"drafts/nvidia/" + loraBase + ".json": `{"model": "m", "weights": "` + cookbooktest.Weights +
			`", "engine": "ctr-tpl@0123456789ab", "set": {}, "card": "` + cookbooktest.Card + `", "proof": []}`,
		"vesta/dialects.json": `{"` + cookbooktest.Profile + `": "basalt", "ctr-tpl": "llamacpp-inkling"}`,
	}
	for rel, body := range files {
		writeFile(t, filepath.Join(f.Dir, rel), body)
	}
	return f
}

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildAppliesAdapter(t *testing.T) {
	f := loraFixture(t)
	c := f.Catalog(t)
	req := Request{Base: loraBase, Adapter: &cookbook.Adapter{Weights: " " + loraWeights + " ", Path: "lora.gguf"}}
	p, err := Build(c, cards, req)
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != loraBase || !strings.Contains(p.Conflict, "a Draft with other settings") {
		t.Fatalf("plan %s, conflict %q: an adapter makes another Draft than its base", p.ID, p.Conflict)
	}
	req.Variant = "lora"
	if p, err = Build(c, cards, req); err != nil {
		t.Fatal(err)
	}
	want := `{"model":"m","weights":"` + cookbooktest.Weights + `","adapter":{"weights":"` + loraWeights +
		`","path":"lora.gguf"},"engine":"ctr-tpl@0123456789ab","set":{},"card":"` + cookbooktest.Card + `","proof":[]}` + "\n"
	if p.ID != loraBase+".lora" || p.Conflict != "" || string(p.File) != want {
		t.Fatalf("plan %s, conflict %q, file\n got %s\nwant %s", p.ID, p.Conflict, p.File, want)
	}
	args := []string{"-m", "/models/w/m.gguf", "-c", "65536", "--lora", "/models/adapter/lora.gguf"}
	if !slices.Equal(p.Launch.Args, args) || len(p.Launch.Weights) != 2 || p.Launch.Weights[1].Repo != "org/lora" {
		t.Fatalf("launch = %+v", p.Launch)
	}

	writeFile(t, filepath.Join(f.Dir, p.Path), string(p.File))
	again, err := Build(f.Catalog(t), cards, req)
	if err != nil || !again.Exists || again.Conflict != "" {
		t.Fatalf("the saved Draft again: %+v, %v; want Exists", again, err)
	}
	other := req
	other.Adapter = &cookbook.Adapter{Weights: loraWeights, Path: "other.gguf"}
	if p, err := Build(f.Catalog(t), cards, other); err != nil || p.Exists || p.Conflict == "" {
		t.Fatalf("another adapter, same id: %+v, %v; want a conflict", p, err)
	}

	none, err := Build(c, cards, Request{Base: loraBase, Adapter: &cookbook.Adapter{}})
	if err != nil || !none.Exists || strings.Contains(string(none.File), "adapter") {
		t.Fatalf("an empty adapter: %+v, %v; want the base, with no adapter", none, err)
	}
}

func TestBuildRefusesAdapters(t *testing.T) {
	c := loraFixture(t).Catalog(t)
	cases := map[string]Request{
		"native profile": {Base: cookbooktest.BaseID, Adapter: &cookbook.Adapter{Weights: loraWeights, Path: "lora.gguf"}},
		"unpinned":       {Base: loraBase, Adapter: &cookbook.Adapter{Weights: "org/lora", Path: "lora.gguf"}},
		"no path":        {Base: loraBase, Adapter: &cookbook.Adapter{Weights: loraWeights}},
		"escaping path":  {Base: loraBase, Adapter: &cookbook.Adapter{Weights: loraWeights, Path: "../lora.gguf"}},
	}
	for name, req := range cases {
		if _, err := Build(c, cards, req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}
