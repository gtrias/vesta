package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
)

// side is one Host in these tests: a real control handler over its own fleet and client registry in a temp dir.
type side struct {
	name string
	base string // stands in for XDG_CONFIG_HOME; the vesta config dir is base/vesta
	keys *clients.Keys
	fl   *fleet.Fleet
	ctl  ctlFunc
}

// newSide builds a Host named name. addr is its tailnet listen address; "" means it listens on loopback only.
func newSide(t *testing.T, name, addr, card string) *side {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "vesta")
	keys, err := clients.OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	fl, err := fleet.Open(dir, name)
	if err != nil {
		t.Fatal(err)
	}
	listen := []string{"127.0.0.1:7700"}
	if addr != "" {
		listen = append(listen, addr)
	}
	h := control.Handler(control.Deps{
		Host:  config.Host{Name: name, Cards: []string{card}, Listen: listen},
		Keys:  keys,
		Fleet: fl,
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &side{name: name, base: base, keys: keys, fl: fl, ctl: httpCtl(srv.URL)}
}

// httpCtl is call against an HTTP base URL instead of the unix socket, with the same error shape.
func httpCtl(base string) ctlFunc {
	return func(method, path string, body, out any) error {
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				return err
			}
			rd = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, base+path, rd)
		if err != nil {
			return err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode >= 300 {
			var e struct {
				Error string `json:"error"`
			}
			_ = json.NewDecoder(res.Body).Decode(&e)
			return fmt.Errorf("%s %s: %d %s", method, path, res.StatusCode, e.Error)
		}
		if out != nil {
			return json.NewDecoder(res.Body).Decode(out)
		}
		return nil
	}
}

// sshTo replaces openSession with in-memory sessions whose far end runs vesta peer on b, and records each call's
// target and arguments.
func sshTo(t *testing.T, b *side) *[]string {
	t.Helper()
	var calls []string
	prev := openSession
	openSession = func(target, remote string, args ...string) (session, error) {
		calls = append(calls, target+" "+remote+" "+strings.Join(args, " "))
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			var err error
			switch {
			case slices.Equal(args, []string{"peer", "join"}):
				err = peerJoin(b.ctl, inR, outW)
			case len(args) == 4 && args[0] == "peer" && args[1] == "leave" && args[2] == "--name":
				err = peerLeave(args[3], b.ctl)
			default:
				err = fmt.Errorf("unexpected remote command %q", args)
			}
			outW.Close()
			_, _ = io.Copy(io.Discard, inR) // a remote process keeps reading stdin until it closes
			done <- err
		}()
		return session{In: inW, Out: outR, Wait: func() error { return <-done }}, nil
	}
	prevProbe := probePeer
	probePeer = func(_ context.Context, p fleet.Peer, _ string) peerProbe { return peerProbe{State: "up", Host: p.Name} }
	t.Cleanup(func() { openSession, probePeer = prev, prevProbe })
	return &calls
}

func TestHostAddRegistersBothSides(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	calls := sshTo(t, b)
	var out bytes.Buffer
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	if want := []string{"vicuna ~/.local/bin/vesta peer join"}; !slices.Equal(*calls, want) {
		t.Fatalf("ssh calls = %q, want %q", *calls, want)
	}
	pa, pb := a.fl.Peers(), b.fl.Peers()
	if len(pa) != 1 || pa[0].Name != "vicuna" || pa[0].SSH != "vicuna" || pa[0].URL != "http://100.64.0.2:7700" ||
		!slices.Equal(pa[0].Cards, []string{"rtx-3090-24gb"}) {
		t.Fatalf("A's peers = %+v", pa)
	}
	if len(pb) != 1 || pb[0].Name != "alpaca" || pb[0].SSH != "" || pb[0].URL != "http://100.64.0.1:7700" {
		t.Fatalf("B's peers = %+v", pb)
	}
	tokAB, ok := a.fl.Token("vicuna")
	if c, found := b.keys.Lookup(tokAB); !ok || !found || c.Name != "peer-alpaca" || c.Harness != "peer" {
		t.Fatalf("A's token for B authenticates on B as %+v (%v, %v)", c, ok, found)
	}
	tokBA, ok := b.fl.Token("alpaca")
	if c, found := a.keys.Lookup(tokBA); !ok || !found || c.Name != "peer-vicuna" {
		t.Fatalf("B's token for A authenticates on A as %+v (%v, %v)", c, ok, found)
	}
	if !strings.Contains(out.String(), "added vicuna (rtx-3090-24gb) at http://100.64.0.2:7700") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestHostAddAgainRotatesBothTokens(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	oldAB, _ := a.fl.Token("vicuna")
	oldBA, _ := b.fl.Token("alpaca")
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	newAB, _ := a.fl.Token("vicuna")
	newBA, _ := b.fl.Token("alpaca")
	if _, ok := b.keys.Lookup(oldAB); ok {
		t.Fatal("A's old token still works on B")
	}
	if _, ok := a.keys.Lookup(oldBA); ok {
		t.Fatal("B's old token still works on A")
	}
	if _, ok := b.keys.Lookup(newAB); !ok {
		t.Fatal("A's new token does not work on B")
	}
	if _, ok := a.keys.Lookup(newBA); !ok {
		t.Fatal("B's new token does not work on A")
	}
	if len(a.fl.Peers()) != 1 || len(b.fl.Peers()) != 1 {
		t.Fatal("re-adding duplicated an entry")
	}
}

func TestHostAddRefusesAPeerWithTheSameName(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "alpaca", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, b)
	err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "both Hosts are named alpaca") {
		t.Fatalf("err = %v", err)
	}
	if len(a.fl.Peers()) != 0 || len(b.fl.Peers()) != 0 {
		t.Fatal("a refused join changed a fleet")
	}
}

func TestHostAddNeedsAnAddressPeersCanReach(t *testing.T) {
	a := newSide(t, "alpaca", "", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	calls := sshTo(t, b)
	err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "listens only on loopback") {
		t.Fatalf("err = %v", err)
	}
	if len(*calls) != 0 {
		t.Fatal("SSH was opened for a Host that cannot join")
	}
}

func TestHostRmRemovesBothSides(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	calls := sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := hostRm("vicuna", defaultRemoteVESTA, a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	if (*calls)[1] != "vicuna ~/.local/bin/vesta peer leave --name alpaca" {
		t.Fatalf("ssh calls = %q", *calls)
	}
	if len(a.fl.Peers()) != 0 || len(b.fl.Peers()) != 0 {
		t.Fatalf("peers left: A %v, B %v", a.fl.Peers(), b.fl.Peers())
	}
	for _, c := range append(a.keys.List(), b.keys.List()...) {
		t.Fatalf("client %s left behind", c.Name)
	}
	if strings.Contains(out.String(), "warn") {
		t.Fatalf("output = %q, want no warning", out.String())
	}
}

func TestHostRmOnTheJoinedSideWarnsToRunItOnTheOther(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	calls := sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := hostRm("alpaca", defaultRemoteVESTA, b.ctl, &out); err != nil {
		t.Fatal(err)
	}
	if len(*calls) != 1 {
		t.Fatalf("ssh calls = %q, want only the join", *calls)
	}
	if !strings.Contains(out.String(), "run `vesta host rm vicuna` there too") {
		t.Fatalf("output = %q", out.String())
	}
}

func TestHostLsShowsPeersAndTheirState(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	b := newSide(t, "vicuna", "100.64.0.2:7700", "rtx-3090-24gb")
	sshTo(t, b)
	if err := hostAdd("vicuna", defaultRemoteVESTA, a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", a.base)
	want, _ := a.fl.Token("vicuna")
	prev, prevVersion := probePeer, Version
	probePeer = func(_ context.Context, p fleet.Peer, token string) peerProbe {
		if p.Name != "vicuna" || token != want {
			t.Errorf("probe(%s, token ok %v)", p.Name, token == want)
		}
		return peerProbe{State: "up", Version: "3f65714"}
	}
	Version = "76d3da6"
	t.Cleanup(func() { probePeer, Version = prev, prevVersion })
	var out bytes.Buffer
	if err := hostLs(a.ctl, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"vicuna", "rtx-3090-24gb", "up", "3f65714 (differs)", "alpaca (this Host) runs 76d3da6"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestHostLsProbesThePeersAtOnce(t *testing.T) {
	a := newSide(t, "alpaca", "100.64.0.1:7700", "rtx-5090-32gb")
	for _, name := range []string{"one", "two", "three"} {
		if err := a.fl.Put(fleet.Peer{Name: name, URL: "http://" + name + ".test:7700", Cards: []string{"c"}}); err != nil {
			t.Fatal(err)
		}
		if err := a.fl.SetToken(name, "tok"); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_CONFIG_HOME", a.base)
	prev := probePeer
	var inFlight, peak atomic.Int32
	probePeer = func(context.Context, fleet.Peer, string) peerProbe {
		n := inFlight.Add(1)
		for {
			m := peak.Load()
			if n <= m || peak.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
		inFlight.Add(-1)
		return peerProbe{State: "up"}
	}
	t.Cleanup(func() { probePeer = prev })
	start := time.Now()
	if err := hostLs(a.ctl, io.Discard); err != nil {
		t.Fatal(err)
	}
	if peak.Load() != 3 || time.Since(start) > 250*time.Millisecond {
		t.Fatalf("peak %d probes at once in %v, want 3 at once in about 100ms", peak.Load(), time.Since(start))
	}
}

// A peer that answers but cannot use its cards says so in host ls: the cause in the table, the why under it.
func TestHostLsSaysWhyAPeerCannotLoadAModel(t *testing.T) {
	why := "gpu-unusable: the driver and its libraries are two versions (kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"
	if got := cardsDown(peerapi.HelloReply{GPUUnusable: why[len("gpu-unusable: "):], GPULost: []string{"0000:01:00.0"}}); got != why {
		t.Fatalf("cardsDown = %q, want the unusable driver first: %q", got, why)
	}
	if got := cardsDown(peerapi.HelloReply{GPULost: []string{"0000:01:00.0"}}); got != "gpu-lost: 0000:01:00.0 fell off the bus; the Host needs a reboot" {
		t.Fatalf("cardsDown for a lost card = %q", got)
	}
	if got := cardsDown(peerapi.HelloReply{}); got != "" {
		t.Fatalf("cardsDown with working cards = %q", got)
	}
	rows := []hostRow{{Peer: fleet.Peer{Name: "kelymaster", URL: "http://100.64.0.3:7700", Cards: []string{"rtx-3090-24gb"}}, State: "up", Version: "3f65714", Down: why}}
	var out bytes.Buffer
	if err := writeHostLs(&out, "alpaca", "3f65714", "3f65714", rows); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"up     gpu-unusable\n", "kelymaster: gpu-unusable: the driver and its libraries are two versions", "reboot, or reload the nvidia module"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("table:\n%s\nwant %q", out.String(), want)
		}
	}
}

func TestHostLsTableMarksVersionsAndGivesReasons(t *testing.T) {
	rows := []hostRow{
		{Peer: fleet.Peer{Name: "vicuna", URL: "http://100.64.0.2:7700", Cards: []string{"rtx-3090-24gb"}}, State: "up", Version: "8a73e0b"},
		{Peer: fleet.Peer{Name: "guanaco", URL: "http://100.64.0.9:7700", Cards: []string{"rtx-4060-laptop-8gb"}}, State: "down", Reason: "timeout"},
		{Peer: fleet.Peer{Name: "same", URL: "http://100.64.0.10:7700", Cards: []string{"c"}}, State: "up", Version: "3f65714"},
	}
	var out bytes.Buffer
	if err := writeHostLs(&out, "alpaca", "3f65714", "3f65714", rows); err != nil {
		t.Fatal(err)
	}
	want := `NAME     CARDS                URL                      VERSION            STATE  REASON
vicuna   rtx-3090-24gb        http://100.64.0.2:7700   8a73e0b (differs)  up     -
guanaco  rtx-4060-laptop-8gb  http://100.64.0.9:7700   -                  down   timeout
same     c                    http://100.64.0.10:7700  3f65714            up     -
alpaca (this Host) runs 3f65714
`
	if out.String() != want {
		t.Fatalf("table:\n%s\nwant:\n%s", out.String(), want)
	}

	out.Reset()
	if err := writeHostLs(&out, "alpaca", "3f65714", "3f65714", rows[2:]); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "differs") || strings.Contains(out.String(), "this Host") {
		t.Fatalf("a Fleet on one version says nothing about versions:\n%s", out.String())
	}
}

func TestHostLsComparesWithTheDaemonNotTheBinary(t *testing.T) {
	rows := []hostRow{
		{Peer: fleet.Peer{Name: "vicuna", URL: "http://100.64.0.2:7700", Cards: []string{"c"}}, State: "up", Version: "3f65714"},
	}
	var out bytes.Buffer
	// The binary was rebuilt (aaaaaaa) and not deployed: the daemon, and so the peers' comparison, is 3f65714.
	if err := writeHostLs(&out, "alpaca", "3f65714", "aaaaaaa", rows); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "differs") ||
		!strings.HasSuffix(out.String(), "alpaca runs 3f65714; this vesta binary is aaaaaaa\n") {
		t.Fatalf("output:\n%s", out.String())
	}

	// A daemon that did not report its version (an older vesta): the binary's is what the peers are compared with.
	out.Reset()
	if err := writeHostLs(&out, "alpaca", "", "aaaaaaa", rows); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "3f65714 (differs)") ||
		!strings.HasSuffix(out.String(), "alpaca (this Host) runs aaaaaaa\n") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestHelloProbeNamesWhyAPeerIsNotUp(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != peerapi.Hello {
			t.Errorf("probed %s", r.URL.Path)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"host":"vicuna","version":"abc1234","control":true}`))
	}))
	defer srv.Close()
	p := fleet.Peer{Name: "vicuna", URL: srv.URL + "/"}
	c := peerapi.New()
	ctx := context.Background()

	if got := helloProbe(ctx, c, p, "tok"); got.State != "up" || got.Version != "abc1234" || got.Host != "vicuna" {
		t.Fatalf("up: %+v", got)
	}
	if got := helloProbe(ctx, c, p, ""); got.State != "no key" || got.Reason == "" {
		t.Fatalf("no key: %+v", got)
	}
	status = http.StatusUnauthorized
	if got := helloProbe(ctx, c, p, "tok"); got.State != "bad key" || got.Reason == "" {
		t.Fatalf("bad key: %+v", got)
	}
	status = http.StatusNotFound
	if got := helloProbe(ctx, c, p, "tok"); got.State != "up" || got.Version != "" || !strings.Contains(got.Reason, "older vesta") {
		t.Fatalf("older vesta: %+v", got)
	}
	srv.Close()
	if got := helloProbe(ctx, c, p, "tok"); got.State != "down" || got.Reason != "refused" {
		t.Fatalf("refused: %+v", got)
	}
}

func TestHostLsComparesVersionsByPrefixWithoutDirty(t *testing.T) {
	rows := []hostRow{
		{Peer: fleet.Peer{Name: "short", URL: "u", Cards: []string{"c"}}, State: "up", Version: "3f65714"},
		{Peer: fleet.Peer{Name: "dirty", URL: "u", Cards: []string{"c"}}, State: "up", Version: "3f65714ab12c+dirty"},
		{Peer: fleet.Peer{Name: "other", URL: "u", Cards: []string{"c"}}, State: "up", Version: "8a73e0b"},
	}
	var out bytes.Buffer
	if err := writeHostLs(&out, "alpaca", "3f65714ab12c", "3f65714ab12c", rows); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Count(got, "(differs)") != 1 || !strings.Contains(got, "8a73e0b (differs)") {
		t.Errorf("only the other commit differs, the 7-hex and +dirty forms of this one do not:\n%s", got)
	}
	out.Reset()
	if err := writeHostLs(&out, "alpaca", "3f65714", "3f65714ab12c", rows[:1]); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "this vesta binary is") {
		t.Errorf("a daemon stamped 3f65714 and a binary of 3f65714ab12c are the same build:\n%s", out.String())
	}
}
