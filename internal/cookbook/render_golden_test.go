package cookbook

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// labLaunch is the part of lab.py render's output that Vesta renders too.
type labLaunch struct {
	Image      string            `json:"image"`
	Entrypoint OneOrMany         `json:"entrypoint"`
	Args       []string          `json:"args"`
	Env        map[string]string `json:"env"`
	Port       int               `json:"port"`
	Shm        string            `json:"shm"`
	Weights    labWeights        `json:"weights"`
	Config     *struct {
		At   string `json:"at"`
		Text string `json:"text"`
	} `json:"config"`
	Ctx     int            `json:"ctx"`
	Seqs    int            `json:"seqs"`
	Vision  bool           `json:"vision"`
	Backend string         `json:"backend"`
	Needs   map[string]any `json:"needs"`
}

// labWeights is lab.py's weights: one object, or a list of them.
type labWeights []labWeight

type labWeight struct {
	Repo     string `json:"repo"`
	Revision string `json:"revision"`
	At       string `json:"at"`
}

func (w *labWeights) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, (*[]labWeight)(w))
	}
	*w = make(labWeights, 1)
	return json.Unmarshal(b, &(*w)[0])
}

// TestRenderMatchesLabPy renders every recipe of the fixture through Catalog.Launch and compares the result with what
// lab.py render printed for it. testdata/render/gen.sh writes both the fixture and golden.json.
func TestRenderMatchesLabPy(t *testing.T) {
	checkRender(t, filepath.Join("testdata", "render"), false)
}

// checkRender compares Catalog.Launch for every recipe under dir/tree with dir/golden.json. With partial, a recipe
// without a golden entry (lab.py could not render it) must be refused by Launch too, and the golden need not cover all.
func checkRender(t *testing.T, dir string, partial bool) {
	t.Helper()
	c, err := Load(filepath.Join(dir, "tree"), "registry")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]labLaunch
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	if len(golden) == 0 || !partial && len(golden) != len(c.Recipes) {
		t.Fatalf("golden.json has %d launches for %d recipes", len(golden), len(c.Recipes))
	}
	for _, r := range c.Recipes {
		want, ok := golden[r.ID]
		if !ok && partial {
			if _, err := c.Launch(r); err == nil {
				t.Errorf("%s: lab.py cannot render it but Vesta does", r.ID)
			}
			continue
		}
		if !ok {
			t.Errorf("%s: not in golden.json", r.ID)
			continue
		}
		got, err := c.Launch(r)
		if partial && errors.Is(err, errUnsupported) {
			continue // lab.py renders it, Vesta refuses it on purpose
		}
		if err != nil {
			t.Errorf("%s: %v", r.ID, err)
			continue
		}
		check := func(what string, ok bool) {
			if !ok {
				t.Errorf("%s: %s differs:\n got %+v\nwant %+v", r.ID, what, got, want)
			}
		}
		check("image", got.Image == want.Image)
		check("entrypoint", slices.Equal(got.Entrypoint, want.Entrypoint))
		check("args", slices.Equal(got.Args, want.Args))
		check("env", maps.Equal(got.Env, want.Env))
		check("port", got.Port == want.Port)
		check("shm", got.Shm == want.Shm)
		check("weights", len(got.Weights) == len(want.Weights) && slices.EqualFunc(got.Weights, want.Weights,
			func(g Weights, w labWeight) bool {
				return g.Repo == w.Repo && g.Revision == w.Revision && g.At == w.At
			}))
		// A config given as a file of the Registry is not read by Vesta (Config.File, Text empty): lab.py inlines it.
		byFile := got.Config != nil && got.Config.File != "" && got.Config.Text == ""
		check("config", (got.Config == nil) == (want.Config == nil) && (got.Config == nil || byFile && got.Config.At == want.Config.At ||
			got.Config.At == want.Config.At && got.Config.Text == want.Config.Text))
		check("ctx, seqs, vision, backend", got.Ctx == want.Ctx && got.Seqs == want.Seqs &&
			got.Vision == want.Vision && got.Backend == want.Backend)
		check("needs", sameNeeds(got.Raw["needs"], want.Needs))
	}
}

// sameNeeds compares rendered needs (numbers as json.Number) with lab.py's (numbers as float64).
func sameNeeds(got any, want map[string]any) bool {
	g, _ := got.(map[string]any)
	if len(g) != len(want) {
		return false
	}
	for k, w := range want {
		switch w := w.(type) {
		case float64:
			n, ok := g[k].(json.Number)
			if f, err := n.Float64(); !ok || err != nil || f != w {
				return false
			}
		default:
			if g[k] != w {
				return false
			}
		}
	}
	return true
}
