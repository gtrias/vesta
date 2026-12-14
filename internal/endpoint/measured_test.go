package endpoint

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

type fakeSpeeds struct {
	host  string
	since time.Time
}

func (f *fakeSpeeds) RecipeSpeeds(host string, since time.Time) (map[string]telemetry.Speed, error) {
	f.host, f.since = host, since
	return map[string]telemetry.Speed{"rtx-5090-32gb/x": {Runs: 3, DecodeTPS: 200}}, nil
}

func TestMeasuredIsForPeersOnly(t *testing.T) {
	h := newHarness("http://unused")
	if rr := h.do(http.MethodGet, "/v1/vesta/measured", "Bearer key-peer", ""); rr.Code != http.StatusNotFound {
		t.Fatalf("without a speed source: %d, want 404", rr.Code)
	}
	sp := &fakeSpeeds{}
	h.srv.deps.Speeds = sp
	if rr := h.do(http.MethodGet, "/v1/vesta/measured", "Bearer key-omp", ""); rr.Code != http.StatusForbidden {
		t.Fatalf("a non-peer client: %d, want 403", rr.Code)
	}
	rr := h.do(http.MethodGet, "/v1/vesta/measured", "Bearer key-peer", "")
	var got struct {
		Host    string                     `json:"host"`
		Recipes map[string]telemetry.Speed `json:"recipes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if got.Host != testHost().Name || got.Recipes["rtx-5090-32gb/x"].DecodeTPS != 200 || sp.host != testHost().Name {
		t.Fatalf("reply %+v, asked for host %q", got, sp.host)
	}
	if ago := time.Since(sp.since); ago < 29*24*time.Hour || ago > 31*24*time.Hour {
		t.Fatalf("since %v ago, want about 30 days", ago)
	}
}

// The reply carries this Host's room verdicts when it has a Room source, and none without.
func TestMeasuredSendsRoom(t *testing.T) {
	h := newHarness("http://unused")
	h.srv.deps.Speeds = &fakeSpeeds{}
	read := func() map[string]json.RawMessage {
		t.Helper()
		rr := h.do(http.MethodGet, "/v1/vesta/measured", "Bearer key-peer", "")
		var got map[string]json.RawMessage
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("%d %s", rr.Code, rr.Body)
		}
		return got
	}
	if _, ok := read()["room"]; ok {
		t.Fatal("room sent without a Room source")
	}
	h.srv.deps.Room = func() fit.Report {
		return fit.Report{
			Why:       map[string]string{"rtx-5090-32gb/x": "", "rtx-5090-32gb/big": "needs 55 GiB RAM; gpu-a has 31 GiB"},
			Installed: map[string]bool{"rtx-5090-32gb/x": true, "rtx-5090-32gb/big": false},
		}
	}
	if got := string(read()["room"]); got != `{"rtx-5090-32gb/big":"needs 55 GiB RAM; gpu-a has 31 GiB","rtx-5090-32gb/x":""}` {
		t.Fatalf("room = %s", got)
	}
	if got := string(read()["installed"]); got != `{"rtx-5090-32gb/big":false,"rtx-5090-32gb/x":true}` {
		t.Fatalf("installed = %s", got)
	}
}
