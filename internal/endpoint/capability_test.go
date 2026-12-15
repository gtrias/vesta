package endpoint

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

const (
	idImage = "rtx-5090-32gb/sd.sdcpp"
	idAudio = "rtx-5090-32gb/whisper.whispercpp"
)

// mediaHarness is newHarness with an image model "painter" and a transcription model "ear" in its Catalog.
func mediaHarness(upstream string) *harness {
	h := newHarness(upstream)
	cat := testCatalog()
	cat.Recipes = append(cat.Recipes,
		cookbook.Recipe{ID: idImage, Card: "rtx-5090-32gb", Engine: "sdcpp@0123456789ab"},
		cookbook.Recipe{ID: idAudio, Card: "rtx-5090-32gb", Engine: "whispercpp@0123456789ab"})
	cat.Launches["sdcpp"] = cookbook.Launch{ID: "sdcpp", Engine: "sd.cpp", Capability: cookbook.CapabilityImage}
	cat.Launches["whispercpp"] = cookbook.Launch{ID: "whispercpp", Engine: "whisper.cpp", Capability: cookbook.CapabilityTranscribe}
	cat.Aliases["painter"], cat.Aliases["ear"] = idImage, idAudio
	h.srv.deps.Catalog = cookbook.NewLive(cat)
	h.mgr.status.Recipe = idImage
	return h
}

func TestImagesGenerationsReachesTheEngineWithTheServedModel(t *testing.T) {
	var got map[string]any
	var path string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		got = map[string]any{"body": string(raw), "type": r.Header.Get("Content-Type")}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"b64_json":"AAAA"}]}`))
	}))
	t.Cleanup(ts.Close)
	h := mediaHarness(ts.URL)

	rr := h.do("POST", "/v1/images/generations", "Bearer key-omp", `{"model":"painter","prompt":"a cat","size":"512x512"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if path != "/v1/images/generations" || got["type"] != "application/json" ||
		got["body"] != `{"model":"served-inkling","prompt":"a cat","size":"512x512"}` {
		t.Fatalf("engine saw %s %v", path, got)
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].API != "images" || h.rec.reqs[0].Recipe != idImage || h.rec.reqs[0].Outcome != "ok" {
		t.Fatalf("telemetry = %+v", h.rec.reqs)
	}
}

func transcription(t *testing.T, model string) (body, contentType string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	_ = w.WriteField("response_format", "json")
	_ = w.WriteField("model", model)
	f, _ := w.CreateFormFile("file", "clip.wav")
	_, _ = f.Write([]byte("RIFF\x00\x01binary\r\n--not-a-boundary\x00"))
	_ = w.Close()
	return b.String(), w.FormDataContentType()
}

func TestTranscriptionsRenamesTheModelFieldAndKeepsTheRest(t *testing.T) {
	var model, format, file, contentType string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("engine got no multipart form: %v", err)
			return
		}
		model, format = r.FormValue("model"), r.FormValue("response_format")
		f, _, _ := r.FormFile("file")
		b, _ := io.ReadAll(f)
		file = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text":"hello"}`))
	}))
	t.Cleanup(ts.Close)
	h := mediaHarness(ts.URL)
	h.mgr.status.Recipe = idAudio

	body, ct := transcription(t, "ear")
	req := httptest.NewRequest("POST", "/v1/audio/transcriptions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || rr.Body.String() != `{"text":"hello"}` {
		t.Fatalf("code = %d, body %s", rr.Code, rr.Body.String())
	}
	if model != "served-inkling" || format != "json" || file != "RIFF\x00\x01binary\r\n--not-a-boundary\x00" {
		t.Fatalf("engine saw model %q, response_format %q, file %q", model, format, file)
	}
	if !strings.HasPrefix(contentType, "multipart/form-data; boundary=") {
		t.Fatalf("engine Content-Type = %q", contentType)
	}
	if len(h.rec.reqs) != 1 || h.rec.reqs[0].API != "transcriptions" || h.rec.reqs[0].Recipe != idAudio {
		t.Fatalf("telemetry = %+v", h.rec.reqs)
	}
}

func TestTranscriptionsRefusesWhatIsNotMultipartWithAModel(t *testing.T) {
	h := mediaHarness("http://unused")
	for name, c := range map[string]struct{ ct, body string }{
		"json":     {"application/json", `{"model":"ear"}`},
		"no model": {"", ""},
	} {
		body, ct := transcription(t, "")
		if name == "json" {
			body, ct = c.body, c.ct
		}
		req := httptest.NewRequest("POST", "/v1/audio/transcriptions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer key-omp")
		req.Header.Set("Content-Type", ct)
		rr := httptest.NewRecorder()
		h.srv.Handler().ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%s: code = %d, body %s", name, rr.Code, rr.Body.String())
		}
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("a refused request started a Deployment: %v", h.mgr.calls)
	}
}

func TestARouteRefusesAModelOfAnotherCapabilityBeforeStartingIt(t *testing.T) {
	h := mediaHarness("http://unused")
	for _, c := range []struct{ path, model, want string }{
		{"/v1/chat/completions", "painter", "use POST /v1/images/generations"},
		{"/v1/embeddings", "ear", "use POST /v1/audio/transcriptions"},
		{"/v1/images/generations", "inkling", "does not serve image"},
		{"/v1/images/generations", "ear", "does not serve image"},
	} {
		rr := h.do("POST", c.path, "Bearer key-omp", `{"model":"`+c.model+`"}`)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), c.want) {
			t.Errorf("%s %s: code = %d, body %s; want 400 saying %q", c.path, c.model, rr.Code, rr.Body.String(), c.want)
		}
	}
	if len(h.mgr.calls) != 0 {
		t.Fatalf("a refused request started a Deployment: %v", h.mgr.calls)
	}
}

func TestTranscriptionForAPeersModelKeepsTheMultipartBodyAndType(t *testing.T) {
	var contentType, body string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/vesta/control/status" {
			_, _ = io.WriteString(w, `{"gpu_lost":[]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		contentType, body = r.Header.Get("Content-Type"), string(b)
		_, _ = io.WriteString(w, `{"text":"hi"}`)
	}))
	t.Cleanup(ts.Close)
	h := newHarnessWith("http://unused", cubeFleet(ts.URL, true))
	cat := testCatalog()
	cat.Launches["basalt"] = cookbook.Launch{ID: "basalt", Engine: "basalt", Capability: cookbook.CapabilityTranscribe}
	h.srv.deps.Catalog = cookbook.NewLive(cat)

	sent, ct := transcription(t, "elsewhere")
	req := httptest.NewRequest("POST", "/v1/audio/transcriptions", strings.NewReader(sent))
	req.Header.Set("Authorization", "Bearer key-omp")
	req.Header.Set("Content-Type", ct)
	rr := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rr, req)

	if rr.Code != http.StatusOK || contentType != ct || body != sent {
		t.Fatalf("code = %d; peer got type %q (want %q), body equal = %v", rr.Code, contentType, ct, body == sent)
	}
}
