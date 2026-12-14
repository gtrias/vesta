package dialect

// vllmQwen3 is Qwen3.8 served by vLLM (HyperQwen). Its chat template reads reasoning_effort and enable_thinking from
// chat_template_kwargs, as Inkling's does under llama.cpp, so the same translation applies. The template honors four
// levels and folds the other two itself: minimal becomes low, high becomes xhigh, medium gets no instruction, and a
// request with no level gets xhigh. The dialect applies the same folds, so the level it reports and the levels a
// Harness is offered are the ones the template really uses.
var vllmQwen3 = kwargsTemplate{
	name:   "vllm-qwen3",
	levels: []string{"none", "low", "medium", "xhigh"},
	folds:  map[string]string{"minimal": "low", "high": "xhigh"},
}

// tabbyapi is a model served by TabbyAPI (ExLlamaV3) whose chat template has only an on/off switch, enable_thinking
// (Qwen3.5, Gemma 4): none turns thinking off, any other level leaves it on. The level still goes into kwargs, where
// the template ignores it.
var tabbyapi = kwargsTemplate{
	name:   "tabbyapi",
	levels: []string{"none", "xhigh"},
	folds:  map[string]string{"minimal": "xhigh", "low": "xhigh", "medium": "xhigh", "high": "xhigh"},
}
