package discover

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
)

// Quant is how a recipe's weights are quantized, as their names say: a label ("Q2_0", "3.05 bpw", "NVFP4") and about
// how many bits a weight takes; 0 bits means quantized, but the names do not say how far ("EXL3").
type Quant struct {
	Label string  `json:"label"`
	Bits  float64 `json:"bits"`
}

// The quant patterns, tried in this order on each name. A named format comes before a GGUF type so that
// "NVFP4-q8" reads NVFP4. An ExLlama format without a bpw says the weights are quantized, not how far.
var (
	bpwRe   = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*bpw`)
	namedRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(nvfp4|mxfp4|fp8|int4|int8|w4a16|w8a8|awq|gptq|bf16|fp16)(?:$|[^a-z0-9])`)
	ggufRe  = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:ud-)?(i?q([1-8])(?:_[a-z0-9]+)*)(?:$|[^a-z0-9])`)
	bitRe   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d)-?bit(?:$|[^a-z0-9])`)
	oqRe    = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(oq(\d)[a-z]?)(?:$|[^a-z0-9])`)
	exlRe   = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(exl[23])(?:$|[^a-z0-9])`)
)

var namedBits = map[string]float64{"NVFP4": 4, "MXFP4": 4, "FP8": 8, "INT4": 4, "INT8": 8, "W4A16": 4, "W8A8": 8,
	"AWQ": 4, "GPTQ": 4, "BF16": 16, "FP16": 16}

// quantOf reads the quantization of l's main weights (the first; later ones are draft models) from its files, its
// path and its repo, in that order. nil means the names do not say.
func quantOf(l cookbook.Launch) *Quant {
	if len(l.Weights) == 0 {
		return nil
	}
	w := l.Weights[0]
	var names []string
	for _, f := range w.Files {
		if !strings.HasPrefix(strings.ToLower(path.Base(f)), "mmproj") {
			names = append(names, f)
		}
	}
	names = append(names, w.At, w.Repo)
	for _, s := range names {
		if q := quantIn(s); q != nil {
			return q
		}
	}
	return nil
}

func quantIn(s string) *Quant {
	if m := bpwRe.FindStringSubmatch(s); m != nil {
		bits, _ := strconv.ParseFloat(m[1], 64)
		return &Quant{Label: m[1] + " bpw", Bits: bits}
	}
	if m := namedRe.FindStringSubmatch(s); m != nil {
		label := strings.ToUpper(m[1])
		return &Quant{Label: label, Bits: namedBits[label]}
	}
	if m := ggufRe.FindStringSubmatch(s); m != nil {
		bits, _ := strconv.ParseFloat(m[2], 64)
		return &Quant{Label: strings.ToUpper(m[1]), Bits: bits}
	}
	if m := bitRe.FindStringSubmatch(s); m != nil {
		bits, _ := strconv.ParseFloat(m[1], 64)
		return &Quant{Label: m[1] + "-bit", Bits: bits}
	}
	if m := oqRe.FindStringSubmatch(s); m != nil {
		bits, _ := strconv.ParseFloat(m[2], 64)
		return &Quant{Label: m[1], Bits: bits}
	}
	if m := exlRe.FindStringSubmatch(s); m != nil {
		return &Quant{Label: strings.ToUpper(m[1])}
	}
	return nil
}
