package control

import (
	"context"
	"errors"
	"net/http"

	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/starter"
)

// StartReply is GET /start: what the web UI's Get started card shows while this Host has served no request. Doctor,
// Suggest, Tools, Alias and Curl come from Deps.Start (the CLI's own `vesta doctor`, `suggest` and `connect`, read the
// way they read them); Served is the daemon's: whether its Store holds a request.
type StartReply struct {
	Doctor  StartDoctor  `json:"doctor"`
	Suggest StartSuggest `json:"suggest"`
	// Tools are the Harnesses `vesta connect` knows, with whether one is on PATH and whether it has a Client.
	Tools []StartTool `json:"tools"`
	// Alias is the model a Harness asks for (the Cookbook's default alias), "" until a model has an alias.
	Alias string `json:"alias"`
	// Curl is a request any HTTP client can repeat, with the key of the Client `other` read from its file; "" while
	// there is no alias to ask for.
	Curl string `json:"curl,omitempty"`
	// Served is true once this Host has answered a request.
	Served bool `json:"served"`
}

// StartDoctor is `vesta doctor --json` for the card: ok is "nothing blocking"; Passed counts the checks that passed.
type StartDoctor struct {
	OK       bool                `json:"ok"`
	Blocking []preflight.Finding `json:"blocking"`
	ToFix    []preflight.Finding `json:"to_fix"`
	Passed   int                 `json:"passed"`
}

// StartSuggest is `vesta suggest` for the card: the first pick, or why there is none and the closest recipe.
type StartSuggest struct {
	Card    string            `json:"card"`
	Pick    *starter.Pick     `json:"pick,omitempty"`
	Why     string            `json:"why,omitempty"`
	Closest *starter.Rejected `json:"closest,omitempty"`
}

// StartTool is one Harness of `vesta connect`.
type StartTool struct {
	Harness   string `json:"harness"`
	Found     bool   `json:"found"`     // its program is on PATH
	Connected bool   `json:"connected"` // a Client of that Harness exists
	Command   string `json:"command"`   // the command that connects it
}

// startRoutes registers GET /start. A daemon built without Deps.Start answers 503.
func startRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /start", func(w http.ResponseWriter, r *http.Request) {
		if d.Start == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not serve the Get started card"))
			return
		}
		reply, err := d.Start(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		reply.Tools = nonNil(reply.Tools)
		reply.Doctor.Blocking = nonNil(reply.Doctor.Blocking)
		reply.Doctor.ToFix = nonNil(reply.Doctor.ToFix)
		if d.Store != nil {
			rows, err := d.Store.Requests(d.Host.Name, 1, 0)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			reply.Served = len(rows) > 0
		}
		httpjson.Write(w, http.StatusOK, reply)
	})
}

// StartFunc reads what the Get started card shows that only the CLI's code knows how to read.
type StartFunc func(ctx context.Context) (StartReply, error)
