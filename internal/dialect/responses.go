package dialect

// responsesEffort reads reasoning.effort, normalized like the other APIs' efforts. It returns the reasoning object so
// the caller can rewrite or remove the effort; ok is false when the body names no effort.
func responsesEffort(body map[string]any) (reasoning map[string]any, level string, ok bool, err error) {
	reasoning, _ = body["reasoning"].(map[string]any)
	if reasoning == nil {
		return nil, "", false, nil
	}
	level, ok, err = effortOf(reasoning["effort"])
	return reasoning, level, ok, err
}
