package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/sockettest"
)

// fakeControl serves the routes the CLI calls on a unix socket under t.TempDir, and points
// ctlSocket at it for the duration of the test.
func fakeControl(t *testing.T, routes map[string]http.HandlerFunc) {
	t.Helper()
	sock := filepath.Join(sockettest.Dir(t), "control.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for pattern, h := range routes {
		mux.HandleFunc(pattern, h)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	prev := ctlSocket
	ctlSocket = func() string { return sock }
	t.Cleanup(func() { ctlSocket = prev })
}

func TestPsTablePrintsRows(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]deploy.Status{{
				Name: "inkling-2-mini-3d-coder.llama.cpp.64k", Alias: "coder-3d", State: "ready",
				URL: "http://127.0.0.1:8001", Served: "inkling-2-mini-3d-coder.llama.cpp.64k", PID: 4242,
			}})
		},
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"NAME", "STATE", "inkling-2-mini-3d-coder.llama.cpp.64k", "ready", "4242"} {
		if !strings.Contains(s, want) {
			t.Fatalf("ps output missing %q:\n%s", want, s)
		}
	}
}

func TestPsJSONPrintsArray(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[]"))
		},
	})
	prev := jsonOut
	jsonOut = true
	t.Cleanup(func() { jsonOut = prev })
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("ps --json = %q, want []", out.String())
	}
}

func TestPsWarnsAboutLostGPUs(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("warnings") == "" {
				t.Error("ps asked for the bare list, which has no warnings")
			}
			_ = json.NewEncoder(w).Encode(control.PsReply{
				Deployments: []deploy.Status{{Name: "inkling-2-mini.basalt.256k", Alias: "inkling", State: "failed", Cause: "gpu-lost"}},
				GPULost:     []string{"0000:01:00.0"},
				Yielded:     []deploy.Yielded{{Unit: "idol-demo.service", For: "qwen4-35b-a3b.llama.cpp", At: time.Now().Add(-3 * time.Minute)}},
				CatalogError: &cookbook.Refusal{
					Heads: []string{"abc1234"}, At: time.Date(2026, 12, 8, 7, 56, 54, 0, time.Local), Error: "alias ghost is unknown", Serving: "the last good Catalog",
				},
			})
		},
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	for _, want := range []string{"gpu-lost: 0000:01:00.0 fell off the bus; this Host needs a reboot", "catalog: refused cookbook abc1234 at 2026-12-08 07:56: alias ghost",
		"yielded: idol-demo.service was stopped 3m ago for qwen4-35b-a3b.llama.cpp; vesta does not start it again",
		"--user start idol-demo.service)"} { // the line wraps at 119 columns
		if !strings.Contains(s, want) {
			t.Fatalf("ps output missing %q:\n%s", want, s)
		}
	}
}

// ps says why no card can be used under the Deployments, and a start that waited for the card past card_wait says so
// under its row like a failure does.
func TestPsSaysWhenNoCardIsUsableAndWhenAStartIsStalled(t *testing.T) {
	why := "the driver and its libraries are two versions (kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"
	stalled := "waiting for the card for 4m with no other Deployment, claim or hold ahead of it; something outside vesta may hold the card"
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(control.PsReply{
				Deployments: []deploy.Status{{Name: "qwen4-uncensored", State: "starting", Detail: stalled}},
				GPULost:     []string{}, GPUUnusable: why,
			})
		},
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	joined := strings.Join(strings.Fields(s), " ") // the lines wrap at 119 columns
	for _, want := range []string{"detail: waiting for the card for 4m with no other Deployment, claim or hold ahead of it", "gpu-unusable: this Host: the driver and its libraries are two versions",
		"(kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ps output missing %q:\n%s", want, s)
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if len([]rune(line)) > 119 {
			t.Fatalf("line of %d columns: %q", len([]rune(line)), line)
		}
	}
}

func TestUpRequiresOneModel(t *testing.T) {
	for _, args := range [][]string{nil, {"--force"}, {"a", "b"}, {"--bogus", "a"}} {
		if err := runUp(args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Fatalf("runUp(%q) err = %v, want errUsage", args, err)
		}
	}
}

// --force goes before or after the model; without it the server checks the Host's room.
func TestUpForceFlagSendsForce(t *testing.T) {
	var got struct {
		Model string `json:"model"`
		Force bool   `json:"force"`
	}
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /up": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"name":"x","state":"ready"}`))
		},
	})
	for _, c := range []struct {
		args  []string
		force bool
	}{{[]string{"big"}, false}, {[]string{"--force", "big"}, true}, {[]string{"big", "--force"}, true}} {
		got.Force = !c.force
		if err := runUp(c.args, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if got.Model != "big" || got.Force != c.force {
			t.Fatalf("runUp(%q) sent %+v, want force %v", c.args, got, c.force)
		}
	}
}

func TestUpPrintsServerError(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /up": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "cards are held"})
		},
	})
	err := runUp([]string{"coder-3d"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "cards are held") {
		t.Fatalf("runUp err = %v, want server message", err)
	}
}

func TestFreeReleaseFlagSendsRelease(t *testing.T) {
	var got struct {
		Release bool `json:"release"`
	}
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /free": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(&got)
			_, _ = w.Write([]byte(`{"held":false}`))
		},
	})
	var out bytes.Buffer
	if err := runFree([]string{"--release"}, &out); err != nil {
		t.Fatal(err)
	}
	if !got.Release {
		t.Fatal("free --release did not send release=true")
	}
	if !strings.Contains(out.String(), "released") {
		t.Fatalf("output = %q, want released", out.String())
	}
}

func TestDownNoSocketHintsServe(t *testing.T) {
	prev := ctlSocket
	ctlSocket = func() string { return filepath.Join(t.TempDir(), "absent.sock") }
	t.Cleanup(func() { ctlSocket = prev })
	err := runDown(nil, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "vesta serve") {
		t.Fatalf("runDown err = %v, want hint to run vesta serve", err)
	}
}

func TestPsTableEndsWithTheServedFileName(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]deploy.Status{{
				Name: "qwen4", State: "ready", URL: "http://127.0.0.1:18200", PID: 7, Cause: "switch",
				Served: "/models/weights/UD-Q4_K_XL/Qwen4-00001-of-00002.gguf",
			}})
		},
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("ps output = %q, want a header and a row", out.String())
	}
	head, row := strings.Fields(lines[0]), strings.Fields(lines[1])
	if head[len(head)-1] != "SERVED" || row[len(row)-1] != "Qwen4-00001-of-00002.gguf" {
		t.Fatalf("ps output = %q, want SERVED as the last column", out.String())
	}
}

// A stopped Deployment has no engine: its address, process and served name are dashes, not a stale URL, PID 0 and the
// engine's path inside its container.
func TestPsShowsDashesForAStoppedDeployment(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode([]deploy.Status{{
				Name: "qwen4", Alias: "qwen4", State: "stopped", URL: "http://127.0.0.1:18200", Cause: "switch",
				Served: "/models/weights/UD-Q4_K_XL/Qwen4-00001-of-00002.gguf",
			}})
		},
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if got := strings.Fields(lines[1]); strings.Join(got, " ") != "qwen4 stopped qwen4 - - switch -" {
		t.Fatalf("ps row = %q", lines[1])
	}
}

// A command that needs the daemon when none runs says where it looked and the next command to run, not only that
// something is missing.
func TestNoSocketNamesTheNextStep(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "absent.sock")
	prev := ctlSocket
	ctlSocket = func() string { return sock }
	t.Cleanup(func() { ctlSocket = prev })
	err := runPs(nil, &bytes.Buffer{})
	if err == nil {
		t.Fatal("runPs without a daemon succeeded")
	}
	for _, want := range []string{"no vesta serve answers on " + sock, "vesta service install", "vesta service status", "vesta doctor"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to say %q", err, want)
		}
	}
}
