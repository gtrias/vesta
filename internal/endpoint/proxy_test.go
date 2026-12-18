package endpoint

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// upstreamEngine records the JSON body it receives and answers with reply.
func upstreamEngine(t *testing.T, reply string, got *map[string]any) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, got); err != nil {
			t.Errorf("upstream body is not JSON: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(ts.Close)
	return ts
}

const oaiReply = `{"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":10,"completion_tokens":2},"timings":{"cache_n":4,"prompt_n":6,"predicted_n":2,"prompt_per_second":100,"predicted_per_second":50}}`

func TestChatRewritesModelAppliesEffortAndRecords(t *testing.T) {
	var got map[string]any
	ts := upstreamEngine(t, oaiReply, &got)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp",
		`{"model":"inkling","reasoning_effort":"minimal","messages":[]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if got["model"] != "served-inkling" {
		t.Fatalf("engine saw model %v, want served-inkling", got["model"])
	}
	if got["reasoning_effort"] != "none" {
		t.Fatalf("engine saw reasoning_effort %v, want none (basalt minimal -> none)", got["reasoning_effort"])
	}
	if rr.Header().Get("X-Vesta-Effort") != "none" {
		t.Fatalf("X-Vesta-Effort = %q, want none", rr.Header().Get("X-Vesta-Effort"))
	}
	if len(h.mgr.calls) != 1 || h.mgr.calls[0] != idBasalt+" client:omp" {
		t.Fatalf("Ensure calls = %v", h.mgr.calls)
	}
	if len(h.rec.reqs) != 1 {
		t.Fatalf("recorded %d requests, want 1", len(h.rec.reqs))
	}
	q := h.rec.reqs[0]
	if q.Outcome != "ok" || q.Recipe != idBasalt || q.Deployment != "inkling-2-mini.basalt.256k" || q.Effort != "none" {
		t.Fatalf("telemetry = %+v", q)
	}
	if q.PromptTokens != 10 || q.CachedTokens != 4 || q.OutputTokens != 2 {
		t.Fatalf("tokens = %d/%d/%d, want 10/4/2", q.PromptTokens, q.CachedTokens, q.OutputTokens)
	}
	if q.PrefillTPS != 100 || q.DecodeTPS != 50 {
		t.Fatalf("tps = %v/%v, want 100/50", q.PrefillTPS, q.DecodeTPS)
	}
}

// The Deployment stays held while the engine answers, so a switch for another client's model cannot cut the request
// off, and is released once the response is done, so that switch can go ahead.
// A request that ran while another Deployment held the card (a Group) is recorded as shared, so its speed stays out of
// the model's own.
func TestRequestOnASharedCardIsRecordedAsShared(t *testing.T) {
	var got map[string]any
	ts := upstreamEngine(t, oaiReply, &got)
	for _, shared := range []bool{false, true} {
		h := newHarness(ts.URL)
		h.mgr.shared = shared
		if rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","messages":[]}`); rr.Code != http.StatusOK {
			t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
		}
		if len(h.rec.reqs) != 1 || h.rec.reqs[0].Shared != shared {
			t.Fatalf("shared=%v: recorded %+v", shared, h.rec.reqs)
		}
	}
}

func TestDeploymentHeldUntilResponseDone(t *testing.T) {
	var h *harness
	var heldUpstream int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		heldUpstream = h.mgr.held.Load()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(oaiReply))
	}))
	t.Cleanup(ts.Close)
	h = newHarness(ts.URL)

	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","messages":[]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if heldUpstream != 1 {
		t.Fatalf("held while the engine answered = %d, want 1", heldUpstream)
	}
	if n := h.mgr.held.Load(); n != 0 {
		t.Fatalf("held after the response = %d, want 0", n)
	}
}

func TestMessagesAppliesAnthropicDialect(t *testing.T) {
	var got map[string]any
	ts := upstreamEngine(t, `{"type":"message","usage":{"input_tokens":7,"output_tokens":9}}`, &got)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/messages", "Bearer key-omp",
		`{"model":"inkling","thinking":{"type":"enabled","budget_tokens":5000},"messages":[]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	oc, _ := got["output_config"].(map[string]any)
	if oc["effort"] != "medium" {
		t.Fatalf("engine output_config = %v, want effort medium", got["output_config"])
	}
	if _, ok := got["thinking"]; !ok {
		t.Fatal("thinking was removed before forwarding")
	}
}

func TestCompletionsForwardsWithoutDialect(t *testing.T) {
	var got map[string]any
	ts := upstreamEngine(t, `{"choices":[]}`, &got)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/completions", "Bearer key-omp",
		`{"model":"inkling","reasoning_effort":"high","prompt":"x"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d", rr.Code)
	}
	if got["reasoning_effort"] != "high" {
		t.Fatalf("engine saw reasoning_effort %v; completions must not be rewritten", got["reasoning_effort"])
	}
	if rr.Header().Get("X-Vesta-Effort") != "" {
		t.Fatal("X-Vesta-Effort set on a route with no dialect")
	}
}

func TestClassifyForwardsToEnginesClassifyRoute(t *testing.T) {
	var path string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"index":0,"label":"AI","probs":[0.1,0.9]}]}`))
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/classify", "Bearer key-omp", `{"model":"inkling","input":["x"]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if path != "/v1/classify" {
		t.Fatalf("engine saw path %q, want /v1/classify", path)
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].API != "classify" {
		t.Fatalf("telemetry = %+v, want one classify row", h.rec.reqs)
	}
}

func TestUnknownModelIs404(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"nope"}`)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", rr.Code)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatal("Ensure called for an unknown model")
	}
}

func TestBadEffortIs400BeforeEnsure(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp",
		`{"model":"inkling","reasoning_effort":"turbo"}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400", rr.Code)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatal("Ensure called for a bad effort")
	}
}

func TestEnsureFailureIs503AndRecorded(t *testing.T) {
	h := newHarness("http://unused")
	h.mgr.err = errors.New("no GPU")
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503", rr.Code)
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Outcome != "error" || h.rec.reqs[0].Status != 503 {
		t.Fatalf("telemetry = %+v", h.rec.reqs)
	}
}

func TestCancelledRequestIsRecordedCancelled(t *testing.T) {
	h := newHarness("http://127.0.0.1:1") // nothing listens; Do fails and the context is already done
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling"}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer key-omp")
	h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Outcome != "cancelled" {
		t.Fatalf("telemetry = %+v, want one cancelled", h.rec.reqs)
	}
}

func TestEngineErrorStatusIsRecordedError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"bad"}`))
	}))
	defer ts.Close()
	h := newHarness(ts.URL)
	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("code = %d, want 400 passed through", rr.Code)
	}
	if h.rec.reqs[0].Outcome != "error" || h.rec.reqs[0].Status != 400 {
		t.Fatalf("telemetry = %+v", h.rec.reqs[0])
	}
}

// sseFirstLine is the first event the streaming tests send before anything they hold back.
const sseFirstLine = "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n"

// readFirstLine reads one line of a streamed body in the background, so a test can time out instead of hanging when
// the proxy holds bytes back.
func readFirstLine(body io.Reader) <-chan string {
	ch := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(body).ReadString('\n')
		ch <- line
	}()
	return ch
}

// TestStreamIsFlushedPerRead: the client sees the first event while the engine still holds the second back.
func TestStreamIsFlushedPerRead(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseFirstLine+"\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)
	srv := httptest.NewServer(h.srv.Handler())
	t.Cleanup(srv.Close)

	req, _ := http.NewRequest("POST", srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"inkling","stream":true}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	select {
	case line := <-readFirstLine(res.Body):
		if line != sseFirstLine {
			t.Fatalf("first line = %q", line)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first event not flushed while the engine holds the second back")
	}
	close(release)
	rest, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("rest = %q, want the [DONE] event", rest)
	}
}

// TestClientDisconnectCancelsUpstream: when the client goes away mid-stream, the engine's request context ends.
func TestClientDisconnectCancelsUpstream(t *testing.T) {
	cancelled := make(chan struct{})
	stop := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseFirstLine+"\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(cancelled)
		case <-stop:
		}
	}))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { close(stop) })
	h := newHarness(ts.URL)
	srv := httptest.NewServer(h.srv.Handler())
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/v1/chat/completions", strings.NewReader(`{"model":"inkling","stream":true}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	select {
	case <-readFirstLine(res.Body):
	case <-time.After(5 * time.Second):
		t.Fatal("first event not received")
	}

	cancel()
	res.Body.Close()
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("upstream request not cancelled after the client disconnected")
	}
}

func TestCancelledEnsureIsRecordedCancelled(t *testing.T) {
	h := newHarness("http://unused")
	h.mgr.delay = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	time.AfterFunc(50*time.Millisecond, cancel)
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling"}`)).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer key-omp")
	h.srv.Handler().ServeHTTP(httptest.NewRecorder(), req)

	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Outcome != "cancelled" {
		t.Fatalf("telemetry = %+v, want one cancelled row", h.rec.reqs)
	}
}

func TestCountTokensIsRecordedAsCountTokens(t *testing.T) {
	var got map[string]any
	ts := upstreamEngine(t, `{"input_tokens":5}`, &got)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/messages/count_tokens", "Bearer key-omp", `{"model":"inkling","messages":[]}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].API != "count_tokens" {
		t.Fatalf("telemetry = %+v, want one count_tokens row", h.rec.reqs)
	}
}

// TestInBandStreamErrorIsRecordedError: an engine that fails after the stream has started still answers 200, but the
// call is an error.
func TestInBandStreamErrorIsRecordedError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseFirstLine+"\n"+`data: {"error":{"message":"boom","type":"server_error"}}`+"\n\n"+"data: [DONE]\n\n")
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","stream":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, want the 200 the stream started with", rr.Code)
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Outcome != "error" || h.rec.reqs[0].Status != 200 {
		t.Fatalf("telemetry = %+v, want one error row with status 200", h.rec.reqs)
	}
}

// TestTTFTExcludesEnsureAndPrefill: the clock starts at the engine call, so the 400ms load in Ensure is not counted,
// while the 300ms the engine spends before its first token is. The role chunk and keep-alive do not count.
func TestTTFTExcludesEnsureAndPrefill(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"role":"assistant","content":""}}]}`+"\n\n: keep-alive\n\n")
		w.(http.Flusher).Flush()
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, sseFirstLine+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)
	h.mgr.delay = 400 * time.Millisecond

	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling","stream":true}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if len(h.rec.reqs) != 1 {
		t.Fatalf("telemetry rows = %d, want 1", len(h.rec.reqs))
	}
	if ttft := h.rec.reqs[0].TTFTMS; ttft < 250 || ttft >= 650 {
		t.Fatalf("ttft = %dms, want about 300ms (prefill only, not the 400ms Ensure)", ttft)
	}
}

func TestStoppingRefusesNewRequests(t *testing.T) {
	h := newHarness("http://unused")
	close(h.stop)

	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "5" {
		t.Fatalf("code = %d, Retry-After = %q; want 503 and 5", rr.Code, rr.Header().Get("Retry-After"))
	}
	if len(h.mgr.calls) != 0 || len(h.rec.reqs) != 0 {
		t.Fatalf("ensure calls %v, telemetry %+v; want none", h.mgr.calls, h.rec.reqs)
	}
}

// TestShutdownCancelsEnsureAndRecordsError: shutdown during a load cancels the wait. The client is still
// connected, so this is an error, not a client cancel.
func TestShutdownCancelsEnsureAndRecordsError(t *testing.T) {
	h := newHarness("http://unused")
	h.mgr.delay = time.Hour
	time.AfterFunc(50*time.Millisecond, func() { close(h.stop) })

	rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
	if rr.Code != http.StatusServiceUnavailable || rr.Header().Get("Retry-After") != "5" {
		t.Fatalf("code = %d, Retry-After = %q; want 503 and 5", rr.Code, rr.Header().Get("Retry-After"))
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Outcome != "error" || h.rec.reqs[0].Status != 503 {
		t.Fatalf("telemetry = %+v; want one error row with status 503", h.rec.reqs)
	}
}

// TestStreamFinishesAfterShutdownBegins: shutdown refuses new work but lets a running stream finish.
func TestStreamFinishesAfterShutdownBegins(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, sseFirstLine+"\n")
		w.(http.Flusher).Flush()
		close(started)
		<-release
		_, _ = io.WriteString(w, sseFirstLine+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling","stream":true}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	rr := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		h.srv.Handler().ServeHTTP(rr, req)
		close(done)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("stream never started")
	}
	close(h.stop)
	close(release)
	<-done

	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "[DONE]") {
		t.Fatalf("code = %d, body %q; want the full stream", rr.Code, rr.Body.String())
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].Outcome != "ok" {
		t.Fatalf("telemetry = %+v; want one ok row", h.rec.reqs)
	}
}

// TestSlowBodyIsCutOff: a client that stops sending its body gets 400 once the body deadline passes, and
// nothing is started.
func TestSlowBodyIsCutOff(t *testing.T) {
	h := newHarness("http://unused")
	h.srv.bodyTimeout = 200 * time.Millisecond
	ts := httptest.NewServer(h.srv.Handler())
	t.Cleanup(ts.Close)

	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "POST /v1/chat/completions HTTP/1.1\r\nHost: vesta\r\nAuthorization: Bearer key-omp\r\n"+
		"Content-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"model\"")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("no response: %v", err)
	}
	if !strings.HasPrefix(status, "HTTP/1.1 400") {
		t.Fatalf("status line = %q, want 400", status)
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("ensure calls %v; want none", h.mgr.calls)
	}
}

// fakeTransport answers every upstream request with a fixed response and keeps the request it got.
type fakeTransport struct {
	got    *http.Request
	header http.Header
}

func (f *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	f.got = req
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     f.header.Clone(),
		Body:       io.NopCloser(strings.NewReader(`{"choices":[],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)),
		Request:    req,
	}, nil
}

func TestHopHeadersAreStrippedBothWays(t *testing.T) {
	ft := &fakeTransport{header: http.Header{
		"Content-Type":     {"application/json"},
		"Connection":       {"X-Hop, Keep-Alive"},
		"X-Hop":            {"1"},
		"Keep-Alive":       {"timeout=5"},
		"Upgrade":          {"websocket"},
		"Proxy-Connection": {"keep-alive"},
		"X-Keep":           {"yes"},
	}}
	h := newHarness("http://engine.test")
	h.srv.upstream = &http.Client{Transport: ft}

	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"inkling"}`))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set("Connection", "X-Hop, Keep-Alive")
	req.Header.Set("X-Hop", "1")
	req.Header.Set("Keep-Alive", "timeout=5")
	req.Header.Set("Proxy-Authorization", "Basic eHl6")
	req.Header.Set("Proxy-Connection", "keep-alive")
	req.Header.Set("Te", "trailers")
	req.Header.Set("Trailer", "X-T")
	req.Header.Set("Transfer-Encoding", "chunked")
	req.Header.Set("Upgrade", "h2c")
	req.Header.Set("Expect", "100-continue")
	req.Header.Set("X-Keep", "yes")
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	for _, name := range []string{"Connection", "X-Hop", "Keep-Alive", "Proxy-Authorization", "Proxy-Connection",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Expect"} {
		if v := ft.got.Header.Get(name); v != "" {
			t.Errorf("upstream request kept %s: %q", name, v)
		}
	}
	for _, name := range []string{"Connection", "X-Hop", "Keep-Alive", "Upgrade", "Proxy-Connection"} {
		if v := rr.Header().Get(name); v != "" {
			t.Errorf("response kept %s: %q", name, v)
		}
	}
	if got := ft.got.Header.Get("X-Keep"); got != "yes" {
		t.Errorf("upstream request lost X-Keep: %q", got)
	}
	if got := rr.Header().Get("X-Keep"); got != "yes" {
		t.Errorf("response lost X-Keep: %q", got)
	}
	if got := ft.got.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("upstream Content-Type = %q, want application/json", got)
	}
}

func TestResponsesAppliesDialectAndRecords(t *testing.T) {
	var got map[string]any
	ts := upstreamEngine(t, `{"object":"response","usage":{"input_tokens":10,"input_tokens_details":{"cached_tokens":4},"output_tokens":2}}`, &got)
	h := newHarness(ts.URL)

	rr := h.do("POST", "/v1/responses", "Bearer key-omp",
		`{"model":"inkling","stream":false,"store":false,"reasoning":{"effort":"minimal","summary":"auto"},"input":"hi"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if got["model"] != "served-inkling" {
		t.Fatalf("engine saw model %v, want served-inkling", got["model"])
	}
	if r, _ := got["reasoning"].(map[string]any); r["effort"] != "none" || r["summary"] != "auto" {
		t.Fatalf("engine saw reasoning %v, want effort none (basalt minimal) and summary kept", got["reasoning"])
	}
	if rr.Header().Get("X-Vesta-Effort") != "none" {
		t.Fatalf("X-Vesta-Effort = %q, want none", rr.Header().Get("X-Vesta-Effort"))
	}
	if len(h.rec.reqs) != 1 {
		t.Fatalf("recorded %d requests, want 1", len(h.rec.reqs))
	}
	q := h.rec.reqs[0]
	if q.API != "responses" || q.Outcome != "ok" || q.PromptTokens != 10 || q.CachedTokens != 4 || q.OutputTokens != 2 {
		t.Fatalf("telemetry = %+v", q)
	}
	if n := h.mgr.held.Load(); n != 0 {
		t.Fatalf("held after the response = %d, want 0", n)
	}
}

// Codex asks the provider's /models with client_version for its own catalog format; Vesta has none, and an empty
// one keeps Codex from logging a decode error. Without the parameter the answer stays OpenAI's list.
func TestModelsAnswersCodexWithAnEmptyCatalog(t *testing.T) {
	h := newHarness("http://unused")
	rr := h.do("GET", "/v1/models?client_version=0.169.0", "Bearer key-omp", "")
	if rr.Code != http.StatusOK || strings.TrimSpace(rr.Body.String()) != `{"models":[]}` {
		t.Fatalf("codex models: %d %s", rr.Code, rr.Body.String())
	}
	rr = h.do("GET", "/v1/models", "Bearer key-omp", "")
	if !strings.Contains(rr.Body.String(), `"object":"list"`) {
		t.Fatalf("plain models: %s", rr.Body.String())
	}
}

// The engine gets the Deployment's key as its Bearer token, in place of the Client's own key, which never reaches it;
// a Deployment without a key gets no Authorization header at all.
func TestForwardSendsTheEnginesKey(t *testing.T) {
	for _, tc := range []struct{ key, want string }{
		{"engine-secret", "Bearer engine-secret"},
		{"", ""},
	} {
		ft := &fakeTransport{header: http.Header{"Content-Type": {"application/json"}}}
		h := newHarness("http://engine.test")
		h.mgr.status.Key = tc.key
		h.srv.upstream = &http.Client{Transport: ft}

		rr := h.do("POST", "/v1/chat/completions", "Bearer key-omp", `{"model":"inkling"}`)
		if rr.Code != http.StatusOK {
			t.Fatalf("key %q: code = %d, body %s", tc.key, rr.Code, rr.Body.String())
		}
		if got := ft.got.Header.Get("Authorization"); got != tc.want {
			t.Fatalf("key %q: engine saw Authorization %q, want %q", tc.key, got, tc.want)
		}
	}
}
