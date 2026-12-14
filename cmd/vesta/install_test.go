package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/install"
)

// installControl serves an install that logs chunks, one per GET, then ends in last.
func installControl(t *testing.T, chunks []string, last install.Status, posted *map[string]any) {
	t.Helper()
	prev := installPoll
	installPoll = time.Millisecond
	t.Cleanup(func() { installPoll = prev })
	var gets atomic.Int32
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /install": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewDecoder(r.Body).Decode(posted)
			_ = json.NewEncoder(w).Encode(install.Status{Phase: install.PhaseBuilding})
		},
		"GET /install": func(w http.ResponseWriter, r *http.Request) {
			n := int(gets.Add(1)) - 1
			st, text := install.Status{Phase: install.PhaseBuilding}, ""
			if n < len(chunks) {
				text = chunks[n]
			}
			if n >= len(chunks)-1 {
				st = last
			}
			offset := 0
			for _, c := range chunks[:min(n+1, len(chunks))] {
				offset += len(c)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"phase": st.Phase, "error": st.Error, "log": text,
				"offset": offset})
		},
	})
}

func TestInstallFollowsTheLog(t *testing.T) {
	var posted map[string]any
	installControl(t, []string{"building\n", "preparing\n", "done\n"}, install.Status{Phase: install.PhaseDone}, &posted)
	var out bytes.Buffer
	if err := runInstall([]string{"--force", "m.strata.128k"}, &out); err != nil {
		t.Fatal(err)
	}
	if posted["model"] != "m.strata.128k" || posted["force"] != true {
		t.Fatalf("posted %v", posted)
	}
	if out.String() != "building\npreparing\ndone\ninstalled m.strata.128k\n" {
		t.Fatalf("out = %q", out.String())
	}
}

func TestInstallFailureIsAnError(t *testing.T) {
	var posted map[string]any
	installControl(t, []string{"boom\n"}, install.Status{Phase: install.PhaseFailed, Error: "prepare /bin/sh: exit status 3"},
		&posted)
	var out bytes.Buffer
	err := runInstall([]string{"m.strata.128k"}, &out)
	if err == nil || err.Error() != "install m.strata.128k: prepare /bin/sh: exit status 3" || out.String() != "boom\n" {
		t.Fatalf("err = %v, out = %q", err, out.String())
	}
}

func TestInstallAfterADaemonRestartIsNotInstalled(t *testing.T) {
	var posted map[string]any
	installControl(t, []string{"building\n", ""}, install.Status{Phase: install.PhaseNone}, &posted)
	var out bytes.Buffer
	err := runInstall([]string{"m.strata.128k"}, &out)
	if err == nil || !strings.Contains(err.Error(), "daemon restarted") || !strings.Contains(err.Error(), "vesta install m.strata.128k again") {
		t.Fatalf("err = %v, want the restart hint", err)
	}
	if strings.Contains(out.String(), "installed") {
		t.Fatalf("out = %q: a restarted install is not installed", out.String())
	}
}

func TestInstallAlreadyAndCancel(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /install": func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(install.Status{Phase: install.PhaseDone, Already: true})
		},
		"DELETE /install": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("model") != "m.strata.128k" {
				http.Error(w, "model", http.StatusBadRequest)
			}
			_ = json.NewEncoder(w).Encode(install.Status{Phase: install.PhaseFailed, Error: "cancelled"})
		},
	})
	var out bytes.Buffer
	if err := runInstall([]string{"m.strata.128k"}, &out); err != nil || !strings.Contains(out.String(), "already installed") {
		t.Fatalf("already: %v %q", err, out.String())
	}
	out.Reset()
	if err := runInstall([]string{"--cancel", "m.strata.128k"}, &out); err != nil ||
		out.String() != "m.strata.128k: failed: cancelled\n" {
		t.Fatalf("cancel: %v %q", err, out.String())
	}
	if err := runInstall([]string{"--force", "--cancel", "m"}, &out); err == nil {
		t.Fatal("--force with --cancel")
	}
}

// --source goes to the daemon with the install; --source and --cancel do not go together.
func TestInstallSendsTheSource(t *testing.T) {
	var posted map[string]any
	installControl(t, []string{"done\n"}, install.Status{Phase: install.PhaseDone}, &posted)
	for _, args := range [][]string{{"--source", "torrent", "m.strata.128k"}, {"m.strata.128k", "--source=torrent"}} {
		posted = nil
		if err := runInstall(args, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if posted["source"] != "torrent" {
			t.Fatalf("%v: posted %v", args, posted)
		}
	}
	for _, args := range [][]string{{"--source"}, {"--cancel", "--source", "hf", "m.strata.128k"}} {
		if err := runInstall(args, &bytes.Buffer{}); err == nil {
			t.Errorf("%v: want a usage error", args)
		}
	}
}
