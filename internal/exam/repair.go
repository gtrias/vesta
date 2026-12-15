package exam

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
)

// Repairer is the forgiving Harness mode: a loopback proxy between the Harness and the endpoint that repairs the
// slips local models make in a tool call (arguments that are an object or a JSON string inside a string, a trailing
// comma, a code fence around them, a tool name in the wrong case) before the Harness's own parser sees the reply.
// It asks the endpoint for a whole reply, repairs it and hands it back as a stream when the Harness asked for one.
// Strict mode has no Repairer: the Harness talks to the endpoint as is.
type Repairer struct {
	srv      *http.Server
	ln       net.Listener
	repaired atomic.Int64
	URL      string // the base URL to give the Harness, in place of the endpoint's
}

// StartRepairer listens on a loopback port and forwards to upstream (the endpoint's ".../v1" base URL).
func StartRepairer(upstream string) (*Repairer, error) {
	u, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &Repairer{ln: ln, URL: "http://" + ln.Addr().String() + u.Path}
	rp := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: u.Scheme, Host: u.Host})
	rp.Transport = &http.Transport{Proxy: nil}
	prefix := strings.TrimRight(u.Path, "/")
	r.srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/chat/completions") {
			r.chat(w, req, u, prefix)
			return
		}
		rp.ServeHTTP(w, req)
	})}
	go r.srv.Serve(ln)
	return r, nil
}

// Repaired is how many tool calls were changed so far.
func (r *Repairer) Repaired() int { return int(r.repaired.Load()) }

// Close stops the proxy.
func (r *Repairer) Close() error { return r.srv.Close() }

func (r *Repairer) chat(w http.ResponseWriter, req *http.Request, up *url.URL, prefix string) {
	raw, err := io.ReadAll(io.LimitReader(req.Body, 64<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(raw, &body) != nil {
		http.Error(w, "not JSON", http.StatusBadRequest)
		return
	}
	var stream bool
	json.Unmarshal(body["stream"], &stream)
	var tools []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	json.Unmarshal(body["tools"], &tools)
	names := make([]string, 0, len(tools))
	for _, t := range tools {
		names = append(names, t.Function.Name)
	}
	body["stream"] = []byte("false")
	delete(body, "stream_options")
	out, _ := json.Marshal(body)
	target := *up
	target.Path = prefix + strings.TrimPrefix(req.URL.Path, prefix)
	ureq, err := http.NewRequestWithContext(req.Context(), http.MethodPost, target.String(), bytes.NewReader(out))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	ureq.Header = req.Header.Clone()
	ureq.Header.Del("Content-Length")
	ureq.Header.Set("Accept", "application/json")
	resp, err := (&http.Client{Transport: &http.Transport{Proxy: nil}}).Do(ureq)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if resp.StatusCode != http.StatusOK {
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		w.Write(reply)
		return
	}
	fixed, n := RepairReply(reply, names)
	r.repaired.Add(int64(n))
	if !stream {
		w.Header().Set("Content-Type", "application/json")
		w.Write(fixed)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Write(replyAsStream(fixed))
}

// RepairReply repairs the tool calls of a chat completion reply and returns it with the number of calls it changed.
// A reply it cannot parse comes back as it was. tools are the names the request offered.
func RepairReply(reply []byte, tools []string) ([]byte, int) {
	var doc map[string]any
	if json.Unmarshal(reply, &doc) != nil {
		return reply, 0
	}
	n := 0
	choices, _ := doc["choices"].([]any)
	for _, c := range choices {
		msg, _ := c.(map[string]any)["message"].(map[string]any)
		calls, _ := msg["tool_calls"].([]any)
		for _, tc := range calls {
			fn, _ := tc.(map[string]any)["function"].(map[string]any)
			if fn == nil {
				continue
			}
			changed := false
			if name, ok := fn["name"].(string); ok {
				if fixed := fixName(name, tools); fixed != name {
					fn["name"], changed = fixed, true
				}
			}
			if args, fixed, ok := fixArguments(fn["arguments"]); ok {
				fn["arguments"], changed = args, changed || fixed
			}
			if changed {
				n++
			}
		}
	}
	if n == 0 {
		return reply, 0
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return reply, 0
	}
	return out, n
}

func fixName(name string, tools []string) string {
	for _, t := range tools {
		if t == name {
			return name
		}
	}
	match := ""
	for _, t := range tools {
		if strings.EqualFold(t, strings.TrimSpace(name)) {
			if match != "" {
				return name
			}
			match = t
		}
	}
	if match == "" {
		return name
	}
	return match
}

var trailingComma = regexp.MustCompile(`,\s*([}\]])`)

// fixArguments returns the arguments as a JSON string of an object and whether that changed them; ok is false when
// they are no repairable value (they stay as sent).
func fixArguments(v any) (string, bool, bool) {
	switch a := v.(type) {
	case map[string]any:
		b, _ := json.Marshal(a)
		return string(b), true, true
	case string:
		if isObject(a) {
			return a, false, true
		}
		s := strings.TrimSpace(a)
		s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "```json"), "```"), "```")
		s = strings.TrimSpace(s)
		if isObject(s) {
			return s, true, true
		}
		if t := trailingComma.ReplaceAllString(s, "$1"); isObject(t) {
			return t, true, true
		}
		var inner string // arguments encoded twice
		if json.Unmarshal([]byte(s), &inner) == nil && isObject(inner) {
			return inner, true, true
		}
		if s == "" {
			return "{}", true, true
		}
	}
	return "", false, false
}

func isObject(s string) bool {
	var m map[string]any
	return json.Unmarshal([]byte(s), &m) == nil && m != nil
}

// replyAsStream writes a whole chat completion as the stream a Harness expects: one chunk with the message, one with
// the finish reason and usage, then [DONE].
func replyAsStream(reply []byte) []byte {
	var doc map[string]any
	json.Unmarshal(reply, &doc)
	var buf bytes.Buffer
	emit := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(&buf, "data: %s\n\n", b)
	}
	chunk := func(choices []any, extra map[string]any) map[string]any {
		c := map[string]any{"id": doc["id"], "object": "chat.completion.chunk", "created": doc["created"], "model": doc["model"], "choices": choices}
		for k, v := range extra {
			c[k] = v
		}
		return c
	}
	choices, _ := doc["choices"].([]any)
	var finals []any
	for i, c := range choices {
		cm, _ := c.(map[string]any)
		msg, _ := cm["message"].(map[string]any)
		delta := map[string]any{"role": "assistant"}
		for _, k := range []string{"content", "reasoning_content", "reasoning"} {
			if s, ok := msg[k].(string); ok && s != "" {
				delta[k] = s
			}
		}
		if calls, ok := msg["tool_calls"].([]any); ok && len(calls) > 0 {
			for j, tc := range calls {
				if m, ok := tc.(map[string]any); ok {
					m["index"] = j
				}
			}
			delta["tool_calls"] = calls
		}
		emit(chunk([]any{map[string]any{"index": i, "delta": delta, "finish_reason": nil}}, nil))
		finals = append(finals, map[string]any{"index": i, "delta": map[string]any{}, "finish_reason": cm["finish_reason"]})
	}
	extra := map[string]any{}
	if u, ok := doc["usage"]; ok {
		extra["usage"] = u
	}
	emit(chunk(finals, extra))
	buf.WriteString("data: [DONE]\n\n")
	return buf.Bytes()
}
