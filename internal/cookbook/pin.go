package cookbook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// hostPinKeys are the launch fields that feed a host launch's pin, in lab.py's order (sorted on encode).
var hostPinKeys = []string{"command", "install", "pip", "env", "port", "weights", "ctx", "seqs", "vision", "wired_limit_reserve_mb"}

// Pin returns the full hex pin for l, matching the Registry's lab.py pin().
// A container launch pins to its image digest, or without an image to its build.commit. A host launch pins to the sha256 of the pyEncode of
// its pin fields plus config text (inline "text" only); "cards" and "machines" count only when present
// and not 1, and Vesta's "nix", "archive" and "python" only when present, so launches without it keep lab.py's pin. Missing fields encode
// as null.
func Pin(l Launch) (string, error) { return pinRaw(l.ID, l.Raw) }

// pinRaw pins a launch or a profile from the raw form of its file.
func pinRaw(id string, raw map[string]any) (string, error) {
	if raw == nil {
		return "", fmt.Errorf("%s: launch has no raw form to pin", id)
	}
	if kind, _ := raw["kind"].(string); kind != "host" {
		return containerPin(id, raw)
	}
	return hostPin(id, raw)
}

func containerPin(id string, raw map[string]any) (string, error) {
	image, _ := raw["image"].(string)
	if image == "" {
		build, _ := raw["build"].(map[string]any)
		if commit, _ := build["commit"].(string); commit != "" {
			return commit, nil
		}
		return "", fmt.Errorf("%s: a launch without an image needs build.commit to pin", id)
	}
	_, digest, ok := strings.Cut(image, "@sha256:")
	if !ok {
		return "", fmt.Errorf("%s: image %q has no @sha256: digest", id, image)
	}
	return digest, nil
}

func hostPin(id string, raw map[string]any) (string, error) {
	obj := map[string]any{}
	for _, k := range hostPinKeys {
		obj[k] = raw[k]
	}
	for _, k := range []string{"cards", "machines"} {
		if v, ok := raw[k]; ok && !isOne(v) {
			obj[k] = v
		}
	}
	if v, ok := raw["nix"]; ok {
		obj["nix"] = v
	}
	if v, ok := raw["archive"]; ok {
		obj["archive"] = v
	}
	if v, ok := raw["python"]; ok {
		obj["python"] = v
	}
	cfg, err := configText(id, raw)
	if err != nil {
		return "", err
	}
	obj["config"] = cfg
	payload, err := pyEncode(obj)
	if err != nil {
		return "", fmt.Errorf("%s: %w", id, err)
	}
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:]), nil
}

// configText returns the inline config text, or nil when the launch has no config.
func configText(id string, raw map[string]any) (any, error) {
	cfg, _ := raw["config"].(map[string]any)
	if len(cfg) == 0 {
		return nil, nil
	}
	text, ok := cfg["text"].(string)
	if !ok {
		return nil, fmt.Errorf("%s: config needs inline text to pin (config file is not supported)", id)
	}
	return text, nil
}

// isOne reports whether v is the number 1, as Python's "!= 1" test sees it.
func isOne(v any) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	f, err := n.Float64()
	return err == nil && f == 1
}
