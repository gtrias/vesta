package endpoint

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
	"github.com/vestahq/vesta/internal/roles"
	"github.com/vestahq/vesta/internal/telemetry"
)

// rolesHarness is a Server whose Cookbook claims omp's default Role on Pool default: Opus through max while max has a
// Surplus, then Sonnet, then the Fleet's inkling. effect is max's state; "key-omp" is omp's Client.
func rolesHarness(t *testing.T, effect string) *harness {
	t.Helper()
	cat := testCatalog()
	cat.Plans = map[string]cookbook.Plan{"max": {Provider: "anthropic", Kind: cookbook.PlanSubscription,
		Models: []string{"opus", "sonnet"}, Harnesses: []string{"omp"}}}
	if err := json.Unmarshal([]byte(`{"default": [{"plan": "max", "model": "opus", "surplus": true},
		{"plan": "max", "model": "sonnet"}, "inkling"]}`), &cat.Pools); err != nil {
		t.Fatal(err)
	}
	cat.Roles = map[string]map[string]string{"omp": {"default": "default"}}
	rec := &fakeRecorder{}
	srv := New(Deps{
		Host: testHost(), Catalog: cookbook.NewLive(cat), Manager: &fakeManager{}, Store: rec,
		Keys: fakeKeys{"key-omp": {Name: "omp", Harness: "omp"}, "key-cc": {Name: "cc", Harness: "claude-code"}},
		PlanStates: func(context.Context) []quota.PlanState {
			return []quota.PlanState{{Name: "max", Effect: effect, Why: effect + " why"}}
		},
		HarnessRoles: func() (map[string]map[string]string, []error) {
			return map[string]map[string]string{"omp": {"default": "anthropic/sonnet"}}, nil
		},
	})
	return &harness{srv: srv, rec: rec}
}

func TestChooseAnswersTheRolesModel(t *testing.T) {
	for effect, want := range map[string]string{
		quota.EffectFirst:   "anthropic/opus",
		quota.EffectNone:    "anthropic/sonnet",
		quota.EffectGiveWay: "vesta/inkling",
	} {
		rr := rolesHarness(t, effect).do(http.MethodPost, "/v1/vesta/choose", "Bearer key-omp", `{"role": "default"}`)
		var c roles.Choice
		if err := json.Unmarshal(rr.Body.Bytes(), &c); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", effect, rr.Code, rr.Body)
		}
		if c.Model != want || c.Pool != "default" || c.Current != "anthropic/sonnet" {
			t.Errorf("%s: model %q pool %q, want %q", effect, c.Model, c.Pool, want)
		}
	}
	h := rolesHarness(t, quota.EffectNone)
	if rr := h.do(http.MethodPost, "/v1/vesta/choose", "Bearer key-cc", `{"role": "default"}`); rr.Code != http.StatusNotFound {
		t.Errorf("a Role the Cookbook does not claim for the Harness: %d, want 404", rr.Code)
	}
	if rr := h.do(http.MethodPost, "/v1/vesta/choose", "Bearer key-omp", `{}`); rr.Code != http.StatusBadRequest {
		t.Errorf("no role: %d, want 400", rr.Code)
	}
}

func TestReportRecordsProviderCalls(t *testing.T) {
	h := rolesHarness(t, quota.EffectFirst)
	for _, body := range []string{
		`{"model": "anthropic/opus", "pool": "default", "member": "max:opus", "why": "behind", "outcome": "ok",
			"status": 200, "prompt_tokens": 1000, "cached_tokens": 800, "output_tokens": 50, "ttft_ms": 900, "duration_ms": 4000}`,
		`{"model": "openai-codex/gpt", "outcome": "error"}`,
		`{"model": "vesta/inkling", "outcome": "ok"}`,
	} {
		if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", body); rr.Code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", body, rr.Code, rr.Body)
		}
	}
	if len(h.rec.reqs) != 2 {
		t.Fatalf("recorded %+v, want two: Vesta's own models are recorded as the endpoint serves them", h.rec.reqs)
	}
	a, b := h.rec.reqs[0], h.rec.reqs[1]
	if a.API != "provider" || a.Recipe != "max:opus" || a.Pool != "default" || a.PoolWhy != "behind" || a.Client != "omp" ||
		a.PromptTokens != 1000 || a.CachedTokens != 800 || a.OutputTokens != 50 || a.Deployment != "" {
		t.Errorf("chosen call = %+v", a)
	}
	if b.Recipe != "openai-codex/gpt" || b.Pool != "" || b.Outcome != "error" {
		t.Errorf("call no Pool chose = %+v", b)
	}
	if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", `{}`); rr.Code != http.StatusBadRequest {
		t.Errorf("no model: %d, want 400", rr.Code)
	}
}

func TestReportRecordsStepsPerRoleWithTheOverrideOfAChoice(t *testing.T) {
	h := rolesHarness(t, quota.EffectFirst)
	for _, body := range []string{
		// chosen and kept; no Role, no Step
		`{"model": "anthropic/opus", "pool": "default", "member": "max:opus", "role": "default", "outcome": "ok", "duration_ms": 7}`,
		// the owner picked another model over Vesta's choice: the Choice is named, the call is no use of the member
		`{"model": "openai-codex/gpt", "pool": "default", "member": "max:opus", "role": "default", "override": "picked", "outcome": "ok"}`,
		// Vesta's own model is a Step too, and no Request
		`{"model": "vesta/inkling", "pool": "default", "member": "inkling", "role": "default", "override": "off", "outcome": "cancelled"}`,
		`{"model": "openai-codex/gpt", "outcome": "ok"}`,
	} {
		if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", body); rr.Code != http.StatusNoContent {
			t.Fatalf("%s: %d %s", body, rr.Code, rr.Body)
		}
	}
	if len(h.rec.steps) != 3 {
		t.Fatalf("steps %+v, want the three that name a Role", h.rec.steps)
	}
	a, b, c := h.rec.steps[0], h.rec.steps[1], h.rec.steps[2]
	if a.Harness != "omp" || a.Client != "omp" || a.Role != "default" || a.Pool != "default" || a.Member != "max:opus" ||
		a.Model != "anthropic/opus" || a.Override != "" || a.DurationMS != 7 {
		t.Errorf("chosen step = %+v", a)
	}
	if b.Override != telemetry.OverridePicked || b.Pool != "default" || b.Member != "max:opus" || b.Model != "openai-codex/gpt" {
		t.Errorf("picked step = %+v", b)
	}
	if c.Override != telemetry.OverrideOff || c.Outcome != "cancelled" || c.Model != "vesta/inkling" {
		t.Errorf("off step = %+v", c)
	}
	if len(h.rec.reqs) != 3 || h.rec.reqs[1].Pool != "" || h.rec.reqs[1].Recipe != "openai-codex/gpt" {
		t.Errorf("requests %+v: an overridden call must not count as the member's", h.rec.reqs)
	}
	if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", `{"model": "a/b", "role": "default", "override": "x"}`); rr.Code != http.StatusBadRequest {
		t.Errorf("unknown override: %d, want 400", rr.Code)
	}
}

func TestReportKeepsTheSessionAndDirectoryOfAStep(t *testing.T) {
	h := rolesHarness(t, quota.EffectFirst)
	body := `{"model": "anthropic/opus", "role": "default", "outcome": "error", "session": "s-1", "cwd": "/src/vesta"}`
	if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", body); rr.Code != http.StatusNoContent {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if len(h.rec.steps) != 1 || h.rec.steps[0].Session != "s-1" || h.rec.steps[0].Cwd != "/src/vesta" {
		t.Fatalf("steps %+v, want the session and directory kept", h.rec.steps)
	}
	long := `{"model": "a/b", "role": "default", "session": "` + strings.Repeat("x", 201) + `"}`
	if rr := h.do(http.MethodPost, "/v1/vesta/report", "Bearer key-omp", long); rr.Code != http.StatusBadRequest {
		t.Errorf("an id of 201 bytes: %d, want 400", rr.Code)
	}
}
