package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// jsonFailure answers a control route's own error: a status and {"error": msg}.
func jsonFailure(status int, msg string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	}
}

// TestCommandMistakesAndDaemonFailuresExit checks the message on stderr and the exit status of the mistakes
// the round 7 audit found, through run and exitCode as main wires them.
func TestCommandMistakesAndDaemonFailuresExit(t *testing.T) {
	t.Cleanup(func() { hostName, jsonOut = "", false })
	forward := func(h http.HandlerFunc) map[string]http.HandlerFunc {
		return map[string]http.HandlerFunc{"GET /forward/vicuna/ps": h}
	}
	for _, c := range []struct {
		name   string
		args   []string
		routes map[string]http.HandlerFunc
		code   int
		stderr string // the whole line
	}{
		{"metrics bad since", []string{"metrics", "--since", "banana"}, nil, 2,
			`vesta: since "banana": want days as 7d or a duration as 12h`},
		{"metrics zero since", []string{"metrics", "--since", "0h"}, nil, 2,
			`vesta: since "0h": want a positive window`},
		{"metrics bad since with =", []string{"metrics", "--since=banana"}, nil, 2,
			`vesta: since "banana": want days as 7d or a duration as 12h`},
		{"pools bad since", []string{"pools", "--since", "banana"}, nil, 2,
			`vesta: since "banana": want days as 7d or a duration as 12h`},
		{"pools bad since with =", []string{"pools", "--since=-3d"}, nil, 2,
			`vesta: since "-3d": want a positive window`},
		{"version extra argument", []string{"version", "extra"}, nil, 2, "vesta: usage: vesta version"},
		{"models no match", []string{"models", "nonesuch"}, map[string]http.HandlerFunc{
			"GET /models": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(modelsReply()) },
		}, 1, `vesta: no recipe matches "nonesuch"`},
		{"models no match here", []string{"models", "--here", "3090"}, map[string]http.HandlerFunc{
			"GET /models": func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(modelsReply()) },
		}, 1, `vesta: no recipe matches "3090" on this Host`},
		{"ps --host on a daemon without /forward", []string{"ps", "--host", "vicuna"}, nil, 1,
			"vesta: this Host's vesta serve is older than this vesta (it has no route GET /ps): restart it"},
		{"ps on a daemon without the route", []string{"ps"}, nil, 1,
			"vesta: this Host's vesta serve is older than this vesta (it has no route GET /ps): restart it"},
		{"ps --host unknown Host", []string{"ps", "--host", "vicuna"},
			forward(jsonFailure(http.StatusNotFound, "no host vicuna in the Fleet (vesta host ls lists them)")), 1,
			"vesta: no host vicuna in the Fleet (vesta host ls lists them)"},
		{"ps --host key refused", []string{"ps", "--host", "vicuna"},
			forward(jsonFailure(http.StatusUnauthorized, "vicuna refused this Host's key; run vesta host add again")), 1,
			"vesta: vicuna refused this Host's key; run vesta host add again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hostName, jsonOut = "", false
			fakeControl(t, c.routes)
			var out, errb bytes.Buffer
			err := run(c.args, &out, &errb)
			code := exitCode(err, &errb)
			if code != c.code {
				t.Errorf("exit %d, want %d (err %v)", code, c.code, err)
			}
			if got := strings.TrimSpace(errb.String()); got != c.stderr {
				t.Errorf("stderr = %q, want %q", got, c.stderr)
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", out.String())
			}
		})
	}
}
