package yield

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSystemctl puts a systemctl on PATH that logs its arguments and says unit "up.service" is active.
func fakeSystemctl(t *testing.T, stopFails bool) string {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	stop := "exit 0"
	if stopFails {
		stop = `echo "Failed to stop: access denied" >&2; exit 1`
	}
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$2" in
is-active) [ "$5" = "up.service" ] && exit 0; exit 3 ;;
stop) ` + stop + ` ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func calls(t *testing.T, log string) string {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// An active unit is stopped; an inactive one is not stopped and is not an error.
func TestStopStopsOnlyAnActiveUnit(t *testing.T) {
	log := fakeSystemctl(t, false)

	if ok, err := (Systemd{}).Stop(context.Background(), "down.service"); ok || err != nil {
		t.Fatalf("Stop(inactive) = %v, %v, want false, nil", ok, err)
	}
	if strings.Contains(calls(t, log), "stop") {
		t.Fatalf("calls = %q: an inactive unit must not be stopped", calls(t, log))
	}
	if ok, err := (Systemd{}).Stop(context.Background(), "up.service"); !ok || err != nil {
		t.Fatalf("Stop(active) = %v, %v, want true, nil", ok, err)
	}
	if want := "--user stop -- up.service"; !strings.Contains(calls(t, log), want) {
		t.Fatalf("calls = %q, want %q: the unit follows --", calls(t, log), want)
	}
}

// A stop systemctl refuses is an error that carries its message, and the unit is not reported as stopped.
func TestStopReportsWhatSystemctlSays(t *testing.T) {
	fakeSystemctl(t, true)
	ok, err := (Systemd{}).Stop(context.Background(), "up.service")
	if ok || err == nil || !strings.Contains(err.Error(), "access denied") {
		t.Fatalf("Stop = %v, %v, want an error saying access denied", ok, err)
	}
}

// Without systemctl the unit cannot be judged: that is an error, not a unit that is inactive.
func TestStopWithoutSystemctlIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if ok, err := (Systemd{}).Stop(context.Background(), "up.service"); ok || err == nil {
		t.Fatalf("Stop = %v, %v, want an error", ok, err)
	}
}

// Active reads the unit's state without stopping it; an inactive unit is false and not an error, and without systemctl
// the state is unknown: an error.
func TestActiveReadsWithoutStopping(t *testing.T) {
	log := fakeSystemctl(t, false)
	if ok, err := (Systemd{}).Active(context.Background(), "up.service"); !ok || err != nil {
		t.Fatalf("Active(up) = %v, %v, want true, nil", ok, err)
	}
	if ok, err := (Systemd{}).Active(context.Background(), "down.service"); ok || err != nil {
		t.Fatalf("Active(down) = %v, %v, want false, nil", ok, err)
	}
	if strings.Contains(calls(t, log), "stop") {
		t.Fatalf("calls = %q: reading a unit must not stop it", calls(t, log))
	}
	t.Setenv("PATH", t.TempDir())
	if ok, err := (Systemd{}).Active(context.Background(), "up.service"); ok || err == nil {
		t.Fatalf("Active without systemctl = %v, %v, want an error", ok, err)
	}
}

func TestStartCommandNamesTheServiceManagerOfTheUnit(t *testing.T) {
	for _, c := range []struct{ goos, unit, want string }{
		{"linux", "idol-demo.service", "systemctl --user start idol-demo.service"},
		{"linux", "com.example.idol", "launchctl kickstart gui/$(id -u)/com.example.idol"},
		{"darwin", "com.example.idol", "launchctl kickstart gui/$(id -u)/com.example.idol"},
		{"darwin", "com.example.idol.service", "launchctl kickstart gui/$(id -u)/com.example.idol.service"},
	} {
		if got := StartCommand(c.goos, c.unit); got != c.want {
			t.Errorf("StartCommand(%s, %s) = %q, want %q", c.goos, c.unit, got, c.want)
		}
	}
}
