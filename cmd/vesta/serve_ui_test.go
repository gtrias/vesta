package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/control"
)

// socketClient returns an HTTP client that dials the control socket at sock.
func socketClient(sock string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		},
	}}
}

// awaitSocket polls until the control socket file exists.
func awaitSocket(t *testing.T, sock string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(sock); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("control socket %s did not appear within 5s", sock)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestServePairsBrowserThroughSocketAndCookie: a code made over the control socket is consumed on the TCP
// listener. The cookie then opens /ui/api, and a request without it does not.
func TestServePairsBrowserThroughSocketAndCookie(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	o := newServeOpts(t, out, net.Listen)
	o.Host.Listen = []string{ln.Addr().String()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := startServe(ctx, o, []net.Listener{ln}, nil)

	awaitUnauthorized(t, ln.Addr().String())
	awaitSocket(t, o.Sock)

	sock := socketClient(o.Sock)
	resp, err := sock.Post("http://vesta/ui/pair", "application/json", strings.NewReader(`{"name":"deck"}`))
	if err != nil {
		t.Fatal(err)
	}
	var reply control.PairReply
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(reply.URLs) != 1 {
		t.Fatalf("POST /ui/pair: status %d, reply %+v", resp.StatusCode, reply)
	}
	u, err := url.Parse(reply.URLs[0])
	if err != nil {
		t.Fatal(err)
	}
	code, _ := strings.CutPrefix(u.Fragment, "code=")

	base := "http://" + ln.Addr().String()
	req, _ := http.NewRequest(http.MethodPost, base+"/ui/api/pair", strings.NewReader(`{"code":"`+code+`"}`))
	req.Header.Set("X-Vesta-UI", "1")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /ui/api/pair: status %d, want 200", resp.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "vesta_ui" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("pairing set no vesta_ui cookie")
	}

	req, _ = http.NewRequest(http.MethodGet, base+"/ui/api/ps", nil)
	req.AddCookie(cookie)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/api/ps with cookie: status %d, want 200", resp.StatusCode)
	}

	resp, err = http.Get(base + "/ui/api/ps")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /ui/api/ps without cookie: status %d, want 401", resp.StatusCode)
	}

	resp, err = http.Get(base + "/ui/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<html") {
		t.Fatalf("GET /ui/: status %d, body lacks <html>", resp.StatusCode)
	}

	// Close idle keep-alive connections first so shutdown is not held up by them.
	sock.CloseIdleConnections()
	http.DefaultClient.CloseIdleConnections()
	if err := awaitStop(t, cancel, done); err != nil {
		t.Fatalf("serve returned %v", err)
	}
}
