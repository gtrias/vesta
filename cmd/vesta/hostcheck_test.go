package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/preflight"
)

func hostCheckFake(t *testing.T, missing string) {
	t.Helper()
	old := hostCheckEnv
	t.Cleanup(func() { hostCheckEnv = old; jsonOut = false })
	hostCheckEnv = func() preflight.Env {
		return preflight.Env{
			LookPath: func(f string) (string, error) {
				if f == missing {
					return "", errors.New("not found")
				}
				return "/usr/bin/" + f, nil
			},
			DialSocket:   func(string) error { return nil },
			NixAvailable: func(context.Context) error { return nil },
			DockerInfo:   func(context.Context) error { return nil },
			StoreFree:    func(config.Host) uint64 { return 500 << 30 },
			Writable:     func(string) error { return nil },
		}
	}
}

// The command reads host.json and the Cookbook itself (no daemon), prints one line per check and fails on an error.
func TestHostCheckPrintsOneLinePerCheck(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	hostCheckFake(t, "")
	root := filepath.Dir(cook)
	for _, dir := range []string{"registry/cards", "lab"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "lab.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := hostCheck(&out); err != nil {
		t.Fatalf("err = %v, output %q; want a passing Host", err, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 11 {
		t.Fatalf("%d lines: %q; want cards, registry, lab, berth x2, docker, nix, images, store, adopted and the summary", len(lines), out.String())
	}
	if lines[10] != "10 ok, 0 warn, 0 error" {
		t.Errorf("summary %q; want 10 ok", lines[10])
	}
	for _, l := range lines[:10] {
		if !strings.HasPrefix(l, "ok ") {
			t.Errorf("line %q; want ok", l)
		}
	}

	hostCheckFake(t, "docker")
	out.Reset()
	err := hostCheck(&out)
	if err == nil || errors.Is(err, errUsage) || err.Error() != "host check: 1 error" {
		t.Fatalf("err = %v; want %q, not a usage error", err, "host check: 1 error")
	}
	if !strings.Contains(out.String(), "error docker: ") || !strings.Contains(out.String(), "fix: install Docker") {
		t.Errorf("output %q; want the docker error with its fix", out.String())
	}
}

func TestHostCheckJSON(t *testing.T) {
	fixture(t, `{"l": "basalt"}`) // its Registry has no cards/
	hostCheckFake(t, "")
	var out, errb bytes.Buffer
	err := run([]string{"host", "check", "--json"}, &out, &errb)
	if err == nil || errors.Is(err, errUsage) {
		t.Fatalf("err = %v; want a failure for the Registry", err)
	}
	var rep struct {
		OK       bool                `json:"ok"`
		Findings []preflight.Finding `json:"findings"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil || rep.OK || len(rep.Findings) == 0 {
		t.Fatalf("output %q: %+v, %v; want ok false and the findings", out.String(), rep, err)
	}
	var found bool
	for _, c := range rep.Findings {
		if c.Check == "registry" && c.Level == preflight.Error && c.Fix != "" {
			found = true
		}
	}
	if !found {
		t.Errorf("findings %+v; want the registry error with a fix", rep.Findings)
	}
}

func TestHostCheckBadHostJSONIsOneError(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	hostCheckFake(t, "")
	var out bytes.Buffer
	if err := hostCheck(&out); err == nil {
		t.Fatal("missing host.json: want an error")
	}
	if got := out.String(); !strings.HasPrefix(got, "error host.json: ") || strings.Count(got, "\n") < 1 {
		t.Errorf("output %q; want an error line for host.json", got)
	}
}

// A Host whose nvidia-smi cannot start NVML fails host check with the loaded module's version and the libraries'.
func TestHostCheckReportsTheDriverLibraryMismatch(t *testing.T) {
	cook := fixture(t, `{"l": "basalt"}`)
	hostCheckFake(t, "")
	root := filepath.Dir(cook)
	for _, dir := range []string{"registry/cards", "lab"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "lab", "lab.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	base := hostCheckEnv
	hostCheckEnv = func() preflight.Env {
		env := base()
		env.NvidiaSMI = func(context.Context) (string, error) {
			return "Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 620.85\n", errors.New("exit status 18")
		}
		env.ProcVersion = func() string {
			return "NVRM version: NVIDIA UNIX x86_64 Kernel Module  620.70  Tue Dec  2 18:44:03 UTC 2026\n"
		}
		return env
	}
	var out bytes.Buffer
	err := hostCheck(&out)
	if err == nil || err.Error() != "host check: 1 error" {
		t.Fatalf("err = %v; want one error", err)
	}
	want := "error nvidia driver: nvidia-smi cannot use the driver: the driver and its libraries are two versions " +
		"(kernel module 620.70, libraries 620.85); fix: reboot, or reload the nvidia module"
	if !strings.Contains(out.String(), want) {
		t.Fatalf("output:\n%s\nwant the line %q", out.String(), want)
	}
}
