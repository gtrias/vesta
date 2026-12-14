package dialect

import (
	"slices"
	"testing"
)

// The Qwen template folds minimal into low and high into xhigh; the dialect sends and reports the folded level, and
// lists only the levels the template tells apart.
func TestVllmQwen3FoldsAsItsTemplate(t *testing.T) {
	if got, want := vllmQwen3.Levels(), []string{"none", "low", "medium", "xhigh"}; !slices.Equal(got, want) {
		t.Fatalf("Levels = %v, want %v", got, want)
	}
	for asked, want := range map[string]string{
		"none": "none", "minimal": "low", "low": "low", "medium": "medium", "high": "xhigh", "xhigh": "xhigh",
	} {
		t.Run(asked, func(t *testing.T) {
			body := map[string]any{"reasoning_effort": asked}
			out, got, err := sentOf(body, vllmQwen3.Chat)
			if err != nil || got != want {
				t.Fatalf("Chat = %q, %v; want %s", got, err, want)
			}
			if kw := kwargs(out); kw["reasoning_effort"] != want {
				t.Fatalf("kwargs reasoning_effort = %v, want %s", kw["reasoning_effort"], want)
			}
		})
	}
}

// A template with only an on/off switch offers none and xhigh: every level but none keeps thinking on.
func TestTabbyapiIsAnOnOffSwitch(t *testing.T) {
	if got, want := tabbyapi.Levels(), []string{"none", "xhigh"}; !slices.Equal(got, want) {
		t.Fatalf("Levels = %v, want %v", got, want)
	}
	for asked, want := range map[string]string{"none": "none", "low": "xhigh", "medium": "xhigh", "xhigh": "xhigh"} {
		t.Run(asked, func(t *testing.T) {
			body := map[string]any{"reasoning_effort": asked}
			out, got, err := sentOf(body, tabbyapi.Chat)
			if err != nil || got != want {
				t.Fatalf("Chat = %q, %v; want %s", got, err, want)
			}
			if off := kwargs(out)["enable_thinking"] == false; off != (want == "none") {
				t.Fatalf("enable_thinking off = %v for %s", off, asked)
			}
		})
	}
}
