package exam

import (
	"slices"
	"strings"
)

// families are the model families Families knows by a word of the model's name, most specific first.
var families = []struct{ word, family string }{
	{"claude", "anthropic"}, {"anthropic", "anthropic"},
	{"gpt", "openai"}, {"codex", "openai"}, {"openai", "openai"}, {"chatgpt", "openai"},
	{"gemini", "google"}, {"gemma", "google"}, {"google", "google"},
	{"deepseek", "deepseek"},
	{"qwen", "qwen"}, {"qwq", "qwen"},
	{"llama", "meta"},
	{"mistral", "mistral"}, {"mixtral", "mistral"}, {"devstral", "mistral"}, {"codestral", "mistral"}, {"magistral", "mistral"},
	{"glm", "zhipu"}, {"zai", "zhipu"},
	{"kimi", "moonshot"}, {"moonshot", "moonshot"},
	{"minimax", "minimax"},
	{"grok", "xai"},
	{"phi-", "microsoft"}, {"phi3", "microsoft"}, {"phi4", "microsoft"},
	{"command-r", "cohere"}, {"cohere", "cohere"},
	{"granite", "ibm"},
	{"nemotron", "nvidia"},
	{"seed-oss", "bytedance"},
	{"olmo", "ai2"},
}

// Families are the families of model, as omp names it (provider/model, or vesta/ALIAS for a local one). It is a set
// because a name can carry two (deepseek-r1-distill-qwen-32b is a DeepSeek and a Qwen), and a judge must share none with
// the candidate. A name no word of the table is in is its Provider's, or when it has none (a local Alias, which omp
// calls vesta/...) its leading letters.
func Families(model string) []string {
	provider, name, ok := strings.Cut(strings.ToLower(model), "/")
	if !ok {
		name, provider = provider, ""
	}
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	var out []string
	for _, f := range families {
		if strings.Contains(name, f.word) && !slices.Contains(out, f.family) {
			out = append(out, f.family)
		}
	}
	if len(out) > 0 {
		return out
	}
	if provider != "" && provider != "vesta" {
		return []string{provider}
	}
	if i := strings.IndexFunc(name, func(r rune) bool { return r < 'a' || r > 'z' }); i > 0 {
		name = name[:i]
	}
	return []string{name}
}

// provider is the part of model before its slash, "" when none or when it is only Vesta (a local Alias).
func provider(model string) string {
	p, _, ok := strings.Cut(strings.ToLower(model), "/")
	if !ok || p == "vesta" {
		return ""
	}
	return p
}

// SameFamily reports whether a and b are models of one family or of one Provider, which a judge and its candidate must
// not be.
func SameFamily(a, b string) bool {
	if pa := provider(a); pa != "" && pa == provider(b) {
		return true
	}
	fb := Families(b)
	return slices.ContainsFunc(Families(a), func(f string) bool { return slices.Contains(fb, f) })
}
