package dialect

import (
	"slices"
	"testing"
)

// Qwen4's template takes xhigh, high, low and off: the dialect folds minimal and medium onto those, reports the
// canonical level, and writes "off" for none, with thinking switched off.
func TestLlamacppQwen4SpeaksItsTemplatesWords(t *testing.T) {
	if got, want := llamacppQwen4.Levels(), []string{"none", "low", "high", "xhigh"}; !slices.Equal(got, want) {
		t.Fatalf("Levels = %v, want %v", got, want)
	}
	for asked, c := range map[string]struct{ applied, word string }{
		"none": {"none", "off"}, "minimal": {"low", "low"}, "low": {"low", "low"}, "medium": {"high", "high"},
		"high": {"high", "high"}, "xhigh": {"xhigh", "xhigh"},
	} {
		t.Run(asked, func(t *testing.T) {
			body := map[string]any{"reasoning_effort": asked}
			out, got, err := sentOf(body, llamacppQwen4.Chat)
			if err != nil || got != c.applied {
				t.Fatalf("Chat = %q, %v; want %s", got, err, c.applied)
			}
			kw := kwargs(out)
			if kw["reasoning_effort"] != c.word {
				t.Fatalf("kwargs reasoning_effort = %v, want %s", kw["reasoning_effort"], c.word)
			}
			if off := kw["enable_thinking"] == false; off != (c.applied == "none") {
				t.Fatalf("enable_thinking = %v for %s", kw["enable_thinking"], asked)
			}
		})
	}
}
