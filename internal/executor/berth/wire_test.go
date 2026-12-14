package berth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

// fakeSocket serves each accepted connection with serve, on a Unix socket under /tmp (short path).
func fakeSocket(t *testing.T, serve func(c net.Conn)) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "berth")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "b.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return path
}

// quickPolls shortens the waits a test would otherwise sit through in full: how often Stop polls status and the first
// delay before an events stream reconnects. The previous values return when t ends, so call it before the test starts
// the goroutines that read them.
func quickPolls(t *testing.T) {
	t.Helper()
	prevPoll, prevMin := stopPoll, reconnectMin
	stopPoll, reconnectMin = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { stopPoll, reconnectMin = prevPoll, prevMin })
}

func TestSocketPathPrecedence(t *testing.T) {
	t.Setenv("BERTH_SOCKET", "/from/env.sock")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1000")
	if got := SocketPath(config.BerthConfig{Socket: "/from/config.sock"}); got != "/from/config.sock" {
		t.Errorf("config socket: got %q", got)
	}
	if got := SocketPath(config.BerthConfig{}); got != "/from/env.sock" {
		t.Errorf("BERTH_SOCKET: got %q", got)
	}
	t.Setenv("BERTH_SOCKET", "")
	if got := SocketPath(config.BerthConfig{}); got != "/run/user/1000/berth.sock" {
		t.Errorf("XDG_RUNTIME_DIR: got %q", got)
	}
}

func TestStatusDecodesLeases(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		if err := json.NewDecoder(c).Decode(&req); err != nil || req.Op != opStatus {
			t.Errorf("request = %+v, %v; want op status", req, err)
			return
		}
		_ = json.NewEncoder(c).Encode(msg{Op: opStatus, Status: &status{Leases: []lease{
			{Engine: "basalt", State: "active", Used: 123},
		}}})
	})
	e := New(config.BerthConfig{Socket: sock})
	leases, err := e.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(leases) != 1 || leases[0].Engine != "basalt" || leases[0].Used != 123 {
		t.Errorf("leases = %+v", leases)
	}
}

func TestRefusedReplyIsError(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		var req msg
		_ = json.NewDecoder(c).Decode(&req)
		_ = json.NewEncoder(c).Encode(msg{Op: opRefused, Reason: "engine name is required"})
	})
	_, err := New(config.BerthConfig{Socket: sock}).status(context.Background())
	if err == nil || !strings.Contains(err.Error(), "engine name is required") {
		t.Errorf("err = %v; want the refusal reason", err)
	}
}

// A peer that never replies must not hang the call: the default timeout ends it.
func TestCallBoundsSilentPeer(t *testing.T) {
	old := callTimeout
	callTimeout = 100 * time.Millisecond
	t.Cleanup(func() { callTimeout = old })
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		_, _ = io.Copy(io.Discard, c)
	})
	start := time.Now()
	_, err := New(config.BerthConfig{Socket: sock}).status(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v; want the deadline", err)
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Errorf("call took %v; want it bounded by callTimeout", el)
	}
}

// Cancelling the context interrupts a call blocked on a silent peer.
func TestCallCancelInterruptsIO(t *testing.T) {
	sock := fakeSocket(t, func(c net.Conn) {
		defer c.Close()
		_, _ = io.Copy(io.Discard, c)
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := New(config.BerthConfig{Socket: sock}).status(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v; want context.Canceled", err)
	}
	if el := time.Since(start); el > 2*time.Second {
		t.Errorf("cancelled call took %v", el)
	}
}
