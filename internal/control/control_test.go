package control

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/executor"
	"github.com/vestahq/vesta/internal/sockettest"
	"github.com/vestahq/vesta/internal/telemetry"
)

// nopExec has no engines and no events. Only Hold does real work, for /free.
type nopExec struct{}

func (nopExec) Start(context.Context, executor.Spec) (executor.Proc, error) {
	return nil, context.Canceled
}
func (nopExec) Stop(context.Context, string) error { return nil }
func (nopExec) Hold(context.Context, string) (func() error, error) {
	return func() error { return nil }, nil
}
func (nopExec) Usage(context.Context) (map[string]uint64, error) { return nil, nil }
func (nopExec) Unleased(context.Context) ([]string, error)       { return nil, nil }
func (nopExec) Events(context.Context) (<-chan executor.Event, error) {
	return make(chan executor.Event), nil
}

// newDeps returns Deps over an empty cookbook, so any model name is unknown.
func newDeps(t *testing.T) Deps {
	t.Helper()
	st, err := telemetry.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cat := &cookbook.Catalog{Aliases: map[string]string{}}
	h := config.Host{Name: "test", Cards: []string{"rtx-5090-32gb"}}
	return Deps{Manager: deploy.New(h, cookbook.NewLive(cat), nopExec{}, st)}
}

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPsEmptyIsArrayNotNull(t *testing.T) {
	rec := do(Handler(newDeps(t)), "GET", "/ps", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("GET /ps = %d %q, want 200 []", rec.Code, rec.Body.String())
	}
}

func TestPsWarningsAreOptInAndAlwaysArrays(t *testing.T) {
	d := newDeps(t)
	d.Catalog = cookbook.NewLive(&cookbook.Catalog{Aliases: map[string]string{}})
	h := Handler(d)
	var reply struct {
		Deployments  []json.RawMessage `json:"deployments"`
		GPULost      []string          `json:"gpu_lost"`
		CatalogError *struct{}         `json:"catalog_error"`
	}
	rec := do(h, "GET", "/ps?warnings=1", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil {
		t.Fatalf("GET /ps?warnings=1 = %d %q", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); !strings.Contains(body, `"deployments":[]`) || !strings.Contains(body, `"gpu_lost":[]`) || !strings.Contains(body, `"gpu_unusable":""`) ||
		!strings.Contains(body, `"catalog_error":null`) {
		t.Fatalf("GET /ps?warnings=1 = %q, want empty arrays and a null catalog_error", body)
	}
	if plain := do(h, "GET", "/ps", ""); strings.TrimSpace(plain.Body.String()) != "[]" {
		t.Fatalf("plain GET /ps = %q, want the bare list peers read", plain.Body.String())
	}
}

func TestUpRequiresModel(t *testing.T) {
	rec := do(Handler(newDeps(t)), "POST", "/up", `{"model":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /up empty model = %d, want 400", rec.Code)
	}
}

func TestUpUnknownModelIs404WithErrorBody(t *testing.T) {
	rec := do(Handler(newDeps(t)), "POST", "/up", `{"model":"no-such-model"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST /up unknown = %d, want 404; body %s", rec.Code, rec.Body.String())
	}
	var e map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e["error"] == "" {
		t.Fatalf("error body = %q, want {\"error\": ...}", rec.Body.String())
	}
}

func TestDownEmptyOK(t *testing.T) {
	rec := do(Handler(newDeps(t)), "POST", "/down", `{"model":""}`)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"ok":true,"stopped":[]}` {
		t.Fatalf("POST /down = %d %q", rec.Code, rec.Body.String())
	}
}

func TestFreeAndReleaseTellWhatChanged(t *testing.T) {
	h := Handler(newDeps(t))
	for _, c := range []struct {
		release bool
		want    string
	}{
		{true, `{"held":false,"stopped":[],"already_held":false,"released":false}`}, // nothing held yet
		{false, `{"held":true,"stopped":[],"already_held":false,"released":false}`},
		{false, `{"held":true,"stopped":[],"already_held":true,"released":false}`}, // a second free changes nothing
		{true, `{"held":false,"stopped":[],"already_held":false,"released":true}`},
		{true, `{"held":false,"stopped":[],"already_held":false,"released":false}`}, // released twice
	} {
		rec := do(h, "POST", "/free", fmt.Sprintf(`{"release":%t}`, c.release))
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != c.want {
			t.Fatalf("POST /free release=%t = %d %q, want %s", c.release, rec.Code, rec.Body.String(), c.want)
		}
	}
}

func TestServeOverUnixSocket(t *testing.T) {
	sock := filepath.Join(sockettest.Dir(t), "control.sock")
	deps := newDeps(t)
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, sock, deps) }()

	waitForSocket(t, sock)
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
	resp, err := client.Get("http://vesta/ps")
	if err != nil {
		t.Fatalf("GET over socket: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "[]" {
		t.Fatalf("GET /ps over socket = %d %q", resp.StatusCode, body)
	}

	cancel()
	if err := <-served; err != nil {
		t.Fatalf("Serve returned %v after cancel, want nil", err)
	}
}

func waitForSocket(t *testing.T, sock string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sock); err == nil {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("socket %s never appeared", sock)
}

func TestServeReplacesStaleSocketAndIsOwnerOnly(t *testing.T) {
	sock := filepath.Join(sockettest.Dir(t), "control.sock")
	if err := os.WriteFile(sock, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, sock, newDeps(t)) }()

	deadline := time.Now().Add(2 * time.Second)
	for {
		if info, err := os.Stat(sock); err == nil && info.Mode().Type() == os.ModeSocket {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("socket %s never replaced the stale file", sock)
		}
		time.Sleep(time.Millisecond)
	}
	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v %v, want socket 0600", info.Mode().Type(), info.Mode().Perm())
	}

	cancel()
	if err := <-served; err != nil {
		t.Fatalf("Serve returned %v after cancel, want nil", err)
	}
}

// TestServeSocketIsOwnerOnlyInPreexistingDir: a state dir that already exists as 0755 becomes 0700,
// the socket is 0600 from the moment it is bound, and Serve restores the process umask.
func TestServeSocketIsOwnerOnlyInPreexistingDir(t *testing.T) {
	dir := filepath.Join(sockettest.Dir(t), "state")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "control.sock")
	orig := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(orig) })

	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, sock, newDeps(t)) }()
	waitForSocket(t, sock)

	info, err := os.Stat(sock)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode = %v %v, want socket 0600", info.Mode().Type(), info.Mode().Perm())
	}
	dinfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if dinfo.Mode().Perm() != 0o700 {
		t.Fatalf("state dir mode = %v, want 0700", dinfo.Mode().Perm())
	}

	cancel()
	if err := <-served; err != nil {
		t.Fatalf("Serve returned %v after cancel, want nil", err)
	}
	if got := syscall.Umask(0o022); got != 0o022 {
		t.Fatalf("umask after Serve = %o, want 022 restored", got)
	}
}

// An error that carries a hint adds it next to "error" and leaves the text of "error" as the error's own, which is what
// the CLI prints.
func TestManagerErrorsCarryTheHintNextToTheUnchangedText(t *testing.T) {
	err := fmt.Errorf("start big: %w", deploy.ErrHeld)
	rec := httptest.NewRecorder()
	writeManagerError(rec, err)
	var body struct {
		Error string       `json:"error"`
		Hint  *deploy.Hint `json:"hint"`
	}
	if rec.Code != http.StatusConflict || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
		t.Fatalf("reply = %d %s, want 409 JSON", rec.Code, rec.Body.String())
	}
	if body.Error != err.Error() || body.Hint == nil || body.Hint.Kind != deploy.HintHeld {
		t.Fatalf("reply = %s, want the error's text and a held hint", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	writeManagerError(rec, fmt.Errorf("boom"))
	if rec.Code != http.StatusInternalServerError || strings.TrimSpace(rec.Body.String()) != `{"error":"boom"}` {
		t.Fatalf("an error without a hint answers %d %s, want 500 {\"error\":\"boom\"}", rec.Code, rec.Body.String())
	}
}

// A body the route would read differently from what the sender meant must change nothing: a mistyped field of /down
// would otherwise stop every Deployment, and one of /free would hold the cards instead of releasing them.
func TestRoutesRefuseBodiesTheyWouldMisread(t *testing.T) {
	big := `{"model":"` + strings.Repeat("x", maxBody) + `"}`
	for _, c := range []struct {
		name, path, body string
		status           int
	}{
		{"unknown field of down", "/down", `{"modle":"qwen"}`, http.StatusBadRequest},
		{"unknown field of free", "/free", `{"relase":true}`, http.StatusBadRequest},
		{"an unknown field beside a known one", "/free", `{"release":true,"force":true}`, http.StatusBadRequest},
		{"data after the object", "/down", `{"model":""} garbage`, http.StatusBadRequest},
		{"a second object", "/down", `{} {}`, http.StatusBadRequest},
		{"null", "/down", `null`, http.StatusBadRequest},
		{"an array", "/down", `[]`, http.StatusBadRequest},
		{"a wrong type", "/free", `{"release":"yes"}`, http.StatusBadRequest},
		{"truncated", "/down", `{"model":`, http.StatusBadRequest},
		{"too large", "/down", big, http.StatusRequestEntityTooLarge},
		{"too large after the object", "/down", `{}` + strings.Repeat(" ", maxBody), http.StatusRequestEntityTooLarge},
		{"empty body", "/free", ``, http.StatusOK},
		{"empty object", "/down", ` {} `, http.StatusOK},
		{"known fields", "/free", "\n{\"release\": true}\n", http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := newDeps(t)
			rec := do(Handler(d), "POST", c.path, c.body)
			if rec.Code != c.status {
				t.Fatalf("POST %s = %d %.100s, want %d", c.path, rec.Code, rec.Body.String(), c.status)
			}
			if c.status != http.StatusOK {
				var e map[string]string
				if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e["error"] == "" {
					t.Fatalf("a refusal must be {\"error\": ...}, got %.100s", rec.Body.String())
				}
				if held := do(Handler(d), "POST", "/free", `{"release":true}`); !strings.Contains(held.Body.String(), `"released":false`) {
					t.Fatalf("a refused body held the cards: %s", held.Body.String())
				}
			}
		})
	}
}
