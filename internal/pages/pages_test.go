package pages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

func TestBestLabels(t *testing.T) {
	cases := []struct {
		name string
		ps   []cookbook.Proof
		want Evidence
		ok   bool
	}{
		{"none", nil, None, false},
		{"withdrawn", []cookbook.Proof{{At: "2026-01-01", Withdrawn: true}}, None, false},
		{"lab", []cookbook.Proof{{At: "2026-01-01", TPS: 50}}, Tested, true},
		{"reported", []cookbook.Proof{{At: "2026-01-01", Reported: true}}, Reported, true},
		{"legacy", []cookbook.Proof{{On: "legacy"}}, Earlier, true},
		{"lab wins over reported", []cookbook.Proof{{At: "2026-02-01", Reported: true}, {At: "2026-01-01"}}, Tested, true},
	}
	for _, c := range cases {
		_, got, ok := best(c.ps)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: got %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestWriteNeverPublishesMachineOrLog(t *testing.T) {
	dir := t.TempDir()
	w := func(rel, s string) {
		p := filepath.Join(dir, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("cards/nvidia/rtx-5090-32gb.json", `{"id":"rtx-5090-32gb","name":"GeForce RTX 5090","vendor":"nvidia","backend":"nvidia","vram_gb":32}`)
	w("recipes/nvidia/rtx-5090-32gb/m.vllm.64k.json", `{"model":"m","weights":"org/M-NVFP4@`+strings.Repeat("a", 40)+`","engine":"vllm@8a69ffad015f","set":{"ctx":65536},"card":"rtx-5090-32gb","proof":[{"at":"2026-09-26","on":"secret-box","gpu":"RTX 5090","gates":"load","tps":67.6,"prefill":5539,"log":"sha256:deadbeef"}]}`)
	w("recipes/nvidia/rtx-5090-32gb/n.vllm.64k.json", `{"model":"n","weights":"org/N@`+strings.Repeat("b", 40)+`","engine":"vllm@8a69ffad015f","set":{},"card":"rtx-5090-32gb","proof":[]}`)
	w("models.json", `{"models":{"m":{"name":"Model M"}}}`)
	c, err := cookbook.Load(dir, "registry")
	if err != nil {
		t.Fatal(err)
	}
	rows := Rows(c, []string{"rtx-5090-32gb"})
	if len(rows) != 1 || rows[0].Decode != 67.6 || rows[0].Ctx != 65536 || rows[0].Format != "NVFP4" {
		t.Fatalf("rows = %+v", rows)
	}
	out := t.TempDir()
	if err := Write(c, rows, out); err != nil {
		t.Fatal(err)
	}
	var all string
	for _, rel := range []string{"gpu/rtx-5090-32gb", "models/m", "gpu", "models"} {
		b, err := os.ReadFile(filepath.Join(out, rel, "index.html"))
		if err != nil {
			t.Fatal(err)
		}
		all += string(b)
	}
	for _, bad := range []string{"secret-box", "deadbeef", "models/n"} {
		if strings.Contains(all, bad) {
			t.Errorf("pages mention %q", bad)
		}
	}
	if !strings.Contains(all, "Tested on this card") || !strings.Contains(all, "67.6") {
		t.Error("figure or label missing")
	}
}
