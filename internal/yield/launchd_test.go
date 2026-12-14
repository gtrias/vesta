package yield

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The testdata/print-*.txt files are launchctl print as macOS 15 writes it, set down by hand from its documented shape
// until the first run on a Mac replaces them (kata tpp4, the borrowed-MacBook protocol).

// fakeLaunchctl puts a launchctl on PATH that serves the print text in dir/LABEL, answers 113 for a label without one,
// logs its arguments, and on stop either fails or marks the label stopped: its second print after that serves
// dir/LABEL.after (the job's text once it has exited) when there is one.
func fakeLaunchctl(t *testing.T, stopFails bool, jobs map[string]string) (dir, log string) {
	t.Helper()
	dir = t.TempDir()
	log = filepath.Join(dir, "calls")
	for label, fixture := range jobs {
		text, err := os.ReadFile(filepath.Join("testdata", fixture))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, label), text, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "not-found"), mustRead(t, "testdata/print-not-found.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	stop := `touch "` + dir + `/$2.stopped"`
	if stopFails {
		stop = `echo "Could not stop: Operation not permitted" >&2; exit 1`
	}
	script := `#!/bin/sh
echo "$*" >> ` + log + `
d=` + dir + `
case "$1" in
print)
  label=${2##*/}
  [ -f "$d/$label" ] || { cat "$d/not-found" >&2; exit 113; }
  [ "$label" = broken ] && { echo "launchctl: boom" >&2; exit 1; }
  if [ -f "$d/$label.stopped" ] && [ -f "$d/$label.seen" ] && [ -f "$d/$label.after" ]; then cat "$d/$label.after"; exit 0; fi
  [ -f "$d/$label.stopped" ] && touch "$d/$label.seen"
  cat "$d/$label" ;;
stop) ` + stop + ` ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir, log
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testLaunchd() Launchd {
	return Launchd{uid: 501, poll: 5 * time.Millisecond, wait: 2 * time.Second}
}

func TestParsePrint(t *testing.T) {
	for _, c := range []struct {
		file string
		want job
	}{
		{"print-running.txt", job{running: true}},
		{"print-running-keepalive.txt", job{running: true, keepAlive: true}},
		// Its endpoints block holds a "pid = 77" that is not the job's.
		{"print-waiting.txt", job{}},
	} {
		if got := parsePrint(string(mustRead(t, "testdata/"+c.file))); got != c.want {
			t.Errorf("%s: parsePrint = %+v, want %+v", c.file, got, c.want)
		}
	}
	// A job whose state line is missing is still running when it has a pid.
	if got := parsePrint("gui/501/x = {\n\tpid = 12\n}\n"); !got.running {
		t.Errorf("a pid line alone: %+v, want running", got)
	}
}

// Active asks launchctl print for the job in the GUI domain of the user: running is true, waiting and not loaded are false
// without an error.
func TestLaunchdActive(t *testing.T) {
	_, log := fakeLaunchctl(t, false, map[string]string{"up": "print-running.txt", "idle": "print-waiting.txt"})
	for label, want := range map[string]bool{"up": true, "idle": false, "gone": false} {
		got, err := testLaunchd().Active(context.Background(), label)
		if err != nil || got != want {
			t.Errorf("Active(%s) = %v, %v, want %v, nil", label, got, err, want)
		}
	}
	if want := "print gui/501/up"; !strings.Contains(string(mustRead(t, log)), want) {
		t.Errorf("calls = %q, want %q", mustRead(t, log), want)
	}
}

// A launchctl that fails for another reason than a job that is not loaded, or that is missing, cannot judge the job.
func TestLaunchdActiveErrors(t *testing.T) {
	fakeLaunchctl(t, false, map[string]string{"broken": "print-running.txt"})
	if ok, err := testLaunchd().Active(context.Background(), "broken"); ok || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("Active(broken) = %v, %v, want an error saying boom", ok, err)
	}
	t.Setenv("PATH", t.TempDir())
	if ok, err := testLaunchd().Active(context.Background(), "up"); ok || err == nil {
		t.Fatalf("Active without launchctl = %v, %v, want an error", ok, err)
	}
}

// Stop stops a running job, returns only once its process has exited, and unloads nothing; a job that is not running is not
// stopped and is not an error.
func TestLaunchdStopWaitsForTheExit(t *testing.T) {
	dir, log := fakeLaunchctl(t, false, map[string]string{"up": "print-running.txt", "idle": "print-waiting.txt"})
	if err := os.WriteFile(filepath.Join(dir, "up.after"), mustRead(t, "testdata/print-waiting.txt"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, label := range []string{"idle", "gone"} {
		if ok, err := testLaunchd().Stop(context.Background(), label); ok || err != nil {
			t.Fatalf("Stop(%s) = %v, %v, want false, nil", label, ok, err)
		}
	}
	if strings.Contains(string(mustRead(t, log)), "stop") {
		t.Fatalf("calls = %q: a job that is not running must not be stopped", mustRead(t, log))
	}

	if ok, err := testLaunchd().Stop(context.Background(), "up"); !ok || err != nil {
		t.Fatalf("Stop(up) = %v, %v, want true, nil", ok, err)
	}
	calls := string(mustRead(t, log))
	if !strings.Contains(calls, "stop up") || strings.Contains(calls, "bootout") {
		t.Fatalf("calls = %q, want launchctl stop and no bootout", calls)
	}
	if strings.Count(calls, "print gui/501/up") < 3 {
		t.Fatalf("calls = %q: Stop returned before it saw the job exit", calls)
	}
}

// A job that keeps running after launchctl stop is an error, not a stop.
func TestLaunchdStopThatDoesNotEnd(t *testing.T) {
	fakeLaunchctl(t, false, map[string]string{"up": "print-running.txt"})
	l := testLaunchd()
	l.wait = 50 * time.Millisecond
	if ok, err := l.Stop(context.Background(), "up"); ok || err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("Stop = %v, %v, want an error saying still running", ok, err)
	}
}

// A stop launchctl refuses is an error that carries its message.
func TestLaunchdStopReportsWhatLaunchctlSays(t *testing.T) {
	fakeLaunchctl(t, true, map[string]string{"up": "print-running.txt"})
	if ok, err := testLaunchd().Stop(context.Background(), "up"); ok || err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Fatalf("Stop = %v, %v, want an error saying Operation not permitted", ok, err)
	}
}

// KeepAlive reads the job's properties: launchd restarts a job that has it, so stopping it frees the card for a moment.
func TestLaunchdKeepAlive(t *testing.T) {
	fakeLaunchctl(t, false, map[string]string{"plain": "print-running.txt", "kept": "print-running-keepalive.txt"})
	for label, want := range map[string]bool{"plain": false, "kept": true, "gone": false} {
		got, err := testLaunchd().KeepAlive(context.Background(), label)
		if err != nil || got != want {
			t.Errorf("KeepAlive(%s) = %v, %v, want %v, nil", label, got, err, want)
		}
	}
}

func TestForPicksTheServiceManager(t *testing.T) {
	if _, ok := For("linux").(Systemd); !ok {
		t.Errorf("For(linux) = %T, want Systemd", For("linux"))
	}
	if _, ok := For("darwin").(Launchd); !ok {
		t.Errorf("For(darwin) = %T, want Launchd", For("darwin"))
	}
}
