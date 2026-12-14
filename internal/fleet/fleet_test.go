package fleet

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var cube = Peer{Name: "vicuna", SSH: "vicuna", URL: "http://100.64.0.2:7700", Cards: []string{"rtx-3090-24gb"}}

func open(t *testing.T, dir string) *Fleet {
	t.Helper()
	f, err := Open(dir, "alpaca")
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestOpenWithoutFileHasNoPeers(t *testing.T) {
	f := open(t, t.TempDir())
	if p := f.Peers(); len(p) != 0 {
		t.Fatalf("peers = %v, want none", p)
	}
}

func TestNilFleetHasNoPeers(t *testing.T) {
	var f *Fleet
	if f.Peers() != nil {
		t.Fatal("nil fleet listed peers")
	}
	if _, ok := f.Token("x"); ok {
		t.Fatal("nil fleet has a token")
	}
}

func TestPutAndSetTokenSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir)
	other := Peer{Name: "deck", URL: "http://100.1.2.3:7700", Cards: []string{"steam-deck"}}
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	if err := f.Put(other); err != nil {
		t.Fatal(err)
	}
	if err := f.SetToken("vicuna", "vesta_abc"); err != nil {
		t.Fatal(err)
	}
	g := open(t, dir)
	got := g.Peers()
	if len(got) != 2 || got[0].Name != "vicuna" || got[1].Name != "deck" || got[0].SSH != "vicuna" ||
		!slices.Equal(got[0].Cards, cube.Cards) {
		t.Fatalf("peers after reopen = %+v", got)
	}
	if tok, ok := g.Token("vicuna"); !ok || tok != "vesta_abc" {
		t.Fatalf("token = %q, %v", tok, ok)
	}
	if _, ok := g.Token("deck"); ok {
		t.Fatal("deck has a token nobody stored")
	}
	for _, p := range []string{filepath.Join(dir, "hosts.json"), KeyPath(dir, "vicuna")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %o, want 600", p, info.Mode().Perm())
		}
	}
}

func TestPutReplacesInPlaceAndDropsToken(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir)
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	if err := f.Put(Peer{Name: "deck", URL: "http://100.1.2.3:7700", Cards: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	if err := f.SetToken("vicuna", "old"); err != nil {
		t.Fatal(err)
	}
	moved := cube
	moved.URL = "http://100.9.9.9:7700"
	if err := f.Put(moved); err != nil {
		t.Fatal(err)
	}
	got := f.Peers()
	if len(got) != 2 || got[0].Name != "vicuna" || got[0].URL != moved.URL {
		t.Fatalf("peers = %+v, want vicuna replaced in first place", got)
	}
	if _, ok := f.Token("vicuna"); ok {
		t.Fatal("token kept across a re-join")
	}
	if _, err := os.Stat(KeyPath(dir, "vicuna")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("token file still there: %v", err)
	}
}

func TestPutRejectsInvalidPeers(t *testing.T) {
	f := open(t, t.TempDir())
	for _, p := range []Peer{
		{Name: "alpaca", URL: "http://1.2.3.4:7700", Cards: []string{"x"}}, // this Host's own name
		{Name: "fleet", URL: "http://1.2.3.4:7700", Cards: []string{"x"}},  // the web UI's "all Hosts"
		{Name: "Bad Name", URL: "http://1.2.3.4:7700", Cards: []string{"x"}},
		{Name: "a", URL: "http://1.2.3.4:7700"},                                           // no cards
		{Name: "a", URL: "http://1.2.3.4:7700/v1", Cards: []string{"x"}},                  // a path
		{Name: "a", URL: "1.2.3.4:7700", Cards: []string{"x"}},                            // no scheme
		{Name: strings.Repeat("a", 60), URL: "http://1.2.3.4:7700", Cards: []string{"x"}}, // peer- prefix would not fit
	} {
		if err := f.Put(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("Put(%+v) = %v, want ErrInvalid", p, err)
		}
	}
	if len(f.Peers()) != 0 {
		t.Fatal("an invalid peer was stored")
	}
}

func TestOpenRejectsBadFiles(t *testing.T) {
	for name, body := range map[string]string{
		"malformed": `{"hosts": [`,
		"own name":  `{"hosts": [{"name": "alpaca", "url": "http://1.2.3.4:7700", "cards": ["x"]}]}`,
		"twice":     `{"hosts": [{"name": "a", "url": "http://1.2.3.4:7700", "cards": ["x"]}, {"name": "a", "url": "http://1.2.3.4:7700", "cards": ["x"]}]}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "hosts.json"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir, "alpaca"); err == nil || !strings.Contains(err.Error(), "hosts.json") {
			t.Errorf("%s: err = %v, want an error naming hosts.json", name, err)
		}
	}
}

func TestSetTokenAndRemoveNeedAKnownPeer(t *testing.T) {
	f := open(t, t.TempDir())
	if err := f.SetToken("ghost", "t"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetToken = %v, want ErrNotFound", err)
	}
	if err := f.Remove("ghost"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove = %v, want ErrNotFound", err)
	}
}

func TestSetTokenRejectsBlankOrSpacedTokens(t *testing.T) {
	f := open(t, t.TempDir())
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"", "a b", "a\n"} {
		if err := f.SetToken("vicuna", tok); !errors.Is(err, ErrInvalid) {
			t.Errorf("SetToken(%q) = %v, want ErrInvalid", tok, err)
		}
	}
}

func TestRemoveDeletesEntryAndToken(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir)
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	if err := f.SetToken("vicuna", "t"); err != nil {
		t.Fatal(err)
	}
	if err := f.Remove("vicuna"); err != nil {
		t.Fatal(err)
	}
	if len(open(t, dir).Peers()) != 0 {
		t.Fatal("peer still listed after reopen")
	}
	if _, err := os.Stat(KeyPath(dir, "vicuna")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("token file still there: %v", err)
	}
}

func TestSelfURL(t *testing.T) {
	cases := []struct {
		listen []string
		want   string
	}{
		{[]string{"127.0.0.1:7700", "100.64.0.1:7700"}, "http://100.64.0.1:7700"},
		{[]string{"0.0.0.0:7700", "192.168.1.19:7700"}, "http://192.168.1.19:7700"},
		{[]string{"[::1]:7700", "[fd7a::1]:7700"}, "http://[fd7a::1]:7700"},
		{[]string{"localhost:7700", "vicuna.ts.net:7700"}, "http://vicuna.ts.net:7700"},
	}
	for _, c := range cases {
		got, err := SelfURL(c.listen)
		if err != nil || got != c.want {
			t.Errorf("SelfURL(%v) = %q, %v; want %q", c.listen, got, err, c.want)
		}
	}
	if _, err := SelfURL([]string{"127.0.0.1:7700", ":7700"}); err == nil {
		t.Error("loopback and unspecified only: want an error")
	}
}

func TestPutKeepsTheSSHTargetOfTheEntryItReplaces(t *testing.T) {
	f := open(t, t.TempDir())
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	joined := cube // what the joined side sends: no SSH target
	joined.SSH = ""
	joined.Cards = []string{"rtx-3090-24gb", "rtx-3090-24gb"}
	if err := f.Put(joined); err != nil {
		t.Fatal(err)
	}
	if got := f.Peers(); len(got) != 1 || got[0].SSH != "vicuna" || len(got[0].Cards) != 2 {
		t.Fatalf("peers = %+v, want the SSH target kept and the cards replaced", got)
	}
	other := cube
	other.SSH = "cube.lan"
	if err := f.Put(other); err != nil {
		t.Fatal(err)
	}
	if got := f.Peers(); got[0].SSH != "cube.lan" {
		t.Fatalf("ssh = %q, want the new target to win", got[0].SSH)
	}
}

func TestPutRefusesAnotherNameForAURL(t *testing.T) {
	f := open(t, t.TempDir())
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	if err := f.SetToken("vicuna", "tok"); err != nil {
		t.Fatal(err)
	}
	renamed := cube
	renamed.Name = "cube"
	renamed.URL = "HTTP://100.64.0.2:7700/" // the same endpoint
	err := f.Put(renamed)
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "vicuna") {
		t.Fatalf("err = %v, want ErrConflict naming vicuna", err)
	}
	if got := f.Peers(); len(got) != 1 || got[0].Name != "vicuna" {
		t.Fatalf("peers = %+v", got)
	}
	if tok, ok := f.Token("vicuna"); !ok || tok != "tok" {
		t.Fatal("a refused Put cost the other peer its token")
	}
	same := cube // the same peer again is no conflict
	if err := f.Put(same); err != nil {
		t.Fatal(err)
	}
}

func TestRestorePutsAPeerBackAsItWas(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir)
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	if err := f.SetToken("vicuna", "old"); err != nil {
		t.Fatal(err)
	}
	prev := f.Peers()[0]
	moved := cube
	moved.URL = "http://100.9.9.9:7700"
	if err := f.Put(moved); err != nil {
		t.Fatal(err)
	}
	if err := f.Restore("vicuna", &prev, "old"); err != nil {
		t.Fatal(err)
	}
	g := open(t, dir) // what is on disk, not only in memory
	if got := g.Peers(); len(got) != 1 || got[0].URL != cube.URL || got[0].SSH != "vicuna" {
		t.Fatalf("peers = %+v", got)
	}
	if tok, ok := g.Token("vicuna"); !ok || tok != "old" {
		t.Fatalf("token = %q, %v", tok, ok)
	}
	if err := f.Restore("vicuna", &prev, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Token("vicuna"); ok {
		t.Fatal("a peer that had no token has one after Restore")
	}
	if err := f.Restore("vicuna", nil, ""); err != nil || len(f.Peers()) != 0 {
		t.Fatalf("Restore(nil) = %v, peers %v", err, f.Peers())
	}
	if err := f.Restore("vicuna", nil, ""); err != nil {
		t.Fatalf("restoring an absent peer to absent: %v", err)
	}
}

func TestSetCardsReplacesTheListAndNeedsAKnownPeer(t *testing.T) {
	dir := t.TempDir()
	f := open(t, dir)
	if err := f.Put(cube); err != nil {
		t.Fatal(err)
	}
	if err := f.SetCards("vicuna", []string{"rtx-4090-24gb"}); err != nil {
		t.Fatal(err)
	}
	if got := open(t, dir).Peers(); !slices.Equal(got[0].Cards, []string{"rtx-4090-24gb"}) || got[0].SSH != "vicuna" {
		t.Fatalf("peers = %+v", got)
	}
	if err := f.SetCards("vicuna", nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty cards: %v", err)
	}
	if err := f.SetCards("nobody", []string{"x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown peer: %v", err)
	}
}

func TestReadKeyDropsTheTrailingNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "k.key")
	if err := os.WriteFile(path, []byte("sk-abc\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadKey(path); err != nil || got != "sk-abc" {
		t.Fatalf("ReadKey = %q, %v; want sk-abc", got, err)
	}
	if _, err := ReadKey(path + ".missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: err = %v, want not exist", err)
	}
}
