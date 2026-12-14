package cookbook

import (
	"path/filepath"
	"testing"
)

// The Apple cards, the llama.cpp Metal engine profile (an archive install) and one small recipe in
// testdata/apple are a Cookbook that loads and passes Check; they are what README's "Set up a Mac" copies.
func TestAppleCookbook(t *testing.T) {
	c, err := Load(filepath.Join("testdata", "apple"), "cookbook")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"apple-m1-16gb", "apple-m2-16gb", "apple-m3-24gb", "apple-m4-pro-24gb"} {
		card, ok := c.Cards[id]
		if !ok || card.Vendor != "apple" || card.Backend != "metal" || !card.Match.UnifiedMemory || card.VRAMGB == 0 {
			t.Errorf("card %s: %+v", id, card)
		}
	}
	if errs := c.Check(); len(errs) != 0 {
		t.Fatalf("Check: %v", errs)
	}
	if len(c.Recipes) != 1 {
		t.Fatalf("recipes: %v", c.Recipes)
	}
	l, err := c.Launch(c.Recipes[0])
	if err != nil {
		t.Fatal(err)
	}
	url, sha, ok := l.ArchivePin()
	if !ok || l.Kind != "host" || l.Backend != "metal" || sha == "" || url == "" {
		t.Fatalf("launch is not a pinned archive host launch: %+v", l)
	}
}

func TestPinCoversTheArchive(t *testing.T) {
	raw := func(install string) map[string]any {
		return map[string]any{"kind": "host", "install": install, "archive": map[string]any{}}
	}
	a, err := pinRaw("x", raw("archive:https://h/a.tar.gz#sha256=aa"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pinRaw("x", raw("archive:https://h/a.tar.gz#sha256=bb"))
	if a == b {
		t.Fatal("another archive, the same pin")
	}
	without := raw("archive:https://h/a.tar.gz#sha256=aa")
	delete(without, "archive")
	if c, _ := pinRaw("x", without); c == a {
		t.Fatal("the archive object is not in the pin")
	}
}

func TestCheckRejectsAnUnpinnedArchive(t *testing.T) {
	for _, install := range []string{"", "archive:https://h/a.tar.gz", "archive:ftp://h/a#sha256=" + sha64, "https://h/a#sha256=" + sha64} {
		l := Launch{ID: "x", Install: install, Archive: &ArchiveInstall{}}
		if _, _, ok := l.ArchivePin(); ok {
			t.Errorf("%q accepted", install)
		}
		if len(checkArchive(l)) != 1 {
			t.Errorf("%q: not reported", install)
		}
	}
	good := Launch{ID: "x", Install: "archive:https://h/a.tar.gz#sha256=" + sha64, Archive: &ArchiveInstall{}}
	if _, _, ok := good.ArchivePin(); !ok || len(checkArchive(good)) != 0 {
		t.Error("a pinned archive is refused")
	}
}

const sha64 = "2aabc6be47f7287c30c734c6af2118a765b8e1db17bde84af3a34c134561d84b"
