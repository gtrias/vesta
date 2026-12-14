package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/deploy"
)

// syncBuffer is a bytes.Buffer a test may read while the progress line writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func writeJSON(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

// terminal makes runUp see its output as a terminal that redraws every 10 ms.
func terminal(t *testing.T) {
	t.Helper()
	prevTTY, prevEvery := isTerminal, progressEvery
	isTerminal, progressEvery = func(io.Writer) bool { return true }, 10*time.Millisecond
	t.Cleanup(func() { isTerminal, progressEvery = prevTTY, prevEvery })
}

func TestUpShowsWhatItWaitsForOnATerminal(t *testing.T) {
	terminal(t)
	release := make(chan struct{})
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /up": func(w http.ResponseWriter, _ *http.Request) {
			<-release
			writeJSON(w, deploy.Status{Name: "coder", State: deploy.Ready, URL: "http://127.0.0.1:1", Served: "coder"})
		},
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, []deploy.Status{{Name: "coder", Alias: "coder-3d", State: deploy.Starting}})
		},
		"GET /status": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"claims":["game"]}`))
		},
	})
	var out syncBuffer
	done := make(chan error, 1)
	go func() { done <- runUp([]string{"coder-3d"}, &out) }()
	deadline := time.Now().Add(2 * time.Second)
	for !strings.Contains(out.String(), "coder-3d: loading, ") {
		if time.Now().After(deadline) {
			t.Fatalf("no status line after 2 s; output %q", out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "; held by claim game") {
		t.Errorf("status line does not name the claim: %q", got)
	}
	// The last status line is erased before the result, which stays alone on its line.
	if !strings.HasSuffix(got, "\r\x1b[Kready coder at http://127.0.0.1:1 (served as coder)\n") {
		t.Errorf("output ends %q, want the status line erased and ready printed", got)
	}
}

func TestUpStaysSilentOffATerminalAndInJSON(t *testing.T) {
	for _, c := range []struct {
		name string
		tty  bool
		json bool
	}{{"not a terminal", false, false}, {"--json", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			prevTTY, prevEvery, prevJSON := isTerminal, progressEvery, jsonOut
			isTerminal, progressEvery, jsonOut = func(io.Writer) bool { return c.tty }, time.Millisecond, c.json
			t.Cleanup(func() { isTerminal, progressEvery, jsonOut = prevTTY, prevEvery, prevJSON })
			polled := false
			fakeControl(t, map[string]http.HandlerFunc{
				"POST /up": func(w http.ResponseWriter, _ *http.Request) {
					time.Sleep(50 * time.Millisecond)
					writeJSON(w, deploy.Status{Name: "coder", State: deploy.Ready})
				},
				"GET /ps": func(w http.ResponseWriter, _ *http.Request) { polled = true; _, _ = w.Write([]byte("[]")) },
			})
			var out bytes.Buffer
			if err := runUp([]string{"coder"}, &out); err != nil {
				t.Fatal(err)
			}
			if polled || strings.Contains(out.String(), "\x1b") {
				t.Errorf("polled %v, output %q; want no status line", polled, out.String())
			}
		})
	}
}

func TestProgressLine(t *testing.T) {
	loading := deploy.Status{Name: "coder.64k", Alias: "coder-3d", State: deploy.Starting}
	ready := deploy.Status{Name: "inkling.256k", Alias: "inkling", State: deploy.Ready}
	failed := deploy.Status{Name: "coder.64k", State: deploy.Failed}
	for _, c := range []struct {
		name   string
		model  string
		runs   []deploy.Status
		claims []string
		at     time.Duration
		want   string
	}{
		{"loading, by alias", "coder-3d", []deploy.Status{loading}, nil, 14 * time.Second, "coder-3d: loading, 14s"},
		{"loading, by name", "coder.64k", []deploy.Status{ready, loading}, nil, 125 * time.Second, "coder.64k: loading, 2m5s"},
		{"another model first", "coder-3d", []deploy.Status{ready}, nil, 3 * time.Second, "coder-3d: stopping inkling to make room, 3s"},
		{"no card yet, a claim holds it", "coder-3d", nil, []string{"game", "render"}, 2 * time.Second, "coder-3d: waiting for the cards, 2s; held by claim game, render"},
		{"an old failed run is not loading", "coder.64k", []deploy.Status{failed}, nil, 2 * time.Second, "coder.64k: waiting for the cards, 2s"},
	} {
		if got := progressLine(c.model, c.at, c.runs, c.claims); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Ctrl-C ends the wait, not the load: the message says so and names the commands that show or stop it.
func TestUpInterruptedSaysTheLoadMayGoOn(t *testing.T) {
	t.Cleanup(func() { hostName = "" })
	for _, c := range []struct {
		host, route, want string
	}{
		{"", "POST /up", "stopped waiting; coder-3d may keep loading: vesta ps, vesta down coder-3d"},
		{"vicuna", "POST /forward/vicuna/up", "stopped waiting; coder-3d may keep loading: vesta ps --host vicuna, vesta down --host vicuna coder-3d"},
	} {
		hostName = c.host
		entered := make(chan struct{})
		fakeControl(t, map[string]http.HandlerFunc{
			c.route: func(w http.ResponseWriter, r *http.Request) {
				close(entered)
				<-r.Context().Done()
			},
		})
		done := make(chan error, 1)
		go func() { done <- runUp([]string{"coder-3d"}, &bytes.Buffer{}) }()
		<-entered
		if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			if err == nil || err.Error() != c.want {
				t.Errorf("host %q: err = %v, want %q", c.host, err, c.want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("host %q: runUp did not return after Ctrl-C", c.host)
		}
	}
}

func TestDownAndFreeSayWhatChanged(t *testing.T) {
	t.Cleanup(func() { hostName, jsonOut = "", false })
	halted := []deploy.Halted{{Name: "coder.64k", Alias: "coder-3d", State: deploy.Ready}, {Name: "inkling.256k", State: deploy.Starting}}
	for _, c := range []struct {
		name  string
		run   func(*bytes.Buffer) error
		route string
		reply any
		want  string
	}{
		{"down names what it stopped", func(b *bytes.Buffer) error { return runDown([]string{"coder-3d"}, b) }, "POST /down",
			control.DownReply{OK: true, Stopped: halted[:1]}, "stopped coder-3d (was ready)"},
		{"down all lists each", func(b *bytes.Buffer) error { return runDown(nil, b) }, "POST /down",
			control.DownReply{OK: true, Stopped: halted}, "stopped coder-3d (was ready), inkling.256k (was starting)"},
		{"down of a model that was not running", func(b *bytes.Buffer) error { return runDown([]string{"coder-3d"}, b) }, "POST /down",
			control.DownReply{OK: true, Stopped: []deploy.Halted{}}, "coder-3d was not running; nothing stopped"},
		{"down of nothing", func(b *bytes.Buffer) error { return runDown(nil, b) }, "POST /down",
			control.DownReply{OK: true, Stopped: []deploy.Halted{}}, "nothing was running; nothing stopped"},
		{"down on a daemon older than the report", func(b *bytes.Buffer) error { return runDown(nil, b) }, "POST /down",
			map[string]bool{"ok": true}, "stopped"},
		{"free names what it stopped and what clients get", func(b *bytes.Buffer) error { return runFree(nil, b) }, "POST /free",
			control.FreeReply{Held: true, Stopped: halted[:1]},
			"stopped coder-3d (was ready); cards held by vesta free: clients get 409 until vesta free --release"},
		{"free with nothing running", func(b *bytes.Buffer) error { return runFree(nil, b) }, "POST /free",
			control.FreeReply{Held: true, Stopped: []deploy.Halted{}},
			"nothing was running; cards held by vesta free: clients get 409 until vesta free --release"},
		{"free while already held", func(b *bytes.Buffer) error { return runFree(nil, b) }, "POST /free",
			control.FreeReply{Held: true, Stopped: []deploy.Halted{}, AlreadyHeld: true},
			"cards were already held by vesta free; nothing to stop. Clients get 409 until vesta free --release"},
		{"release of a hold", func(b *bytes.Buffer) error { return runFree([]string{"--release"}, b) }, "POST /free",
			control.FreeReply{Stopped: []deploy.Halted{}, Released: true}, "cards released: clients can start engines again"},
		{"release with nothing held", func(b *bytes.Buffer) error { return runFree([]string{"--release"}, b) }, "POST /free",
			control.FreeReply{Stopped: []deploy.Halted{}}, "no hold to release: the cards were not held by vesta free"},
		{"release on a daemon older than the report", func(b *bytes.Buffer) error { return runFree([]string{"--release"}, b) }, "POST /free",
			map[string]bool{"held": false}, "cards released"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hostName, jsonOut = "", false
			fakeControl(t, map[string]http.HandlerFunc{
				c.route: func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, c.reply) },
			})
			var out bytes.Buffer
			if err := c.run(&out); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(out.String()); got != c.want {
				t.Errorf("output %q, want %q", got, c.want)
			}
		})
	}
}

// On another Host the messages say which, and name the commands with --host.
func TestFreeOnAnotherHostNamesItInTheNextStep(t *testing.T) {
	t.Cleanup(func() { hostName, jsonOut = "", false })
	hostName, jsonOut = "vicuna", false
	fakeControl(t, map[string]http.HandlerFunc{
		"POST /forward/vicuna/free": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, control.FreeReply{Held: true, Stopped: []deploy.Halted{}})
		},
	})
	var out bytes.Buffer
	if err := runFree(nil, &out); err != nil {
		t.Fatal(err)
	}
	const want = "nothing was running; cards held by vesta free on vicuna: clients get 409 until vesta free --host vicuna --release"
	if got := strings.TrimSpace(out.String()); got != want {
		t.Errorf("output %q, want %q", got, want)
	}
}

func TestPsShowsWhyAFailedRunFailed(t *testing.T) {
	fakeControl(t, map[string]http.HandlerFunc{
		"GET /ps": func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, []deploy.Status{
				{Name: "coder.64k", State: deploy.Failed, Cause: "oom", Detail: "CUDA error: out of memory", Log: "/logs/coder.64k.log"},
				{Name: "inkling.256k", State: deploy.Ready, Cause: "cli"},
			})
		},
		"GET /status": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) },
	})
	var out bytes.Buffer
	if err := runPs(nil, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[1], "coder.64k") ||
		strings.TrimSpace(lines[2]) != "detail: CUDA error: out of memory (log: /logs/coder.64k.log)" ||
		!strings.HasPrefix(lines[3], "inkling.256k") {
		t.Fatalf("ps output:\n%s", out.String())
	}
	// The detail line sits under the STATE column, and the rows around it stay aligned with the header.
	state := strings.Index(lines[0], "STATE")
	if !strings.HasPrefix(lines[2], strings.Repeat(" ", state)+"detail:") ||
		strings.Index(lines[1], "failed") != state || strings.Index(lines[3], "ready") != state {
		t.Errorf("detail line or rows not aligned with the STATE column (%d):\n%s", state, out.String())
	}
}

// What the user sees, and the exit status, when each way of failing comes back from the daemon.
func TestUpFailuresSayWhyAndWhatToDo(t *testing.T) {
	t.Cleanup(func() { hostName, jsonOut = "", false })
	for _, c := range []struct {
		name   string
		args   []string
		routes map[string]http.HandlerFunc
		stderr string
	}{
		{"failed engine", []string{"up", "big"}, map[string]http.HandlerFunc{
			"POST /up": jsonFailure(http.StatusServiceUnavailable, "big is failed: oom: CUDA error: out of memory (engine log: /logs/big.log); something else holds the card's memory: stop it, then vesta up --force big"),
		}, "vesta: big is failed: oom: CUDA error: out of memory (engine log: /logs/big.log); something else holds the card's memory: stop it, then vesta up --force big"},
		{"failed engine on another Host", []string{"up", "--host", "vicuna", "big"}, map[string]http.HandlerFunc{
			"POST /forward/vicuna/up": jsonFailure(http.StatusServiceUnavailable, "big is failed: oom: CUDA error: out of memory (engine log: /logs/big.log); something else holds the card's memory: stop it, then vesta up --force big"),
		}, "vesta: big is failed: oom: CUDA error: out of memory (engine log: /logs/big.log); something else holds the card's memory: stop it, then vesta up --host vicuna --force big"},
		{"cards held", []string{"up", "--host", "vicuna", "big"}, map[string]http.HandlerFunc{
			"POST /forward/vicuna/up": jsonFailure(http.StatusConflict, `cards are held by vesta free; run "vesta free --release" first`),
		}, `vesta: cards are held by vesta free; run "vesta free --host vicuna --release" first`},
		{"not installed on another Host", []string{"up", "--host", "vicuna", "big"}, map[string]http.HandlerFunc{
			"POST /forward/vicuna/up": jsonFailure(http.StatusConflict, "start big: not installed on vicuna: run vesta install big"),
		}, "vesta: start big: not installed on vicuna: run vesta install --host vicuna big"},
		{"no room", []string{"up", "big"}, map[string]http.HandlerFunc{
			"POST /up": jsonFailure(http.StatusConflict, "start big: needs 55 GiB RAM; alpaca has 31.3 GiB; pick a smaller recipe (vesta models --here), or vesta up --force big to try anyway"),
		}, "vesta: start big: needs 55 GiB RAM; alpaca has 31.3 GiB; pick a smaller recipe (vesta models --here), or vesta up --force big to try anyway"},
	} {
		t.Run(c.name, func(t *testing.T) {
			hostName, jsonOut = "", false
			fakeControl(t, c.routes)
			var out, errb bytes.Buffer
			err := run(c.args, &out, &errb)
			if code := exitCode(err, &errb); code != 1 {
				t.Errorf("exit %d, want 1 (err %v)", code, err)
			}
			if got := strings.TrimSpace(errb.String()); got != c.stderr {
				t.Errorf("stderr:\n got %s\nwant %s", got, c.stderr)
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", out.String())
			}
		})
	}
}

// A daemon that sends the error's Hint has its next step rewritten for --host from the Hint, wherever the text puts
// it; the message around it stays as it is, and a Hint without a Next falls back to searching the text.
func TestUpFailureNextStepComesFromTheHint(t *testing.T) {
	t.Cleanup(func() { hostName, jsonOut = "", false })
	hinted := func(msg string, h deploy.Hint) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": msg, "hint": h})
		}
	}
	stuck := deploy.Hint{Kind: deploy.HintStuck, Next: "the engine would not stop: vesta down{host} big tries again"}
	oom := deploy.Hint{Kind: deploy.HintOOM, Next: "not started again until the card has room (vesta down{host} big, or vesta up{host} --force big)"}
	for _, c := range []struct {
		name, msg string
		hint      deploy.Hint
		want      string
	}{
		{"one command", "big is failed: stop; " + stuck.NextFor(""), stuck,
			"vesta: big is failed: stop; the engine would not stop: vesta down --host vicuna big tries again"},
		{"two commands in parentheses", "start big: oom: its engine ran out of GPU memory; " + oom.NextFor(""), oom,
			"vesta: start big: oom: its engine ran out of GPU memory; not started again until the card has room (vesta down --host vicuna big, or vesta up --host vicuna --force big)"},
		{"no Next falls back to the text", "start big: gpu-lost: gpu-a fell off the bus; run vesta free", deploy.Hint{Kind: deploy.HintGPULost},
			"vesta: start big: gpu-lost: gpu-a fell off the bus; run vesta free --host vicuna"},
	} {
		hostName, jsonOut = "", false
		fakeControl(t, map[string]http.HandlerFunc{"POST /forward/vicuna/up": hinted(c.msg, c.hint)})
		var out, errb bytes.Buffer
		err := run([]string{"up", "--host", "vicuna", "big"}, &out, &errb)
		exitCode(err, &errb)
		if got := strings.TrimSpace(errb.String()); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
