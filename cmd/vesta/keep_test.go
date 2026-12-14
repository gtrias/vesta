package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/deploy"
)

// keepRoute answers POST /keep with the units it is given and records the body it was sent.
func keepRoute(t *testing.T, units []deploy.UnitView, got *map[string]any) map[string]http.HandlerFunc {
	t.Helper()
	return map[string]http.HandlerFunc{
		"POST /keep": func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(got); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(control.KeepReply{Units: units, Released: true})
		},
	}
}

// The unit comes before or after the flags, and the body carries the duration and the note.
func TestKeepSendsTheUnitDurationAndNote(t *testing.T) {
	until := time.Now().Add(4 * time.Hour)
	units := []deploy.UnitView{{Unit: "idol-demo.service", Active: true,
		Kept: &deploy.Keep{Unit: "idol-demo.service", At: time.Now(), Until: &until, Note: "batch for Mike"}}}
	for _, args := range [][]string{
		{"idol-demo.service", "--for", "4h", "--note", "batch for Mike"},
		{"--for", "4h", "--note", "batch for Mike", "idol-demo.service"},
	} {
		var got map[string]any
		fakeControl(t, keepRoute(t, units, &got))
		var out bytes.Buffer
		if err := runKeep(args, &out); err != nil {
			t.Fatalf("keep %v: %v", args, err)
		}
		if got["unit"] != "idol-demo.service" || got["for"] != "4h" || got["note"] != "batch for Mike" || got["release"] != nil {
			t.Fatalf("keep %v sent %v", args, got)
		}
		if s := out.String(); !strings.Contains(s, "kept for idol-demo.service") || !strings.Contains(s, "models cannot start") || !strings.Contains(s, "(batch for Mike)") {
			t.Fatalf("output = %q, want what the Keep does and its note", s)
		}
	}
}

// --release takes several units and says which had no Keep; a mistake in the command line is a usage error that
// reaches no daemon.
func TestKeepReleaseAndUsageErrors(t *testing.T) {
	var got map[string]any
	fakeControl(t, keepRoute(t, nil, &got))
	var out bytes.Buffer
	if err := runKeep([]string{"--release", "a.service", "b.service"}, &out); err != nil || got["release"] != true {
		t.Fatalf("keep --release: %v, sent %v", err, got)
	}
	if s := out.String(); !strings.Contains(s, "no longer kept for a.service") || !strings.Contains(s, "no longer kept for b.service") {
		t.Fatalf("output = %q, want both units released", s)
	}

	got = nil
	for _, args := range [][]string{
		{"--release"},
		{"--release", "--for", "1h", "a.service"},
		{"a.service", "b.service"},
		{"--for", "1h"},
		{"--nope"},
	} {
		if err := runKeep(args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Errorf("keep %v = %v, want a usage error", args, err)
		}
	}
	if got != nil {
		t.Fatalf("a usage error reached the daemon with %v", got)
	}
}

// With no argument keep lists the units, whether they run and their Keeps; a Host without yield says so.
func TestKeepListsUnits(t *testing.T) {
	until := time.Now().Add(time.Hour)
	reply := control.KeepReply{Units: []deploy.UnitView{
		{Unit: "idol-demo.service", Active: true, Kept: &deploy.Keep{Unit: "idol-demo.service", At: time.Now(), Until: &until, Note: "batch"}},
		{Unit: "demo.service"},
	}}
	fakeControl(t, map[string]http.HandlerFunc{"GET /keep": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(reply) }})
	var out bytes.Buffer
	if err := runKeep(nil, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[1], "running") || !strings.Contains(lines[1], "(batch)") ||
		!strings.Contains(lines[2], "stopped") || !strings.HasSuffix(strings.TrimSpace(lines[2]), "-") {
		t.Fatalf("output = %q", out.String())
	}

	fakeControl(t, map[string]http.HandlerFunc{"GET /keep": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"units":[]}`)) }})
	out.Reset()
	if err := runKeep(nil, &out); err != nil || !strings.Contains(out.String(), "no yield") {
		t.Fatalf("output = %q, %v, want it to say the Host lists no yield", out.String(), err)
	}
}

// `vesta ps` shows a Keep in force and how to end it.
func TestPsShowsKeeps(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(control.PsReply{
				Deployments: []deploy.Status{}, GPULost: []string{}, Yielded: []deploy.Yielded{},
				Kept: []deploy.Keep{{Unit: "idol-demo.service", At: time.Now(), Note: "batch"}},
			})
		},
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	if s := strings.Join(strings.Fields(out.String()), " "); !strings.Contains(s, "kept: the card is kept for idol-demo.service until released (batch)") ||
		!strings.Contains(s, "vesta keep --release idol-demo.service") {
		t.Fatalf("ps = %q, want the Keep and how to release it", s)
	}
}
