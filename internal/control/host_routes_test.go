package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/fleet"
)

type hostFixture struct {
	mux     *http.ServeMux
	keys    *clients.Keys
	fl      *fleet.Fleet
	changed *atomic.Int32 // FleetChanged calls
}

func newHostFixture(t *testing.T) hostFixture { return newHostFixtureWindow(t, 0) }

// newHostFixtureWindow is newHostFixture with the join window set; 0 is the default.
func newHostFixtureWindow(t *testing.T, window time.Duration) hostFixture {
	t.Helper()
	dir := t.TempDir()
	keys, err := clients.OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	fl, err := fleet.Open(dir, "alpaca")
	if err != nil {
		t.Fatal(err)
	}
	changed := new(atomic.Int32)
	mux := http.NewServeMux()
	hostRoutes(mux, Deps{
		Host: config.Host{Name: "alpaca", Cards: []string{"rtx-5090-32gb"},
			Listen: []string{"127.0.0.1:7700", "100.64.0.1:7700"}},
		Keys:         keys,
		Fleet:        fl,
		FleetChanged: func() { changed.Add(1) },
		JoinWindow:   window,
		Version:      "3f65714",
	})
	return hostFixture{mux: mux, keys: keys, fl: fl, changed: changed}
}

func (f hostFixture) do(method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

const cubeJSON = `{"name":"vicuna","ssh":"vicuna","url":"http://100.64.0.2:7700","cards":["rtx-3090-24gb"]}`

// postCube registers vicuna and returns the token its client got.
func (f hostFixture) postCube(t *testing.T) string {
	t.Helper()
	rec := f.do(http.MethodPost, "/hosts", cubeJSON)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /hosts: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "vesta_") {
		t.Fatal("reply leaks the token")
	}
	var reply struct {
		Client  string `json:"client"`
		KeyPath string `json:"key_path"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Client != "peer-vicuna" || reply.KeyPath != f.keys.KeyPath("peer-vicuna") {
		t.Fatalf("reply = %+v", reply)
	}
	raw, err := os.ReadFile(reply.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func TestGetHostsReportsSelfAndPeers(t *testing.T) {
	f := newHostFixture(t)
	f.postCube(t)
	rec := f.do(http.MethodGet, "/hosts", "")
	var got struct {
		Self  fleet.Self   `json:"self"`
		Hosts []fleet.Peer `json:"hosts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode %s: %v", rec.Body, err)
	}
	if got.Self.Name != "alpaca" || got.Self.URL != "http://100.64.0.1:7700" || len(got.Self.Cards) != 1 {
		t.Fatalf("self = %+v", got.Self)
	}
	if len(got.Hosts) != 1 || got.Hosts[0].Name != "vicuna" || got.Hosts[0].SSH != "vicuna" {
		t.Fatalf("hosts = %+v", got.Hosts)
	}
}

func TestPostHostsRotatesThePeerClient(t *testing.T) {
	f := newHostFixture(t)
	first := f.postCube(t)
	second := f.postCube(t)
	if _, ok := f.keys.Lookup(first); ok {
		t.Fatal("the first token still authenticates after a re-join")
	}
	c, ok := f.keys.Lookup(second)
	if !ok || c.Name != "peer-vicuna" || c.Harness != "peer" {
		t.Fatalf("Lookup(second) = %+v, %v", c, ok)
	}
	if n := len(f.fl.Peers()); n != 1 {
		t.Fatalf("%d entries for vicuna, want 1", n)
	}
}

func TestPostHostsRejectsThisHostsOwnName(t *testing.T) {
	f := newHostFixture(t)
	rec := f.do(http.MethodPost, "/hosts", `{"name":"alpaca","url":"http://1.2.3.4:7700","cards":["x"]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code %d, want 400; body %s", rec.Code, rec.Body)
	}
	if len(f.keys.List()) != 0 {
		t.Fatal("a client was minted for a refused peer")
	}
}

func TestPutTokenStoresItAndNeedsAKnownPeer(t *testing.T) {
	f := newHostFixture(t)
	if rec := f.do(http.MethodPut, "/hosts/vicuna/token", `{"token":"vesta_x"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown peer: code %d, want 404", rec.Code)
	}
	f.postCube(t)
	if rec := f.do(http.MethodPut, "/hosts/vicuna/token", `{"token":"vesta_x"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("code %d, want 204; body %s", rec.Code, rec.Body)
	}
	if tok, ok := f.fl.Token("vicuna"); !ok || tok != "vesta_x" {
		t.Fatalf("token = %q, %v", tok, ok)
	}
}

func TestDeleteHostRemovesEntryTokenAndClient(t *testing.T) {
	f := newHostFixture(t)
	tok := f.postCube(t)
	if rec := f.do(http.MethodPut, "/hosts/vicuna/token", `{"token":"vesta_x"}`); rec.Code != http.StatusNoContent {
		t.Fatal(rec.Body)
	}
	if rec := f.do(http.MethodDelete, "/hosts/vicuna", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("code %d, want 204; body %s", rec.Code, rec.Body)
	}
	if len(f.fl.Peers()) != 0 {
		t.Fatal("entry still there")
	}
	if _, ok := f.fl.Token("vicuna"); ok {
		t.Fatal("token still there")
	}
	if _, ok := f.keys.Lookup(tok); ok {
		t.Fatal("peer client still authenticates")
	}
	if rec := f.do(http.MethodDelete, "/hosts/vicuna", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: code %d, want 404", rec.Code)
	}
}

func TestFleetChangesCallFleetChanged(t *testing.T) {
	f := newHostFixture(t)
	steps := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/hosts", cubeJSON, 1},
		{http.MethodPost, "/hosts", `{"name":"alpaca","url":"http://1.2.3.4:7700","cards":["x"]}`, 1}, // refused
		{http.MethodPut, "/hosts/vicuna/token", `{"token":"vesta_x"}`, 1},                             // no model change
		{http.MethodDelete, "/hosts/vicuna", "", 2},
		{http.MethodDelete, "/hosts/vicuna", "", 2}, // 404
	}
	for _, s := range steps {
		f.do(s.method, s.path, s.body)
		if int(f.changed.Load()) != s.want {
			t.Fatalf("after %s %s: FleetChanged called %d times, want %d", s.method, s.path, f.changed.Load(), s.want)
		}
	}
}

func TestGetHostsTellsTheRunningVersion(t *testing.T) {
	rec := newHostFixture(t).do(http.MethodGet, "/hosts", "")
	var got struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Version != "3f65714" {
		t.Fatalf("%d %s (%v)", rec.Code, rec.Body, err)
	}
}

func TestCommitKeepsTheJoin(t *testing.T) {
	f := newHostFixture(t)
	tok := f.postCube(t)
	if rec := f.do(http.MethodPost, "/hosts/vicuna/commit", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body)
	}
	rec := f.do(http.MethodPost, "/hosts/vicuna/rollback", "")
	if !strings.Contains(rec.Body.String(), `"unchanged"`) {
		t.Fatalf("rollback after commit: %d %s", rec.Code, rec.Body)
	}
	if _, ok := f.keys.Lookup(tok); !ok || len(f.fl.Peers()) != 1 {
		t.Fatal("a committed join was undone")
	}
}

func TestRollbackOfAFirstJoinLeavesNothing(t *testing.T) {
	f := newHostFixture(t)
	tok := f.postCube(t)
	rec := f.do(http.MethodPost, "/hosts/vicuna/rollback", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed"`) {
		t.Fatalf("rollback: %d %s", rec.Code, rec.Body)
	}
	if len(f.fl.Peers()) != 0 || len(f.keys.List()) != 0 {
		t.Fatalf("peers %v, clients %v left", f.fl.Peers(), f.keys.List())
	}
	if _, ok := f.keys.Lookup(tok); ok {
		t.Fatal("the new key still authenticates")
	}
}

func TestRollbackOfAReJoinBringsBackEntryTokenAndKey(t *testing.T) {
	f := newHostFixture(t)
	first := f.postCube(t)
	f.do(http.MethodPut, "/hosts/vicuna/token", `{"token":"vesta_theirs"}`)
	f.do(http.MethodPost, "/hosts/vicuna/commit", "")

	// The re-join the joined side sends: no SSH target, another URL and card.
	rec := f.do(http.MethodPost, "/hosts", `{"name":"vicuna","url":"http://100.9.9.9:7700","cards":["rtx-4090-24gb"]}`)
	if rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if _, ok := f.keys.Lookup(first); ok {
		t.Fatal("the re-join did not rotate the key")
	}
	if _, ok := f.fl.Token("vicuna"); ok {
		t.Fatal("the re-join kept the old token")
	}
	if got := f.fl.Peers()[0]; got.SSH != "vicuna" {
		t.Fatalf("the re-join dropped the SSH target: %+v", got)
	}

	rec = f.do(http.MethodPost, "/hosts/vicuna/rollback", "")
	if !strings.Contains(rec.Body.String(), `"restored"`) {
		t.Fatalf("rollback: %d %s", rec.Code, rec.Body)
	}
	if c, ok := f.keys.Lookup(first); !ok || c.Name != "peer-vicuna" || c.Harness != "peer" {
		t.Fatalf("the old key after rollback: %+v, %v", c, ok)
	}
	if tok, ok := f.fl.Token("vicuna"); !ok || tok != "vesta_theirs" {
		t.Fatalf("token = %q, %v", tok, ok)
	}
	if got := f.fl.Peers(); len(got) != 1 || got[0].URL != "http://100.64.0.2:7700" || got[0].SSH != "vicuna" ||
		got[0].Cards[0] != "rtx-3090-24gb" {
		t.Fatalf("peers = %+v", got)
	}
	if n := len(f.keys.List()); n != 1 {
		t.Fatalf("%d clients, want 1", n)
	}
}

func TestAJoinThatIsNeverCommittedRollsBackByItself(t *testing.T) {
	f := newHostFixtureWindow(t, 40*time.Millisecond)
	tok := f.postCube(t)
	deadline := time.Now().Add(5 * time.Second)
	for f.changed.Load() != 2 { // the join, then its rollback
		if time.Now().After(deadline) {
			t.Fatal("the join was not rolled back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(f.fl.Peers()) != 0 {
		t.Fatal("the entry of a join that never finished is still listed")
	}
	if _, ok := f.keys.Lookup(tok); ok || len(f.keys.List()) != 0 {
		t.Fatal("the key of a join that never finished still works")
	}
}

func TestAJoinStartedAgainRollsBackToBeforeTheFirst(t *testing.T) {
	f := newHostFixture(t)
	f.postCube(t) // never committed: its ssh died
	f.postCube(t)
	f.do(http.MethodPost, "/hosts/vicuna/rollback", "")
	if len(f.fl.Peers()) != 0 || len(f.keys.List()) != 0 {
		t.Fatalf("the second join's rollback restored the first's half-done state: %v, %v", f.fl.Peers(), f.keys.List())
	}
}

func TestPostHostsRefusesAnotherNameForAKnownURL(t *testing.T) {
	f := newHostFixture(t)
	old := f.postCube(t)
	f.do(http.MethodPost, "/hosts/vicuna/commit", "")
	rec := f.do(http.MethodPost, "/hosts", `{"name":"cube","url":"http://100.64.0.2:7700","cards":["rtx-3090-24gb"]}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "vicuna") {
		t.Fatalf("code %d, want 409 naming vicuna; body %s", rec.Code, rec.Body)
	}
	if _, ok := f.keys.Lookup(old); !ok || len(f.keys.List()) != 1 || len(f.fl.Peers()) != 1 {
		t.Fatal("a refused join changed the Fleet or its keys")
	}
}

func TestPutCardsRefreshesAPeersCards(t *testing.T) {
	f := newHostFixture(t)
	f.postCube(t)
	before := f.changed.Load()
	if rec := f.do(http.MethodPut, "/hosts/vicuna/cards", `{"cards":["rtx-4090-24gb","rtx-4090-24gb"]}`); rec.Code != http.StatusNoContent {
		t.Fatalf("code %d %s", rec.Code, rec.Body)
	}
	if got := f.fl.Peers()[0]; len(got.Cards) != 2 || got.Cards[0] != "rtx-4090-24gb" || got.SSH != "vicuna" {
		t.Fatalf("peer = %+v", got)
	}
	if f.changed.Load() != before+1 {
		t.Fatal("a card change must reach the models listing: FleetChanged was not called")
	}
	if rec := f.do(http.MethodPut, "/hosts/vicuna/cards", `{"cards":[]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty cards: code %d, want 400", rec.Code)
	}
	if rec := f.do(http.MethodPut, "/hosts/nobody/cards", `{"cards":["x"]}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown peer: code %d, want 404", rec.Code)
	}
}

func TestCommitAfterTheAutomaticRollbackIsRefused(t *testing.T) {
	f := newHostFixtureWindow(t, 40*time.Millisecond)
	f.postCube(t)
	deadline := time.Now().Add(5 * time.Second)
	for f.changed.Load() != 2 { // the join, then its rollback
		if time.Now().After(deadline) {
			t.Fatal("the join was not rolled back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if rec := f.do(http.MethodPost, "/hosts/vicuna/commit", ""); rec.Code != http.StatusConflict {
		t.Fatalf("commit after the rollback: %d %s, want 409", rec.Code, rec.Body)
	}
	if len(f.fl.Peers()) != 0 {
		t.Fatal("a refused commit brought the peer back")
	}
}
