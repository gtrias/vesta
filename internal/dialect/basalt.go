package dialect

// basalt is the Basalt serve engine. It reads a top-level reasoning_effort and an Anthropic output_config.effort in
// the same words. Basalt treats "minimal" as off, so it has no minimal level: Nearest maps it to none.
// Source: basalt/serve/frontend.py:87-104 (EFFORT, effort_kwargs), :497-513 (chat precedence), :578-589 (Anthropic).
type basalt struct{}

func (basalt) Name() string { return "basalt" }

func (basalt) Levels() []string { return []string{"none", "low", "medium", "high", "xhigh"} }

func (b basalt) Chat(body map[string]any) (Edit, string, error) {
	level, ok, err := chatEffort(body, []string{"none", "minimal"})
	if err != nil || !ok {
		return Edit{}, "", err
	}
	d := newDraft(body)
	takeChatEffort(d)
	applied := Nearest(b.Levels(), level)
	d.set("reasoning_effort", applied)
	return d.edit(), applied, nil
}

// Messages writes the resolved level into output_config.effort and leaves thinking untouched, so Basalt's own
// precedence sees the same level the client asked for.
func (b basalt) Messages(body map[string]any) (Edit, string, error) {
	level, ok, err := requestedLevel(body)
	if err != nil || !ok {
		return Edit{}, "", err
	}
	d := newDraft(body)
	applied := Nearest(b.Levels(), level)
	d.object("output_config")["effort"] = applied
	return d.edit(), applied, nil
}

// Responses writes the nearest level Basalt honors back to reasoning.effort, which Basalt's Responses API reads
// (basalt/serve/api/responses.py:348).
func (b basalt) Responses(body map[string]any) (Edit, string, error) {
	_, level, ok, err := responsesEffort(body)
	if err != nil || !ok {
		return Edit{}, "", err
	}
	d := newDraft(body)
	applied := Nearest(b.Levels(), level)
	d.object("reasoning")["effort"] = applied
	return d.edit(), applied, nil
}
