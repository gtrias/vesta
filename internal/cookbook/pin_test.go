package cookbook

import (
	"os"
	"strings"
	"testing"
)

const goldenPin = "9458abcf6ea56eb5c9e2d13ca051adace91212f9f1d74e73ff6c97724c229816"

// basaltLaunchJSON is the Basalt host launch. Keep it identical to the Basalt launch file in the cookbook repo: the
// pin in basaltPin is computed from these exact values.
const basaltLaunchJSON = `{
  "id": "basalt-inkling-2-mini-nvfp4-q8-256k-rtx-5090-32gb",
  "kind": "host",
  "engine": "basalt",
  "backend": "nvidia",
  "install": "file:///home/user/src/basalt/bin/basalt#sha256=8302422d85c0b7b4a46a2cc259b291980d0d9e405feef97ef77767d3f823bfa7",
  "command": [
    "/home/user/src/basalt/bin/basalt",
    "serve",
    "--model",
    "models/Inkling-2-Mini-NVFP4-q8.basalt",
    "--alias",
    "inkling-2-mini",
    "--host",
    "127.0.0.1",
    "--port",
    "18101",
    "--gpu",
    "0",
    "--kv",
    "fp8",
    "--max-context",
    "262144",
    "--vision",
    "dynamic",
    "--fit-max-tokens"
  ],
  "port": 18101,
  "ctx": 262144,
  "seqs": 1,
  "vision": true,
  "weights": [
    {
      "repo": "thinkingmachines/Inkling-2-Mini",
      "revision": "ed40e7da625f594fc9c4990f5f66be24873c22d7",
      "at": "models",
      "layout": "dir",
      "files": ["Inkling-2-Mini-NVFP4-q8.basalt"]
    }
  ]
}`

const basaltPin = "b5cffbdd0ea4b2f8d125e1f12649ee7d388ce99244ef3af3d1bb677f39c047c4"

func TestPinMatchesRegistryGolden(t *testing.T) {
	b, err := os.ReadFile("testdata/golden-llama-b12649.json")
	if err != nil {
		t.Fatal(err)
	}
	l, err := parseLaunch(b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Pin(l)
	if err != nil {
		t.Fatal(err)
	}
	if got != goldenPin {
		t.Fatalf("Pin = %s, want %s", got, goldenPin)
	}
}

func TestPinHostLaunchMatchesBasaltDraft(t *testing.T) {
	l, err := parseLaunch([]byte(basaltLaunchJSON))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Pin(l)
	if err != nil {
		t.Fatal(err)
	}
	if got != basaltPin {
		t.Fatalf("Pin = %s, want %s", got, basaltPin)
	}
}

// A host launch's pin covers its nix key when it has one; launches without it, the Registry's, keep their pins.
func TestPinCoversNix(t *testing.T) {
	pin := func(nix string) string {
		t.Helper()
		l, err := parseLaunch([]byte(strings.Replace(basaltLaunchJSON, "{", `{"nix": `+nix+`,`, 1)))
		if err != nil {
			t.Fatal(err)
		}
		got, err := Pin(l)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	a := pin(`{"package": "p", "prepare": ["${nix}/bin/x", "--a"]}`)
	b := pin(`{"package": "p", "prepare": ["${nix}/bin/x", "--b"]}`)
	if a == basaltPin || b == basaltPin || a == b {
		t.Fatalf("pins %s, %s: want both unlike %s and unlike each other", a, b, basaltPin)
	}
}

func TestPinContainerIsImageDigest(t *testing.T) {
	l, err := parseLaunch([]byte(`{"id":"x","image":"llama-server:latest@sha256:abc123"}`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Pin(l)
	if err != nil {
		t.Fatal(err)
	}
	if got != "abc123" {
		t.Fatalf("Pin = %q, want abc123", got)
	}
}

func TestPinNeedsRaw(t *testing.T) {
	if _, err := Pin(Launch{ID: "x"}); err == nil {
		t.Fatal("launch without Raw: want error")
	}
}

// pinOf pins the host launch below with extra fields merged in (the keys of extra override it), as lab.py pin() does.
func pinOf(t *testing.T, extra string) (string, error) {
	t.Helper()
	const base = `"id":"x","kind":"host","engine":"e","command":["/bin/e","--port","1"],"install":"file:///bin/e#sha256=ab",` +
		`"port":1,"ctx":4096,"seqs":1,"vision":false,"env":{"A":"b","Z":"é"},` +
		`"weights":[{"repo":"o/m","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","at":"models","layout":"dir","files":["f.gguf"]}]`
	body := "{" + base
	if extra != "" {
		body += "," + extra
	}
	l, err := parseLaunch([]byte(body + "}"))
	if err != nil {
		t.Fatal(err)
	}
	return Pin(l)
}

// The goldens are what lab.py's pin() printed for the same launch (cards and machines count only when not 1; config
// counts by its inline text).
func TestPinHostTopologyAndConfigMatchLabPy(t *testing.T) {
	const single = "4beb7de80fe0907469df9986544b0a78fe8a3322ac6b2ced40a72eb588bb246f"
	for _, tc := range []struct{ name, extra, want string }{
		{"no topology", "", single},
		{"one card is the default", `"cards":1`, single},
		{"one card and one machine", `"cards":1,"machines":1`, single},
		{"one card written 1.0", `"cards":1.0`, single},
		{"an empty config is none", `"config":{}`, single},
		{"two cards", `"cards":2`, "081640dc8e59276b3cfaaaaee67015acd273797a53eb63c5b7bec617f9cbd779"},
		{"four cards", `"cards":4`, "435499acd1c1be7a22cabd1de25e54eb06b047ba2a289ed386cdec435bb5d3b7"},
		{"two machines", `"machines":2`, "c1c077a9d6069d750e312cb13bca145c50ab21e3e3ee7d59739fde87a49e8cbc"},
		{"two cards on two machines", `"cards":2,"machines":2`, "71fdf5af1d42f1102c4bc825e518a76f341765ae252a9fb7dad661c97fb531e6"},
		{"inline config text", `"config":{"file":"c.toml","text":"a = 1\nb = \"é\"\n"}`, "59c66f8d48fc5fef9cd2332d6cea2b9d71c3b0705eb660dcaea80fe3c887341b"},
	} {
		got, err := pinOf(t, tc.extra)
		if err != nil || got != tc.want {
			t.Errorf("%s: Pin = %s, %v; want %s", tc.name, got, err, tc.want)
		}
	}
}

// A config that names a file and has no text cannot be pinned: lab.py reads the file next to the profile, which a
// Launch does not carry, so a pin from nothing would silently differ from the Registry's.
func TestPinConfigFileWithoutTextIsAnError(t *testing.T) {
	_, err := pinOf(t, `"config":{"file":"launcher.sh"}`)
	if err == nil || !strings.Contains(err.Error(), "inline text") {
		t.Fatalf("Pin = %v, want an error asking for inline text", err)
	}
}

// A container launch built from a pinned commit has no image; like lab.py's pin() it pins to build.commit.
func TestPinContainerBuiltFromCommit(t *testing.T) {
	pin := func(raw string) (string, error) {
		t.Helper()
		l, err := parseLaunch([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		return Pin(l)
	}
	if got, err := pin(`{"id": "x", "build": {"commit": "abcdef0123456789"}}`); err != nil || got != "abcdef0123456789" {
		t.Fatalf("Pin = %q, %v, want the build commit", got, err)
	}
	if got, err := pin(`{"id": "x", "image": "r/x:t@sha256:00ff", "build": {"commit": "abcdef"}}`); err != nil || got != "00ff" {
		t.Fatalf("Pin = %q, %v: an image's digest wins", got, err)
	}
	for _, raw := range []string{`{"id": "x"}`, `{"id": "x", "build": {}}`, `{"id": "x", "build": null}`, `{"id": "x", "build": {"commit": ""}}`} {
		if got, err := pin(raw); err == nil || !strings.Contains(err.Error(), "build.commit") {
			t.Fatalf("Pin(%s) = %q, %v: want an error naming build.commit", raw, got, err)
		}
	}
}
