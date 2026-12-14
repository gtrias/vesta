package control

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/telemetry"
)

// runningUnits is a deploy.Yielder whose units are all active and never stopped.
type runningUnits struct{}

func (*runningUnits) Active(context.Context, string) (bool, error) { return true, nil }
func (*runningUnits) Stop(context.Context, string) (bool, error)   { return false, nil }

// keepDeps is Deps over a Host that lists idol-demo.service under yield.
func keepDeps(t *testing.T) Deps {
	t.Helper()
	d := newUIDeps(t)
	d.Host.Yield = []string{"idol-demo.service"}
	st, err := telemetry.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	d.Store = st
	live := cookbook.NewLive(uiTestCatalog())
	d.Catalog = live
	d.Manager = deploy.New(config.Host{Name: "test", Cards: []string{uiCard}, Yield: d.Host.Yield}, live, nopExec{}, st)
	d.Manager.SetYielder(&runningUnits{})
	return d
}

func decodeKeep(t *testing.T, body string) KeepReply {
	t.Helper()
	var r KeepReply
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	return r
}

// The web UI pins a unit, sees it in /status and in the reply, a start is refused with a hint that names the unit, and
// releasing it ends all three.
func TestKeepRoutePinsAndReleasesAUnit(t *testing.T) {
	d := keepDeps(t)
	h := Handler(d)

	rec := do(h, http.MethodPost, "/keep", `{"unit":"idol-demo.service","note":"batch for Mike"}`)
	got := decodeKeep(t, rec.Body.String())
	if rec.Code != http.StatusOK || len(got.Units) != 1 || !got.Units[0].Active || got.Units[0].Kept == nil ||
		got.Units[0].Kept.Note != "batch for Mike" || got.Units[0].Kept.Until != nil {
		t.Fatalf("POST /keep = %d %s, want the unit active and kept until released", rec.Code, rec.Body.String())
	}

	var s StatusReply
	if err := json.Unmarshal(do(h, http.MethodGet, "/status", "").Body.Bytes(), &s); err != nil || len(s.Units) != 1 || s.Units[0].Kept == nil {
		t.Fatalf("status units = %+v, %v, want the Keep", s.Units, err)
	}

	up := do(h, http.MethodPost, "/up", `{"model":"inkling"}`)
	var refused struct {
		Hint *deploy.Hint `json:"hint"`
	}
	if up.Code != http.StatusConflict || json.Unmarshal(up.Body.Bytes(), &refused) != nil || refused.Hint == nil ||
		refused.Hint.Kind != deploy.HintKept || refused.Hint.Unit != "idol-demo.service" {
		t.Fatalf("POST /up while kept = %d %s, want 409 with a kept hint for the unit", up.Code, up.Body.String())
	}

	rec = do(h, http.MethodPost, "/keep", `{"unit":"idol-demo.service","release":true}`)
	got = decodeKeep(t, rec.Body.String())
	if rec.Code != http.StatusOK || !got.Released || got.Units[0].Kept != nil {
		t.Fatalf("release = %d %s, want released and no Keep", rec.Code, rec.Body.String())
	}
	if up := do(h, http.MethodPost, "/up", `{"model":"inkling"}`); strings.Contains(up.Body.String(), `"kept"`) {
		t.Fatalf("POST /up after the release = %s, still refused for a Keep", up.Body.String())
	}
}

// A unit the Host does not list is a 404, a bad duration a 400, and neither keeps anything.
func TestKeepRouteRefusesWhatItCannotKeep(t *testing.T) {
	h := Handler(keepDeps(t))
	for body, want := range map[string]int{
		`{"unit":"other.service"}`:                  http.StatusNotFound,
		`{"unit":"idol-demo.service","for":"soon"}`: http.StatusBadRequest,
		`{"unit":"idol-demo.service","for":"-1h"}`:  http.StatusBadRequest,
		`{"unit":""}`: http.StatusBadRequest,
		`{"unit":"idol-demo.service","note":"a\nb"}`: http.StatusBadRequest,
		`{"unit":"idol-demo.service","typo":true}`:   http.StatusBadRequest,
	} {
		if rec := do(h, http.MethodPost, "/keep", body); rec.Code != want {
			t.Errorf("POST /keep %s = %d %s, want %d", body, rec.Code, rec.Body.String(), want)
		}
	}
	if got := decodeKeep(t, do(h, http.MethodGet, "/keep", "").Body.String()); got.Units[0].Kept != nil {
		t.Fatalf("GET /keep = %+v, want nothing kept", got)
	}
}

// A Host that lists no unit answers an empty array, never null, in /status and /keep; and the browser may call /keep.
func TestKeepWithoutYieldIsAnEmptyArrayAndBrowserRoutes(t *testing.T) {
	h := Handler(newUIDeps(t))
	for _, path := range []string{"/status", "/keep"} {
		if body := do(h, http.MethodGet, path, "").Body.String(); !strings.Contains(body, `"units":[]`) {
			t.Errorf("GET %s = %s, want units as []", path, body)
		}
	}
	if !UIRoute(http.MethodPost, "/keep") || !UIRoute(http.MethodGet, "/keep") {
		t.Fatal("the web UI's allowlist lacks /keep")
	}
}
