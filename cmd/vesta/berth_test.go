package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/executor/berth"
)

func TestBerthCommandRejectsUnknownSubcommand(t *testing.T) {
	c, ok := commands["berth"]
	if !ok {
		t.Fatal("berth command not registered")
	}
	err := c.run([]string{"remove"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "usage: vesta berth install") {
		t.Errorf("err = %v; want the usage error", err)
	}
}

// isolateHome points HOME and XDG_CONFIG_HOME at a temp dir so nothing under the real home is touched.
func isolateHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	return root
}

func TestBerthInstallDefaultsToServiceConfig(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: berth's service config is under ~/Library/Application Support, not XDG_CONFIG_HOME (macOS Host, slice 2)")
	}
	root := isolateHome(t)
	var got berth.InstallOptions
	old := installBerth
	installBerth = func(_ context.Context, o berth.InstallOptions) error {
		got = o
		return nil
	}
	t.Cleanup(func() { installBerth = old })

	if err := runBerth([]string{"install"}, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if !got.Service {
		t.Error("Service = false; the service must be installed")
	}
	if want := filepath.Join(root, "config", "berth", "berth.toml"); got.ConfigPath != want {
		t.Errorf("ConfigPath = %s; want the service config %s", got.ConfigPath, want)
	}
	if want := filepath.Join(root, ".local", "bin", "berth"); got.Bin != want {
		t.Errorf("Bin = %s; want %s", got.Bin, want)
	}
}

func TestBerthInstallRefusesConfigOutsideService(t *testing.T) {
	root := isolateHome(t)
	bin := filepath.Join(root, "bin", "berth")
	other := filepath.Join(root, "elsewhere", "berth.toml")

	err := runBerth([]string{"install", "--bin", bin, "--config", other}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "is not the file berthd reads") {
		t.Fatalf("err = %v; want Install's refusal", err)
	}
	for _, p := range []string{bin, other} {
		if _, statErr := os.Stat(p); !os.IsNotExist(statErr) {
			t.Errorf("%s exists after refusal; want nothing written", p)
		}
	}
}
