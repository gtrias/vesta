package cookbook

import "testing"

func TestImageRef(t *testing.T) {
	cases := map[string]string{
		"llama-server:latest@sha256:ab": "llama-server@sha256:ab",
		"ghcr.io/x/llama:v1@sha256:ab":  "ghcr.io/x/llama@sha256:ab",
		"registry:5000/img@sha256:ab":   "registry:5000/img@sha256:ab",
		"img":                           "img",
	}
	for in, want := range cases {
		if got := (Launch{Image: in}).ImageRef(); got != want {
			t.Fatalf("ImageRef(%q) = %q, want %q", in, got, want)
		}
	}
}
