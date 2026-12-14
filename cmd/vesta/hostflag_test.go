package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/install"
)

func TestSplitHostStandsAnywhereAndStopsAtDoubleDash(t *testing.T) {
	for _, c := range []struct {
		args []string
		rest string
		name string
	}{
		{[]string{"--host", "vicuna", "ps"}, "ps", "vicuna"},
		{[]string{"fit", "qwen", "--host=vicuna"}, "fit qwen", "vicuna"},
		{[]string{"up", "--", "--host", "x"}, "up -- --host x", ""},
		{[]string{"ps"}, "ps", ""},
	} {
		rest, name, err := splitHost(c.args)
		if err != nil || strings.Join(rest, " ") != c.rest || name != c.name {
			t.Errorf("%q = %q, %q, %v; want %q, %q", c.args, rest, name, err, c.rest, c.name)
		}
	}
	for _, args := range [][]string{{"ps", "--host"}, {"ps", "--host", "--json"}, {"ps", "--host="}} {
		if _, _, err := splitHost(args); !errors.Is(err, errUsage) {
			t.Errorf("%q: err = %v, want a usage error", args, err)
		}
	}
}

func TestHostIsRefusedByCommandsThatActOnThisHostOnly(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	for _, args := range [][]string{{"--host", "vicuna", "serve"}, {"models", "--host", "vicuna"}, {"clients", "--host=x", "ls"}} {
		var out, errb bytes.Buffer
		err := run(args, &out, &errb)
		if !errors.Is(err, errUsage) || !strings.Contains(err.Error(), "does not take --host") {
			t.Errorf("%v: err = %v, want a usage error saying --host is not taken", args, err)
		}
	}
}

func TestHostRunsTheCommandThroughTheForwardRoute(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	var upBody map[string]any
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /forward/vicuna/ps": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(control.PsReply{
				Deployments: []deploy.Status{{Name: "qwen", State: "ready", PID: 7}}, GPULost: []string{"0000:01:00.0"},
			})
		},
		"POST /forward/vicuna/up": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&upBody)
			_ = json.NewEncoder(w).Encode(deploy.Status{Name: "qwen", URL: "http://127.0.0.1:8001", Served: "qwen"})
		},
		"POST /forward/vicuna/down": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"ok":true}`)) },
		"GET /ps":                   func(http.ResponseWriter, *http.Request) { t.Error("this Host's own /ps was called") },
	})
	run1 := func(args ...string) string {
		t.Helper()
		var out, errb bytes.Buffer
		if err := run(args, &out, &errb); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out.String()
	}
	ps := run1("ps", "--host", "vicuna")
	if !strings.Contains(ps, "qwen") || !strings.Contains(ps, "vicuna needs a reboot") {
		t.Errorf("ps = %q: want the peer's table and a lost card named after the peer", ps)
	}
	if up := run1("--host", "vicuna", "up", "--force", "qwen"); !strings.Contains(up, "on vicuna") || upBody["model"] != "qwen" || upBody["force"] != true {
		t.Errorf("up = %q, body %v", up, upBody)
	}
	if down := run1("down", "qwen", "--host=vicuna"); strings.TrimSpace(down) != "stopped on vicuna" {
		t.Errorf("down = %q", down)
	}
	// The flag does not leak into the next run.
	if hostName = "left over"; true {
		var out, errb bytes.Buffer
		_ = run([]string{"version"}, &out, &errb)
		if hostName != "" {
			t.Errorf("hostName = %q after a run without --host", hostName)
		}
	}
}

func TestHostMetricsReadsThePeersDocument(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	var since string
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /forward/vicuna/metrics": func(w http.ResponseWriter, r *http.Request) {
			since = r.URL.Query().Get("since")
			m := testMetrics()
			m.Host = "vicuna"
			_ = json.NewEncoder(w).Encode(m)
		},
		"GET /metrics": func(http.ResponseWriter, *http.Request) { t.Error("this Host's own /metrics was called") },
	})
	var out, errb bytes.Buffer
	if err := run([]string{"metrics", "--since=7d", "--host", "vicuna"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "vicuna  ") || since != "7d" {
		t.Errorf("since %q, output %q: want the peer's document with the window passed on", since, out.String())
	}
}

func TestHostRefusalListsTheCommandsThatTakeIt(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	var out, errb bytes.Buffer
	err := run([]string{"models", "--host", "vicuna"}, &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "(down, fit, free, install, keep, metrics, ps and up do)") {
		t.Fatalf("err = %v", err)
	}
}

func TestHostFailureMessageNamesThePeer(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /forward/vicuna/fit": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":"vicuna runs an older vesta without this route; update it","code":"outdated"}`))
		},
	})
	var out, errb bytes.Buffer
	err := run([]string{"fit", "qwen", "--host", "vicuna"}, &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "vicuna runs an older vesta") {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallFollowsTheLogOnAPeer(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	prev := installPoll
	installPoll = time.Millisecond
	t.Cleanup(func() { installPoll = prev })
	var gets atomic.Int32
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /forward/vicuna/install": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(install.Status{Phase: install.PhaseBuilding})
		},
		"GET /forward/vicuna/install": func(w http.ResponseWriter, r *http.Request) {
			if gets.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"phase":"building","log":"building\n","offset":9}`))
				return
			}
			if r.URL.Query().Get("offset") != "9" {
				t.Errorf("second poll asked offset %q, want 9", r.URL.Query().Get("offset"))
			}
			_, _ = w.Write([]byte(`{"phase":"done","log":"done\n","offset":14}`))
		},
	})
	var out, errb bytes.Buffer
	if err := run([]string{"install", "--host", "vicuna", "m.strata"}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "building\ndone\ninstalled m.strata on vicuna\n" {
		t.Errorf("output = %q", got)
	}
}
