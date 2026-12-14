package dialect

// llamacppQwen4 is Qwen4 served by llama.cpp (b12969 or later). Its chat template reads reasoning_effort from
// chat_template_kwargs with four values, "xhigh", "high" (the default), "low" and "off", and enable_thinking=false means
// off (Qwen/Qwen4-35B-A3B README, Thinking Control). The template has no minimal or medium: minimal folds to low and
// medium to high, the template's default. none goes in as "off", the template's word for it.
var llamacppQwen4 = kwargsTemplate{
	name:   "llamacpp-qwen4",
	levels: []string{"none", "low", "high", "xhigh"},
	folds:  map[string]string{"minimal": "low", "medium": "high"},
	words:  map[string]string{"none": "off"},
}
