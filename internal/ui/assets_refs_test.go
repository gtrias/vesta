package ui

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

var assetRef = regexp.MustCompile(`(?:href|src)="([^"]+)"`)

// TestIndexReferencesExist checks that every file index.html names is in the embed. A missing file would load as a
// 404 and leave the page unstyled or without its script, which no other test would catch.
func TestIndexReferencesExist(t *testing.T) {
	b, err := fs.ReadFile(assets, "assets/index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	refs := assetRef.FindAllStringSubmatch(string(b), -1)
	if len(refs) == 0 {
		t.Fatal("index.html names no files")
	}
	for _, m := range refs {
		if strings.HasPrefix(m[1], "http://") || strings.HasPrefix(m[1], "https://") {
			continue // external anchor navigation; no resource is loaded
		}
		ref := strings.TrimPrefix(m[1], "/ui/")
		if _, err := fs.Stat(assets, "assets/"+ref); err != nil {
			t.Errorf("index.html references %q: %v", m[1], err)
		}
	}
}
