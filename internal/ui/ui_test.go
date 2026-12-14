package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/pairing"
)

// fakeClock is a settable clock for pairing.New.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

// testUI is a UI handler over a temp Keys store, a pairing table on a fake clock, and a fake control handler
// that echoes what it received. lastCtl holds the last request the fake control handler got.
type testUI struct {
	h       http.Handler
	dir     string
	keys    *clients.Keys
	codes   *pairing.Codes
	clock   *fakeClock
	lastCtl *http.Request
}

func newTestUI(t *testing.T) *testUI {
	t.Helper()
	dir := t.TempDir()
	keys, err := clients.OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	u := &testUI{dir: dir, keys: keys, clock: &fakeClock{t: time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)}}
	u.codes = pairing.New(u.clock.now)
	ctl := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.lastCtl = r
		_ = json.NewEncoder(w).Encode(map[string]any{
			"method":     r.Method,
			"path":       r.URL.Path,
			"authorized": control.Authorized(r),
		})
	})
	u.h = Handler(Deps{Control: ctl, Keys: keys, Pairing: u.codes})
	return u
}

// webCookie registers a web client and returns the vesta_ui cookie that carries its token.
func (u *testUI) webCookie(t *testing.T, name string) *http.Cookie {
	t.Helper()
	token, err := u.keys.Add(name, "web")
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: cookieName, Value: token}
}

// do sends a request through the handler and returns the recorder.
func (u *testUI) do(method, target, body string, hdr map[string]string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	u.h.ServeHTTP(rec, req)
	return rec
}

func mustStatus(t *testing.T, rec *httptest.ResponseRecorder, want int) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("status %d, want %d; body %q", rec.Code, want, rec.Body)
	}
}

func TestIndexServedWithoutCookie(t *testing.T) {
	u := newTestUI(t)
	for _, target := range []string{"/ui/", "/ui/pair"} {
		rec := u.do(http.MethodGet, target, "", nil)
		mustStatus(t, rec, http.StatusOK)
		if !strings.Contains(rec.Body.String(), "<html") {
			t.Fatalf("%s: body lacks <html", target)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("%s: Content-Type %q, want text/html", target, ct)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s: missing nosniff", target)
		}
	}
}

func TestStaticFileMissingIs404AndNonGETIs405(t *testing.T) {
	u := newTestUI(t)
	mustStatus(t, u.do(http.MethodGet, "/ui/missing.js", "", nil), http.StatusNotFound)
	rec := u.do(http.MethodPost, "/ui/", "", nil)
	mustStatus(t, rec, http.StatusMethodNotAllowed)
	if rec.Header().Get("Allow") != "GET, HEAD" {
		t.Fatalf("Allow = %q", rec.Header().Get("Allow"))
	}
}

func TestAPIWithoutCookieIs401(t *testing.T) {
	u := newTestUI(t)
	rec := u.do(http.MethodGet, "/ui/api/status", "", nil)
	mustStatus(t, rec, http.StatusUnauthorized)
	if !strings.Contains(rec.Body.String(), "not paired") {
		t.Fatalf("body %q", rec.Body)
	}
}

func TestAPIRefusesBearerKeyAndOmpCookie(t *testing.T) {
	u := newTestUI(t)
	omp, err := u.keys.Add("laptop", "omp")
	if err != nil {
		t.Fatal(err)
	}
	mustStatus(t, u.do(http.MethodGet, "/ui/api/status", "", map[string]string{"Authorization": "Bearer " + omp}), http.StatusUnauthorized)
	mustStatus(t, u.do(http.MethodGet, "/ui/api/status", "", nil, &http.Cookie{Name: cookieName, Value: omp}), http.StatusUnauthorized)
}

func TestAPIForwardsAllowlistedRoutesWithPrefixStripped(t *testing.T) {
	u := newTestUI(t)
	cookie := u.webCookie(t, "deck")
	routes := []struct{ method, path string }{
		{http.MethodGet, "/status"},
		{http.MethodGet, "/ps"},
		{http.MethodGet, "/series"},
		{http.MethodGet, "/events"},
		{http.MethodGet, "/requests"},
		{http.MethodGet, "/stream"},
		{http.MethodGet, "/fit"},
		{http.MethodPost, "/up"},
		{http.MethodPost, "/down"},
		{http.MethodPost, "/free"},
	}
	for _, rt := range routes {
		rec := u.do(rt.method, "/ui/api"+rt.path, "", map[string]string{"X-Vesta-UI": "1"}, cookie)
		mustStatus(t, rec, http.StatusOK)
		var got struct {
			Method     string `json:"method"`
			Path       string `json:"path"`
			Authorized bool   `json:"authorized"`
		}
		if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got.Method != rt.method || got.Path != rt.path || !got.Authorized {
			t.Fatalf("%s %s reached control as %+v", rt.method, rt.path, got)
		}
	}
}

func TestAPIRefusesNonAllowlistedRoutes(t *testing.T) {
	u := newTestUI(t)
	cookie := u.webCookie(t, "deck")
	hdr := map[string]string{"X-Vesta-UI": "1"}
	for _, rt := range []struct{ method, path string }{
		{http.MethodGet, "/clients/check"},
		{http.MethodDelete, "/clients/deck"},
		{http.MethodPost, "/ui/pair"},
		{http.MethodPut, "/status"},
		{http.MethodGet, "/"},
		{http.MethodPost, "/auditions/import"},
		{http.MethodPost, "/install"},
		{http.MethodDelete, "/install"},
	} {
		rec := u.do(rt.method, "/ui/api"+rt.path, "", hdr, cookie)
		mustStatus(t, rec, http.StatusNotFound)
	}
	if u.lastCtl != nil {
		t.Fatal("a refused route reached control")
	}
}

func TestAPINonGETNeedsCSRFHeader(t *testing.T) {
	u := newTestUI(t)
	cookie := u.webCookie(t, "deck")
	rec := u.do(http.MethodPost, "/ui/api/up", "", nil, cookie)
	mustStatus(t, rec, http.StatusForbidden)
	if u.lastCtl != nil {
		t.Fatal("a POST without the header reached control")
	}
	mustStatus(t, u.do(http.MethodPost, "/ui/api/up", "", map[string]string{"X-Vesta-UI": "1"}, cookie), http.StatusOK)
}

func TestAuthorizerRechecksCookieAfterRemoval(t *testing.T) {
	u := newTestUI(t)
	cookie := u.webCookie(t, "deck")
	mustStatus(t, u.do(http.MethodGet, "/ui/api/stream", "", nil, cookie), http.StatusOK)
	if !control.Authorized(u.lastCtl) {
		t.Fatal("authorizer refused a paired cookie")
	}
	if err := u.keys.Remove("deck"); err != nil {
		t.Fatal(err)
	}
	if control.Authorized(u.lastCtl) {
		t.Fatal("authorizer still accepts a removed client's cookie")
	}
}

func TestAPIRequestEndsWhenStoppingCloses(t *testing.T) {
	u := newTestUI(t)
	cookie := u.webCookie(t, "deck")
	stop := make(chan struct{})
	waiting := make(chan struct{})
	ctl := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(waiting)
		<-r.Context().Done()
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	h := Handler(Deps{Control: ctl, Keys: u.keys, Pairing: u.codes, Stopping: stop})
	req := httptest.NewRequest(http.MethodPost, "/ui/api/up", strings.NewReader("{}"))
	req.Header.Set(csrfHeader, "1")
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.ServeHTTP(rec, req)
		close(done)
	}()
	select {
	case <-waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("control handler never received the request")
	}
	close(stop)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("UI request still waiting after Stopping closed")
	}
	mustStatus(t, rec, http.StatusServiceUnavailable)
}

// The Models view's routes reach the control handler with their query intact, and writes need the UI header.
func TestAPIAllowsTheModelsRoutes(t *testing.T) {
	u := newTestUI(t)
	c := u.webCookie(t, "deck")
	csrf := map[string]string{csrfHeader: "1"}
	for _, rt := range []struct{ method, target, path string }{
		{http.MethodGet, "/ui/api/models?sort=fastest", "/models"},
		{http.MethodGet, "/ui/api/profiles", "/profiles"},
		{http.MethodPost, "/ui/api/drafts/preview", "/drafts/preview"},
		{http.MethodPost, "/ui/api/drafts", "/drafts"},
		{http.MethodDelete, "/ui/api/drafts?id=rtx%2Fm.fake.128k", "/drafts"},
	} {
		mustStatus(t, u.do(rt.method, rt.target, "{}", csrf, c), http.StatusOK)
		if u.lastCtl.Method != rt.method || u.lastCtl.URL.Path != rt.path {
			t.Fatalf("%s %s reached control as %s %s", rt.method, rt.target, u.lastCtl.Method, u.lastCtl.URL.Path)
		}
	}
	if got := u.lastCtl.URL.Query().Get("id"); got != "rtx/m.fake.128k" {
		t.Fatalf("id = %q", got)
	}
	mustStatus(t, u.do(http.MethodDelete, "/ui/api/drafts?id=x", "", nil, c), http.StatusForbidden)
}
