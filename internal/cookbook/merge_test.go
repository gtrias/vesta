package cookbook

import (
	"encoding/json"
	"testing"
)

// A Cookbook entry in models.json overlays the Registry's entry field by field, so a Cookbook that only renames a model
// keeps the Registry's intelligence index.
func TestMergeModelsPerField(t *testing.T) {
	reg := &Catalog{Models: map[string]map[string]any{
		"qwen3.8-27b": {"name": "Qwen3.8 27B", "aa": map[string]any{"index": 27.6}, "vision": true},
		"only-reg":    {"name": "R"},
	}}
	cook := &Catalog{Models: map[string]map[string]any{
		"qwen3.8-27b": {"name": "Qwen3.8-27B", "vision": false},
		"only-cook":   {"name": "C"},
	}}
	m := Merge(cook, reg).Models
	q := m["qwen3.8-27b"]
	if q["name"] != "Qwen3.8-27B" || q["vision"] != false {
		t.Fatalf("Cookbook fields must win: %v", q)
	}
	if aa, _ := q["aa"].(map[string]any); aa["index"] != 27.6 {
		t.Fatalf("the Registry's aa was lost: %v", q)
	}
	if m["only-reg"]["name"] != "R" || m["only-cook"]["name"] != "C" {
		t.Fatalf("models only one side has: %v", m)
	}
	if reg.Models["qwen3.8-27b"]["name"] != "Qwen3.8 27B" {
		t.Fatal("Merge changed the Registry's own map")
	}
}

func TestProofReportedDecodes(t *testing.T) {
	var p Proof
	if err := json.Unmarshal([]byte(`{"at": "2026-09-30", "tps": 101.4, "reported": true}`), &p); err != nil || !p.Reported {
		t.Fatalf("Reported = %v, %v", p.Reported, err)
	}
}
