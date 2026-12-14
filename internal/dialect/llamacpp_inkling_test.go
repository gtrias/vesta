package dialect

import "testing"

func kwargs(body map[string]any) map[string]any {
	kw, _ := body["chat_template_kwargs"].(map[string]any)
	return kw
}

func TestLlamacppInklingChat(t *testing.T) {
	t.Run("low goes to kwargs and top level is removed", func(t *testing.T) {
		body := map[string]any{"reasoning_effort": "low"}
		out, got, err := sentOf(body, llamacppInkling.Chat)
		if err != nil || got != "low" {
			t.Fatalf("Chat = %q, %v; want low, nil", got, err)
		}
		if _, ok := out["reasoning_effort"]; ok {
			t.Fatalf("top-level reasoning_effort still set: %v", out["reasoning_effort"])
		}
		if kw := kwargs(out); kw["reasoning_effort"] != "low" {
			t.Fatalf("kwargs reasoning_effort = %v, want low", kw["reasoning_effort"])
		}
		if body["reasoning_effort"] != "low" {
			t.Fatal("Chat mutated the body")
		}
	})

	t.Run("none sets enable_thinking false", func(t *testing.T) {
		body := map[string]any{"reasoning_effort": "off"}
		out, got, err := sentOf(body, llamacppInkling.Chat)
		if err != nil || got != "none" {
			t.Fatalf("Chat = %q, %v; want none, nil", got, err)
		}
		kw := kwargs(out)
		if kw["reasoning_effort"] != "none" || kw["enable_thinking"] != false {
			t.Fatalf("kwargs = %v; want reasoning_effort none and enable_thinking false", kw)
		}
		if body["reasoning_effort"] != "off" {
			t.Fatal("Chat mutated the body")
		}
	})

	t.Run("minimal is kept, it is a level here", func(t *testing.T) {
		body := map[string]any{"reasoning_effort": "minimal"}
		_, got, _ := sentOf(body, llamacppInkling.Chat)
		if got != "minimal" {
			t.Fatalf("Chat = %q, want minimal", got)
		}
	})

	t.Run("absent is no request", func(t *testing.T) {
		body := map[string]any{"model": "x"}
		out, got, err := sentOf(body, llamacppInkling.Chat)
		if err != nil || got != "" || out != nil {
			t.Fatalf("Chat = %q, %v, out = %v; want empty, nil, nil", got, err, out)
		}
	})

	t.Run("bogus is an error", func(t *testing.T) {
		body := map[string]any{"reasoning_effort": "turbo"}
		if _, _, err := sentOf(body, llamacppInkling.Chat); err == nil {
			t.Fatal("Chat(turbo) returned no error")
		}
	})

	t.Run("reasoning_budget 0 is none even over an effort", func(t *testing.T) {
		body := map[string]any{"reasoning_budget": 0, "reasoning_effort": "high"}
		out, got, err := sentOf(body, llamacppInkling.Chat)
		kw := kwargs(out)
		if err != nil || got != "none" || kw["reasoning_effort"] != "none" || kw["enable_thinking"] != false {
			t.Fatalf("Chat = %q, %v, kwargs = %v; want none with enable_thinking false", got, err, kw)
		}
		if _, ok := out["reasoning_budget"]; ok {
			t.Fatal("reasoning_budget still set")
		}
		if _, ok := out["reasoning_effort"]; ok {
			t.Fatal("top-level reasoning_effort still set")
		}
		if _, ok := body["reasoning_budget"]; !ok {
			t.Fatal("Chat dropped the body's reasoning_budget")
		}
	})

	t.Run("reasoning_budget -1 is xhigh", func(t *testing.T) {
		body := map[string]any{"reasoning_budget": -1}
		out, got, _ := sentOf(body, llamacppInkling.Chat)
		if got != "xhigh" || kwargs(out)["reasoning_effort"] != "xhigh" {
			t.Fatalf("Chat = %q, kwargs = %v; want xhigh", got, kwargs(out))
		}
	})

	t.Run("an effort beats reasoning_budget, and the budget is removed", func(t *testing.T) {
		body := map[string]any{"reasoning_budget": 9000, "reasoning_effort": "low"}
		out, got, _ := sentOf(body, llamacppInkling.Chat)
		if got != "low" || kwargs(out)["reasoning_effort"] != "low" {
			t.Fatalf("Chat = %q, kwargs = %v; want low", got, kwargs(out))
		}
		if _, ok := out["reasoning_budget"]; ok {
			t.Fatal("reasoning_budget still set; llama.cpp b12651 ignores it, so Chat must drop it")
		}
	})

	t.Run("minimal is a level for llamacpp, so kwargs high wins", func(t *testing.T) {
		body := map[string]any{"reasoning_effort": "minimal", "chat_template_kwargs": map[string]any{"reasoning_effort": "high"}}
		out, got, _ := sentOf(body, llamacppInkling.Chat)
		if got != "high" || kwargs(out)["reasoning_effort"] != "high" {
			t.Fatalf("Chat = %q, kwargs = %v; want high", got, kwargs(out))
		}
	})
}

func TestLlamacppInklingMessages(t *testing.T) {
	t.Run("output_config effort moves to kwargs", func(t *testing.T) {
		body := map[string]any{"output_config": map[string]any{"effort": "high"}}
		out, got, err := sentOf(body, llamacppInkling.Messages)
		if err != nil || got != "high" {
			t.Fatalf("Messages = %q, %v; want high, nil", got, err)
		}
		if kw := kwargs(out); kw["reasoning_effort"] != "high" {
			t.Fatalf("kwargs reasoning_effort = %v, want high", kw["reasoning_effort"])
		}
		oc, _ := out["output_config"].(map[string]any)
		if _, ok := oc["effort"]; ok {
			t.Fatalf("output_config.effort still set; it would override kwargs in llama.cpp")
		}
		if _, ok := body["output_config"].(map[string]any)["effort"]; !ok {
			t.Fatal("Messages mutated the body")
		}
	})

	t.Run("thinking disabled is none with enable_thinking false", func(t *testing.T) {
		body := map[string]any{"thinking": map[string]any{"type": "disabled"}}
		out, got, _ := sentOf(body, llamacppInkling.Messages)
		kw := kwargs(out)
		if got != "none" || kw["enable_thinking"] != false {
			t.Fatalf("Messages = %q, kwargs = %v; want none and enable_thinking false", got, kw)
		}
		if _, ok := out["thinking"]; !ok {
			t.Fatal("thinking was removed; it must stay untouched")
		}
	})

	t.Run("budget 5000 is medium", func(t *testing.T) {
		body := map[string]any{"thinking": map[string]any{"type": "enabled", "budget_tokens": 5000}}
		out, got, _ := sentOf(body, llamacppInkling.Messages)
		if got != "medium" || kwargs(out)["reasoning_effort"] != "medium" {
			t.Fatalf("Messages = %q, kwargs = %v; want medium", got, kwargs(out))
		}
	})

	t.Run("no effort no change", func(t *testing.T) {
		body := map[string]any{"model": "x"}
		out, got, err := sentOf(body, llamacppInkling.Messages)
		if err != nil || got != "" || out != nil {
			t.Fatalf("Messages = %q, %v, out = %v; want empty, nil, nil", got, err, out)
		}
	})

	t.Run("client enable_thinking false is dropped when the level is not none", func(t *testing.T) {
		body := map[string]any{
			"output_config":        map[string]any{"effort": "high"},
			"chat_template_kwargs": map[string]any{"enable_thinking": false, "preserve_reasoning": true},
		}
		out, got, _ := sentOf(body, llamacppInkling.Messages)
		kw := kwargs(out)
		if got != "high" || kw["reasoning_effort"] != "high" {
			t.Fatalf("Messages = %q, kwargs = %v; want high", got, kw)
		}
		if _, ok := kw["enable_thinking"]; ok {
			t.Fatalf("enable_thinking=false survived; llama.cpp would turn thinking off")
		}
		if kw["preserve_reasoning"] != true {
			t.Fatalf("preserve_reasoning lost: %v", kw)
		}
	})
}
