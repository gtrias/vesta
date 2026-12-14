package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/control"
)

// plans, pools and roles list a peer that did not answer with its reason.
func TestFleetReportsPrintWhyAPeerWasNotReached(t *testing.T) {
	down := []control.Unreached{{Name: "guanaco", Reason: "timeout"}, {Name: "dev-old", Reason: "older vesta"}}
	reply := func(body any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(body) }
	}
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /plans": reply(control.PlansReply{Unreachable: down}),
		"GET /pools": reply(control.PoolsReply{Window: "30d", Pools: []control.PoolReport{{Name: "auto"}}, Unreachable: down}),
		"GET /roles": reply(control.RolesReply{Unreachable: down}),
	})
	for name, run := range map[string]func([]string, *bytes.Buffer) error{
		"plans": func(a []string, b *bytes.Buffer) error { return runPlans(a, b) },
		"pools": func(a []string, b *bytes.Buffer) error { return runPools(a, b) },
		"roles": func(a []string, b *bytes.Buffer) error { return runRoles(a, b) },
	} {
		var out bytes.Buffer
		if err := run(nil, &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(out.String(), "not reached: guanaco (timeout), dev-old (older vesta)") {
			t.Errorf("%s printed:\n%s", name, out.String())
		}
	}
}
