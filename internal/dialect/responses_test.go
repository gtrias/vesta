package dialect

import (
	"reflect"
	"testing"
)

func TestResponsesEffort(t *testing.T) {
	cases := []struct {
		name       string
		d          Dialect
		reasoning  map[string]any // the request's reasoning object; nil means absent
		want       string
		wantReason map[string]any // reasoning after the call
		wantKwargs map[string]any // chat_template_kwargs after the call; nil means absent
	}{
		{
			name:       "basalt writes the nearest level back",
			d:          basalt{},
			reasoning:  map[string]any{"effort": "minimal", "summary": "auto"},
			want:       "none",
			wantReason: map[string]any{"effort": "none", "summary": "auto"},
		},
		{
			name:       "basalt keeps a level it has",
			d:          basalt{},
			reasoning:  map[string]any{"effort": "high"},
			want:       "high",
			wantReason: map[string]any{"effort": "high"},
		},
		{
			name:       "vllm-qwen3 folds high and moves it to kwargs",
			d:          vllmQwen3,
			reasoning:  map[string]any{"effort": "high", "summary": "auto", "context": "all_turns"},
			want:       "xhigh",
			wantReason: map[string]any{"summary": "auto", "context": "all_turns"},
			wantKwargs: map[string]any{"reasoning_effort": "xhigh"},
		},
		{
			name:       "llamacpp-inkling none turns thinking off",
			d:          llamacppInkling,
			reasoning:  map[string]any{"effort": "none"},
			want:       "none",
			wantReason: map[string]any{},
			wantKwargs: map[string]any{"reasoning_effort": "none", "enable_thinking": false},
		},
		{
			name:       "no effort changes nothing",
			d:          vllmQwen3,
			reasoning:  map[string]any{"summary": "auto"},
			want:       "",
			wantReason: map[string]any{"summary": "auto"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := map[string]any{"model": "x", "reasoning": c.reasoning}
			before := clone(body)
			out, got, err := sentOf(body, c.d.Responses)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("applied = %q, want %q", got, c.want)
			}
			sent := out
			if sent == nil {
				sent = body
			}
			if !reflect.DeepEqual(sent["reasoning"], c.wantReason) {
				t.Fatalf("reasoning = %v, want %v", sent["reasoning"], c.wantReason)
			}
			kw, _ := sent["chat_template_kwargs"].(map[string]any)
			if c.wantKwargs == nil && kw != nil || c.wantKwargs != nil && !reflect.DeepEqual(kw, c.wantKwargs) {
				t.Fatalf("chat_template_kwargs = %v, want %v", kw, c.wantKwargs)
			}
			if !reflect.DeepEqual(body, before) {
				t.Fatalf("Responses mutated the body: %v", body)
			}
		})
	}
}

func TestResponsesWithoutReasoningOrWithBadEffort(t *testing.T) {
	for _, d := range []Dialect{basalt{}, vllmQwen3, llamacppInkling} {
		body := map[string]any{"model": "x"}
		if out, got, err := sentOf(body, d.Responses); err != nil || got != "" || out != nil || len(body) != 1 {
			t.Fatalf("%s without reasoning: %q, %v, body %v", d.Name(), got, err, body)
		}
		bad := map[string]any{"reasoning": map[string]any{"effort": "turbo"}}
		if _, _, err := sentOf(bad, d.Responses); err == nil {
			t.Fatalf("%s accepted effort turbo", d.Name())
		}
	}
}
