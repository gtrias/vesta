package dialect

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestBasaltChat(t *testing.T) {
	cases := []struct {
		name    string
		in      any // nil means the key is absent
		want    string
		wantErr bool
	}{
		{name: "absent", in: nil, want: ""},
		{name: "low", in: "low", want: "low"},
		{name: "minimal becomes none", in: "minimal", want: "none"},
		{name: "off becomes none", in: "off", want: "none"},
		{name: "max becomes xhigh", in: "max", want: "xhigh"},
		{name: "bogus is an error", in: "turbo", wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := map[string]any{"model": "x"}
			if c.in != nil {
				body["reasoning_effort"] = c.in
			}
			before := clone(body)
			out, got, err := sentOf(body, basalt{}.Chat)
			if (err != nil) != c.wantErr {
				t.Fatalf("Chat err = %v, wantErr %v", err, c.wantErr)
			}
			if got != c.want {
				t.Fatalf("applied = %q, want %q", got, c.want)
			}
			if c.in != nil && !c.wantErr && out["reasoning_effort"] != c.want {
				t.Fatalf("sent reasoning_effort = %v, want %q", out["reasoning_effort"], c.want)
			}
			if !reflect.DeepEqual(body, before) {
				t.Fatalf("Chat mutated the body: %v", body)
			}
		})
	}
}

func TestBasaltMessages(t *testing.T) {
	cases := []struct {
		name       string
		body       map[string]any
		want       string
		wantEffort any // output_config.effort after the call; nil means no output_config
	}{
		{
			name:       "no effort no change",
			body:       map[string]any{"model": "x"},
			want:       "",
			wantEffort: nil,
		},
		{
			name:       "thinking disabled is none",
			body:       map[string]any{"thinking": map[string]any{"type": "disabled", "budget_tokens": 9000}},
			want:       "none",
			wantEffort: "none",
		},
		{
			name:       "output_config effort wins over budget",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 9000}, "output_config": map[string]any{"effort": "high"}},
			want:       "high",
			wantEffort: "high",
		},
		{
			name:       "budget 1000 is low",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 1000}},
			want:       "low",
			wantEffort: "low",
		},
		{
			name:       "budget 5000 is medium",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 5000}},
			want:       "medium",
			wantEffort: "medium",
		},
		{
			name:       "budget 9000 is high",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 9000}},
			want:       "high",
			wantEffort: "high",
		},
		{
			name:       "budget 2048 is still low",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(2048)}},
			want:       "low",
			wantEffort: "low",
		},
		{
			name:       "budget 2049 is medium",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(2049)}},
			want:       "medium",
			wantEffort: "medium",
		},
		{
			name:       "budget 8192 is still medium",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(8192)}},
			want:       "medium",
			wantEffort: "medium",
		},
		{
			name:       "budget 8193 is high",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(8193)}},
			want:       "high",
			wantEffort: "high",
		},
		{
			name:       "budget zero is no request",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": float64(0)}},
			want:       "",
			wantEffort: nil,
		},
		{
			name:       "integer budget is read",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 1000}},
			want:       "low",
			wantEffort: "low",
		},
		{
			name:       "json.Number budget is read",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": json.Number("5000")}},
			want:       "medium",
			wantEffort: "medium",
		},
		{
			name:       "non-numeric budget is no request",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": "5000"}},
			want:       "",
			wantEffort: nil,
		},
		{
			name:       "enabled without budget or effort is no request",
			body:       map[string]any{"thinking": map[string]any{"type": "enabled"}},
			want:       "",
			wantEffort: nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, got, err := sentOf(c.body, basalt{}.Messages)
			if err != nil {
				t.Fatalf("Messages: %v", err)
			}
			if got != c.want {
				t.Fatalf("applied = %q, want %q", got, c.want)
			}
			oc, _ := out["output_config"].(map[string]any)
			var eff any
			if oc != nil {
				eff = oc["effort"]
			}
			if !reflect.DeepEqual(eff, c.wantEffort) {
				t.Fatalf("output_config.effort = %v, want %v", eff, c.wantEffort)
			}
		})
	}
}

func TestBasaltChatFields(t *testing.T) {
	cases := []struct {
		name     string
		body     map[string]any
		want     string
		wantBody map[string]any
		wantErr  bool
	}{
		{
			name:     "chat_template_kwargs wins over top level",
			body:     map[string]any{"model": "x", "reasoning_effort": "low", "chat_template_kwargs": map[string]any{"reasoning_effort": "high"}},
			want:     "high",
			wantBody: map[string]any{"model": "x", "reasoning_effort": "high"},
		},
		{
			name:     "top level wins over reasoning.effort, which is removed",
			body:     map[string]any{"model": "x", "reasoning_effort": "low", "reasoning": map[string]any{"effort": "high"}},
			want:     "low",
			wantBody: map[string]any{"model": "x", "reasoning_effort": "low"},
		},
		{
			name:     "reasoning.effort is read when the top level is empty",
			body:     map[string]any{"model": "x", "reasoning_effort": "", "reasoning": map[string]any{"effort": "medium"}},
			want:     "medium",
			wantBody: map[string]any{"model": "x", "reasoning_effort": "medium"},
		},
		{
			name:     "enable_thinking false is none",
			body:     map[string]any{"model": "x", "chat_template_kwargs": map[string]any{"enable_thinking": false}},
			want:     "none",
			wantBody: map[string]any{"model": "x", "reasoning_effort": "none"},
		},
		{
			name:     "reasoning.enabled false is none and keeps other reasoning fields",
			body:     map[string]any{"model": "x", "reasoning": map[string]any{"enabled": false, "foo": 1}},
			want:     "none",
			wantBody: map[string]any{"model": "x", "reasoning": map[string]any{"foo": 1}, "reasoning_effort": "none"},
		},
		{
			name:     "none in any effort field is off whatever else is set",
			body:     map[string]any{"reasoning_effort": "none", "chat_template_kwargs": map[string]any{"reasoning_effort": "high"}},
			want:     "none",
			wantBody: map[string]any{"reasoning_effort": "none"},
		},
		{
			name:     "other template kwargs survive",
			body:     map[string]any{"chat_template_kwargs": map[string]any{"reasoning_effort": "high", "preserve_reasoning": true}},
			want:     "high",
			wantBody: map[string]any{"chat_template_kwargs": map[string]any{"preserve_reasoning": true}, "reasoning_effort": "high"},
		},
		{
			name:     "no effort leaves the body alone",
			body:     map[string]any{"model": "x", "reasoning": map[string]any{"enabled": true}},
			want:     "",
			wantBody: map[string]any{"model": "x", "reasoning": map[string]any{"enabled": true}},
		},
		{
			name:     "reasoning_budget 0 is off, even over an effort, and the budget stays",
			body:     map[string]any{"model": "x", "reasoning_budget": 0, "reasoning_effort": "high"},
			want:     "none",
			wantBody: map[string]any{"model": "x", "reasoning_budget": 0, "reasoning_effort": "none"},
		},
		{
			name:     "reasoning_budget -1 is xhigh",
			body:     map[string]any{"model": "x", "reasoning_budget": -1},
			want:     "xhigh",
			wantBody: map[string]any{"model": "x", "reasoning_budget": -1, "reasoning_effort": "xhigh"},
		},
		{
			name:     "reasoning_budget 5000 is medium",
			body:     map[string]any{"reasoning_budget": 5000.0},
			want:     "medium",
			wantBody: map[string]any{"reasoning_budget": 5000.0, "reasoning_effort": "medium"},
		},
		{
			name:     "an effort beats reasoning_budget, and the budget stays",
			body:     map[string]any{"reasoning_budget": 9000, "reasoning_effort": "low"},
			want:     "low",
			wantBody: map[string]any{"reasoning_budget": 9000, "reasoning_effort": "low"},
		},
		{
			name:    "fractional reasoning_budget is an error",
			body:    map[string]any{"reasoning_budget": 2.5},
			wantErr: true,
		},
		{
			name:     "minimal is off for basalt, even over kwargs high",
			body:     map[string]any{"reasoning_effort": "minimal", "chat_template_kwargs": map[string]any{"reasoning_effort": "high"}},
			want:     "none",
			wantBody: map[string]any{"reasoning_effort": "none"},
		},
		{
			name:     "minimal in kwargs is off for basalt",
			body:     map[string]any{"reasoning_effort": "high", "chat_template_kwargs": map[string]any{"reasoning_effort": "minimal"}},
			want:     "none",
			wantBody: map[string]any{"reasoning_effort": "none"},
		},
		{
			name:    "bogus in chat_template_kwargs is an error",
			body:    map[string]any{"chat_template_kwargs": map[string]any{"reasoning_effort": "turbo"}},
			wantErr: true,
		},
		{
			name:    "numeric effort is refused",
			body:    map[string]any{"reasoning_effort": 40},
			wantErr: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := clone(c.body)
			out, got, err := sentOf(c.body, basalt{}.Chat)
			if (err != nil) != c.wantErr {
				t.Fatalf("Chat err = %v, wantErr %v", err, c.wantErr)
			}
			if c.wantErr {
				return
			}
			if got != c.want {
				t.Fatalf("applied = %q, want %q", got, c.want)
			}
			sent := out
			if sent == nil {
				sent = c.body // no effort: the body goes as it is
			}
			if !reflect.DeepEqual(sent, c.wantBody) {
				t.Fatalf("sent body = %v, want %v", sent, c.wantBody)
			}
			if !reflect.DeepEqual(c.body, before) {
				t.Fatalf("Chat mutated the body: %v", c.body)
			}
		})
	}
}
