package main

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/fleet"
)

func TestVersionFormatting(t *testing.T) {
	build := func(main string, settings ...string) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) {
			bi := &debug.BuildInfo{Main: debug.Module{Version: main}}
			for i := 0; i+1 < len(settings); i += 2 {
				bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
			}
			return bi, true
		}
	}
	const rev = "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name, ldflags string
		read          func() (*debug.BuildInfo, bool)
		want          string
	}{
		{"ldflags win", "abc1234", build("(devel)", "vcs.revision", rev), "abc1234"},
		{"commit", "dev", build("(devel)", "vcs.revision", rev, "vcs.modified", "false"), "0123456789ab"},
		{"dirty", "dev", build("(devel)", "vcs.revision", rev, "vcs.modified", "true"), "0123456789ab+dirty"},
		{"short revision", "dev", build("(devel)", "vcs.revision", "abc"), "abc"},
		{"module version", "dev", build("v1.2.3"), "v1.2.3"},
		{"nothing known", "dev", build("(devel)"), "dev"},
		{"no build info", "dev", func() (*debug.BuildInfo, bool) { return nil, false }, "dev"},
	}
	for _, c := range cases {
		if got := version(c.ldflags, c.read); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// Every reader of Version (vesta version, hello, /hosts, host ls) gets the version main resolved at startup, not "dev".
func TestSetVersionResolvesDevOnceForEveryReader(t *testing.T) {
	prev := Version
	t.Cleanup(func() { Version = prev })
	read := func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "0123456789abcdef"}}}, true
	}
	Version = "dev"
	setVersion(read)
	if Version != "0123456789ab" {
		t.Fatalf("Version = %q", Version)
	}
	var out bytes.Buffer
	if err := runVersion(nil, &out); err != nil || out.String() != "vesta 0123456789ab\n" {
		t.Fatalf("vesta version = %q, %v", out.String(), err)
	}
	var table bytes.Buffer
	writeHostLs(&table, "alpaca", "", Version, []hostRow{{Peer: fleet.Peer{Name: "p", URL: "http://p:7700"}, State: "up", Version: "abc"}})
	if !strings.Contains(table.String(), "alpaca (this Host) runs 0123456789ab") {
		t.Fatalf("host ls does not use it:\n%s", table.String())
	}
	setVersion(func() (*debug.BuildInfo, bool) { return nil, false })
	if Version != "0123456789ab" {
		t.Fatalf("a second resolve changed Version to %q", Version)
	}
}
