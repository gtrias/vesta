package telemetry

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// smiStream keeps one long-lived `nvidia-smi -lms` running and hands out its latest reading, so the Sampler does not
// fork nvidia-smi (about 56 ms of CPU, mostly driver start-up) every second while a Deployment is active.
//
// Each iteration of nvidia-smi prints one CSV line per card. Lines are grouped into one reading when the card index
// stops rising (a new iteration began) or when no line has followed for gapFlush, so a reading is published as soon
// as its iteration is out. A reading older than staleAfter counts as none: read then reports an error, with the tail
// of nvidia-smi's stderr when it printed any, and kills a process that stopped printing. A process that exits is
// restarted with backoff, and read answers the exit error the one-shot query would have, so observeGPU sees the same
// lost-card messages.
type smiStream struct {
	command    func(ctx context.Context) *exec.Cmd // the nvidia-smi child; a test swaps it
	now        func() time.Time
	staleAfter time.Duration
	gapFlush   time.Duration
	minBackoff time.Duration
	maxBackoff time.Duration

	mu      sync.Mutex
	cancel  context.CancelFunc // stops the supervisor; nil while the stream is off
	done    chan struct{}      // closed when the supervisor has returned
	kill    context.CancelFunc // kills the current child
	runAt   time.Time          // when the stream was switched on or its child last started
	text    string             // latest complete reading
	at      time.Time          // when text was published; zero when there is none
	err     error              // why the child ended, until a reading arrives
	stderr  *tailBuffer        // stderr of the current child
	changed chan struct{}      // closed and replaced whenever text or err change
	pending []string           // lines of the iteration being read
	lastIdx int                // card index of the last pending line
	timer   *time.Timer        // flushes pending after gapFlush
}

func newSMIStream() *smiStream {
	return &smiStream{
		command: func(ctx context.Context) *exec.Cmd {
			return exec.CommandContext(ctx, "nvidia-smi", gpuQueryArg, "--format=csv,noheader,nounits", "-lms", "1000")
		},
		now:        time.Now,
		staleAfter: 3 * time.Second,
		gapFlush:   150 * time.Millisecond,
		minBackoff: time.Second,
		maxBackoff: 10 * time.Second,
		changed:    make(chan struct{}),
	}
}

// setActive switches the stream on or off. Off waits for the child to be gone.
func (g *smiStream) setActive(on bool) {
	g.mu.Lock()
	if on {
		if g.cancel != nil {
			g.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		g.cancel, g.done = cancel, make(chan struct{})
		g.text, g.at, g.err, g.runAt = "", time.Time{}, nil, g.now()
		g.resetPendingLocked()
		go g.supervise(ctx, g.done)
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

// read returns the latest reading as nvidia-smi CSV. It waits (bounded by ctx and staleAfter) for the first reading
// of a fresh stream, and fails when there is none fresh enough.
func (g *smiStream) read(ctx context.Context) (string, error) {
	for {
		g.mu.Lock()
		now := g.now()
		if !g.at.IsZero() && now.Sub(g.at) <= g.staleAfter {
			text := g.text
			g.mu.Unlock()
			return text, nil
		}
		if g.err != nil {
			err := g.err
			g.mu.Unlock()
			return "", err
		}
		since := g.at
		if since.IsZero() {
			since = g.runAt
		}
		if wait := g.staleAfter - now.Sub(since); wait <= 0 {
			err := g.staleErrLocked(now.Sub(since))
			if g.kill != nil {
				g.kill()
			}
			g.mu.Unlock()
			return "", err
		}
		changed := g.changed
		wait := g.staleAfter - now.Sub(since) + time.Millisecond
		g.mu.Unlock()
		timer := time.NewTimer(wait)
		select {
		case <-changed:
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return "", fmt.Errorf("nvidia-smi: %w", ctx.Err())
		}
		timer.Stop()
	}
}

func (g *smiStream) staleErrLocked(age time.Duration) error {
	msg := fmt.Sprintf("nvidia-smi: no reading for %s", age.Round(100*time.Millisecond))
	if g.stderr != nil {
		if tail := g.stderr.String(); tail != "" {
			msg += ": " + tail
		}
	}
	return errors.New(msg)
}

// supervise runs the child until ctx ends, restarting it after a wait that doubles while it keeps failing without
// producing a reading.
func (g *smiStream) supervise(ctx context.Context, done chan struct{}) {
	defer close(done)
	backoff := g.minBackoff
	for ctx.Err() == nil {
		produced := g.runOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if produced {
			backoff = g.minBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if !produced {
			backoff = min(backoff*2, g.maxBackoff)
		}
	}
}

// runOnce runs one child to its end and records why it ended. It reports whether the child printed a reading.
func (g *smiStream) runOnce(ctx context.Context) (produced bool) {
	rctx, kill := context.WithCancel(ctx)
	defer kill()
	cmd := g.command(rctx)
	cmd.WaitDelay = 2 * time.Second // a grandchild that keeps the pipe open must not hold Wait past a kill
	tail := &tailBuffer{max: 2048}
	cmd.Stderr = tail
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		g.fail(ctx, fmt.Errorf("nvidia-smi: %w", err))
		return false
	}
	g.mu.Lock()
	g.kill, g.stderr, g.runAt = kill, tail, g.now()
	g.mu.Unlock()
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		if g.addLine(sc.Text()) {
			produced = true
		}
	}
	err = cmd.Wait()
	switch {
	case err == nil:
		err = errors.New("nvidia-smi: stream ended")
	default:
		if s := tail.String(); s != "" {
			err = fmt.Errorf("nvidia-smi: %w: %s", err, s)
		} else {
			err = fmt.Errorf("nvidia-smi: %w", err)
		}
	}
	g.fail(ctx, err)
	return produced
}

// fail records the end of a child. A child ended by shutdown is no failure.
func (g *smiStream) fail(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	g.mu.Lock()
	g.text, g.at, g.err, g.kill = "", time.Time{}, err, nil
	g.resetPendingLocked()
	g.notifyLocked()
	g.mu.Unlock()
}

// addLine takes one stdout line. It reports whether it completed a reading.
func (g *smiStream) addLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" {
		return false
	}
	idx, ok := leadingIndex(line)
	g.mu.Lock()
	defer g.mu.Unlock()
	published := false
	if len(g.pending) > 0 && (!ok || idx <= g.lastIdx) {
		published = g.flushLocked()
	}
	g.pending = append(g.pending, line)
	g.lastIdx = idx
	if !ok {
		// not a card line: hand it on alone, so the parse error reads as the one-shot query's would
		return g.flushLocked() || published
	}
	if g.timer == nil {
		g.timer = time.AfterFunc(g.gapFlush, g.flushTimer)
	} else {
		g.timer.Reset(g.gapFlush)
	}
	return published
}

func (g *smiStream) flushTimer() {
	g.mu.Lock()
	g.flushLocked()
	g.mu.Unlock()
}

// flushLocked publishes the pending lines as the latest reading.
func (g *smiStream) flushLocked() bool {
	if len(g.pending) == 0 {
		return false
	}
	g.text = strings.Join(g.pending, "\n") + "\n"
	g.at, g.err = g.now(), nil
	g.pending = g.pending[:0]
	if g.timer != nil {
		g.timer.Stop()
	}
	g.notifyLocked()
	return true
}

func (g *smiStream) resetPendingLocked() {
	g.pending = g.pending[:0]
	if g.timer != nil {
		g.timer.Stop()
	}
}

func (g *smiStream) notifyLocked() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// leadingIndex reads the card index, the first CSV field of a card line.
func leadingIndex(line string) (int, bool) {
	first, _, _ := strings.Cut(line, ",")
	n, err := strconv.Atoi(strings.TrimSpace(first))
	return n, err == nil
}

// tailBuffer keeps the last max bytes written to it, for nvidia-smi's stderr.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.buf))
}
