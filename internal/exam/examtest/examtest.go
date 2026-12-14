// Package examtest is a fake chat endpoint for Probe tests: it answers each scripted request the way the test says a
// model would, and records what it was asked.
package examtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/vestahq/vesta/internal/exam"
)

// Seen is one request the fake endpoint received.
type Seen struct {
	Auth  string
	Model string
	Tools int
	Case  string // the Probe case it matched, "" when none did
}

// Answer is what the fake sends for one request: a status and a body.
type Answer struct {
	Status int
	Body   string
}

// Fake is a chat endpoint at URL (".../v1").
type Fake struct {
	URL string

	mu   sync.Mutex
	seen []Seen
}

// Requests are the requests received so far, in order.
func (f *Fake) Requests() []Seen {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Seen(nil), f.seen...)
}

// New starts a fake endpoint that answers request n (from 0) for Probe case c with answer(c, n). The request is
// matched to its case by the text of its first user message.
func New(t *testing.T, answer func(c exam.ProbeCase, n int) Answer) *Fake {
	t.Helper()
	f := &Fake{}
	cases := exam.ProbeCases()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
			Tools    []any            `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var c exam.ProbeCase
		for _, k := range cases {
			if firstUser(k.Messages) == firstUser(req.Messages) {
				c = k
			}
		}
		f.mu.Lock()
		n := len(f.seen)
		f.seen = append(f.seen, Seen{Auth: r.Header.Get("Authorization"), Model: req.Model, Tools: len(req.Tools), Case: c.Name})
		f.mu.Unlock()
		a := answer(c, n)
		w.Header().Set("Content-Type", "application/json")
		if a.Status != 0 {
			w.WriteHeader(a.Status)
		}
		_, _ = w.Write([]byte(a.Body))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.URL = srv.URL + "/v1"
	return f
}

func firstUser(msgs []map[string]any) string {
	for _, m := range msgs {
		if m["role"] == "user" {
			s, _ := m["content"].(string)
			return s
		}
	}
	return ""
}

// Good is the reply a model that does everything right gives to c: the call it is due, built from the arguments c
// asks for, or the text it must say.
func Good(c exam.ProbeCase) Answer {
	if c.Want == "" {
		return Text(c.Says + " is my answer.")
	}
	args := map[string]any{}
	for k, v := range c.Has {
		args[k] = v
	}
	for k, v := range c.Ints {
		args[k] = v
	}
	if c.Want == "find" { // Has pins only the directory; the glob must be a whole one
		args["glob"] = "docs/**/*.md"
	}
	return ToolCall(c.Want, args)
}

// ToolCall is a finished reply that calls name with args as the API defines them: a string holding a JSON object.
func ToolCall(name string, args any) Answer { return ToolCallRaw(name, jsonString(args)) }

// ToolCallRaw is ToolCall with the arguments field written as it is, already JSON.
func ToolCallRaw(name, arguments string) Answer {
	return completion(fmt.Sprintf(`{"role":"assistant","content":null,"tool_calls":[{"id":"x","type":"function",`+
		`"function":{"name":%q,"arguments":%s}}]}`, name, arguments), "tool_calls")
}

// Text is a finished reply that is only text.
func Text(s string) Answer {
	return completion(fmt.Sprintf(`{"role":"assistant","content":%s}`, jsonValue(s)), "stop")
}

// Empty is a finished reply with no text and no call.
func Empty() Answer { return completion(`{"role":"assistant","content":""}`, "stop") }

// Cut is a reply that ran to the token limit.
func Cut(s string) Answer {
	return completion(fmt.Sprintf(`{"role":"assistant","content":%s}`, jsonValue(s)), "length")
}

func completion(message, finish string) Answer {
	return Answer{Status: http.StatusOK, Body: fmt.Sprintf(`{"choices":[{"index":0,"finish_reason":%q,"message":%s}]}`, finish, message)}
}

func jsonValue(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// jsonString is v as JSON text, itself encoded as a JSON string.
func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return jsonValue(strings.TrimSpace(string(b)))
}
