package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/vestahq/vesta/internal/prove"
)

// proveControl answers POST /prove with res and records the request it got.
func proveControl(t *testing.T, res prove.Result) *prove.Request {
	t.Helper()
	var got prove.Request
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /prove": func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(res)
		},
	})
	return &got
}

func TestProvePrintsAPassingProof(t *testing.T) {
	req := proveControl(t, prove.Result{Recipe: "rtx-5090-32gb/qwen4-35b-a3b.basalt.1m", Deployment: "qwen4-35b-a3b.basalt.1m",
		Passed: true, Gates: "load chat reasoning tools context speed", TPS: 361.4, Prefill: 30123, PeakVRAM: 30 << 30,
		Evidence: "/home/user/.local/share/vesta/proofs/rtx-5090-32gb.qwen4.json",
		Path:     "recipes/nvidia/rtx-5090-32gb/qwen4-35b-a3b.basalt.1m.json", Commit: "0123456789abcdef0123"})
	var out bytes.Buffer
	if err := runProve([]string{"--keep-running", "qwen4"}, &out); err != nil {
		t.Fatal(err)
	}
	if *req != (prove.Request{Model: "qwen4", KeepRunning: true}) {
		t.Fatalf("request = %+v", *req)
	}
	want := "rtx-5090-32gb/qwen4-35b-a3b.basalt.1m  passed  gates load chat reasoning tools context speed  decode 361 t/s" +
		"  prefill 30123 t/s  peak 30.0 GiB\n" +
		"  proof: recipes/nvidia/rtx-5090-32gb/qwen4-35b-a3b.basalt.1m.json (commit 0123456789ab)\n" +
		"  evidence: /home/user/.local/share/vesta/proofs/rtx-5090-32gb.qwen4.json\n" +
		"  qwen4-35b-a3b.basalt.1m stopped\n"
	if out.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
	}
}

// Failed gates print the result and exit 1, so a script sees the proof did not pass.
func TestProveExitsOneWhenAGateFails(t *testing.T) {
	proveControl(t, prove.Result{Recipe: "rtx-5090-32gb/m.fake.256k", Deployment: "m.fake.256k", Gates: "load chat",
		Failed: "tools", TPS: 40, Evidence: "/tmp/run.json"})
	var out bytes.Buffer
	err := runProve([]string{"m"}, &out)
	if !errors.Is(err, errNotProven) {
		t.Fatalf("runProve = %v, want errNotProven", err)
	}
	if want := "rtx-5090-32gb/m.fake.256k  failed: tools  gates load chat  decode 40 t/s  peak ?\n" +
		"  evidence: /tmp/run.json\n  m.fake.256k stopped\n"; out.String() != want {
		t.Fatalf("output =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestProveRequiresOneModel(t *testing.T) {
	for _, args := range [][]string{nil, {"a", "b"}, {"--bogus", "a"}} {
		if err := runProve(args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Fatalf("runProve(%v) = %v, want errUsage", args, err)
		}
	}
}
