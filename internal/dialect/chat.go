package dialect

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
)

// chatEffort reads a chat body's requested effort the way Basalt does (basalt/serve/frontend.py:497-513). ok is
// false when the body names no effort, and the body is then left alone. It changes nothing: the caller hands a draft
// to takeChatEffort, which removes the fields the level consumed.
//
// Off wins over any level: reasoning.enabled false, chat_template_kwargs.enable_thinking falsy, reasoning_budget 0, or
// a level listed in offLevels in either effort field. The caller picks those levels: Basalt also turns minimal off.
// Otherwise chat_template_kwargs.reasoning_effort wins; then the top-level reasoning_effort, or reasoning.effort when
// the top-level value is falsy (Python's `or`) but not JSON false, which means none; last the level that a
// reasoning_budget implies (negative: xhigh; positive: a token budget banded as Anthropic's budget_tokens).
//
// Levels are named only. Vesta does not take Basalt's numeric 1-100 efforts, so normalize refuses them with an error.
func chatEffort(body map[string]any, offLevels []string) (level string, ok bool, err error) {
	tk, _ := body["chat_template_kwargs"].(map[string]any)
	rs, _ := body["reasoning"].(map[string]any)

	picked := body["reasoning_effort"]
	if _, isBool := picked.(bool); !isBool && falsy(picked) {
		picked = rs["effort"]
	}
	pickedLevel, pickedOK, err := effortOf(picked)
	if err != nil {
		return "", false, err
	}
	tkLevel, tkOK, err := effortOf(tk["reasoning_effort"])
	if err != nil {
		return "", false, err
	}
	budLevel, budOff, budOK, err := budgetOf(body["reasoning_budget"])
	if err != nil {
		return "", false, err
	}
	_, thinkingSet := tk["enable_thinking"]
	off := budOff || rs["enabled"] == false || (thinkingSet && falsy(tk["enable_thinking"])) ||
		slices.Contains(offLevels, pickedLevel) || slices.Contains(offLevels, tkLevel)

	switch {
	case off:
		return "none", true, nil
	case tkOK:
		return tkLevel, true, nil
	case pickedOK:
		return pickedLevel, true, nil
	case budOK:
		return budLevel, true, nil
	default:
		return "", false, nil
	}
}

// takeChatEffort removes from d the effort fields chatEffort read, so the caller writes only its own effort field.
// reasoning_budget is read for the level but left in the body: Basalt also reads it as a token cap. Call it only when
// chatEffort returned ok.
func takeChatEffort(d *draft) {
	d.remove("reasoning_effort")
	d.removeIn("reasoning", "effort", "enabled")
	d.removeIn("chat_template_kwargs", "reasoning_effort", "enable_thinking")
	d.dropEmpty("reasoning")
	d.dropEmpty("chat_template_kwargs")
}

// budgetOf reads llama.cpp's reasoning_budget as Basalt's llama_budget does (basalt/serve/frontend.py:116-130): 0 is
// off, a negative value asks for xhigh, and a positive value is a token budget banded as budgetLevel. ok is false when
// the field is absent or null.
func budgetOf(v any) (level string, off, ok bool, err error) {
	var n int
	switch x := v.(type) {
	case nil:
		return "", false, false, nil
	case int:
		n = x
	case float64:
		if x != math.Trunc(x) {
			return "", false, false, fmt.Errorf("reasoning_budget must be a whole number, got %v", x)
		}
		n = int(x)
	case json.Number:
		i, convErr := x.Int64()
		if convErr != nil {
			return "", false, false, fmt.Errorf("reasoning_budget must be a whole number, got %v", x)
		}
		n = int(i)
	default:
		return "", false, false, fmt.Errorf("reasoning_budget must be a whole number, got %T", v)
	}
	switch {
	case n == 0:
		return "", true, true, nil
	case n < 0:
		return "xhigh", false, true, nil
	default:
		return budgetLevel(n), false, true, nil
	}
}

// falsy follows Python's truthiness for the values a decoded JSON body can hold.
func falsy(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case float64:
		return x == 0
	case int:
		return x == 0
	case json.Number:
		f, err := x.Float64()
		return err == nil && f == 0
	case map[string]any:
		return len(x) == 0
	case []any:
		return len(x) == 0
	}
	return false
}
