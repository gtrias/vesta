package telemetry

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// runTool runs a command to its end and returns its stdout.
func runTool(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return string(out), nil
}

// metalSource is the GPUSource of an Apple Silicon Mac: one integrated GPU, no bus id. GPU memory in use and the
// utilisation fallback come from ioreg, utilisation, power and temperature from macmon when it is installed (absent
// means 0), and RAM is the Sampler's own read.
type metalSource struct {
	run    func(ctx context.Context, name string, args ...string) (string, error)
	macmon *macmonStream
	// limit is the GPU memory limit, Sample.VRAMTotal. The card stubs it: 0 until the unified-memory slice.
	limit func() uint64
}

func newMetalSource() *metalSource {
	return &metalSource{run: runTool, macmon: newMacmonStream(), limit: func() uint64 { return 0 }}
}

// SetActive keeps macmon streaming while a Deployment is active, and reads it once per call otherwise.
func (m *metalSource) SetActive(on bool) { m.macmon.setActive(on) }

// Close stops macmon.
func (m *metalSource) Close() error {
	m.macmon.setActive(false)
	return nil
}

// Read returns the one GPU. ioreg failing is an error; macmon missing or failing is not.
func (m *metalSource) Read(ctx context.Context) ([]Reading, error) {
	out, err := m.run(ctx, "ioreg", "-r", "-d", "1", "-w0", "-c", "AGXAccelerator")
	if err != nil {
		return nil, err
	}
	st, err := parseIOReg(out)
	if err != nil {
		return nil, err
	}
	r := Reading{VRAMUsed: st.inUse, VRAMTotal: m.limit(), UtilPct: st.utilPct}
	var mm macmonSample
	var ok bool
	if m.macmon.on() {
		mm, ok = m.macmon.latest()
	} else {
		mm, ok = m.macmonOnce(ctx)
	}
	if ok {
		r.UtilPct, r.PowerW, r.TempC = mm.utilPct, mm.powerW, mm.tempC
	}
	return []Reading{r}, nil
}

// macmonOnce takes one macmon sample; no macmon, or a failing one, is no sample.
func (m *metalSource) macmonOnce(ctx context.Context) (macmonSample, bool) {
	out, err := m.run(ctx, "macmon", "pipe", "-s", "1", "-i", "1000")
	if err != nil {
		return macmonSample{}, false
	}
	for _, line := range strings.Split(out, "\n") {
		if s, err := parseMacmon(line); err == nil {
			return s, true
		}
	}
	return macmonSample{}, false
}

// ioregStats is what AGXAccelerator's PerformanceStatistics says.
type ioregStats struct {
	inUse   uint64  // "In use system memory", bytes
	alloc   uint64  // "Alloc system memory", bytes
	utilPct float64 // "Device Utilization %"
}

var ioregKV = regexp.MustCompile(`"([^"]+)"\s*=\s*(\d+)`)

// parseIOReg reads the PerformanceStatistics dictionary from `ioreg -r -d 1 -w0 -c AGXAccelerator`.
func parseIOReg(out string) (ioregStats, error) {
	var st ioregStats
	var haveUse bool
	for _, line := range strings.Split(out, "\n") {
		_, dict, ok := strings.Cut(line, `"PerformanceStatistics" = {`)
		if !ok {
			continue
		}
		for _, kv := range ioregKV.FindAllStringSubmatch(dict, -1) {
			v, err := strconv.ParseUint(kv[2], 10, 64)
			if err != nil {
				return ioregStats{}, fmt.Errorf("ioreg %s %q: %w", kv[1], kv[2], err)
			}
			switch kv[1] {
			case "In use system memory":
				st.inUse, haveUse = v, true
			case "Alloc system memory":
				st.alloc = v
			case "Device Utilization %":
				st.utilPct = float64(v)
			}
		}
		if !haveUse {
			return ioregStats{}, errors.New(`ioreg: PerformanceStatistics has no "In use system memory"`)
		}
		return st, nil
	}
	return ioregStats{}, errors.New("ioreg: no AGXAccelerator PerformanceStatistics")
}

// macmonSample is one line of `macmon pipe`.
type macmonSample struct {
	utilPct float64
	powerW  float64
	tempC   float64
}

// parseMacmon reads one JSON line of `macmon pipe`. The GPU's active ratio is gpu_active_ratio, or the second element
// of gpu_usage ([MHz, ratio]) in releases that name it so; both are 0..1. Absent fields read as 0.
func parseMacmon(line string) (macmonSample, error) {
	var j struct {
		Ratio    *float64  `json:"gpu_active_ratio"`
		Usage    []float64 `json:"gpu_usage"`
		GPUPower float64   `json:"gpu_power"`
		Temp     struct {
			GPU float64 `json:"gpu_temp_avg"`
		} `json:"temp"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &j); err != nil {
		return macmonSample{}, fmt.Errorf("macmon: %w", err)
	}
	s := macmonSample{powerW: j.GPUPower, tempC: j.Temp.GPU}
	switch {
	case j.Ratio != nil:
		s.utilPct = *j.Ratio * 100
	case len(j.Usage) == 2:
		s.utilPct = j.Usage[1] * 100
	}
	return s, nil
}

// macmonStream keeps `macmon pipe` running while a Deployment is active and hands out its latest line. A macmon that
// is not installed or keeps failing leaves latest empty, with a restart backoff that doubles up to maxBackoff.
type macmonStream struct {
	command    func(ctx context.Context) *exec.Cmd
	now        func() time.Time
	staleAfter time.Duration
	minBackoff time.Duration
	maxBackoff time.Duration

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
	sample macmonSample
	at     time.Time
}

func newMacmonStream() *macmonStream {
	return &macmonStream{
		command: func(ctx context.Context) *exec.Cmd {
			return exec.CommandContext(ctx, "macmon", "pipe", "-i", "1000")
		},
		now:        time.Now,
		staleAfter: 3 * time.Second,
		minBackoff: time.Second,
		maxBackoff: 30 * time.Second,
	}
}

func (g *macmonStream) on() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.cancel != nil
}

// setActive starts or stops the stream; stopping waits for the child to be gone.
func (g *macmonStream) setActive(on bool) {
	g.mu.Lock()
	if on {
		if g.cancel == nil {
			ctx, cancel := context.WithCancel(context.Background())
			g.cancel, g.done = cancel, make(chan struct{})
			g.at = time.Time{}
			go g.supervise(ctx, g.done)
		}
		g.mu.Unlock()
		return
	}
	cancel, done := g.cancel, g.done
	g.cancel, g.done = nil, nil
	g.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

// latest is the newest sample, when it is fresh.
func (g *macmonStream) latest() (macmonSample, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.at.IsZero() || g.now().Sub(g.at) > g.staleAfter {
		return macmonSample{}, false
	}
	return g.sample, true
}

func (g *macmonStream) supervise(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := g.minBackoff
	for ctx.Err() == nil {
		if g.runOnce(ctx) {
			backoff = g.minBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, g.maxBackoff)
	}
}

func (g *macmonStream) runOnce(ctx context.Context) (produced bool) {
	cmd := g.command(ctx)
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return false
	}
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		s, err := parseMacmon(sc.Text())
		if err != nil {
			continue
		}
		produced = true
		g.mu.Lock()
		g.sample, g.at = s, g.now()
		g.mu.Unlock()
	}
	_ = cmd.Wait()
	return produced
}

// darwinRAM reads RAM in use and total from `sysctl -n hw.memsize` and `vm_stat`. Used is total less the pages the
// system can hand out again: free, inactive, speculative and purgeable.
func darwinRAM(ctx context.Context, run func(ctx context.Context, name string, args ...string) (string, error)) (used, total uint64, err error) {
	mem, err := run(ctx, "sysctl", "-n", "hw.memsize")
	if err != nil {
		return 0, 0, err
	}
	vm, err := run(ctx, "vm_stat")
	if err != nil {
		return 0, 0, err
	}
	return parseDarwinRAM(mem, vm)
}

var vmPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// parseDarwinRAM takes the text of `sysctl -n hw.memsize` and of `vm_stat`.
func parseDarwinRAM(memsize, vmstat string) (used, total uint64, err error) {
	total, err = strconv.ParseUint(strings.TrimSpace(memsize), 10, 64)
	if err != nil || total == 0 {
		return 0, 0, fmt.Errorf("hw.memsize %q: not a size", strings.TrimSpace(memsize))
	}
	m := vmPageSize.FindStringSubmatch(vmstat)
	if m == nil {
		return 0, 0, errors.New("vm_stat: no page size")
	}
	page, _ := strconv.ParseUint(m[1], 10, 64)
	var avail uint64
	seen := 0
	for _, line := range strings.Split(vmstat, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch name {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), "."), 10, 64)
			if err != nil {
				return 0, 0, fmt.Errorf("vm_stat %s: %w", name, err)
			}
			avail += n * page
			seen++
		}
	}
	if seen != 4 {
		return 0, 0, errors.New("vm_stat: free, inactive, speculative or purgeable pages missing")
	}
	return total - min(avail, total), total, nil
}
