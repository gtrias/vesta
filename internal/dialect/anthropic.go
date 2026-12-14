package dialect

import "encoding/json"

// requestedLevel reads the effort an Anthropic messages body asks for, in Basalt's precedence: thinking.type
// "disabled" is none; then a non-empty output_config.effort; then thinking.budget_tokens in bands.
func requestedLevel(body map[string]any) (string, bool, error) {
	th, _ := body["thinking"].(map[string]any)
	if th != nil && th["type"] == "disabled" {
		return "none", true, nil
	}
	if oc, _ := body["output_config"].(map[string]any); oc != nil {
		level, ok, err := requested(oc, "effort")
		if err != nil || ok {
			return level, ok, err
		}
	}
	if n, ok := asInt(th["budget_tokens"]); ok && n != 0 {
		return budgetLevel(n), true, nil
	}
	return "", false, nil
}

// budgetLevel maps a thinking budget in tokens to a level: up to 2048 low, up to 8192 medium, else high. Basalt's
// budget_effort (basalt/serve/frontend.py:107-115) uses the same bands.
func budgetLevel(n int) string {
	switch {
	case n <= 2048:
		return "low"
	case n <= 8192:
		return "medium"
	default:
		return "high"
	}
}

// asInt reads a JSON number that decoded as float64, int or json.Number.
func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}
