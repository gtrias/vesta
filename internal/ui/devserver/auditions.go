//go:build uidev

package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/quota"
)

// The Roles view's fake backend: GET /roles and the /auditions routes of the Audition contract, answered from memory
// so a browser can judge, save and see the tallies move without a GPU, a session store or omp. The same paths are
// answered under /ui/api/ for a paired browser; they are registered on the UI's mux ahead of the control allowlist.

// fakeAudition is one Audition's fixed part. base is the tally of verdicts already given before this dev server
// started, per group; the pairs below add to it as they are judged.
type fakeAudition struct {
	role, candidate, reference string
	base                       map[string]fakeTally
	medianS, costUSD           [2]float64 // candidate, reference
	stale                      bool
	pushError                  string // what saving answers as push_error, to show a failed push
}

type fakeTally struct{ win, tie, loss int }

// fakePair is one answered, unjudged sample. candidateIsA says which side the candidate's answer is on.
type fakePair struct {
	id, role, candidate, group, project string
	tokens                              int
	thinking, tools                     string
	task, start, tail                   string
	cand, ref                           string
	candidateIsA                        bool
}

var fakeAuditions = []fakeAudition{
	{
		role: "default", candidate: "anthropic/claude-sonnet-5-5", reference: "anthropic/claude-opus-5-5",
		base: map[string]fakeTally{
			"tool-short":   {win: 5, tie: 6, loss: 2},
			"tool-long":    {win: 2, tie: 3, loss: 2},
			"reply-short":  {win: 1, tie: 4, loss: 0},
			"after-switch": {win: 0, tie: 1, loss: 3},
		},
		medianS: [2]float64{8.4, 12.1}, costUSD: [2]float64{1.84, 9.21},
	},
	{
		role: "task", candidate: "vesta/qwen4", reference: "anthropic/claude-haiku-4-5",
		base: map[string]fakeTally{
			"tool-short": {win: 3, tie: 2, loss: 4},
			"reply-long": {win: 1, tie: 1, loss: 2},
		},
		medianS: [2]float64{4.9, 2.6}, costUSD: [2]float64{0, 0.31}, stale: true,
		pushError: "remote: rejected (the dev server's second Audition always fails its push, to show the error)",
	},
}

var fakePairs = []fakePair{
	{
		id: "a1b2c3d4e5", role: "default", candidate: "anthropic/claude-sonnet-5-5", group: "tool-short",
		project: "vesta", tokens: 142_300, thinking: "high", tools: "bash, read, edit, grep",
		task:         "Make `Role<T>` generic over the Harness so `roles.Choice` stops carrying two strings & a bool.\nKeep the JSON the same.",
		start:        "Assignment: simplify the Choice type in internal/roles without changing GET /roles.\nRead the existing tests first.",
		tail:         "assistant: I read internal/roles/roles.go and the tests.\ntool(grep): 14 matches for \"Choice{\"\nassistant: Two callers build a Choice by hand; the rest go through Decide.",
		cand:         "I will keep the exported fields and replace the two string fields with one `Model` value:\n\n```go\ntype Choice struct {\n\tHarness string `json:\"harness\"`\n\tModel   Model  `json:\"model\"`\n}\n```\n\nThen update `Decide` and the two literal callers.",
		ref:          "Before touching the type, I'll run `go test ./internal/roles/...` to pin the current JSON, so the refactor can be checked against it. Then I'll change `Choice` and fix the two literal callers.",
		candidateIsA: true,
	},
	{
		id: "f6a7b8c9d0", role: "default", candidate: "anthropic/claude-sonnet-5-5", group: "reply-long",
		project: "gallery-app", tokens: 88_900, thinking: "medium", tools: "bash, read",
		task:         "Why does the `<Gallery>` component re-render on every keystroke in the search box?",
		start:        "Assignment: performance pass on the gallery page.",
		tail:         "assistant: The search input is controlled by the page component.\ntool(read): Gallery.tsx (212 lines)",
		cand:         "Because `query` lives in the page's state and `<Gallery items={items.filter(...)}>` receives a fresh array on every render, so React sees new props each time. Wrap the filter in `useMemo` keyed on `[items, query]` and memoise Gallery with `React.memo`.",
		ref:          "The filter result is a new array each render, and `<Gallery>` isn't memoised. `useMemo` the filtered list and wrap the component in `React.memo`; otherwise typing will keep repainting every card.",
		candidateIsA: false,
	},
	{
		id: "0912ab34cd", role: "task", candidate: "vesta/qwen4", group: "tool-short",
		project: "booking-api", tokens: 31_200, thinking: "", tools: "read, grep, bash",
		task:         "",
		start:        "You are a subagent. Task: list every call to `Booking.refund` outside tests and say which of them pass a nil context.\nReturn a table of file:line and whether the context can be nil.",
		tail:         "tool(grep): 9 matches for \"Booking.refund(\"\nassistant: Nine call sites; I'll open the six outside tests.",
		cand:         "Opening the six files outside tests one by one:\n\n1. `handlers/refund.go:48`\n2. `jobs/expire.go:112`\n3. `jobs/expire.go:140`\n4. `admin/cancel.go:77`\n5. `api/v2/refund.go:33`\n6. `cmd/backfill/main.go:61`",
		ref:          "Reading `jobs/expire.go` first: it has two of the nine call sites and builds its own context, which tells me whether the nil case can happen there.",
		candidateIsA: true,
	},
}

// fakePlans is GET /plans: the fixture's five Plans computed by the real Pace from readings placed relative to now, so
// the card shows one ahead of Pace with a ceiling in use, one behind with a Surplus, one whose ceiling is full, one
// whose reading is stale and one that pays per token.
func fakePlans(now time.Time) control.PlansReply {
	readings := fixtureReadings(now)
	return control.PlansReply{
		Plans:       quota.States(quota.Default(), fixturePlans, readings, now),
		Readings:    readings,
		Errors:      []string{},
		Unreachable: []control.Unreached{},
	}
}

// fakeAuditionStore is the Audition routes' memory: the verdicts given and the Auditions saved this run.
type fakeAuditionStore struct {
	mu       sync.Mutex
	cat      *cookbook.Live
	cookbook string                 // the Cookbook's directory, where the Exams are
	first    bool                   // a Host's first run: the Cookbook declares no Plans and claims no Roles, and no peer is unreachable
	verdicts map[string]fakeVerdict // sample + "\x00" + candidate
	saved    map[string]bool        // role + "\x00" + candidate: its Cookbook summary matches
	commits  int
}

type fakeVerdict struct{ pick, note string }

// newFakeAuditionStore makes the store of a fixture: the full Fleet's Plans and Roles, or none of either on a lone Host
// (single and empty), whose first-run states the Roles view shows.
func newFakeAuditionStore(fixture string, cat *cookbook.Live, cookbookDir string) *fakeAuditionStore {
	return &fakeAuditionStore{cat: cat, cookbook: cookbookDir, first: !fleeted(fixture), verdicts: map[string]fakeVerdict{}, saved: map[string]bool{}}
}

func (s *fakeAuditionStore) isSaved(a fakeAudition) bool {
	return s.saved[a.role+"\x00"+a.candidate]
}

// outcome is what a pick means for the candidate: win, tie or loss.
func (p fakePair) outcome(pick string) string {
	switch {
	case pick == "tie":
		return "tie"
	case (pick == "A") == p.candidateIsA:
		return "win"
	default:
		return "loss"
	}
}

// summary is the Audition as GET /auditions lists it: the base tally plus the verdicts given here.
func (s *fakeAuditionStore) summary(a fakeAudition) map[string]any {
	groups := map[string]fakeTally{}
	for g, t := range a.base {
		groups[g] = t
	}
	left := 0
	for _, p := range fakePairs {
		if p.role != a.role || p.candidate != a.candidate {
			continue
		}
		v, ok := s.verdicts[p.id+"\x00"+p.candidate]
		if !ok {
			left++
			continue
		}
		t := groups[p.group]
		switch p.outcome(v.pick) {
		case "win":
			t.win++
		case "tie":
			t.tie++
		default:
			t.loss++
		}
		groups[p.group] = t
	}
	var total fakeTally
	out := map[string]any{}
	for g, t := range groups {
		total.win, total.tie, total.loss = total.win+t.win, total.tie+t.tie, total.loss+t.loss
		out[g] = map[string]int{"n": t.win + t.tie + t.loss, "win": t.win, "tie": t.tie, "loss": t.loss}
	}
	return map[string]any{
		"role": a.role, "candidate": a.candidate, "reference": a.reference,
		"n": total.win + total.tie + total.loss, "win": total.win, "tie": total.tie, "loss": total.loss, "groups": out,
		"median_s": map[string]float64{"candidate": a.medianS[0], "reference": a.medianS[1]},
		"cost_usd": map[string]float64{"candidate": a.costUSD[0], "reference": a.costUSD[1]},
		"stale":    a.stale, "saved": s.isSaved(a), "left": left,
	}
}

func (s *fakeAuditionStore) list() map[string]any {
	sums := []map[string]any{}
	pending := 0
	for _, a := range fakeAuditions {
		m := s.summary(a)
		pending += m["left"].(int)
		sums = append(sums, m)
	}
	return map[string]any{"auditions": sums, "pending": pending, "save_min": audition.SaveMinPct}
}

// next is the first unjudged pair for the optional role and candidate, or nil. The page gets the sides as a and b and
// never which of them is the candidate's.
func (s *fakeAuditionStore) next(role, candidate string) map[string]any {
	var match []fakePair
	for _, p := range fakePairs {
		if (role == "" || p.role == role) && (candidate == "" || p.candidate == candidate) {
			match = append(match, p)
		}
	}
	done := 0
	for _, p := range match {
		if _, ok := s.verdicts[p.id+"\x00"+p.candidate]; ok {
			done++
		}
	}
	for _, p := range match {
		if _, ok := s.verdicts[p.id+"\x00"+p.candidate]; ok {
			continue
		}
		a, b := p.ref, p.cand
		if p.candidateIsA {
			a, b = p.cand, p.ref
		}
		return map[string]any{
			"sample": map[string]any{
				"id": p.id, "role": p.role, "group": p.group, "project": p.project, "context_tokens": p.tokens,
				"thinking": p.thinking, "tools": p.tools, "task": p.task, "start": p.start, "tail": p.tail,
				"reference": map[string]any{"model": "reference"},
			},
			"a": a, "b": b, "candidate": p.candidate, "done": done, "total": len(match),
		}
	}
	return nil
}

// serve answers one Audition or Roles request. path is the route without the /ui/api prefix.
func (s *fakeAuditionStore) serve(w http.ResponseWriter, r *http.Request, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method + " " + path {
	case "GET /roles":
		if s.first {
			writeFake(w, http.StatusOK, map[string]any{"roles": []any{}, "errors": []string{}, "unreachable": []any{}})
			return
		}
		writeFake(w, http.StatusOK, fakeRoles(s.cat.Current(), s.cookbook, time.Now()))
	case "GET /plans":
		if s.first {
			writeFake(w, http.StatusOK, control.PlansReply{Plans: []quota.PlanState{}, Readings: []quota.Reading{}, Errors: []string{}, Unreachable: []control.Unreached{}})
			return
		}
		writeFake(w, http.StatusOK, fakePlans(time.Now()))
	case "GET /auditions":
		writeFake(w, http.StatusOK, s.list())
	case "GET /auditions/next":
		next := s.next(r.URL.Query().Get("role"), r.URL.Query().Get("candidate"))
		if next == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeFake(w, http.StatusOK, next)
	case "POST /auditions/verdicts":
		var body struct{ Sample, Candidate, Pick, Note string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !slices.Contains([]string{"A", "B", "tie"}, body.Pick) {
			writeFake(w, http.StatusBadRequest, map[string]string{"error": "pick must be A, B or tie"})
			return
		}
		s.verdicts[body.Sample+"\x00"+body.Candidate] = fakeVerdict{body.Pick, body.Note}
		for _, a := range fakeAuditions {
			if a.candidate == body.Candidate {
				delete(s.saved, a.role+"\x00"+a.candidate) // the Cookbook's summary no longer matches
			}
		}
		w.WriteHeader(http.StatusNoContent)
	case "POST /auditions/save":
		var body struct{ Role, Candidate string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeFake(w, http.StatusBadRequest, map[string]string{"error": "bad body"})
			return
		}
		i := slices.IndexFunc(fakeAuditions, func(a fakeAudition) bool { return a.role == body.Role && a.candidate == body.Candidate })
		if i < 0 {
			writeFake(w, http.StatusNotFound, map[string]string{"error": "no such Audition"})
			return
		}
		s.commits++
		s.saved[body.Role+"\x00"+body.Candidate] = true
		writeFake(w, http.StatusOK, map[string]any{
			"commit": fakeCommit(s.commits), "push_error": fakeAuditions[i].pushError,
		})
	default:
		writeFake(w, http.StatusNotFound, map[string]string{"error": "no such route"})
	}
}

// fakeCommit is a commit id for the nth save: 40 hex digits.
func fakeCommit(n int) string {
	sum := sha1.Sum([]byte{byte(n)})
	return hex.EncodeToString(sum[:])
}

func writeFake(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// auditionRoutes puts the fake routes on the UI's mux, with the checks the UI makes for any call: a paired browser
// and, for writes, the UI header.
func auditionRoutes(mux *http.ServeMux, keys *clients.Keys, fixture string, cat *cookbook.Live, cookbookDir string) {
	s := newFakeAuditionStore(fixture, cat, cookbookDir)
	const prefix = "/ui/api"
	h := func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie("vesta_ui")
		if err != nil {
			writeFake(w, http.StatusUnauthorized, map[string]string{"error": "not paired"})
			return
		}
		if cl, ok := keys.Lookup(c.Value); !ok || cl.Harness != "web" {
			writeFake(w, http.StatusUnauthorized, map[string]string{"error": "not paired"})
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-Vesta-UI") != "1" {
			writeFake(w, http.StatusForbidden, map[string]string{"error": "missing UI header"})
			return
		}
		s.serve(w, r, strings.TrimPrefix(r.URL.Path, prefix))
	}
	for _, p := range []string{"/roles", "/plans", "/auditions", "/auditions/next", "/auditions/verdicts", "/auditions/save"} {
		mux.HandleFunc(prefix+p, h)
	}
}
