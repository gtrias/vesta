package endpoint

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/dialect"
)

// engineBody is what the engine received: the exact bytes.
func engineBody(t *testing.T, served, path, body string) (got string, code int) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	t.Cleanup(ts.Close)
	h := newHarness(ts.URL)
	h.mgr.status.Served = served
	rr := h.do("POST", path, "Bearer key-omp", body)
	return got, rr.Code
}

// What the engine receives is what the proxy has always sent: the request's JSON with the served model name and
// the Dialect's changes, nothing else. When neither changes anything the bytes are the caller's own.
func TestEngineBodyEqualsTheDecodedAndRewrittenRequest(t *testing.T) {
	const bigInt = `12345678901234567890123`
	for _, c := range []struct {
		name, path, served, body string
		want                     string // the engine's JSON; "" means the bytes of body
	}{
		{"alias is renamed", "/v1/chat/completions", "served-inkling",
			`{"model":"inkling","seed":` + bigInt + `,"temperature":1.0,"messages":[{"role":"user","content":"<a & b>"}]}`,
			`{"model":"served-inkling","seed":` + bigInt + `,"temperature":1.0,"messages":[{"role":"user","content":"<a & b>"}]}`},
		{"served name equal: bytes untouched", "/v1/chat/completions", "inkling",
			"{ \"messages\" : [ {\"role\":\"user\",\"content\":\"<a & b> \\u00e9 é\"} ],\n\"seed\":" + bigInt + ",  \"model\" :\"inkling\" }\n", ""},
		{"effort is rewritten", "/v1/chat/completions", "inkling",
			`{"model":"inkling","reasoning_effort":"minimal","seed":` + bigInt + `,"messages":[]}`,
			`{"model":"inkling","reasoning_effort":"none","seed":` + bigInt + `,"messages":[]}`},
		{"effort rewritten and model renamed", "/v1/chat/completions", "served-inkling",
			`{"model":"inkling","reasoning_effort":"minimal","messages":[]}`,
			`{"model":"served-inkling","reasoning_effort":"none","messages":[]}`},
		{"messages renamed", "/v1/messages", "served-inkling",
			`{"model":"inkling","max_tokens":5,"messages":[]}`,
			`{"model":"served-inkling","max_tokens":5,"messages":[]}`},
		{"messages thinking is translated", "/v1/messages", "inkling",
			`{"model":"inkling","thinking":{"type":"enabled","budget_tokens":5000},"messages":[]}`,
			`{"model":"inkling","thinking":{"type":"enabled","budget_tokens":5000},"output_config":{"effort":"medium"},"messages":[]}`},
		{"responses renamed", "/v1/responses", "served-inkling",
			`{"model":"inkling","input":"hi","stream":false}`,
			`{"model":"served-inkling","input":"hi","stream":false}`},
		{"responses unchanged", "/v1/responses", "inkling", `{"input":"hi","model":"inkling"}`, ""},
		{"completions renamed, effort left alone", "/v1/completions", "served-inkling",
			`{"model":"inkling","reasoning_effort":"minimal","prompt":"x"}`,
			`{"model":"served-inkling","reasoning_effort":"minimal","prompt":"x"}`},
		{"embeddings unchanged", "/v1/embeddings", "inkling", `{"model":"inkling","input":["a","b"]}`, ""},
		{"escaped model name", "/v1/completions", "served-inkling",
			`{"model":"ink\u006cing","prompt":"x"}`, `{"model":"served-inkling","prompt":"x"}`},
		{"model keys inside nested values are not the model", "/v1/chat/completions", "served-inkling",
			`{"messages":[{"model":"x","content":"\"model\":\"y\""}],"tools":[{"model":"z"}],"model":"inkling"}`,
			`{"messages":[{"model":"x","content":"\"model\":\"y\""}],"tools":[{"model":"z"}],"model":"served-inkling"}`},
		{"last duplicate model key wins", "/v1/completions", "served-inkling",
			`{"model":"coder-3d","model":"inkling","prompt":"x"}`, `{"model":"served-inkling","prompt":"x"}`},
		{"trailing bytes after the object are dropped", "/v1/completions", "served-inkling",
			`{"model":"inkling","prompt":"x"} trailing`, `{"model":"served-inkling","prompt":"x"}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, code := engineBody(t, c.served, c.path, c.body)
			if code != http.StatusOK {
				t.Fatalf("code = %d", code)
			}
			if c.want == "" {
				if got != c.body {
					t.Fatalf("engine got %q, want the caller's bytes %q", got, c.body)
				}
				return
			}
			g, err1 := decodeObject([]byte(got))
			w, err2 := decodeObject([]byte(c.want))
			if err1 != nil || err2 != nil {
				t.Fatalf("not JSON: %v %v (got %q)", err1, err2, got)
			}
			if !reflect.DeepEqual(g, w) {
				t.Fatalf("engine got %s, want %s", got, c.want)
			}
		})
	}
}

func TestBodyThatIsNotAnObjectWithAModelIs400(t *testing.T) {
	for _, body := range []string{`[1]`, `null`, `"inkling"`, `{"model":5}`, `{"model":""}`, `{"messages":[]}`, `{"model":"inkling"`, ``} {
		_, code := engineBody(t, "inkling", "/v1/chat/completions", body)
		if code != http.StatusBadRequest {
			t.Errorf("body %q: code = %d, want 400", body, code)
		}
	}
}

// largeChat is a chat request of about size bytes: many small messages, as a Harness's long session sends.
func largeChat(model string, size int, extra string) string {
	var b strings.Builder
	fmt.Fprintf(&b, `{"model":%q,%s"messages":[`, model, extra)
	text := strings.Repeat("lorem ipsum dolor sit amet, ", 18)
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"role":"user","content":%q,"n":%d}`, text, i)
	}
	b.WriteString(`]}`)
	return b.String()
}

// BenchmarkProxyBody runs a 2 MB chat request through the endpoint to an engine that drains it. "renamed" is an
// alias whose served name differs, "unchanged" a request nothing rewrites, "effort" one whose Dialect rewrites it.
func BenchmarkProxyBody(b *testing.B) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[]}`)
	}))
	b.Cleanup(ts.Close)
	for _, c := range []struct{ name, path, served, model, extra string }{
		{"renamed", "/v1/chat/completions", "served-inkling", "inkling", ""},
		{"unchanged", "/v1/chat/completions", "inkling", "inkling", ""},
		{"effort", "/v1/chat/completions", "served-inkling", "inkling", `"reasoning_effort":"minimal",`},
		{"completions", "/v1/completions", "inkling", "inkling", ""},
	} {
		b.Run(c.name, func(b *testing.B) {
			h := newHarness(ts.URL)
			h.mgr.status.Served = c.served
			body := largeChat(c.model, 2<<20, c.extra)
			b.SetBytes(int64(len(body)))
			b.ReportAllocs()
			for b.Loop() {
				req := httptest.NewRequest("POST", c.path, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer key-omp")
				rr := httptest.NewRecorder()
				h.srv.Handler().ServeHTTP(rr, req)
				if rr.Code != http.StatusOK {
					b.Fatalf("code = %d: %s", rr.Code, rr.Body)
				}
				h.rec.reqs = h.rec.reqs[:0]
			}
		})
	}
}

// withModelOld is how the proxy renamed a body before it kept the caller's bytes: decode, set, encode.
func withModelOld(raw []byte, name string) (map[string]any, error) {
	m, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}
	m["model"] = name
	b, _ := json.Marshal(m)
	return decodeObject(b)
}

func checkRequestBody(t *testing.T, raw string) {
	t.Helper()
	old, oldErr := decodeObject([]byte(raw))
	rb, err := parseRequest([]byte(raw))
	if (err != nil) != (oldErr != nil) {
		t.Fatalf("%q: parseRequest err = %v, decodeObject err = %v", raw, err, oldErr)
	}
	if err != nil {
		return
	}
	if want, _ := old["model"].(string); rb.model != want {
		t.Fatalf("%q: model = %q, want %q", raw, rb.model, want)
	}
	if !reflect.DeepEqual(rb.object(), old) {
		t.Fatalf("%q: object() differs from decodeObject", raw)
	}
	if rb.model == "" {
		return // the proxy answers 400 before it renames
	}
	for _, name := range []string{rb.model, "served", "we\"ird\\<name>é"} {
		out, err := rb.rewrite(name, dialect.Edit{})
		if err != nil {
			t.Fatal(err)
		}
		got, err := decodeObject(out)
		if err != nil {
			t.Fatalf("%q renamed to %q is not a JSON object: %s", raw, name, out)
		}
		want, _ := withModelOld([]byte(raw), name)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q renamed to %q: got %s", raw, name, out)
		}
	}
}

var requestBodies = []string{
	`{"model":"m"}`,
	` {"model" : "m" , "a" : [ 1 , {"model":"n"} ] } `,
	`{"a":"\\","model":"m"}`,
	`{"a":"x\\\"y","model":"m","b":"\\\\"}`,
	`{"a":{"b":{"c":["]","}",{"d":"\""}]}},"model":"m"}`,
	`{"a":true,"b":false,"c":null,"d":-1.5e+3,"model":"m"}`,
	`{"model":"m","a":1}`,
	`{"a":1,"model":"m"}`,
	`{"mod\u0065l":"m","a":1}`,
	`{"Model":"m","model":"n"}`,
	`{"model":"m","model":"n"}`,
	`{"model":null}`,
	`{"model":["m"]}`,
	`{"model":12}`,
	`{"model":"m\u00e9\n"}`,
	`{}`,
	`[]`,
	`null`,
	`7`,
	`"m"`,
	`{"model":"m"`,
	`{"model":"m"}x`,
	`{"model":"m"} {"model":"n"}`,
	"\xef\xbb\xbf{\"model\":\"m\"}",
	`{"model":"m","a":"` + "\xff" + `"}`,
}

func TestRequestBodyMatchesTheDecodedObject(t *testing.T) {
	for _, raw := range requestBodies {
		checkRequestBody(t, raw)
	}
}

func FuzzRequestBody(f *testing.F) {
	for _, raw := range requestBodies {
		f.Add(raw)
	}
	f.Fuzz(func(t *testing.T, raw string) { checkRequestBody(t, raw) })
}
