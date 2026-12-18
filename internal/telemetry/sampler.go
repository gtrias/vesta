package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/nvml"
)

// Sampler writes one Sample per GPU on every tick while a Deployment is active, and one per idleEvery while none is.
// It rolls old samples up once an hour.
type Sampler struct {
	store       *Store
	host        string
	usage       func(context.Context) (map[string]uint64, error)
	active      func() string
	src         GPUSource                             // where tick reads the GPUs; the nvidia-smi source unless the Host is a Mac
	trackLost   bool                                  // src is nvidia-smi: cards can fall off the bus
	queryGPU    func(context.Context) (string, error) // nvidia-smi CSV for gpuQueryArg, behind the nvidia source
	smi         *smiStream                            // the stream readGPU reads while a Deployment is active
	gpuActive   bool                                  // set by tick: a Deployment is active, so readGPU streams
	readMeminfo func() (string, error)
	hostRAM     func() (used, total uint64, err error)
	procVersion func() string // the loaded nvidia module's description, nvml.ReadProcVersion
	now         func() time.Time
	rollupEvery time.Duration
	tickTimeout time.Duration // bounds one tick, so a stalled nvidia-smi or usage read cannot block Run
	idleEvery   time.Duration // sample cadence while no Deployment is active
	lastIdle    time.Time     // when the last idle sample was tried; zero before the first
	lastErr     string        // the failure Run last logged and has not seen end; "" when the last tick worked
	poke        chan struct{} // Poke's signal to Run; holds at most one

	mu     sync.Mutex
	seen   map[string]bool // card bus ids nvidia-smi has reported since start
	misses map[string]int  // consecutive ticks a seen card was missing
	lost   map[string]bool
	// unusable is why no card can be used while nvidia-smi cannot start NVML (nvml.Problem.Reason); "" while it can.
	unusable string
}

// lostAfter is how many consecutive ticks a card must be missing before it counts as lost, so one slow or failed
// query does not flap the state.
const lostAfter = 2

// gpuLostMarkers are lowercased nvidia-smi messages printed when a card fell off the bus.
var gpuLostMarkers = []string{"unable to determine the device handle", "no devices were found"}

// gpuBusID matches a PCI bus id (0000:01:00.0) in nvidia-smi error text, with or without a space after GPU.
var gpuBusID = regexp.MustCompile(`[0-9a-fA-F]{4,8}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.\d`)

// Lost returns the PCI bus ids of cards that have gone missing, ascending.
func (s *Sampler) Lost() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for id := range s.lost {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Unusable is why no card of this Host can be used, "" when nvidia-smi works: NVML does not start, as after a driver
// update whose kernel module and libraries disagree. Unlike a lost card it names no bus id, and a successful query
// ends it.
func (s *Sampler) Unusable() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unusable
}

// observeGPU updates the lost-card state from one nvidia-smi query and records an event on each change, keyed by PCI
// bus id: the index shifts when a card is missing, the bus id does not. A failed query that is not a gpu-lost
// message says nothing about the cards. A gpu-lost message that names a card ("Unable to determine the device
// handle for GPU 0000:01:00.0") loses it at once, even when vesta started with the card already gone; a message
// that names none ("No devices were found") relies on the seen cards and their misses. A failure that says NVML does
// not start (nvml.Classify) says nothing of any card: it makes the Host's cards unusable until a query works again.
func (s *Sampler) observeGPU(gpus []Reading, err error) {
	present := map[string]bool{}
	named := map[string]bool{} // cards the error itself calls out by bus id
	switch {
	case err != nil:
		if p, ok := nvml.Classify(err.Error(), s.procVersion()); ok {
			s.setUnusable(p.Reason())
			return
		}
		msg := strings.ToLower(err.Error())
		isLost := false
		for _, m := range gpuLostMarkers {
			isLost = isLost || strings.Contains(msg, m)
		}
		if !isLost {
			return
		}
		// A Host that has never shown a card has none to lose: its nvidia-smi finds no device to use.
		if s.neverSeen() && strings.Contains(msg, "no devices were found") {
			s.setUnusable("nvidia-smi finds no devices: " + nvml.Fix)
			return
		}
		for _, id := range gpuBusID.FindAllString(msg, -1) {
			named[id] = true
		}
	default:
		s.setUnusable("")
		for _, g := range gpus {
			present[g.BusID] = true
		}
	}
	s.mu.Lock()
	if s.seen == nil {
		s.seen, s.misses, s.lost = map[string]bool{}, map[string]int{}, map[string]bool{}
	}
	var events []Event
	for id := range present {
		s.seen[id] = true
		s.misses[id] = 0
		if s.lost[id] {
			delete(s.lost, id)
			events = append(events, Event{Kind: KindGPUBack, Cause: CauseGPULost, Detail: fmt.Sprintf("GPU %s is back", id)})
		}
	}
	for id := range s.seen {
		if present[id] {
			continue
		}
		s.misses[id]++
		if s.misses[id] >= lostAfter && !s.lost[id] {
			s.lost[id] = true
			events = append(events, Event{Kind: KindGPULost, Cause: CauseGPULost, Detail: fmt.Sprintf("GPU %s fell off the bus; needs a Host reboot", id)})
		}
	}
	for id := range named {
		s.seen[id] = true
		s.misses[id] = 0
		if !s.lost[id] {
			s.lost[id] = true
			events = append(events, Event{Kind: KindGPULost, Cause: CauseGPULost, Detail: fmt.Sprintf("GPU %s fell off the bus; needs a Host reboot", id)})
		}
	}
	s.mu.Unlock()
	for _, e := range events {
		e.At, e.Host = s.now(), s.host
		if aerr := s.store.AddEvent(e); aerr != nil {
			slog.Warn("telemetry gpu event", "err", aerr)
		}
	}
}

// neverSeen reports whether no card has been seen since start.
func (s *Sampler) neverSeen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen) == 0
}

// setUnusable records why the cards are unusable ("" when they are not) and an event when that changes.
func (s *Sampler) setUnusable(reason string) {
	s.mu.Lock()
	was := s.unusable
	s.unusable = reason
	s.mu.Unlock()
	var e Event
	switch {
	case reason == was:
		return
	case reason == "":
		e = Event{Kind: KindGPUUsable, Cause: CauseGPUUnusable, Detail: "nvidia-smi works again"}
	default:
		e = Event{Kind: KindGPUUnusable, Cause: CauseGPUUnusable, Detail: reason}
	}
	e.At, e.Host = s.now(), s.host
	if err := s.store.AddEvent(e); err != nil {
		slog.Warn("telemetry gpu event", "err", err)
	}
}

// NewSampler samples host's cards and RAM into st. usage reports card bytes per Deployment name (Executor.Usage).
// active returns the name of the Deployment that samples are attributed to, or "" when none is active.
func NewSampler(st *Store, host string, usage func(context.Context) (map[string]uint64, error), active func() string) *Sampler {
	s := &Sampler{
		store:       st,
		host:        host,
		usage:       usage,
		active:      active,
		smi:         newSMIStream(),
		readMeminfo: readProcMeminfo,
		procVersion: nvml.ReadProcVersion,
		now:         time.Now,
		rollupEvery: time.Hour,
		tickTimeout: 5 * time.Second,
		idleEvery:   10 * time.Second,
		poke:        make(chan struct{}, 1),
	}
	s.queryGPU = s.readGPU
	s.src, s.trackLost = &nvidiaSource{query: func(ctx context.Context) (string, error) { return s.queryGPU(ctx) }, smi: s.smi}, true
	s.hostRAM = s.linuxRAM
	return s
}

// UseMetal makes s read an Apple Silicon Mac's GPU and RAM instead of nvidia-smi and /proc/meminfo. A Mac has one
// integrated GPU, so no card can fall off the bus and the gpu_lost events never fire.
//
// limit is the GPU memory limit in bytes, read at every sample: it is Sample.VRAMTotal.
func (s *Sampler) UseMetal(limit func() uint64) {
	s.src, s.trackLost = newMetalSource(limit), false
	s.hostRAM = HostRAM
}

// linuxRAM reads RAM through readMeminfo, which tests replace.
func (s *Sampler) linuxRAM() (used, total uint64, err error) {
	meminfo, err := s.readMeminfo()
	if err != nil {
		return 0, 0, fmt.Errorf("meminfo: %w", err)
	}
	return parseMeminfo(meminfo)
}

// Poke asks Run for a sample now, even when none is due: after something changed what the cards hold (an engine
// stopped), the next idle sample is up to idleEvery away. It never blocks, and pokes made before Run takes one count
// as one.
func (s *Sampler) Poke() {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// readGPU is the default queryGPU. While a Deployment is active it reads the latest line of one long-lived
// `nvidia-smi -lms`, started on the first active tick; while none is it stops that stream and forks nvidia-smi once
// per call, which at the idle cadence costs less than keeping the stream.
func (s *Sampler) readGPU(ctx context.Context) (string, error) {
	s.smi.setActive(s.gpuActive)
	if s.gpuActive {
		return s.smi.read(ctx)
	}
	return queryNvidiaSMI(ctx)
}

// Run blocks until ctx ends. Every `every` it checks whether a sample is due: every check is while active() names a
// Deployment, and otherwise one is due once idleEvery has passed since the last idle sample. Every hour it rolls up
// samples older than a day and prunes 1 m rows older than 90 days, and once at the start: a daemon restarted more
// often than that would never reach the hourly one. A Poke takes a sample at once. Failures are logged and the loop
// goes on.
func (s *Sampler) Run(ctx context.Context, every time.Duration) {
	if err := s.store.Rollup(rollupAge); err != nil {
		slog.Warn("telemetry rollup", "err", err)
	}
	defer s.src.Close()
	ticks := time.NewTicker(every)
	defer ticks.Stop()
	rollups := time.NewTicker(s.rollupEvery)
	defer rollups.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks.C:
			// A tick cut short by shutdown is expected, not a failure.
			if tried, err := s.tick(ctx); tried && ctx.Err() == nil {
				s.report(err)
			}
		case <-s.poke:
			s.lastIdle = time.Time{} // makes an idle sample due
			if tried, err := s.tick(ctx); tried && ctx.Err() == nil {
				s.report(err)
			}
		case <-rollups.C:
			if err := s.store.Rollup(rollupAge); err != nil {
				slog.Warn("telemetry rollup", "err", err)
			}
		}
	}
}

// report logs a tick's failure once until it changes, and the recovery once after it, so an nvidia-smi that fails
// for hours writes two lines, not one per tick. Only a tick that tried is reported: an idle tick that skipped its
// query says nothing about whether it works.
func (s *Sampler) report(err error) {
	switch {
	case err == nil:
		if s.lastErr != "" {
			slog.Info("telemetry sample works again")
			s.lastErr = ""
		}
	case err.Error() != s.lastErr:
		s.lastErr = err.Error()
		slog.Warn("telemetry sample", "err", err)
	}
}

// tick takes one Sample per GPU when one is due: on every tick while a Deployment is active, and once per idleEvery
// while none is; an idle attempt that fails counts, so a failing query is not forked again before idleEvery has passed.
// An idle sample names no Deployment and reads no usage, so its DeploymentVRAM is 0. The tick runs under tickTimeout. Any failure skips the whole tick, so a Sample never carries a made-up DeploymentVRAM.
// tried is false when nothing was due: the tick did not query, so its nil error is not a success.
func (s *Sampler) tick(ctx context.Context) (tried bool, err error) {
	at := s.now()
	name := s.active()
	if name == "" && !s.lastIdle.IsZero() && at.Sub(s.lastIdle) < s.idleEvery {
		return false, nil
	}
	if name == "" {
		s.lastIdle = at
	}
	ctx, cancel := context.WithTimeout(ctx, s.tickTimeout)
	defer cancel()
	s.gpuActive = name != ""
	if a, ok := s.src.(activeSetter); ok {
		a.SetActive(s.gpuActive)
	}
	gpus, err := s.src.Read(ctx)
	if s.trackLost {
		s.observeGPU(gpus, err)
	}
	if err != nil {
		return true, err
	}
	ramUsed, ramTotal, err := s.hostRAM()
	if err != nil {
		return true, err
	}
	var held map[string]uint64
	if name != "" {
		held, err = s.usage(ctx)
		if err != nil {
			return true, fmt.Errorf("usage: %w", err)
		}
	}
	holders := 0
	for _, v := range held {
		if v > 0 {
			holders++
		}
	}
	var holdings map[string]uint64
	if holders > 1 {
		holdings = map[string]uint64{}
		for n, v := range held {
			if v > 0 {
				holdings[n] = v
			}
		}
	}
	for _, g := range gpus {
		if err := s.store.AddSample(Sample{
			At:             at,
			Host:           s.host,
			Deployment:     name,
			GPU:            g.Index,
			VRAMUsed:       g.VRAMUsed,
			VRAMTotal:      g.VRAMTotal,
			DeploymentVRAM: held[name],
			UtilPct:        g.UtilPct,
			PowerW:         g.PowerW,
			TempC:          g.TempC,
			RAMUsed:        ramUsed,
			RAMTotal:       ramTotal,
			Holders:        holders,
		}); err != nil {
			return true, err
		}
	}
	if err := s.store.AddHoldings(at, s.host, holdings); err != nil {
		return true, err
	}
	return true, nil
}

// queryNvidiaSMI runs nvidia-smi once and returns its CSV output.
func queryNvidiaSMI(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "nvidia-smi", gpuQueryArg, "--format=csv,noheader,nounits")
	cmd.WaitDelay = 2 * time.Second // a child that keeps the pipe open must not hold Output past ctx
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return "", fmt.Errorf("nvidia-smi: %w: %s", err, strings.TrimSpace(string(ee.Stderr)))
		}
		return "", fmt.Errorf("nvidia-smi: %w", err)
	}
	return string(out), nil
}
