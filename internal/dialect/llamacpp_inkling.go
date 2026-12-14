package dialect

import "slices"

// kwargsTemplate is an engine whose chat template reads the level from chat_template_kwargs. The level goes into
// kwargs, and the top-level and Anthropic output_config copies are removed so the engine cannot merge them back over
// it. none also sets enable_thinking=false. thinking.type=disabled becomes none and budget_tokens is banded to a level
// as Basalt does; thinking itself is left untouched, so thinking_budget_tokens still caps the sampler.
type kwargsTemplate struct {
	name   string
	levels []string          // the levels the template honors, canonical order
	folds  map[string]string // a level the template itself reads as another one; applied before Nearest
	words  map[string]string // the template's own word for a level, when it is not the canonical name
}

// llamacppInkling is Inkling served by llama.cpp. llama.cpp applies top-level reasoning_effort after kwargs
// (tools/server/server-common.cpp:1642-1660), hence the removed copies. Top-level none also sets enable_thinking=false in
// llama.cpp (server-common.cpp:1646-1648); the kwargs path does not, so the dialect sets it explicitly (contract item
// 6). llama.cpp ignores thinking.type=disabled and does not map thinking budgets to an effort
// (server-chat.cpp:630-680).
var llamacppInkling = kwargsTemplate{name: "llamacpp-inkling", levels: Canonical}

func (k kwargsTemplate) Name() string { return k.name }

func (k kwargsTemplate) Levels() []string { return slices.Clone(k.levels) }

func (k kwargsTemplate) Chat(body map[string]any) (Edit, string, error) {
	level, ok, err := chatEffort(body, []string{"none"})
	if err != nil {
		return Edit{}, "", err
	}
	// llama.cpp b12651 ignores a request-level reasoning_budget; its level is already in kwargs.
	_, budget := body["reasoning_budget"]
	if !ok && !budget {
		return Edit{}, "", nil
	}
	d := newDraft(body)
	if ok {
		takeChatEffort(d)
	}
	d.remove("reasoning_budget")
	if !ok {
		return d.edit(), "", nil
	}
	applied := k.setLevel(d, level)
	return d.edit(), applied, nil
}

func (k kwargsTemplate) Messages(body map[string]any) (Edit, string, error) {
	level, ok, err := requestedLevel(body)
	if err != nil || !ok {
		return Edit{}, "", err
	}
	d := newDraft(body)
	d.removeIn("output_config", "effort")
	applied := k.setLevel(d, level)
	return d.edit(), applied, nil
}

// Responses moves the level from reasoning.effort into chat_template_kwargs, as Chat does with reasoning_effort, and
// deletes reasoning.effort so the engine cannot apply it over the kwargs. The rest of reasoning (summary, context)
// stays.
func (k kwargsTemplate) Responses(body map[string]any) (Edit, string, error) {
	_, level, ok, err := responsesEffort(body)
	if err != nil || !ok {
		return Edit{}, "", err
	}
	d := newDraft(body)
	d.removeIn("reasoning", "effort")
	applied := k.setLevel(d, level)
	return d.edit(), applied, nil
}

// setLevel writes the level the template will honor into chat_template_kwargs and turns thinking off for none.
func (k kwargsTemplate) setLevel(d *draft, level string) string {
	if f, ok := k.folds[level]; ok {
		level = f
	}
	applied := Nearest(k.levels, level)
	kw := d.object("chat_template_kwargs")
	kw["reasoning_effort"] = applied
	if w, ok := k.words[applied]; ok {
		kw["reasoning_effort"] = w
	}
	if applied == "none" {
		kw["enable_thinking"] = false
	} else if v, set := kw["enable_thinking"]; set && falsy(v) {
		// A client's enable_thinking=false would turn thinking off in the engine whatever the level says.
		delete(kw, "enable_thinking")
	}
	return applied
}
