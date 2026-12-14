package discover

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/fleet"
)

func TestLoadDownloads(t *testing.T) {
	root := t.TempDir()
	models := filepath.Join(root, "data", "registry", "model")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(root, "registry")
	if err := os.Mkdir(reg, 0o755); err != nil {
		t.Fatal(err)
	}
	// The Registry dir is usually reached through a symlink; downloads sit beside its target.
	link := filepath.Join(t.TempDir(), "registry")
	if err := os.Symlink(reg, link); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"a.json": `{"name": "Qwen/Qwen3.8-27B", "huggingface": {"repository": "unsloth/Qwen3.8-27B-GGUF"}, "downloads": {"last_30d": 900}}`,
		"b.json": `{"name": "lfm", "huggingface": {"repository": "LiquidAI/LFM2.5-2.6B"}, "downloads": {"last_30d": 50}}`,
		"c.json": `not json`,
		"d.json": `{"name": "nodl"}`,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(models, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := LoadDownloads(link)
	if got["Qwen/Qwen3.8-27B"] != 900 || got["unsloth/Qwen3.8-27B-GGUF"] != 900 || got["LiquidAI/LFM2.5-2.6B"] != 50 {
		t.Fatalf("downloads = %v", got)
	}
	if _, ok := got["nodl"]; ok {
		t.Fatalf("a model without downloads is listed: %v", got)
	}
	if none := LoadDownloads(filepath.Join(t.TempDir(), "missing")); len(none) != 0 {
		t.Fatalf("missing dir = %v", none)
	}
}

func TestPeerSpeeds(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/vesta/measured" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"host": "vicuna", "recipes": {"rtx-3090-24gb/x": {"runs": 4, "decode_tps": 77}},
			"room": {"rtx-3090-24gb/x": "", "rtx-3090-24gb/big": "needs 128 GiB RAM; vicuna has 94 GiB"},
			"installed": {"rtx-3090-24gb/x": true, "rtx-3090-24gb/big": false}}`))
	}))
	defer up.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer down.Close()

	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	ps := NewPeerSpeeds()
	ps.now = func() time.Time { return now }
	peers := []fleet.Peer{{Name: "vicuna", URL: up.URL}, {Name: "broken", URL: down.URL}, {Name: "nokey", URL: up.URL}}
	token := func(name string) (string, bool) {
		if name == "nokey" {
			return "", false
		}
		return "tok", true
	}
	speeds, room, installed, status := ps.Get(context.Background(), peers, token)
	if speeds["vicuna"]["rtx-3090-24gb/x"].DecodeTPS != 77 || status["vicuna"] != "ok" {
		t.Fatalf("vicuna: %v %v", speeds, status)
	}
	if r, ok := room["vicuna"]["rtx-3090-24gb/x"]; !ok || r != "" || room["vicuna"]["rtx-3090-24gb/big"] == "" {
		t.Fatalf("room: %v", room)
	}
	if x, ok := installed["vicuna"]["rtx-3090-24gb/x"]; !ok || !x || installed["vicuna"]["rtx-3090-24gb/big"] {
		t.Fatalf("installed: %v", installed)
	}
	if status["broken"] != "unreachable" || status["nokey"] != "unreachable" || speeds["broken"] != nil {
		t.Fatalf("failures: %v", status)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d", calls.Load())
	}
	now = now.Add(59 * time.Second)
	ps.Get(context.Background(), peers, token)
	if calls.Load() != 1 {
		t.Fatalf("a reply under 60 s old was fetched again: %d calls", calls.Load())
	}
	now = now.Add(2 * time.Second)
	speeds, _, _, _ = ps.Get(context.Background(), peers, token)
	if calls.Load() != 2 || speeds["vicuna"]["rtx-3090-24gb/x"].Runs != 4 {
		t.Fatalf("after 61 s: %d calls, %v", calls.Load(), speeds)
	}
}
