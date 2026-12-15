package endpoint

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/roles"
)

// stepHarness is poolHarness whose Pool "auto" applies the step Strategy (mode: "step" or "step?"), with a saved Audition
// in which coder-3d lost 7 of 10 pairs in the tool-short group and inkling has none.
func stepHarness(t *testing.T, mode string) *harness {
	t.Helper()
	h := poolHarness("")
	dir := t.TempDir()
	path := filepath.Join(dir, "vesta", "auditions", "auto", "vesta_coder-3d.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"role":"auto","candidate":"vesta/coder-3d","reference":"vesta/inkling","n":10,"win":2,"tie":1,"loss":7,
		"groups":{"tool-short":{"n":10,"win":2,"tie":1,"loss":7}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	h.srv.deps.CookbookDir = dir
	cat := h.srv.deps.Catalog.Current()
	p := cat.Pools["auto"]
	p.Strategies = []string{mode}
	cat.Pools["auto"] = p
	h.srv.deps.Catalog = cookbook.NewLive(cat)
	return h
}

const toolChat = `{"model":"auto","max_tokens":64,"tools":[{"type":"function","function":{"name":"f"}}],"messages":[{"role":"user","content":"hi"}]}`

func lastStep(t *testing.T, h *harness) (class, dropped string) {
	t.Helper()
	q := h.rec.reqs[len(h.rec.reqs)-1]
	return q.PoolClass, q.PoolDropped
}

func TestStepStrategyDropsAMemberUnfitForTheClass(t *testing.T) {
	h := stepHarness(t, "step")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", toolChat)
	if got := acquired(t, h); got != idBasalt {
		t.Fatalf("acquired %s, want %s: coder-3d is unfit for tool-short", got, idBasalt)
	}
	if c, d := lastStep(t, h); c != "tool-short" || d != "coder-3d" {
		t.Fatalf("record class %q dropped %q, want tool-short and coder-3d", c, d)
	}
}

func TestStepStrategyKeepsAMemberForAClassItHasNoEvidenceFor(t *testing.T) {
	h := stepHarness(t, "step")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", textChat) // no tools: reply-short
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want the first member %s: no evidence against it for reply-short", got, idCoder)
	}
	if c, d := lastStep(t, h); c != "reply-short" || d != "" {
		t.Fatalf("record class %q dropped %q, want reply-short and nothing", c, d)
	}
}

func TestStepStrategyInShadowRecordsAndDropsNothing(t *testing.T) {
	h := stepHarness(t, "step?")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", toolChat)
	if got := acquired(t, h); got != idCoder {
		t.Fatalf("acquired %s, want %s: shadow changes nothing", got, idCoder)
	}
	if c, d := lastStep(t, h); c != "tool-short" || d != "?coder-3d" {
		t.Fatalf("record class %q dropped %q, want tool-short and ?coder-3d", c, d)
	}
}

func TestPoolWithoutStepStrategyRecordsNoClass(t *testing.T) {
	h := poolHarness("")
	h.do("POST", "/v1/chat/completions", "Bearer key-omp", toolChat)
	if c, d := lastStep(t, h); c != "" || d != "" {
		t.Fatalf("record class %q dropped %q, want none", c, d)
	}
}

func TestChooseAppliesTheStepStrategyToTheStepsShape(t *testing.T) {
	h := stepHarness(t, "step")
	cat := h.srv.deps.Catalog.Current()
	cat.Roles = map[string]map[string]string{"omp": {"default": "auto"}}
	h.srv.deps.Keys = fakeKeys{"key-omp": {Name: "omp", Harness: "omp"}}
	pick := func(body string) (model string, dropped []string) {
		rr := h.do(http.MethodPost, "/v1/vesta/choose", "Bearer key-omp", body)
		var c roles.Choice
		if err := json.Unmarshal(rr.Body.Bytes(), &c); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("%d %s", rr.Code, rr.Body)
		}
		return c.Member, c.StepDropped
	}
	if m, d := pick(`{"role":"default","shape":{"tools":true,"tokens":500}}`); m != "inkling" || len(d) != 1 || d[0] != "coder-3d" {
		t.Fatalf("tool-short: member %q dropped %v, want inkling and coder-3d dropped", m, d)
	}
	if m, _ := pick(`{"role":"default","shape":{"tools":false,"tokens":500}}`); m != "coder-3d" {
		t.Fatalf("reply-short: member %q, want coder-3d, which has no evidence against it", m)
	}
	if m, d := pick(`{"role":"default"}`); m != "coder-3d" || d != nil {
		t.Fatalf("no shape: member %q dropped %v, want the Pool's first and no step", m, d)
	}
}
