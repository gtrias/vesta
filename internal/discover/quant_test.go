package discover

import (
	"testing"

	"github.com/vestahq/vesta/internal/cookbook"
)

// The quantization comes from the main weights' files, path or repo, as the Registry names them today.
func TestQuantOf(t *testing.T) {
	cases := []struct {
		repo, at string
		files    []string
		label    string // "" means unknown
		bits     float64
	}{
		{"turboderp/Qwen3.8-Flash-Next-exl3", "/models/turboderp-Qwen3.8-Flash-Next-exl3-3.05bpw_h5_ng5", nil, "3.05 bpw", 3.05},
		{"turboderp/Qwen3.8-27B-exl3", "/models/Qwen3.8-27B-EXL3-SC3.0bpw-H4", nil, "3.0 bpw", 3},
		{"ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF", "../Strata-data/models/Q2_0",
			[]string{"Q2_0/Qwen3.8-Flash-Next-GSQ-RCO-Q2_0-00001-of-00002.gguf"}, "Q2_0", 2},
		{"ISTA-DASLab/Qwen3.8-Flash-Next-GSQ-RCO-GGUF", "../models",
			[]string{"mmproj-Qwen3.8-Flash-Next-BF16.gguf", "IQ3_S/Qwen3.8-Flash-Next-GSQ-RCO-IQ3_S-00001-of-00002.gguf"}, "IQ3_S", 3},
		{"unsloth/Qwen3.8-27B-GGUF", "/models", []string{"Qwen3.8-27B-UD-Q4_K_XL.gguf", "mmproj-F16.gguf"}, "Q4_K_XL", 4},
		{"google/gemma-4-12B-it-qat-q4_0-gguf", "/models", []string{"gemma-4-12b-it-qat-q4_0.gguf"}, "Q4_0", 4},
		{"unsloth/Inkling-2-Mini-GGUF", "models/x", []string{"Inkling-2-Mini-UD-IQ4_XS.gguf", "dspark-Inkling-2-Mini-Q8_0.gguf"}, "IQ4_XS", 4},
		{"thinkingmachines/Inkling-2-Mini", "models", []string{"Inkling-2-Mini-NVFP4-q8.basalt"}, "NVFP4", 4},
		{"Qwen/Qwen3.8-27B-FP8", "/root/.cache/huggingface", nil, "FP8", 8},
		{"dbirks/Qwen3.8-27B-W4A16-AutoRound", "/models/qwen3.8-27b-fast", nil, "W4A16", 4},
		{"cyankiwi/diffusiongemma-26B-A4B-it-AWQ-INT4", "/models/x", nil, "AWQ", 4},
		{"mlx-community/Inkling-2-Mini-4bit", "models/Inkling-2-Mini-4bit-9c0e2960", nil, "4-bit", 4},
		{"LiquidAI/LFM2.5-24B-A2B-MLX-6bit", "models/x", nil, "6-bit", 6},
		{"mlx-community/Inkling-2-Mini-oQ4e-mtp", "models/inkling", nil, "oQ4e", 4},
		{"mlx-community/Qwen3.8-27B-MTP-bf16", "models/x", nil, "BF16", 16},
		{"turboderp/Qwen3.8-Flash-Next-exl3", "/models/Qwen3.8-Flash-Next-exl3-69e33439", nil, "EXL3", 0}, // quantized, bits not named
		{"thinkingmachines/Inkling-2-Mini", "/models", nil, "", 0},
		{"ornith-ai/Ornith-1.5-35B-A3B", "/root/.cache/huggingface", nil, "", 0},
	}
	for _, c := range cases {
		l := cookbook.Launch{Weights: []cookbook.Weights{{Repo: c.repo, At: c.at, Files: c.files}}}
		got := quantOf(l)
		switch {
		case c.label == "" && got != nil:
			t.Errorf("%s: %+v, want unknown", c.repo, got)
		case c.label != "" && (got == nil || got.Label != c.label || got.Bits != c.bits):
			t.Errorf("%s %s: %+v, want %s (%v bits)", c.repo, c.at, got, c.label, c.bits)
		}
	}
	if quantOf(cookbook.Launch{}) != nil {
		t.Error("no weights: want unknown")
	}
	// A draft model's weights come second and do not count.
	two := cookbook.Launch{Weights: []cookbook.Weights{{Repo: "org/m", At: "/models/m"}, {Repo: "z-lab/m-DFlash", At: "/d/m-bf16"}}}
	if got := quantOf(two); got != nil {
		t.Errorf("draft weights: %+v, want unknown", got)
	}
}
