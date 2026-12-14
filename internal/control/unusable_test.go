package control

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/telemetry"
)

// A Host whose nvidia-smi cannot start NVML reports why on every read of its state: ps, status and metrics carry
// gpu_unusable, and it is "" while the cards work.
func TestReadsCarryGPUUnusable(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'Failed to initialize NVML: Driver/library version mismatch' >&2\necho 'NVML library version: 620.85' >&2\nexit 18\n"
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	d := newUIDepsWith(t, nopExec{})
	h := Handler(d)
	if body := do(h, "GET", "/ps?warnings=1", "").Body.String(); !strings.Contains(body, `"gpu_unusable":""`) {
		t.Fatalf("ps without a Sampler = %s, want gpu_unusable empty", body)
	}

	d.Sampler = telemetry.NewSampler(d.Store, "test", func(context.Context) (map[string]uint64, error) { return nil, nil }, func() string { return "" })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.Sampler.Run(ctx, 10*time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for d.Sampler.Unusable() == "" {
		if time.Now().After(deadline) {
			t.Fatal("the Sampler never reported the mismatch")
		}
		time.Sleep(5 * time.Millisecond)
	}
	h = Handler(d)
	for _, path := range []string{"/ps?warnings=1", "/status", "/metrics"} {
		var reply struct {
			GPUUnusable string `json:"gpu_unusable"`
		}
		rec := do(h, "GET", path, "")
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || !strings.Contains(reply.GPUUnusable, "libraries 620.85") ||
			!strings.HasSuffix(reply.GPUUnusable, "reboot, or reload the nvidia module") {
			t.Fatalf("GET %s = %d %s; want gpu_unusable naming the libraries and the fix", path, rec.Code, rec.Body.String())
		}
	}
}
