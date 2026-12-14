package dialect

import (
	"bytes"
	"encoding/json"
)

// corpusCase is one request body a surface ("chat", "messages" or "responses") may carry. The bodies cover what each
// Dialect reads: every effort field, their precedence, off switches, budgets, bad values and the members it must
// leave alone.
type corpusCase struct {
	name, surface, body string
}

var corpus = []corpusCase{
	// chat
	{"chat plain", "chat", `{"model":"m","messages":[{"role":"user","content":"hi"}]}`},
	{"chat empty", "chat", `{}`},
	{"chat top-level effort", "chat", `{"model":"m","reasoning_effort":"high","messages":[]}`},
	{"chat minimal", "chat", `{"model":"m","reasoning_effort":"minimal"}`},
	{"chat medium", "chat", `{"reasoning_effort":"medium"}`},
	{"chat xhigh", "chat", `{"reasoning_effort":"xhigh"}`},
	{"chat low", "chat", `{"reasoning_effort":"low"}`},
	{"chat none", "chat", `{"reasoning_effort":"none"}`},
	{"chat max spelling", "chat", `{"reasoning_effort":"MAX"}`},
	{"chat bool false", "chat", `{"reasoning_effort":false}`},
	{"chat bool true", "chat", `{"reasoning_effort":true}`},
	{"chat null effort", "chat", `{"reasoning_effort":null,"messages":[]}`},
	{"chat empty effort", "chat", `{"reasoning_effort":""}`},
	{"chat number effort", "chat", `{"reasoning_effort":3}`},
	{"chat unknown effort", "chat", `{"reasoning_effort":"turbo"}`},
	{"chat reasoning.effort", "chat", `{"reasoning":{"effort":"low","summary":"auto"},"messages":[]}`},
	{"chat reasoning.effort only", "chat", `{"reasoning":{"effort":"high"}}`},
	{"chat reasoning.effort false", "chat", `{"reasoning":{"effort":false}}`},
	{"chat reasoning empty object", "chat", `{"reasoning":{}}`},
	{"chat reasoning not object", "chat", `{"reasoning":"high","reasoning_effort":"low"}`},
	{"chat top-level empty falls to reasoning.effort", "chat", `{"reasoning_effort":"","reasoning":{"effort":"medium"}}`},
	{"chat top-level wins over reasoning.effort", "chat", `{"reasoning_effort":"low","reasoning":{"effort":"high","summary":"x"}}`},
	{"chat reasoning.enabled false", "chat", `{"reasoning":{"enabled":false,"effort":"high"}}`},
	{"chat reasoning.enabled true", "chat", `{"reasoning":{"enabled":true}}`},
	{"chat kwargs effort", "chat", `{"chat_template_kwargs":{"reasoning_effort":"low","x":1},"reasoning_effort":"high"}`},
	{"chat kwargs only effort", "chat", `{"chat_template_kwargs":{"reasoning_effort":"medium"}}`},
	{"chat kwargs other keys", "chat", `{"chat_template_kwargs":{"preserve_thinking":true},"reasoning_effort":"low"}`},
	{"chat kwargs enable_thinking false", "chat", `{"chat_template_kwargs":{"enable_thinking":false,"k":"v"}}`},
	{"chat kwargs enable_thinking false and level", "chat", `{"chat_template_kwargs":{"enable_thinking":false},"reasoning_effort":"high"}`},
	{"chat kwargs enable_thinking true", "chat", `{"chat_template_kwargs":{"enable_thinking":true},"reasoning_effort":"high"}`},
	{"chat kwargs enable_thinking zero", "chat", `{"chat_template_kwargs":{"enable_thinking":0}}`},
	{"chat kwargs not object", "chat", `{"chat_template_kwargs":"x","reasoning_effort":"low"}`},
	{"chat kwargs empty", "chat", `{"chat_template_kwargs":{},"reasoning_effort":"low"}`},
	{"chat kwargs bad effort", "chat", `{"chat_template_kwargs":{"reasoning_effort":"turbo"}}`},
	{"chat kwargs minimal", "chat", `{"chat_template_kwargs":{"reasoning_effort":"minimal"}}`},
	{"chat budget zero", "chat", `{"reasoning_budget":0,"messages":[]}`},
	{"chat budget negative", "chat", `{"reasoning_budget":-1}`},
	{"chat budget small", "chat", `{"reasoning_budget":1000}`},
	{"chat budget medium", "chat", `{"reasoning_budget":4096}`},
	{"chat budget large", "chat", `{"reasoning_budget":20000}`},
	{"chat budget fraction", "chat", `{"reasoning_budget":1.5}`},
	{"chat budget string", "chat", `{"reasoning_budget":"x"}`},
	{"chat budget null", "chat", `{"reasoning_budget":null,"messages":[]}`},
	{"chat budget with effort", "chat", `{"reasoning_budget":100,"reasoning_effort":"high"}`},
	{"chat all fields", "chat", `{"model":"m","reasoning_effort":"low","reasoning":{"effort":"high","enabled":true,"summary":"s"},"chat_template_kwargs":{"reasoning_effort":"xhigh","enable_thinking":true,"z":[1,2]},"reasoning_budget":50,"tools":[{"type":"function"}]}`},
	{"chat stray members", "chat", `{"model":"m","stream":true,"temperature":0.2,"tools":[{"type":"function","function":{"name":"f","parameters":{"type":"object"}}}],"messages":[{"role":"user","content":"<a & b>"}],"reasoning_effort":"medium"}`},

	// messages
	{"messages plain", "messages", `{"model":"m","max_tokens":5,"messages":[{"role":"user","content":"hi"}]}`},
	{"messages empty", "messages", `{}`},
	{"messages output_config effort", "messages", `{"output_config":{"effort":"high"},"messages":[]}`},
	{"messages output_config minimal", "messages", `{"output_config":{"effort":"minimal"}}`},
	{"messages output_config max", "messages", `{"output_config":{"effort":"max","format":"json"}}`},
	{"messages output_config empty effort", "messages", `{"output_config":{"effort":""}}`},
	{"messages output_config null effort", "messages", `{"output_config":{"effort":null}}`},
	{"messages output_config no effort", "messages", `{"output_config":{"format":"json"}}`},
	{"messages output_config not object", "messages", `{"output_config":"x","thinking":{"budget_tokens":5000}}`},
	{"messages output_config bad effort", "messages", `{"output_config":{"effort":"turbo"}}`},
	{"messages thinking disabled", "messages", `{"thinking":{"type":"disabled"},"output_config":{"effort":"high"}}`},
	{"messages thinking disabled only", "messages", `{"thinking":{"type":"disabled"}}`},
	{"messages thinking enabled budget", "messages", `{"thinking":{"type":"enabled","budget_tokens":1024},"messages":[]}`},
	{"messages thinking budget medium", "messages", `{"thinking":{"type":"enabled","budget_tokens":5000}}`},
	{"messages thinking budget high", "messages", `{"thinking":{"type":"enabled","budget_tokens":32000}}`},
	{"messages thinking budget zero", "messages", `{"thinking":{"type":"enabled","budget_tokens":0}}`},
	{"messages thinking no budget", "messages", `{"thinking":{"type":"enabled"}}`},
	{"messages thinking not object", "messages", `{"thinking":true}`},
	{"messages effort over budget", "messages", `{"thinking":{"budget_tokens":100},"output_config":{"effort":"xhigh"}}`},
	{"messages stray members", "messages", `{"model":"m","system":[{"type":"text","text":"é"}],"tools":[{"name":"t","input_schema":{"type":"object","properties":{"b":{},"a":{}}}}],"messages":[{"role":"user","content":[{"type":"text","text":"<x>"}]}],"thinking":{"type":"enabled","budget_tokens":3000},"max_tokens":9}`},

	// responses
	{"responses plain", "responses", `{"model":"m","input":"hi"}`},
	{"responses empty", "responses", `{}`},
	{"responses effort", "responses", `{"reasoning":{"effort":"high"},"input":[]}`},
	{"responses effort minimal", "responses", `{"reasoning":{"effort":"minimal","summary":"auto"}}`},
	{"responses effort medium", "responses", `{"reasoning":{"effort":"medium","summary":"auto","context":"all_turns"}}`},
	{"responses effort none", "responses", `{"reasoning":{"effort":"none"}}`},
	{"responses effort false", "responses", `{"reasoning":{"effort":false}}`},
	{"responses effort empty", "responses", `{"reasoning":{"effort":""}}`},
	{"responses effort null", "responses", `{"reasoning":{"effort":null}}`},
	{"responses effort bad", "responses", `{"reasoning":{"effort":"turbo"}}`},
	{"responses no effort", "responses", `{"reasoning":{"summary":"auto"}}`},
	{"responses reasoning empty", "responses", `{"reasoning":{}}`},
	{"responses reasoning not object", "responses", `{"reasoning":"high"}`},
	{"responses with kwargs", "responses", `{"reasoning":{"effort":"low"},"chat_template_kwargs":{"enable_thinking":false,"q":1}}`},
	{"responses kwargs not object", "responses", `{"reasoning":{"effort":"low"},"chat_template_kwargs":5}`},
	{"responses stray members", "responses", `{"model":"m","instructions":"<i>","tools":[{"type":"function","name":"f","parameters":{"z":1,"a":2}}],"input":[{"role":"user","content":"hi"}],"reasoning":{"effort":"high"},"stream":false}`},
}

// corpusBody decodes a corpus body the way the endpoint does, numbers kept as json.Number.
func corpusBody(raw string) map[string]any {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		panic(err)
	}
	return m
}

// sentOf runs one surface of a Dialect and returns the body it would send: the body with the Edit applied, or nil when
// the Dialect changes nothing.
func sentOf(body map[string]any, f func(map[string]any) (Edit, string, error)) (map[string]any, string, error) {
	e, applied, err := f(body)
	if err != nil || e.IsZero() {
		return nil, applied, err
	}
	return e.Apply(body), applied, nil
}

// clone deep-copies a decoded body, to check that a Dialect leaves its input as it was.
func clone(body map[string]any) map[string]any {
	return cloneValue(body).(map[string]any)
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = cloneValue(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cloneValue(e)
		}
		return out
	}
	return v
}
