package control

import (
	"context"
	"net/http"

	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/roles"
)

// RolesReply is the GET /roles body: the recommendation for every Role the Cookbook claims, then what could not be
// read: a Harness's config on this Host, a Host's quota readings, a peer that did not answer.
type RolesReply struct {
	Roles       []roles.Choice `json:"roles"`
	Warnings    []string       `json:"warnings"` // what omp on this Host cannot resolve or has no approval for
	Errors      []string       `json:"errors"`
	Unreachable []Unreached    `json:"unreachable"`
}

// rolesRoutes registers GET /roles, the report behind vesta roles: for each claimed Role of each Harness on this Host,
// the model it uses now and the one its Pool recommends from the Plans' states across the Fleet (ADR 0013). It
// recommends only; it writes no Harness config.
func rolesRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /roles", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Write(w, http.StatusOK, rolesReply(r.Context(), d))
	})
}

func rolesReply(ctx context.Context, d Deps) RolesReply {
	pr := plans(ctx, d, true)
	reply := RolesReply{Roles: []roles.Choice{}, Warnings: []string{}, Errors: pr.Errors, Unreachable: pr.Unreachable}
	var current map[string]map[string]string
	if d.HarnessRoles != nil {
		var errs []error
		current, errs = d.HarnessRoles()
		for _, err := range errs {
			reply.Errors = append(reply.Errors, d.Host.Name+": "+err.Error())
		}
	}
	if cat := d.Catalog.Current(); cat != nil {
		reply.Roles = roles.Recommend(cat, pr.Plans, current)
		roles.Attach(reply.Roles, cat, d.Host.Cookbook)
		if d.Warnings != nil {
			reply.Warnings = append(reply.Warnings, d.Warnings(ctx, cat, current)...)
		}
	}
	return reply
}
