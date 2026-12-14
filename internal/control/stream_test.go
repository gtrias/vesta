package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// sseMsg is one parsed SSE message.
type sseMsg struct {
	id    string
	event string
	data  string
}

// setStreamTimings shortens the stream's tick, sample, and ping intervals for one test.
func setStreamTimings(t *testing.T, tick, sample, ping time.Duration) {
	t.Helper()
	oldTick, oldSample, oldPing := streamTick, streamSample, streamPing
	streamTick, streamSample, streamPing = tick, sample, ping
	t.Cleanup(func() { streamTick, streamSample, streamPing = oldTick, oldSample, oldPing })
}

// startStream serves GET /stream for d on an httptest server. ok is the optional authorizer.
func startStream(t *testing.T, d Deps, ok func() bool) *httptest.Server {
	t.Helper()
	h := streamRoute(d)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok != nil {
			r = r.WithContext(WithAuthorizer(r.Context(), ok))
		}
		h(w, r)
	}))
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

// openStream connects to srv and returns a reader over the body.
func openStream(t *testing.T, srv *httptest.Server) (*bufio.Reader, func()) {
	t.Helper()
	return openStreamWith(t, srv, "", "")
}

// openStreamWith connects to srv with ?after=after and the Last-Event-ID header lastID, each when not empty.
func openStreamWith(t *testing.T, srv *httptest.Server, after, lastID string) (*bufio.Reader, func()) {
	t.Helper()
	url := srv.URL
	if after != "" {
		url += "?after=" + after
	}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q", ct)
	}
	return bufio.NewReader(resp.Body), func() { _ = resp.Body.Close() }
}

// readMsg reads one SSE message: an event line, a data line, and a blank line.
func readMsg(t *testing.T, br *bufio.Reader) sseMsg {
	t.Helper()
	var m sseMsg
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case strings.HasPrefix(line, "id: "):
			m.id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "event: "):
			m.event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			m.data = strings.TrimPrefix(line, "data: ")
		case line == "" && m.event != "":
			return m
		}
	}
}

// nextMsg returns the next message of the wanted kind, skipping others.
func nextMsg(t *testing.T, br *bufio.Reader, want string) sseMsg {
	t.Helper()
	for {
		m := readMsg(t, br)
		if m.event == want {
			return m
		}
	}
}

// streamStateOf decodes a state message.
func streamStateOf(t *testing.T, m sseMsg) streamState {
	t.Helper()
	var st streamState
	if err := json.Unmarshal([]byte(m.data), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// drainUntilEOF reads until the server closes the stream.
func drainUntilEOF(t *testing.T, br *bufio.Reader) {
	t.Helper()
	for {
		if _, err := br.ReadString('\n'); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("read: %v, want EOF", err)
			}
			return
		}
	}
}

func TestStreamSendsStateThenEvents(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	st := streamStateOf(t, nextMsg(t, br, "state"))
	if len(st.Models) != 2 || st.Held || len(st.Claims) != 0 {
		t.Fatalf("state = %+v, want 2 models, not held, no claims", st)
	}
	if err := d.Store.AddEvent(telemetry.Event{
		At: time.Now(), Host: "test", Kind: telemetry.KindRequested, Deployment: "inkling-2-mini.basalt.256k",
	}); err != nil {
		t.Fatal(err)
	}
	m := nextMsg(t, br, "event")
	if !strings.Contains(m.data, `"deployment":"inkling-2-mini.basalt.256k"`) {
		t.Fatalf("event data = %s", m.data)
	}
}

func TestStreamStateCarriesHeld(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	if st := streamStateOf(t, nextMsg(t, br, "state")); st.Held {
		t.Fatal("held = true before Free")
	}
	if _, _, err := d.Manager.Free(context.Background()); err != nil {
		t.Fatal(err)
	}
	if st := streamStateOf(t, nextMsg(t, br, "state")); !st.Held {
		t.Fatal("held = false after Free")
	}
}

func TestStreamSendsRequestsAndSamples(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, 10*time.Millisecond, time.Hour)
	d := newUIDeps(t)
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	nextMsg(t, br, "state")
	if err := d.Store.AddRequest(telemetry.Request{
		At: time.Now(), Host: "test", Deployment: "coder-3d", Client: "omp", Status: 200,
	}); err != nil {
		t.Fatal(err)
	}
	if m := nextMsg(t, br, "request"); !strings.Contains(m.data, `"client":"omp"`) {
		t.Fatalf("request data = %s", m.data)
	}
	if err := d.Store.AddSample(telemetry.Sample{
		At: time.Now(), Host: "test", VRAMTotal: 2,
	}); err != nil {
		t.Fatal(err)
	}
	var sm telemetry.Sample
	if err := json.Unmarshal([]byte(nextMsg(t, br, "sample").data), &sm); err != nil {
		t.Fatal(err)
	}
	if sm.VRAMTotal != 2 {
		t.Fatalf("sample = %+v", sm)
	}
}

func TestStreamSendsPing(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, 10*time.Millisecond)
	d := newUIDeps(t)
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	if m := nextMsg(t, br, "ping"); m.data != "{}" {
		t.Fatalf("ping = %+v", m)
	}
}

// The newest sample is sent once: a tick that finds the same one stays quiet, and the next one comes through.
func TestStreamSendsASampleOnlyWhenNewer(t *testing.T) {
	setStreamTimings(t, time.Hour, 10*time.Millisecond, time.Hour)
	d := newUIDeps(t)
	at := time.Now().Truncate(time.Millisecond)
	if err := d.Store.AddSample(telemetry.Sample{At: at, Host: "test", VRAMTotal: 1}); err != nil {
		t.Fatal(err)
	}
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	nextMsg(t, br, "state")
	nextMsg(t, br, "sample")
	// Reads run on their own goroutine so a quiet stream shows as a timeout, not a hang.
	got := make(chan sseMsg, 8)
	go func() {
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return
			}
			if line == "event: sample\n" {
				got <- sseMsg{event: "sample"}
			}
		}
	}()
	select {
	case <-got:
		t.Fatal("the same sample was sent twice")
	case <-time.After(200 * time.Millisecond):
	}
	if err := d.Store.AddSample(telemetry.Sample{At: at.Add(time.Second), Host: "test", VRAMTotal: 2}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("a newer sample was not sent")
	}
}

func TestStreamEndsWhenStopping(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	stopping := make(chan struct{})
	d := newUIDeps(t)
	d.Stopping = stopping
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	nextMsg(t, br, "state")
	close(stopping)
	drainUntilEOF(t, br)
}

func TestStreamEndsWhenUnauthorized(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	var allowed atomic.Bool
	allowed.Store(true)
	d := newUIDeps(t)
	srv := startStream(t, d, allowed.Load)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	nextMsg(t, br, "state")
	allowed.Store(false)
	drainUntilEOF(t, br)
}

func TestStreamHandlerReturnsOnClientDisconnect(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	done := make(chan struct{})
	h := streamRoute(d)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h(w, r)
		close(done)
	}))
	defer srv.Close()
	br, closeBody := openStream(t, srv)
	nextMsg(t, br, "state")
	closeBody()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("stream handler still running after the client disconnected")
	}
}

// addRequests writes one request per client name and returns their ids.
func addRequests(t *testing.T, d Deps, clients ...string) []int64 {
	t.Helper()
	var ids []int64
	for _, c := range clients {
		if err := d.Store.AddRequest(telemetry.Request{At: time.Now(), Host: "test", Deployment: "coder-3d", Client: c, Status: 200}); err != nil {
			t.Fatal(err)
		}
		_, last, err := d.Store.LastIDs("test")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, last)
	}
	return ids
}

// clientsOf reads count request messages and returns their clients and ids.
func clientsOf(t *testing.T, br *bufio.Reader, count int) (clients, ids []string) {
	t.Helper()
	for range count {
		m := nextMsg(t, br, "request")
		var rq telemetry.StoredRequest
		if err := json.Unmarshal([]byte(m.data), &rq); err != nil {
			t.Fatal(err)
		}
		clients = append(clients, rq.Client)
		ids = append(ids, m.id)
	}
	return clients, ids
}

// Every message carries the cursor as its id: the first state message says where the stream began, a request's id
// has the request's own id as its second half.
func TestStreamMessagesCarryTheCursor(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	before := addRequests(t, d, "a")
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	defer closeBody()

	if m := nextMsg(t, br, "state"); m.id != "0."+itoa(before[0]) {
		t.Fatalf("state id = %q, want 0.%d", m.id, before[0])
	}
	ids := addRequests(t, d, "b")
	if _, got := clientsOf(t, br, 1); got[0] != "0."+itoa(ids[0]) {
		t.Fatalf("request id = %q, want 0.%d", got[0], ids[0])
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// A page that fetched the history up to a cursor and opened the stream after a request was written in between gets
// that request exactly once, and none of those it already has.
func TestStreamAfterACursorSendsTheRowsWrittenSince(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	addRequests(t, d, "fetched")
	e, r, err := d.Store.LastIDs("test") // what the window fetch saw
	if err != nil {
		t.Fatal(err)
	}
	addRequests(t, d, "between")
	srv := startStream(t, d, nil)
	br, closeBody := openStreamWith(t, srv, itoa(e)+"."+itoa(r), "")
	defer closeBody()

	if clients, _ := clientsOf(t, br, 1); clients[0] != "between" {
		t.Fatalf("first request = %q, want the one written after the cursor", clients[0])
	}
	addRequests(t, d, "live")
	if clients, _ := clientsOf(t, br, 1); clients[0] != "live" {
		t.Fatalf("next request = %q, want live (the row after the cursor came once)", clients[0])
	}
}

// A reconnect with the last ids replays only the rows missed, events first, and the browser's Last-Event-ID header
// wins over the ?after= the page opened the stream with.
func TestStreamReconnectReplaysOnlyMissedRows(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	srv := startStream(t, d, nil)
	br, closeBody := openStream(t, srv)
	nextMsg(t, br, "state")
	addRequests(t, d, "one", "two")
	_, ids := clientsOf(t, br, 2)
	closeBody()

	addRequests(t, d, "three", "four")
	if err := d.Store.AddEvent(telemetry.Event{At: time.Now(), Host: "test", Kind: telemetry.KindRequested, Deployment: "x"}); err != nil {
		t.Fatal(err)
	}
	br, closeBody = openStreamWith(t, srv, "0.0", ids[1])
	defer closeBody()
	if m := nextMsg(t, br, "state"); m.id != ids[1] {
		t.Fatalf("resumed state id = %q, want %q", m.id, ids[1])
	}
	if m := nextMsg(t, br, "event"); !strings.Contains(m.data, `"deployment":"x"`) {
		t.Fatalf("event = %s", m.data)
	}
	if clients, _ := clientsOf(t, br, 2); clients[0] != "three" || clients[1] != "four" {
		t.Fatalf("replayed %v, want [three four]", clients)
	}
	addRequests(t, d, "five")
	if clients, _ := clientsOf(t, br, 1); clients[0] != "five" {
		t.Fatalf("after the replay got %q, want five", clients[0])
	}
}

// A cursor above the newest ids (the database was replaced) starts at the newest; a malformed one is a 400.
func TestStreamCursorLimits(t *testing.T) {
	setStreamTimings(t, 10*time.Millisecond, time.Hour, time.Hour)
	d := newUIDeps(t)
	addRequests(t, d, "old")
	srv := startStream(t, d, nil)
	br, closeBody := openStreamWith(t, srv, "999.999", "")
	defer closeBody()
	addRequests(t, d, "new")
	if clients, _ := clientsOf(t, br, 1); clients[0] != "new" {
		t.Fatalf("got %q, want new only", clients[0])
	}
	for _, bad := range []string{"7", "a.b", "-1.2", "1.2.3"} {
		resp, err := http.Get(srv.URL + "?after=" + bad)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("after=%s: status %d, want 400", bad, resp.StatusCode)
		}
	}
}
