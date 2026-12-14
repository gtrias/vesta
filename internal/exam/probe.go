package exam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Probe floor: the Exam ends at the Probe when fewer than MinAccuracy of the scripted turns are right or when more than
// MaxSilent of them end with neither text nor a call. Genar's bar (2026-12-14): 90 % and none.
const (
	MinAccuracy = 0.9
	MaxSilent   = 0
)

// Outcomes of one Probe case. Only OutcomePass counts as accurate.
const (
	OutcomePass           = "pass"
	OutcomeWrongTool      = "wrong_tool"      // called a tool other than the one due, or one that does not exist
	OutcomeBadArguments   = "bad_arguments"   // arguments that are not a JSON object of the tool's schema
	OutcomeWrongArguments = "wrong_arguments" // schema-valid arguments that miss what the request asked for
	OutcomeProse          = "prose"           // text where a call was due (a call written as text included)
	OutcomeSilent         = "silent"          // the turn ended with neither text nor a call
	OutcomeUnwantedCall   = "unwanted_call"   // a call where plain text was due
	OutcomeWrongAnswer    = "wrong_answer"    // text that lacks what the answer must say
	OutcomeNoStop         = "no_stop"         // the reply hit the token limit instead of ending
	OutcomeError          = "error"           // the endpoint answered with an error or no answer in time
)

// Tool is a function the Probe offers: Parameters is a JSON schema.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// ProbeCase is one scripted single-turn request. Want names the tool the reply must call; "" means the reply must be
// text, which must contain Says (any case) when that is set. Has lists substrings (any case) that string arguments
// of the call must contain, and Ints integer arguments that must equal.
type ProbeCase struct {
	Name     string
	Messages []map[string]any
	Want     string
	Has      map[string]string
	Ints     map[string]int
	Says     string
}

// ProbeResult is what one case came to.
type ProbeResult struct {
	Case    string `json:"case"`
	Outcome string `json:"outcome"`
	Detail  string `json:"detail,omitempty"`
	Millis  int64  `json:"ms"`
}

// ProbeReport is the Probe's result for one model. Total is the cases the script has and Ran those asked: a Probe whose
// floor is out of reach stops early and says so in Stopped.
type ProbeReport struct {
	Model    string        `json:"model"`
	At       time.Time     `json:"at"`
	Total    int           `json:"total"`
	Ran      int           `json:"ran"`
	Passed   int           `json:"passed"`
	Silent   int           `json:"silent_stops"`
	Accuracy float64       `json:"accuracy"`
	Pass     bool          `json:"pass"`
	Stopped  string        `json:"stopped,omitempty"`
	Results  []ProbeResult `json:"results"`
}

// Prober asks Model the cases through the chat endpoint at BaseURL (".../v1") with Key.
type Prober struct {
	BaseURL string
	Key     string
	Model   string
	HTTP    *http.Client  // nil means http.DefaultClient with no proxy
	Timeout time.Duration // per request; 0 means 2 minutes
	// Progress, when set, is told each result as it comes.
	Progress func(ProbeResult)
}

// refused are the statuses that say the model cannot be reached at all (a bad key, an unknown model, a card held, no
// room or a Plan out of quota), which is no verdict on the model: the Probe stops with an error and no report.
var refused = []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
	http.StatusTooManyRequests, http.StatusServiceUnavailable}

var noProxy = &http.Client{Transport: &http.Transport{Proxy: nil}}

// Run asks each case in order and returns the report. It stops asking once the floor cannot be reached: a silent stop
// beyond MaxSilent, or so many wrong turns that MinAccuracy is out of reach.
func (p Prober) Run(ctx context.Context, cases []ProbeCase) (ProbeReport, error) {
	rep := ProbeReport{Model: p.Model, At: time.Now().UTC(), Total: len(cases), Results: []ProbeResult{}}
	for _, c := range cases {
		res, err := p.ask(ctx, c)
		if err != nil {
			return rep, err
		}
		rep.Results = append(rep.Results, res)
		rep.Ran++
		switch res.Outcome {
		case OutcomePass:
			rep.Passed++
		case OutcomeSilent:
			rep.Silent++
		}
		if p.Progress != nil {
			p.Progress(res)
		}
		if why := unreachable(rep); why != "" {
			rep.Stopped = why
			break
		}
	}
	if rep.Ran > 0 {
		rep.Accuracy = float64(rep.Passed) / float64(rep.Ran)
	}
	rep.Pass = rep.Stopped == "" && rep.Ran == rep.Total && rep.Total > 0 &&
		rep.Accuracy >= MinAccuracy-1e-9 && rep.Silent <= MaxSilent
	return rep, nil
}

// unreachable is why the floor can no longer be met after rep's cases so far, or "".
func unreachable(rep ProbeReport) string {
	if rep.Silent > MaxSilent {
		return fmt.Sprintf("%d silent stops (at most %d allowed)", rep.Silent, MaxSilent)
	}
	failed := rep.Ran - rep.Passed
	if float64(rep.Total-failed)/float64(rep.Total) < MinAccuracy-1e-9 {
		return fmt.Sprintf("%d of %d turns wrong: %.0f %% accuracy is out of reach", failed, rep.Ran, MinAccuracy*100)
	}
	return ""
}

func (p Prober) ask(ctx context.Context, c ProbeCase) (ProbeResult, error) {
	tools := make([]any, len(ProbeTools))
	for i, t := range ProbeTools {
		tools[i] = map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.Parameters}}
	}
	body, err := json.Marshal(map[string]any{"model": p.Model, "messages": c.Messages, "tools": tools,
		"tool_choice": "auto", "temperature": 0, "max_tokens": 4096, "stream": false})
	if err != nil {
		return ProbeResult{}, err
	}
	timeout := p.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return ProbeResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.Key)
	client := p.HTTP
	if client == nil {
		client = noProxy
	}
	start := time.Now()
	res := ProbeResult{Case: c.Name}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if errors.Is(rctx.Err(), context.DeadlineExceeded) {
			res.Outcome, res.Detail, res.Millis = OutcomeError, "no answer in "+timeout.String(), time.Since(start).Milliseconds()
			return res, nil
		}
		return res, fmt.Errorf("endpoint %s: %w", p.BaseURL, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	res.Millis = time.Since(start).Milliseconds()
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		res.Outcome, res.Detail = OutcomeError, "reading the reply: "+err.Error()
		return res, nil
	}
	if resp.StatusCode != http.StatusOK {
		msg := errorMessage(raw)
		if slices.Contains(refused, resp.StatusCode) {
			return res, fmt.Errorf("endpoint answered %d: %s", resp.StatusCode, msg)
		}
		res.Outcome, res.Detail = OutcomeError, fmt.Sprintf("%d: %s", resp.StatusCode, msg)
		return res, nil
	}
	res.Outcome, res.Detail = grade(c, raw)
	return res, nil
}

// errorMessage is the message of an OpenAI-style error body, else the start of the body.
func errorMessage(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return clip(strings.TrimSpace(string(raw)), 200)
}

func clip(s string, n int) string {
	s, _, _ = strings.Cut(s, "\n")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// chatReply is the part of a chat completion the Probe reads. Arguments is raw so that an object where the API says a
// string shows up as a defect instead of failing the decode.
type chatReply struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content   any `json:"content"`
			ToolCalls []struct {
				Function struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
}

// grade judges the chat completion raw against c: its outcome and, unless it passed, why.
func grade(c ProbeCase, raw []byte) (outcome, detail string) {
	var r chatReply
	if err := json.Unmarshal(raw, &r); err != nil || len(r.Choices) == 0 {
		return OutcomeError, "the reply is not a chat completion: " + clip(string(raw), 120)
	}
	ch := r.Choices[0]
	if ch.FinishReason == "length" {
		return OutcomeNoStop, "the reply ran to the token limit"
	}
	text := ""
	switch v := ch.Message.Content.(type) {
	case string:
		text = strings.TrimSpace(v)
	case []any:
		for _, part := range v {
			if m, ok := part.(map[string]any); ok {
				if s, ok := m["text"].(string); ok {
					text += s
				}
			}
		}
		text = strings.TrimSpace(text)
	}
	calls := ch.Message.ToolCalls
	if len(calls) == 0 && text == "" {
		return OutcomeSilent, "the turn ended with no text and no call"
	}
	if c.Want == "" {
		switch {
		case len(calls) > 0:
			return OutcomeUnwantedCall, "called " + calls[0].Function.Name + " where text was due"
		case c.Says != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(c.Says)):
			return OutcomeWrongAnswer, fmt.Sprintf("the answer lacks %q: %s", c.Says, clip(text, 100))
		}
		return OutcomePass, ""
	}
	if len(calls) == 0 {
		if strings.Contains(text, "<tool_call") || strings.Contains(text, "\"arguments\"") {
			return OutcomeProse, "a call written as text: " + clip(text, 100)
		}
		return OutcomeProse, "text where a call to " + c.Want + " was due: " + clip(text, 100)
	}
	var first map[string]any
	for i, call := range calls {
		idx := slices.IndexFunc(ProbeTools, func(t Tool) bool { return t.Name == call.Function.Name })
		if idx < 0 {
			return OutcomeWrongTool, "no tool named " + call.Function.Name
		}
		if i == 0 && call.Function.Name != c.Want {
			return OutcomeWrongTool, fmt.Sprintf("called %s, wanted %s", call.Function.Name, c.Want)
		}
		args, err := decodeArguments(call.Function.Arguments)
		if err == nil {
			err = validate(ProbeTools[idx].Parameters, args, "arguments")
		}
		if err != nil {
			return OutcomeBadArguments, call.Function.Name + ": " + err.Error()
		}
		if i == 0 {
			first = args.(map[string]any)
		}
	}
	for _, k := range sortedKeys(c.Has) {
		if s, _ := first[k].(string); !strings.Contains(strings.ToLower(s), strings.ToLower(c.Has[k])) {
			return OutcomeWrongArguments, fmt.Sprintf("%s should contain %q, got %s", k, c.Has[k], clip(fmt.Sprint(first[k]), 80))
		}
	}
	for _, k := range sortedKeys(c.Ints) {
		if n, _ := first[k].(float64); n != float64(c.Ints[k]) {
			return OutcomeWrongArguments, fmt.Sprintf("%s should be %d, got %v", k, c.Ints[k], first[k])
		}
	}
	return OutcomePass, ""
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// decodeArguments reads a call's arguments, which the API defines as a string holding a JSON object. An object put in
// their place, or a string that is not JSON, is a defect of the model or its parser, not something to be repaired here.
func decodeArguments(raw json.RawMessage) (any, error) {
	var s string
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return nil, errors.New("arguments are not a JSON string")
	}
	var v any
	dec := json.NewDecoder(strings.NewReader(s))
	if err := dec.Decode(&v); err != nil || dec.More() {
		return nil, fmt.Errorf("arguments are not valid JSON: %s", clip(s, 80))
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, errors.New("arguments are not a JSON object")
	}
	return v, nil
}

// validate checks v against the schema subset the Probe's tools use: type object, string (with enum), integer,
// number, boolean and array (with items), required members and additionalProperties false.
func validate(schema map[string]any, v any, path string) error {
	typ, _ := schema["type"].(string)
	switch typ {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%s is not an object", path)
		}
		p, _ := schema["properties"].(map[string]any)
		req, _ := schema["required"].([]string)
		for _, k := range req {
			if _, ok := m[k]; !ok {
				return fmt.Errorf("%s.%s is missing", path, k)
			}
		}
		for _, k := range sortedKeys(m) {
			sub, ok := p[k].(map[string]any)
			if !ok {
				if schema["additionalProperties"] == false {
					return fmt.Errorf("%s.%s is not a parameter", path, k)
				}
				continue
			}
			if err := validate(sub, m[k], path+"."+k); err != nil {
				return err
			}
		}
	case "string":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("%s is not a string", path)
		}
		if values, ok := schema["enum"].([]string); ok && !slices.Contains(values, s) {
			return fmt.Errorf("%s is %q, not one of %s", path, s, strings.Join(values, ", "))
		}
	case "integer":
		n, ok := v.(float64)
		if !ok || n != math.Trunc(n) {
			return fmt.Errorf("%s is not an integer", path)
		}
	case "number":
		if _, ok := v.(float64); !ok {
			return fmt.Errorf("%s is not a number", path)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%s is not a boolean", path)
		}
	case "array":
		a, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%s is not an array", path)
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for i, e := range a {
				if err := validate(items, e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
