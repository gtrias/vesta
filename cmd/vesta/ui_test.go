package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/control"
	"rsc.io/qr"
)

func TestParseUIPairArgs(t *testing.T) {
	cases := []struct {
		args  []string
		name  string
		usage bool
	}{
		{args: []string{"deck"}, name: "deck"},
		{args: []string{}, usage: true},
		{args: []string{"--nope"}, usage: true},
		{args: []string{"deck", "extra"}, usage: true},
		{args: []string{"deck", "--nope"}, usage: true},
	}
	for _, c := range cases {
		name, err := parseUIPairArgs(c.args)
		if c.usage {
			if !errors.Is(err, errUsage) {
				t.Errorf("%q: err %v, want errUsage", c.args, err)
			}
			continue
		}
		if err != nil || name != c.name {
			t.Errorf("%q: got %q, %v; want %q, nil", c.args, name, err, c.name)
		}
	}
}

func TestBlockForCoversFourCombinations(t *testing.T) {
	want := map[[2]bool]rune{
		{true, true}:   '█',
		{true, false}:  '▀',
		{false, true}:  '▄',
		{false, false}: ' ',
	}
	for k, r := range want {
		if got := blockFor(k[0], k[1]); got != r {
			t.Errorf("blockFor(%v, %v) = %q, want %q", k[0], k[1], got, r)
		}
	}
}

func TestRenderBlocksKnownDimensions(t *testing.T) {
	code, err := qr.Encode("HELLO", qr.L)
	if err != nil {
		t.Fatal(err)
	}
	if code.Size != 21 {
		t.Fatalf("version 1 code has %d modules, want 21", code.Size)
	}
	lines := renderBlocks(code, qrQuietZone)
	if len(lines) != 13 {
		t.Fatalf("%d lines, want 13 (ceil(25/2))", len(lines))
	}
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n != 25 {
			t.Fatalf("line %d has %d columns, want 25", i, n)
		}
	}
	if strings.TrimSpace(lines[0]) != "" || strings.TrimSpace(lines[len(lines)-1]) != "" {
		t.Fatal("quiet zone at the top or bottom is not blank")
	}
	drawn := 0
	for _, l := range lines {
		drawn += strings.Count(l, "█") + strings.Count(l, "▀") + strings.Count(l, "▄")
	}
	if drawn == 0 {
		t.Fatal("no dark modules rendered")
	}
}

func TestQRBlocksForPairingURL(t *testing.T) {
	const text = "http://100.64.0.1:7700/ui/pair#code=abcdefghijklmnopqrstuv"
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := qrBlocks(text)
	if err != nil {
		t.Fatal(err)
	}
	wantRows := (code.Size + 2*qrQuietZone + 1) / 2
	if len(lines) != wantRows {
		t.Fatalf("%d lines, want %d", len(lines), wantRows)
	}
	for i, l := range lines {
		if n := utf8.RuneCountInString(l); n != code.Size+2*qrQuietZone {
			t.Fatalf("line %d has %d columns, want %d", i, n, code.Size+2*qrQuietZone)
		}
	}
}

func TestUIPairPrintsURLsExpiryAndQR(t *testing.T) {
	var gotName string
	reply := control.PairReply{
		Name:    "deck",
		URLs:    []string{"http://100.64.0.1:7700/ui/pair#code=abc", "http://127.0.0.1:7700/ui/pair#code=abc"},
		Expires: time.Date(2026, 12, 1, 16, 10, 0, 0, time.UTC),
	}
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /ui/pair": func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Name string `json:"name"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotName = req.Name
			_ = json.NewEncoder(w).Encode(reply)
		},
	})
	var out bytes.Buffer
	if err := uiPair([]string{"deck"}, &out); err != nil {
		t.Fatal(err)
	}
	if gotName != "deck" {
		t.Fatalf("POST body name %q, want deck", gotName)
	}
	s := out.String()
	for _, u := range reply.URLs {
		if !strings.Contains(s, u) {
			t.Fatalf("output lacks %q:\n%s", u, s)
		}
	}
	if !strings.Contains(s, "valid until") {
		t.Fatalf("output lacks the expiry:\n%s", s)
	}
	if !strings.ContainsAny(s, "█▀▄") {
		t.Fatalf("output lacks the QR code:\n%s", s)
	}
}

func TestUIPairJSONPrintsReply(t *testing.T) {
	reply := control.PairReply{Name: "deck", URLs: []string{"http://127.0.0.1:7700/ui/pair#code=x"}}
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /ui/pair": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(reply)
		},
	})
	t.Cleanup(func() { jsonOut = false })
	jsonOut = true
	var out bytes.Buffer
	if err := uiPair([]string{"deck"}, &out); err != nil {
		t.Fatal(err)
	}
	var got control.PairReply
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if got.Name != "deck" || len(got.URLs) != 1 || got.URLs[0] != reply.URLs[0] {
		t.Fatalf("JSON reply %+v, want %+v", got, reply)
	}
}

func TestUIPairWithoutURLsIsError(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /ui/pair": func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(control.PairReply{Name: "deck"})
		},
	})
	var out bytes.Buffer
	err := uiPair([]string{"deck"}, &out)
	if err == nil || !strings.Contains(err.Error(), "no pairing URL") {
		t.Fatalf("err %v, want a no-pairing-URL error", err)
	}
}

// A Host that listens on loopback only says so, with the tunnel to the port the URL names; one with a reachable
// address does not.
func TestUIPairSaysWhenLoopbackOnly(t *testing.T) {
	pair := func(loopback bool, url string) string {
		fakeControl(t, map[string]http.HandlerFunc{
			"POST /ui/pair": func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(control.PairReply{Name: "deck", URLs: []string{url},
					Expires: time.Now().Add(time.Minute), LoopbackOnly: loopback})
			},
		})
		var out bytes.Buffer
		if err := uiPair([]string{"deck"}, &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	s := pair(true, "http://127.0.0.1:7711/ui/pair#code=abc")
	for _, want := range []string{"loopback only", "ssh -L 7711:127.0.0.1:7711 HOST"} {
		if !strings.Contains(s, want) {
			t.Errorf("loopback output lacks %q:\n%s", want, s)
		}
	}
	if s := pair(false, "http://100.64.0.1:7700/ui/pair#code=abc"); strings.Contains(s, "loopback") {
		t.Errorf("a reachable Host is called loopback only:\n%s", s)
	}
}
