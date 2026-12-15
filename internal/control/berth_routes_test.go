package control

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

type fakeDaemon struct {
	down  string
	start error
}

func (f *fakeDaemon) Down(context.Context) string { return f.down }
func (f *fakeDaemon) StartDaemon(context.Context) error {
	if f.start == nil {
		f.down = ""
	}
	return f.start
}

// A stopped berthd shows in GET /status, and POST /berth/start brings it back.
func TestBerthDownInStatusAndStart(t *testing.T) {
	d := newUIDepsWith(t, nopExec{})
	fd := &fakeDaemon{down: "berthd is unreachable: no socket"}
	d.Daemon = fd
	h := Handler(d)
	if body := do(h, "GET", "/status", "").Body.String(); !strings.Contains(body, `"berth_down":"berthd is unreachable: no socket"`) {
		t.Fatalf("status = %s; want berth_down", body)
	}
	if rec := do(h, "POST", "/berth/start", "{}"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"berth_down":""`) {
		t.Fatalf("start = %d %s", rec.Code, rec.Body.String())
	}
	if body := do(h, "GET", "/status", "").Body.String(); !strings.Contains(body, `"berth_down":""`) {
		t.Fatalf("status after start = %s", body)
	}
	fd.down, fd.start = "down", errors.New("unit not found")
	if rec := do(h, "POST", "/berth/start", "{}"); rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "unit not found") {
		t.Fatalf("failed start = %d %s", rec.Code, rec.Body.String())
	}
}

func TestBerthStartWithoutDaemonIs404(t *testing.T) {
	h := Handler(newUIDepsWith(t, nopExec{}))
	if rec := do(h, "POST", "/berth/start", "{}"); rec.Code != http.StatusNotFound {
		t.Fatalf("code = %d", rec.Code)
	}
}
