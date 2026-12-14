package discover

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// LoadDownloads reads Hugging Face downloads over the last 30 days from the Registry clone's model data,
// <registry>/../data/registry/model/*.json, keyed by both the model's name and its Hugging Face repository (a
// models.json "hf" may be either). registryDir is the Catalog's Registry directory, often a symlink into the clone.
// It reads no network; a missing directory or an unreadable file gives no entries.
func LoadDownloads(registryDir string) map[string]int {
	out := map[string]int{}
	dir, err := filepath.EvalSymlinks(registryDir)
	if err != nil {
		return out
	}
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "data", "registry", "model", "*.json"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var m struct {
			Name        string `json:"name"`
			HuggingFace struct {
				Repository string `json:"repository"`
			} `json:"huggingface"`
			Downloads struct {
				Last30d int `json:"last_30d"`
			} `json:"downloads"`
		}
		if json.Unmarshal(b, &m) != nil || m.Downloads.Last30d <= 0 {
			continue
		}
		for _, k := range []string{m.Name, m.HuggingFace.Repository} {
			if k != "" {
				out[k] = m.Downloads.Last30d
			}
		}
	}
	return out
}
