package control

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/cookbook/draft"
	"github.com/vestahq/vesta/internal/deploy"
	"github.com/vestahq/vesta/internal/httpjson"
)

// ProfileView is one engine profile with its recipes on this Host's cards, as the Profiles view shows it.
type ProfileView struct {
	ID       string              `json:"id"`
	Kind     string              `json:"kind"` // "host" or "container"
	Engine   string              `json:"engine"`
	Template bool                `json:"template"` // false for a frozen launch, which has no settings
	Pin      string              `json:"pin"`      // the first 12 hex of its pin; "" when it cannot be pinned
	About    string              `json:"about"`
	Defaults map[string]any      `json:"defaults"` // empty for a frozen launch
	Adapter  bool                `json:"adapter"`  // a Draft on it may apply a LoRA adapter
	Recipes  []ProfileRecipeView `json:"recipes"`
}

// ProfileRecipeView is one recipe on a profile.
type ProfileRecipeView struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"` // Short(), the run name
	Model   string            `json:"model"`
	Card    string            `json:"card"`
	Alias   string            `json:"alias"` // "" when no alias points at it
	Source  string            `json:"source"`
	Draft   bool              `json:"draft"`
	Proven  bool              `json:"proven"`
	Values  map[string]any    `json:"values"`  // every setting with this recipe's value; empty on a frozen launch
	Adapter *cookbook.Adapter `json:"adapter"` // its LoRA adapter; null for none
	Ctx     int               `json:"ctx"`
	State   string            `json:"state"`  // its latest run's deploy.State, "stopped" when it never ran
	Error   string            `json:"error"`  // why its launch does not render; "" when it does
	Launch  cookbook.Launch   `json:"launch"` // what it runs: the base the Profiles view compares a preview with
}

// saveReply is the POST /drafts body.
type saveReply struct {
	ID        string `json:"id"`
	Path      string `json:"path"`
	PushError string `json:"push_error"` // "" when the push worked
}

// draftRoutes registers the Profiles view's routes: the profiles and their recipes, and Drafts preview, save and
// delete. Saving and deleting reload the Catalog before they answer, so the next request sees the change.
func draftRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /profiles", func(w http.ResponseWriter, r *http.Request) {
		httpjson.Write(w, http.StatusOK, Profiles(d))
	})
	mux.HandleFunc("POST /drafts/preview", func(w http.ResponseWriter, r *http.Request) {
		var req draft.Request
		if !decode(w, r, &req) {
			return
		}
		plan, err := draft.Build(d.Catalog.Current(), d.Host.Cards, req)
		if err != nil {
			writeError(w, draftStatus(err), err)
			return
		}
		httpjson.Write(w, http.StatusOK, plan)
	})
	mux.HandleFunc("POST /drafts", func(w http.ResponseWriter, r *http.Request) {
		if d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
			return
		}
		var req draft.Request
		if !decode(w, r, &req) {
			return
		}
		plan, err := draft.Build(d.Catalog.Current(), d.Host.Cards, req)
		if err != nil {
			writeError(w, draftStatus(err), err)
			return
		}
		pushErr, err := d.Drafts.Save(r.Context(), plan)
		if err != nil {
			writeError(w, draftStatus(err), err)
			return
		}
		code := http.StatusOK
		if !plan.Exists {
			code = http.StatusCreated
			if err := d.Reload(); err != nil {
				writeError(w, http.StatusInternalServerError, fmt.Errorf("saved %s, but the Catalog did not reload: %w", plan.ID, err))
				return
			}
		}
		httpjson.Write(w, code, saveReply{ID: plan.ID, Path: plan.Path, PushError: errText(pushErr)})
	})
	mux.HandleFunc("DELETE /drafts", func(w http.ResponseWriter, r *http.Request) {
		if d.Drafts == nil {
			writeError(w, http.StatusServiceUnavailable, errors.New("this Host does not write its Cookbook"))
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			writeError(w, http.StatusBadRequest, errors.New("id is required"))
			return
		}
		pushErr, err := d.Drafts.Delete(r.Context(), d.Catalog.Current(), id)
		if err != nil {
			writeError(w, draftStatus(err), err)
			return
		}
		if err := d.Reload(); err != nil {
			writeError(w, http.StatusInternalServerError, fmt.Errorf("removed %s, but the Catalog did not reload: %w", id, err))
			return
		}
		httpjson.Write(w, http.StatusOK, map[string]string{"push_error": errText(pushErr)})
	})
}

// draftStatus maps draft errors to HTTP status codes.
func draftStatus(err error) int {
	switch {
	case errors.Is(err, draft.ErrInvalid):
		return http.StatusBadRequest
	case errors.Is(err, draft.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, draft.ErrNotFound):
		return http.StatusNotFound
	default:
		return http.StatusInternalServerError
	}
}

// errText is err's message, or "" for nil.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Profiles lists every profile or frozen launch that has a recipe on this Host's cards, with those recipes: profiles
// with a Cookbook recipe first, then by id; within one, Cookbook recipes first, then by id.
func Profiles(d Deps) []ProfileView {
	cat := d.Catalog.Current()
	latest := latestRuns(d.Manager.List())
	byID := map[string]*ProfileView{}
	ours := map[string]bool{}
	for _, r := range cat.Recipes {
		if !slices.Contains(d.Host.Cards, r.Card) {
			continue
		}
		id := r.LaunchID()
		pv, ok := byID[id]
		if !ok {
			v, found := profileView(cat, id)
			if !found {
				continue
			}
			pv = &v
			byID[id] = pv
		}
		pv.Recipes = append(pv.Recipes, recipeView(cat, r, latest))
		ours[id] = ours[id] || r.Source == "cookbook"
	}
	out := make([]ProfileView, 0, len(byID))
	for _, pv := range byID {
		slices.SortFunc(pv.Recipes, func(a, b ProfileRecipeView) int {
			return cmp.Or(cmp.Compare(sourceRank(a.Source), sourceRank(b.Source)), cmp.Compare(a.ID, b.ID))
		})
		out = append(out, *pv)
	}
	slices.SortFunc(out, func(a, b ProfileView) int {
		return cmp.Or(-boolCompare(ours[a.ID], ours[b.ID]), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func sourceRank(source string) int {
	if source == "cookbook" {
		return 0
	}
	return 1
}

func boolCompare(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// profileView describes the template profile or frozen launch id, without recipes.
func profileView(cat *cookbook.Catalog, id string) (ProfileView, bool) {
	if p, ok := cat.Profiles[id]; ok {
		return ProfileView{ID: id, Kind: kindName(p.Kind), Engine: p.Engine, Template: true, Pin: shortPin(p.Pin()),
			About: p.About, Defaults: p.Defaults, Adapter: p.TakesAdapter(), Recipes: []ProfileRecipeView{}}, true
	}
	if l, ok := cat.Launches[id]; ok {
		about, _ := l.Raw["about"].(string)
		return ProfileView{ID: id, Kind: kindName(l.Kind), Engine: l.Engine, Pin: shortPin(cookbook.Pin(l)),
			About: about, Defaults: map[string]any{}, Recipes: []ProfileRecipeView{}}, true
	}
	return ProfileView{}, false
}

// recipeView describes r with its settings, its rendered context and its latest run.
func recipeView(cat *cookbook.Catalog, r cookbook.Recipe, latest map[string]deploy.Status) ProfileRecipeView {
	v := ProfileRecipeView{ID: r.ID, Name: r.Short(), Model: r.Model, Card: r.Card, Alias: cat.AliasFor(r.ID),
		Source: r.Source, Draft: r.Draft, Proven: r.Proven(), Values: map[string]any{}, Adapter: r.Adapter,
		State: string(deploy.Stopped)}
	if p, ok := cat.Profiles[r.LaunchID()]; ok {
		v.Values = p.Settings(r)
	}
	if l, err := cat.Launch(r); err != nil {
		v.Error = err.Error()
	} else {
		v.Ctx, v.Launch = l.Ctx, l
	}
	if s, ok := latest[r.ID]; ok {
		v.State = string(s.State)
	}
	return v
}

func kindName(kind string) string {
	if kind == "host" {
		return "host"
	}
	return "container"
}

// shortPin is the first 12 hex of a pin, or "" when there is none.
func shortPin(pin string, err error) string {
	if err != nil {
		return ""
	}
	return pin[:min(12, len(pin))]
}
