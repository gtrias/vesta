package clients

import (
	"maps"
	"testing"
)

func TestProviderFindings(t *testing.T) {
	names := map[string]bool{providerKey: true, "vesta-old": true, "vesta-b": true, "anthropic": true}
	for _, c := range []struct {
		present, same bool
		level, msg    string
	}{
		{false, false, LevelError, providerKey + " missing from f.json; run vesta clients sync"},
		{true, false, LevelError, providerKey + " differs from the host config; run vesta clients sync"},
		{true, true, LevelOK, providerKey + " matches the host config"},
	} {
		got := providerFindings("h", "f.json", c.present, c.same, maps.Keys(names))
		if len(got) != 3 || got[0].Level != c.level || got[0].Message != c.msg || got[0].Harness != "h" {
			t.Fatalf("present=%v same=%v: %+v", c.present, c.same, got)
		}
		// Leftover providers follow, sorted; a provider that is not vesta-* is not named.
		if got[1].Level != LevelWarn || got[1].Message != "leftover provider vesta-b in f.json; run vesta clients sync" ||
			got[2].Message != "leftover provider vesta-old in f.json; run vesta clients sync" {
			t.Fatalf("leftovers: %+v", got[1:])
		}
	}
}
