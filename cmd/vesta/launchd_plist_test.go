package main

import (
	"encoding/xml"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
)

// plistDict is the top-level dict of a property list as key -> value: the text of a string or integer, else the name of
// the element ("true", "false", "dict", "array").
func plistDict(t *testing.T, text string) map[string]string {
	t.Helper()
	d := xml.NewDecoder(strings.NewReader(text))
	d.Strict = false
	out := map[string]string{}
	depth, key, elem := 0, "", ""
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("the plist is not well-formed: %v", err)
		}
		switch tk := tok.(type) {
		case xml.StartElement:
			depth++
			// depth 1 is plist and 2 its top dict; 3 is a key or the value of the key before it.
			if depth == 3 {
				elem = tk.Name.Local
				if elem != "key" {
					out[key] = elem
				}
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if s := strings.TrimSpace(string(tk)); depth == 3 && s != "" {
				if elem == "key" {
					key = s
				} else {
					out[key] = s
				}
			}
		}
	}
}

// The LaunchAgent template is a well-formed plist that, once @HOME@ is filled in, runs `vesta serve` under the label
// Vesta refuses to stop as a yield job, restarts it after a failure only, and gives it as long to stop as vesta.service.
func TestLaunchAgentTemplate(t *testing.T) {
	b, err := os.ReadFile("../../deploy/app.getvesta.vesta.plist.in")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "@HOME@", "/Users/demo")
	if strings.Contains(text, "@") {
		t.Fatalf("a placeholder other than @HOME@ is left:\n%s", text)
	}
	p := plistDict(t, text)
	for key, want := range map[string]string{
		"Label":             config.LaunchdLabel,
		"RunAtLoad":         "true",
		"KeepAlive":         "dict",
		"ThrottleInterval":  "5",
		"ExitTimeOut":       "270",
		"ProcessType":       "Interactive",
		"StandardOutPath":   "/Users/demo/.local/state/vesta/serve.log",
		"StandardErrorPath": "/Users/demo/.local/state/vesta/serve.log",
	} {
		if _, ok := p[key]; !ok {
			t.Errorf("the plist has no %s", key)
		} else if want != "" && p[key] != want {
			t.Errorf("%s = %q, want %q", key, p[key], want)
		}
	}
	if !strings.Contains(text, "<key>SuccessfulExit</key>\n\t\t<false/>") {
		t.Error("KeepAlive must be SuccessfulExit = false: a clean exit (vesta stop) stays stopped")
	}

	// The same stop budget as the systemd unit: TimeoutStopSec there is ExitTimeOut here.
	unit, err := os.ReadFile("../../deploy/vesta.service")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^TimeoutStopSec=(\d+)$`).FindSubmatch(unit)
	if m == nil || string(m[1]) != p["ExitTimeOut"] {
		t.Errorf("ExitTimeOut = %s, vesta.service TimeoutStopSec = %s: keep them equal", p["ExitTimeOut"], m)
	}
}
