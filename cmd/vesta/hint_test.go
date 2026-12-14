package main

import (
	"bytes"
	"net/http"
	"strings"
	"testing"
)

// A recipe on a card this Host lacks: the error names the Hosts that have it, and --host names the right one.
func TestFitNotOnThisHostNamesTheHostsThatHaveIt(t *testing.T) {
	t.Cleanup(func() { hostName, jsonOut = "", false })
	notHere := jsonFailure(http.StatusNotFound, `no recipe: "qwen4-3090" runs on card rtx-3090-24gb, not on this host`)
	models := func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, modelsReply()) }
	for _, c := range []struct {
		name   string
		args   []string
		routes map[string]http.HandlerFunc
		stderr string
	}{
		{"no --host", []string{"fit", "qwen4-3090"}, map[string]http.HandlerFunc{"GET /fit": notHere, "GET /models": models},
			`vesta: no recipe: "qwen4-3090" runs on card rtx-3090-24gb, not on this host; it runs on vicuna: add --host vicuna`},
		{"asked of a peer", []string{"fit", "--host", "guanaco", "qwen4-3090"}, map[string]http.HandlerFunc{
			"GET /forward/guanaco/fit": notHere, "GET /forward/guanaco/models": models},
			`vesta: no recipe: "qwen4-3090" runs on card rtx-3090-24gb, not on guanaco; it runs on vicuna: add --host vicuna`},
		{"no Host has it", []string{"fit", "qwen4-3090"}, map[string]http.HandlerFunc{
			"GET /fit":    jsonFailure(http.StatusNotFound, `no recipe: "qwen4-3090" runs on card rtx-9999, not on this host`),
			"GET /models": models},
			`vesta: no recipe: "qwen4-3090" runs on card rtx-9999, not on this host`},
	} {
		t.Run(c.name, func(t *testing.T) {
			hostName, jsonOut = "", false
			fakeControl(t, c.routes)
			var out, errb bytes.Buffer
			err := run(c.args, &out, &errb)
			if code := exitCode(err, &errb); code != 1 {
				t.Errorf("exit %d, want 1 (err %v)", code, err)
			}
			if got := strings.TrimSpace(errb.String()); got != c.stderr {
				t.Errorf("stderr:\n got %s\nwant %s", got, c.stderr)
			}
		})
	}
}
