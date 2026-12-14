package control

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
)

// forwardFixture is a Host "alpaca" whose Fleet has one peer, vicuna, served by handler. The peer's key is "k3y".
func forwardFixture(t *testing.T, handler http.Handler) *http.ServeMux {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return forwardTo(t, srv.URL)
}

// forwardTo is the same Host with vicuna at url.
func forwardTo(t *testing.T, url string) *http.ServeMux {
	t.Helper()
	fl, err := fleet.Open(t.TempDir(), "alpaca")
	if err != nil {
		t.Fatal(err)
	}
	if err := fl.Put(fleet.Peer{Name: "vicuna", SSH: "vicuna", URL: url, Cards: []string{"rtx-3090-24gb"}}); err != nil {
		t.Fatal(err)
	}
	if err := fl.SetToken("vicuna", "k3y"); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ps", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`"local ps"`)) })
	forwardRoutes(mux, Deps{Host: config.Host{Name: "alpaca"}, Fleet: fl})
	return mux
}

func forwardDo(mux http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func errorOf(t *testing.T, rec *httptest.ResponseRecorder) (msg, code string) {
	t.Helper()
	var b struct{ Error, Code string }
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", rec.Body, err)
	}
	return b.Error, b.Code
}

func TestForwardSendsRouteQueryBodyAndKeyToPeer(t *testing.T) {
	var gotAuth, gotPath, gotQuery, gotBody string
	mux := forwardFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotAuth, gotPath, gotQuery, gotBody = r.Header.Get("Authorization"), r.URL.Path, r.URL.RawQuery, string(b)
		w.Header().Set(ReplyHeader, "1")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":"no room"}`))
	}))
	rec := forwardDo(mux, "POST", "/forward/vicuna/up?x=1", `{"model":"qwen"}`)
	if gotAuth != "Bearer k3y" || gotPath != "/v1/vesta/control/up" || gotQuery != "x=1" || gotBody != `{"model":"qwen"}` {
		t.Fatalf("peer saw auth=%q path=%q query=%q body=%q", gotAuth, gotPath, gotQuery, gotBody)
	}
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no room") {
		t.Fatalf("the peer's own answer must pass through: %d %s", rec.Code, rec.Body)
	}
}

func TestForwardNamesWhyAPeerFailed(t *testing.T) {
	cases := []struct {
		name     string
		code     peerapi.Bucket
		peer     http.HandlerFunc
		contains string
	}{
		{"older vesta: 404 without the control header", peerapi.BucketOutdated,
			func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) }, "older vesta"},
		// A vesta before this fix marks its reply before it checks the route, in the OpenAI error shape.
		{"older vesta: its own no-such-route behind the header", peerapi.BucketOutdated,
			func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set(ReplyHeader, "1")
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"error":{"message":"no such route","type":"not_found_error","param":null,"code":null}}`)
			}, "older vesta"},
		{"bad key", peerapi.BucketRefused,
			func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }, "refused this Host's key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mux := forwardFixture(t, c.peer)
			rec := forwardDo(mux, "GET", "/forward/vicuna/ps", "")
			msg, code := errorOf(t, rec)
			if rec.Code != http.StatusBadGateway || code != string(c.code) || !strings.Contains(msg, "vicuna") || !strings.Contains(msg, c.contains) {
				t.Fatalf("%d %q %q", rec.Code, msg, code)
			}
		})
	}
	t.Run("not answering", func(t *testing.T) {
		down := httptest.NewServer(http.NotFoundHandler())
		url := down.URL
		down.Close()
		mux := forwardTo(t, url)
		rec := forwardDo(mux, "GET", "/forward/vicuna/ps", "")
		msg, code := errorOf(t, rec)
		if rec.Code != http.StatusBadGateway || code != string(peerapi.BucketUnreachable) || !strings.Contains(msg, "vicuna did not answer") {
			t.Fatalf("%d %q %q", rec.Code, msg, code)
		}
	})
}

func TestForwardRefusesWhatItCannotRoute(t *testing.T) {
	mux := forwardFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the peer must not be asked")
	}))
	for _, c := range []struct {
		method, path, want string
		status             int
	}{
		{"GET", "/forward/vicuna/hosts", "no such route", 404},              // not a route the UI may call
		{"POST", "/forward/vicuna/forward/alpaca/ps", "no such route", 404}, // never forwarded twice
		{"GET", "/forward/nowhere/ps", "no host nowhere in the Fleet", 404},
	} {
		rec := forwardDo(mux, c.method, c.path, "")
		msg, _ := errorOf(t, rec)
		if rec.Code != c.status || !strings.Contains(msg, c.want) {
			t.Errorf("%s %s: %d %q", c.method, c.path, rec.Code, msg)
		}
	}
}

func TestForwardToThisHostServesLocally(t *testing.T) {
	mux := forwardFixture(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the peer must not be asked")
	}))
	if rec := forwardDo(mux, "GET", "/forward/alpaca/ps", ""); rec.Body.String() != `"local ps"` {
		t.Fatalf("body = %q", rec.Body)
	}
}

func TestForwardStreamsBeforeThePeerFinishes(t *testing.T) {
	release := make(chan struct{})
	mux := forwardFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(ReplyHeader, "1")
		_, _ = io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "second\n")
	}))
	front := httptest.NewServer(mux)
	defer front.Close()
	res, err := http.Get(front.URL + "/forward/vicuna/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	br := bufio.NewReader(res.Body)
	line := make(chan string, 1)
	go func() { l, _ := br.ReadString('\n'); line <- l }()
	select {
	case l := <-line:
		if l != "first\n" {
			t.Fatalf("first line = %q", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first line did not arrive while the peer was still answering")
	}
	close(release)
}

func TestForwardKeepsARoutesOwn404(t *testing.T) {
	mux := forwardFixture(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set(ReplyHeader, "1")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"unknown model \"no such route\""}`)
	}))
	rec := forwardDo(mux, "POST", "/forward/vicuna/up", `{"model":"m"}`)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "unknown model") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

// A call that ends because the caller left or this Host stopped must not look like a success: net/http would send
// 200 with an empty body, which the web UI reads as a started model.
func TestForwardAnswersAnErrorWhenTheCallIsCancelled(t *testing.T) {
	asked := make(chan struct{})
	mux := forwardFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices a closed connection only once the body is read
		close(asked)
		<-r.Context().Done()
	}))
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/forward/vicuna/up", strings.NewReader(`{"model":"m"}`)).WithContext(ctx)
	go func() { <-asked; cancel() }()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	msg, _ := errorOf(t, rec)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(msg, "vicuna") || !strings.Contains(msg, "cancelled") {
		t.Fatalf("%d %q", rec.Code, msg)
	}
}
