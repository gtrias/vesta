package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
)

// failingCtl is ctl, except that the request method+" "+path fails.
func failingCtl(ctl ctlFunc, method, path string) ctlFunc {
	return func(m, p string, body, out any) error {
		if m == method && p == path {
			return errors.New("injected failure")
		}
		return ctl(m, p, body, out)
	}
}

// joinedPair is two Hosts that host add joined, with the tokens each uses to call the other.
type joinedPair struct {
	a, b         *side
	tokAB, tokBA string // A's token for B, B's token for A
	peerA, peerB fleet.Peer
}

func newJoinedPair(t *testing.T) joinedPair {
	t.Helper()
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	p := joinedPair{a: a, b: b, peerA: b.fl.Peers()[0], peerB: a.fl.Peers()[0]}
	p.tokAB, _ = a.fl.Token("vicuna")
	p.tokBA, _ = b.fl.Token("alpaca")
	return p
}

// wantUntouched fails unless both Hosts still hold the entries, tokens and keys of p, and each token still works.
func (p joinedPair) wantUntouched(t *testing.T) {
	t.Helper()
	if got := p.a.fl.Peers(); len(got) != 1 || got[0].SSH != "vicuna" || got[0].URL != p.peerB.URL {
		t.Fatalf("A's peers = %+v, want %+v", got, p.peerB)
	}
	if got := p.b.fl.Peers(); len(got) != 1 || got[0].URL != p.peerA.URL {
		t.Fatalf("B's peers = %+v, want %+v", got, p.peerA)
	}
	if tok, _ := p.a.fl.Token("vicuna"); tok != p.tokAB {
		t.Fatal("A's token for B changed")
	}
	if tok, _ := p.b.fl.Token("alpaca"); tok != p.tokBA {
		t.Fatal("B's token for A changed")
	}
	if c, ok := p.b.keys.Lookup(p.tokAB); !ok || c.Name != "peer-alpaca" {
		t.Fatalf("A's token no longer works on B: %+v %v", c, ok)
	}
	if c, ok := p.a.keys.Lookup(p.tokBA); !ok || c.Name != "peer-vicuna" {
		t.Fatalf("B's token no longer works on A: %+v %v", c, ok)
	}
	if len(p.a.keys.List()) != 1 || len(p.b.keys.List()) != 1 {
		t.Fatal("a client was added or lost")
	}
}

func TestFailedReAddKeepsEveryTokenOnBothSides(t *testing.T) {
	p := newJoinedPair(t)
	sshTo(t, p.b)
	// A's own serve refuses to store B's new token, after B already rotated its key for A and A rotated its own.
	ctl := failingCtl(p.a.ctl, http.MethodPut, "/hosts/vicuna/token")
	err := hostAdd("vicuna", defaultRemoteVESTA, ctl, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"this Host: the entry, token and key for vicuna from before are back", "the other Host: "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
	p.wantUntouched(t)
}

func TestFailedFirstAddLeavesNeitherSideWithAHalfJoin(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, b)
	err := hostAdd("vicuna", defaultRemoteVESTA, failingCtl(a.ctl, http.MethodPut, "/hosts/vicuna/token"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "vicuna was not known before and is not now") {
		t.Fatalf("err = %v", err)
	}
	for _, s := range []*side{a, b} {
		if len(s.fl.Peers()) != 0 || len(s.keys.List()) != 0 {
			t.Fatalf("%s: peers %v, clients %v left behind", s.name, s.fl.Peers(), s.keys.List())
		}
	}
}

func TestReAddOfAFailedConfirmRollsHereBack(t *testing.T) {
	p := newJoinedPair(t)
	sshTo(t, p.b)
	// B stores the token and confirms, but this Host's commit then fails: this Host rolls back and says so.
	err := hostAdd("vicuna", defaultRemoteVESTA, failingCtl(p.a.ctl, http.MethodPost, "/hosts/vicuna/commit"), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "run host add again") {
		t.Fatalf("err = %v", err)
	}
	if tok, _ := p.a.fl.Token("vicuna"); tok != p.tokAB {
		t.Fatal("this Host did not go back to the token it had")
	}
}

func TestHostAddRefusesANewNameAtAKnownURL(t *testing.T) {
	p := newJoinedPair(t)
	// vicuna was renamed in its host.json and now joins as "cube" at the same address.
	renamed := newSide(t, "cube", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, renamed)
	err := hostAdd("vicuna", defaultRemoteVESTA, p.a.ctl, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "already listed as vicuna") ||
		!strings.Contains(err.Error(), "vesta host rm vicuna") {
		t.Fatalf("err = %v", err)
	}
	if len(p.a.fl.Peers()) != 1 || p.a.fl.Peers()[0].Name != "vicuna" {
		t.Fatalf("A's peers = %+v", p.a.fl.Peers())
	}
	if len(renamed.fl.Peers()) != 0 || len(renamed.keys.List()) != 0 {
		t.Fatalf("the renamed Host kept half a join: %v, %v", renamed.fl.Peers(), renamed.keys.List())
	}
}

func TestReAddFromTheOtherSideKeepsItsSSHTarget(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	sshTo(t, a)
	if err := hostAdd("alpaca", defaultRemoteVESTA, b.ctl, io.Discard); err != nil { // B learns how to ssh to A
		t.Fatal(err)
	}
	sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil { // A joins B again: B's entry is replaced
		t.Fatal(err)
	}
	if got := b.fl.Peers(); len(got) != 1 || got[0].SSH != "alpaca" {
		t.Fatalf("B's peers = %+v, want the SSH target host add recorded kept", got)
	}
}

// silentSession is a session whose far end never answers; Kill ends it. kills counts them.
func silentSession(kills *int) session {
	inR, inW := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, inR) }()
	outR, outW := io.Pipe()
	return session{In: inW, Out: outR, Wait: func() error { return errors.New("signal: killed") },
		Kill: func() { *kills++; outW.Close() }}
}

func TestHostAddOfAHostThatSaysNothingGivesUp(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	var kills int
	prev, prevDeadline := openSession, joinDeadline
	openSession = func(string, string, ...string) (session, error) { return silentSession(&kills), nil }
	joinDeadline = 50 * time.Millisecond
	t.Cleanup(func() { openSession, joinDeadline = prev, prevDeadline })
	start := time.Now()
	err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "no answer within 50ms") || !strings.Contains(err.Error(), "this Host: nothing changed") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second || kills != 1 {
		t.Fatalf("gave up after %v with %d kills", time.Since(start), kills)
	}
}

func TestHostRmOfAHostThatSaysNothingWarnsAndStillRemoves(t *testing.T) {
	p := newJoinedPair(t)
	var kills int
	prev, prevDeadline := openSession, joinDeadline
	openSession = func(string, string, ...string) (session, error) { return silentSession(&kills), nil }
	joinDeadline = 50 * time.Millisecond
	t.Cleanup(func() { openSession, joinDeadline = prev, prevDeadline })
	var out bytes.Buffer
	if err := hostRm("vicuna", defaultRemoteVESTA, p.a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	if len(p.a.fl.Peers()) != 0 || !strings.Contains(out.String(), "no answer within 50ms") ||
		!strings.Contains(out.String(), "run `vesta host rm alpaca` there") {
		t.Fatalf("peers %v, output %q", p.a.fl.Peers(), out.String())
	}
}

func TestHostAddWithNoRemoteVestaPointsAtTheFlag(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	prev := openSession
	openSession = func(string, string, ...string) (session, error) { // ssh ran, the shell found no vesta and exited 127
		return session{In: nopWriteCloser{io.Discard}, Out: strings.NewReader(""), Wait: func() error { return errors.New("exit status 127") }}, nil
	}
	t.Cleanup(func() { openSession = prev })
	err := hostAdd("vicuna", "/opt/vesta", a.ctl, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "is vesta at /opt/vesta on that Host?") ||
		!strings.Contains(err.Error(), "--remote-vesta PATH") {
		t.Fatalf("err = %v", err)
	}
}

type nopWriteCloser struct{ io.Writer }

func (nopWriteCloser) Close() error { return nil }

func TestSSHArgsTimeOutOnAHostThatIsOff(t *testing.T) {
	got := sshArgs("user@cube", "~/.local/bin/vesta", "peer", "join")
	if i := slices.Index(got, "user@cube"); i < 0 || !slices.Equal(got[i:], []string{"user@cube", "~/.local/bin/vesta", "peer", "join"}) {
		t.Fatalf("target, remote and arguments must come last: %q", got)
	}
	for _, want := range []string{"BatchMode=yes", "ConnectTimeout=10", "ServerAliveInterval=5", "ServerAliveCountMax=3"} {
		if !slices.Contains(got, want) {
			t.Errorf("ssh options lack %s: %q", want, got)
		}
	}
}

func TestHostAddWarnsWhenTheNewPeerDoesNotAnswerAsItShould(t *testing.T) {
	cases := []struct {
		name  string
		probe peerProbe
		want  string
	}{
		{"down", peerProbe{State: "down", Reason: "timeout"}, "vicuna did not answer at http://100.64.0.2:7700 (timeout)"},
		{"another Host", peerProbe{State: "up", Host: "someone-else"}, "answers as someone-else"},
		{"fine", peerProbe{State: "up", Host: "vicuna"}, ""},
		{"an older vesta", peerProbe{State: "up"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
			b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
			sshTo(t, b)
			var probedWith string
			probePeer = func(_ context.Context, _ fleet.Peer, token string) peerProbe { probedWith = token; return c.probe }
			var out bytes.Buffer
			if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, &out); err != nil {
				t.Fatal(err)
			}
			if tok, _ := a.fl.Token("vicuna"); probedWith != tok || tok == "" {
				t.Errorf("probed with %q, the token for the peer is %q", probedWith, tok)
			}
			warned := strings.Contains(out.String(), "warn: ")
			if warned != (c.want != "") || (c.want != "" && !strings.Contains(out.String(), c.want)) {
				t.Fatalf("output %q, want warning %q", out.String(), c.want)
			}
			if len(a.fl.Peers()) != 1 {
				t.Fatal("a warning must not undo the add")
			}
		})
	}
}

func TestHostLsMarksARenamedHostAndKeepsItsCards(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	if err := a.fl.Put(fleet.Peer{Name: "vicuna", URL: "http://100.64.0.2:7700", Cards: []string{"rtx-3090-24gb"}}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", a.base)
	prev := probePeer
	probePeer = func(context.Context, fleet.Peer, string) peerProbe {
		return peerProbe{State: "up", Host: "cube", Cards: []string{"rtx-4090-24gb"}}
	}
	t.Cleanup(func() { probePeer = prev })
	var out bytes.Buffer
	if err := hostLs(a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "answers as cube; vesta host rm vicuna, then vesta host add it again") {
		t.Fatalf("output:\n%s", out.String())
	}
	if got := a.fl.Peers()[0].Cards; !slices.Equal(got, []string{"rtx-3090-24gb"}) {
		t.Fatalf("cards = %v: another Host's cards must not be taken for vicuna's", got)
	}
	jsonOut = true
	t.Cleanup(func() { jsonOut = false })
	out.Reset()
	if err := hostLs(a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || rows[0]["answers_as"] != "cube" {
		t.Fatalf("json %s (%v)", out.String(), err)
	}
}

func TestHostLsRefreshesTheCardsAPeerReports(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	for _, p := range []fleet.Peer{
		{Name: "vicuna", URL: "http://100.64.0.2:7700", Cards: []string{"rtx-3090-24gb"}},
		{Name: "old", URL: "http://100.64.0.9:7700", Cards: []string{"rtx-2080"}},
	} {
		if err := a.fl.Put(p); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", a.base)
	prev := probePeer
	probePeer = func(_ context.Context, p fleet.Peer, _ string) peerProbe {
		if p.Name == "old" { // an older vesta: no cards in its hello
			return peerProbe{State: "up", Host: "old"}
		}
		return peerProbe{State: "up", Host: p.Name, Cards: []string{"rtx-3090-24gb", "rtx-3090-24gb"}}
	}
	t.Cleanup(func() { probePeer = prev })
	var out bytes.Buffer
	if err := hostLs(a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	got := a.fl.Peers()
	if !slices.Equal(got[0].Cards, []string{"rtx-3090-24gb", "rtx-3090-24gb"}) || !slices.Equal(got[1].Cards, []string{"rtx-2080"}) {
		t.Fatalf("peers = %+v", got)
	}
	if !strings.Contains(out.String(), "rtx-3090-24gb,rtx-3090-24gb") {
		t.Fatalf("the table shows the old cards:\n%s", out.String())
	}
}

func TestPeerJoinThatLosesTheAddingHostUndoesItsSide(t *testing.T) {
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	hello, _ := json.Marshal(joinHello{Name: "alpaca", URL: "http://100.64.0.1:7700", Cards: []string{"c"}})
	var out bytes.Buffer
	err := peerJoin(b.ctl, bytes.NewReader(append(hello, '\n')), &out) // ssh died before the token came
	if err == nil {
		t.Fatal("peerJoin succeeded without the adding Host's token")
	}
	if !strings.Contains(out.String(), `"token"`) {
		t.Fatalf("B never answered the hello: %q", out.String())
	}
	if len(b.fl.Peers()) != 0 || len(b.keys.List()) != 0 {
		t.Fatalf("B kept %v and %v", b.fl.Peers(), b.keys.List())
	}
}
