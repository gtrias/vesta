package control

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/cookbook"
	cooktest "github.com/vestahq/vesta/internal/cookbook/cookbooktest"
)

const (
	opusModel   = "anthropic/claude-opus-5-5"
	sonnetModel = "anthropic/claude-sonnet-5-5"
)

// auditionDeps serves the draft fixture's Cookbook with an Auditions store holding two Samples of Role default
// (reference Opus) that Sonnet answered. By the prototype's hashing Sonnet is B on 0d78c2c788 and A on 196e6dd430.
func auditionDeps(t *testing.T) (Deps, cooktest.Fixture) {
	t.Helper()
	d, f := draftDeps(t)
	d.Auditions = &audition.Store{Dir: t.TempDir()}
	for _, id := range []string{"0d78c2c788", "196e6dd430"} {
		x := audition.Sample{ID: id, Role: audition.RoleDefault, Group: "tool-short", Transcript: "secret",
			Reference: audition.Answer{Model: opusModel, Text: "REF " + id, CostUSD: 1, DurationMS: 4000}}
		if err := d.Auditions.PutSample(x); err != nil {
			t.Fatal(err)
		}
		if err := d.Auditions.PutAnswer(id, audition.Answer{Model: sonnetModel, Text: "CAND " + id, CostUSD: 0.5, DurationMS: 2000}); err != nil {
			t.Fatal(err)
		}
	}
	return d, f
}

func getAuditions(t *testing.T, h http.Handler) AuditionsReply {
	t.Helper()
	rec := send(t, h, http.MethodGet, "/auditions", "")
	var got AuditionsReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	return got
}

func TestAuditionVerdictsLastOnAPairWins(t *testing.T) {
	d, _ := auditionDeps(t)
	h := Handler(d)
	if got := getAuditions(t, h); len(got.Auditions) != 1 || got.Pending != 2 || got.Auditions[0].Left != 2 || got.Auditions[0].N != 0 {
		t.Fatalf("before any verdict: %+v", got)
	}
	// Sonnet is A on 196e6dd430: A means it won, then the judge changes their mind to B.
	body := func(pick string) string {
		return `{"sample":"196e6dd430","candidate":"` + sonnetModel + `","pick":"` + pick + `","note":"n"}`
	}
	if rec := send(t, h, http.MethodPost, "/auditions/verdicts", body("A")); rec.Code != http.StatusNoContent {
		t.Fatalf("verdict: %d %s", rec.Code, rec.Body)
	}
	got := getAuditions(t, h)
	a := got.Auditions[0]
	if a.N != 1 || a.Win != 1 || a.Left != 1 || got.Pending != 1 || a.Groups["tool-short"].Win != 1 {
		t.Fatalf("after A: %+v", got)
	}
	if rec := send(t, h, http.MethodPost, "/auditions/verdicts", body("B")); rec.Code != http.StatusNoContent {
		t.Fatalf("second verdict: %d %s", rec.Code, rec.Body)
	}
	if a = getAuditions(t, h).Auditions[0]; a.N != 1 || a.Win != 0 || a.Loss != 1 {
		t.Fatalf("after B: %+v; the last verdict on a pair counts", a)
	}
	// Sonnet is B on 0d78c2c788, so A there is a loss, and a tie is a tie.
	send(t, h, http.MethodPost, "/auditions/verdicts", `{"sample":"0d78c2c788","candidate":"`+sonnetModel+`","pick":"tie"}`)
	if a = getAuditions(t, h).Auditions[0]; a.N != 2 || a.Tie != 1 || a.Loss != 1 || a.Left != 0 {
		t.Fatalf("after the tie: %+v", a)
	}
}

func TestAuditionVerdictRefusesWhatItCannotRead(t *testing.T) {
	d, _ := auditionDeps(t)
	h := Handler(d)
	for body, want := range map[string]int{
		`{"sample":"196e6dd430","candidate":"` + sonnetModel + `","pick":"C"}`:    http.StatusBadRequest,
		`{"sample":"196e6dd430","candidate":"vesta/inkling","pick":"A"}`:          http.StatusNotFound,
		`{"sample":"nope","candidate":"` + sonnetModel + `","pick":"A"}`:          http.StatusNotFound,
		`{"sample":"../../x","candidate":"` + sonnetModel + `","pick":"A"}`:       http.StatusNotFound,
		`{"sample":"196e6dd430","candidate":"` + sonnetModel + `","pick":"skip"}`: http.StatusBadRequest,
	} {
		if rec := send(t, h, http.MethodPost, "/auditions/verdicts", body); rec.Code != want {
			t.Errorf("%s: %d %s, want %d", body, rec.Code, rec.Body, want)
		}
	}
	if got := getAuditions(t, h); got.Auditions[0].N != 0 {
		t.Fatalf("a refused verdict was recorded: %+v", got)
	}
}

func TestAuditionNextIsBlind(t *testing.T) {
	d, _ := auditionDeps(t)
	h := Handler(d)
	rec := send(t, h, http.MethodGet, "/auditions/next?role=default&candidate="+sonnetModel, "")
	var got audition.Next
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	// The prototype's hashed order puts 0d78c2c788 first, where Sonnet is B.
	if got.Sample.ID != "0d78c2c788" || got.A != "REF 0d78c2c788" || got.B != "CAND 0d78c2c788" || got.Total != 2 || got.Done != 0 {
		t.Fatalf("next = %+v", got)
	}
	if strings.Contains(rec.Body.String(), "secret") || got.Sample.Reference.Text != "" {
		t.Fatalf("the reply leaks the transcript or the reference's text: %s", rec.Body)
	}
	for _, id := range []string{"0d78c2c788", "196e6dd430"} {
		send(t, h, http.MethodPost, "/auditions/verdicts", `{"sample":"`+id+`","candidate":"`+sonnetModel+`","pick":"tie"}`)
	}
	if rec := send(t, h, http.MethodGet, "/auditions/next", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("next with nothing left: %d %s, want 204", rec.Code, rec.Body)
	}
}

func TestAuditionSaveCommitsOneSummaryFile(t *testing.T) {
	d, f := auditionDeps(t)
	h := Handler(d)
	send(t, h, http.MethodPost, "/auditions/verdicts", `{"sample":"196e6dd430","candidate":"`+sonnetModel+`","pick":"A"}`)
	if err := os.WriteFile(filepath.Join(f.Dir, "other.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if a := getAuditions(t, h).Auditions[0]; a.Saved {
		t.Fatal("saved before saving")
	}
	rec := send(t, h, http.MethodPost, "/auditions/save", `{"role":"default","candidate":"`+sonnetModel+`"}`)
	var reply saveAuditionReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || rec.Code != http.StatusOK || reply.PushError != "" {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if !strings.EqualFold(reply.Commit, run(t, f.Dir, "rev-parse", "HEAD")) {
		t.Fatalf("commit %q is not HEAD", reply.Commit)
	}
	const path = "vesta/auditions/default/anthropic_claude-sonnet-5-5.json"
	if files := run(t, f.Dir, "show", "--name-only", "--format=", "HEAD"); files != path {
		t.Fatalf("the commit holds %q, want only %s", files, path)
	}
	b, err := os.ReadFile(filepath.Join(f.Dir, path))
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(b, &file); err != nil || file["candidate"] != sonnetModel || file["reference"] != opusModel ||
		file["n"] != 1.0 || file["win"] != 1.0 {
		t.Fatalf("file %s (%v)", b, err)
	}
	if _, ok := file["saved"]; ok {
		t.Fatalf("the file holds saved/left: %s", b)
	}
	if _, ok := file["left"]; ok {
		t.Fatalf("the file holds saved/left: %s", b)
	}
	if a := getAuditions(t, h).Auditions[0]; !a.Saved {
		t.Fatal("not saved after saving")
	}
	// Saving what the Cookbook holds is no commit; a new verdict makes the Cookbook's copy out of date.
	rec = send(t, h, http.MethodPost, "/auditions/save", `{"role":"default","candidate":"`+sonnetModel+`"}`)
	if !strings.Contains(rec.Body.String(), `"commit":""`) {
		t.Fatalf("second save: %s", rec.Body)
	}
	send(t, h, http.MethodPost, "/auditions/verdicts", `{"sample":"0d78c2c788","candidate":"`+sonnetModel+`","pick":"B"}`)
	if a := getAuditions(t, h).Auditions[0]; a.Saved {
		t.Fatal("still saved after a new verdict")
	}
	if rec := send(t, h, http.MethodPost, "/auditions/save", `{"role":"default","candidate":"nobody/model"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("save of an unknown Audition: %d %s", rec.Code, rec.Body)
	}
}

func TestAuditionStaleWhenTheReferenceIsNoLongerInUse(t *testing.T) {
	d, _ := auditionDeps(t)
	cat := d.Catalog.Current()
	cat.Plans = map[string]cookbook.Plan{"max": {Provider: "anthropic", Models: []string{"claude-opus-5-5", "claude-sonnet-5-5"}}}
	cat.Pools = map[string]cookbook.Pool{
		"default": {Members: []cookbook.PoolMember{{Plan: "max", Model: "claude-opus-5-5"}, {Alias: "inkling"}}},
		"task":    {Members: []cookbook.PoolMember{{Plan: "max", Model: "claude-sonnet-5-5"}}},
	}
	cat.Roles = map[string]map[string]string{"omp": {"default": "default", "task": "task"}, "claude-code": {"opus": "default"}}
	current := map[string]map[string]string{"omp": {"default": "anthropic/claude-haiku-5-5"}, "codex": {"model": "vesta/qwen"}}
	d.HarnessRoles = func() (map[string]map[string]string, []error) { return current, nil }
	for _, c := range []struct {
		role, model string
		want        bool
	}{
		{"default", opusModel, true},                    // a member of the Role's Pool
		{"default", "vesta/inkling", true},              // an Alias member
		{"default", "anthropic/claude-haiku-5-5", true}, // what omp's config gives the Role now
		{"default", sonnetModel, false},                 // neither
		{"task", opusModel, false},                      // a member of another Role's Pool only
		{"task", sonnetModel, true},
		{"nothing", opusModel, false}, // a Role no Pool or config names
		{"opus", opusModel, true},     // a member of the Pool Claude Code's Role points at
		{"opus", sonnetModel, false},
		{"model", "vesta/qwen", true}, // what Codex's config gives its Role
		{"model", "vesta/inkling", false},
	} {
		if got := referenceInUse(d)(c.role, c.model); got != c.want {
			t.Errorf("referenceInUse(%s, %s) = %v, want %v", c.role, c.model, got, c.want)
		}
	}
	if a := getAuditions(t, Handler(d)).Auditions[0]; a.Stale {
		t.Fatalf("Opus is in Pool default: %+v", a)
	}
	cat.Pools["default"] = cookbook.Pool{Members: []cookbook.PoolMember{{Plan: "max", Model: "claude-sonnet-5-5"}}}
	if a := getAuditions(t, Handler(d)).Auditions[0]; !a.Stale {
		t.Fatalf("Opus left Pool default and is not what omp uses: want stale: %+v", a)
	}
}

func TestAuditionRoutesAnswer503WithoutAStore(t *testing.T) {
	d, _ := draftDeps(t)
	h := Handler(d)
	for _, r := range [][2]string{{http.MethodGet, "/auditions"}, {http.MethodGet, "/auditions/next"},
		{http.MethodPost, "/auditions/verdicts"}, {http.MethodPost, "/auditions/save"}} {
		if rec := send(t, h, r[0], r[1], `{}`); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s: %d, want 503", r[0], r[1], rec.Code)
		}
		if !UIRoute(r[0], r[1]) {
			t.Errorf("%s %s is not a browser route", r[0], r[1])
		}
	}
}

func TestAuditionImportReadsAPrototypeDir(t *testing.T) {
	d, _ := draftDeps(t)
	d.Auditions = &audition.Store{Dir: t.TempDir()}
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"samples/aaaaaaaaaa.json":                           `{"id":"aaaaaaaaaa","group":"task-tool-short","transcript":"## User\nx","reference":{"model":"anthropic/claude-haiku-5-5","text":"r"}}`,
		"results/aaaaaaaaaa__openai-codex_gpt-6.2-sol.json": `{"sample":"aaaaaaaaaa","model":"openai-codex/gpt-6.2-sol","text":"c","duration_ms":1}`,
		"verdicts.jsonl":                                    `{"sample":"aaaaaaaaaa","model":"openai-codex/gpt-6.2-sol","pick":"tie","verdict":"tie","note":"","at":1.5}` + "\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, rel)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := Handler(d)
	rec := send(t, h, http.MethodPost, "/auditions/import", `{"dir":"`+dir+`"}`)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"samples":1,"answers":1,"verdicts":1}` {
		t.Fatalf("import: %d %s", rec.Code, rec.Body)
	}
	if a := getAuditions(t, h).Auditions; len(a) != 1 || a[0].Role != audition.RoleTask || a[0].Tie != 1 {
		t.Fatalf("auditions = %+v", a)
	}
	if rec := send(t, h, http.MethodPost, "/auditions/import", `{"dir":"/nonexistent/dir"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("import of a missing dir: %d", rec.Code)
	}
}

// run runs git in dir and returns its trimmed output.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// /auditions/import and cancelling an install are the CLI's: a browser cannot call them, a peer (vesta --host) still can.
func TestCLIOnlyRoutesAreNotBrowserRoutes(t *testing.T) {
	d, _ := draftDeps(t)
	h := Handler(d)
	if rec := send(t, h, http.MethodPost, "/auditions/import", `{}`); rec.Code == http.StatusNotFound {
		t.Fatal("the CLI's socket lost /auditions/import")
	}
	for _, r := range [][2]string{{http.MethodPost, "/auditions/import"}, {http.MethodDelete, "/install"}} {
		if UIRoute(r[0], r[1]) {
			t.Errorf("%s %s is a browser route", r[0], r[1])
		}
		if !PeerRoute(r[0], r[1]) {
			t.Errorf("%s %s is not a peer route", r[0], r[1])
		}
	}
	for _, r := range [][2]string{{http.MethodGet, "/status"}, {http.MethodPost, "/auditions/save"}, {http.MethodGet, "/install"}, {http.MethodPost, "/install"}} {
		if !UIRoute(r[0], r[1]) || !PeerRoute(r[0], r[1]) {
			t.Errorf("%s %s must be both a browser and a peer route", r[0], r[1])
		}
	}
	if PeerRoute(http.MethodPost, "/forward/x") || PeerRoute(http.MethodPost, "/ui/pair") {
		t.Error("an unlisted route is a peer route")
	}
}
