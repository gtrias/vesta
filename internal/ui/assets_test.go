package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// vendorPins are the sha256 sums of the vendored uPlot 1.6.30 files (npm tarball
// uplot-1.6.30.tgz, sha256 0557ae330ec4850145d2c0863229a6f8023804bcafbb87b92aac3eaf48451ab4).
var vendorPins = map[string]string{
	"assets/vendor/uPlot.iife.min.js": "7f29cd14e36d84141ab49c5e0a806d88e4d855596a9bc0e10799bc2c114b4c4f",
	"assets/vendor/uPlot.min.css":     "df630c6a8d6f8eeaff264b50f73ce5b114f646ffd9a0bb74f049b0a00135fa04",
	"assets/vendor/LICENSE-uPlot":     "8f989229699b4fe2f1a0432d0e9edc338a8a911e250e2d1b01ecd770a5f5b1bd",
}

func TestVendoredAssetsMatchPins(t *testing.T) {
	for name, want := range vendorPins {
		b, err := fs.ReadFile(assets, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: sha256 %s, want %s", name, got, want)
		}
	}
}

// externalRef finds a tag with an href or src outside /ui/ (http:, https: or protocol-relative); group 1 is the tag.
var externalRef = regexp.MustCompile(`(?i)<([a-z][a-z0-9]*)\b[^>]*\b(?:href|src)="(?:https?:)?//`)

// TestIndexHasNoExternalURLs: the page loads nothing from outside /ui/. Only an <a> may link out, which navigates
// and loads nothing.
func TestIndexHasNoExternalURLs(t *testing.T) {
	b, err := fs.ReadFile(assets, "assets/index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	for _, m := range externalRef.FindAllStringSubmatch(string(b), -1) {
		if !strings.EqualFold(m[1], "a") {
			t.Errorf("index.html loads something from outside /ui/: %q", m[0])
		}
	}
	if strings.Contains(string(b), "@import") {
		t.Error("index.html has an @import; the UI must not load anything from outside /ui/")
	}
}

// pageFiles are the files index.html loads that exist after this task. Each must be referenced by name
// in index.html and be in the embed. app.js is added in Task 13 and is checked there.
var pageFiles = []string{"vendor/uPlot.min.css", "style.css", "vendor/uPlot.iife.min.js"}

func TestIndexLoadsPageFiles(t *testing.T) {
	b, err := fs.ReadFile(assets, "assets/index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	for _, name := range pageFiles {
		if !strings.Contains(string(b), name) {
			t.Errorf("index.html does not reference %s", name)
		}
		if _, err := fs.Stat(assets, "assets/"+name); err != nil {
			t.Errorf("%s is referenced by the page but not embedded: %v", name, err)
		}
	}
}
