package deploy

import (
	"context"
	"log/slog"
	"time"

	"github.com/vestahq/vesta/internal/executor"
)

// The wait between attempts to take the hold doubles from holdRetryMin to holdRetryMax (Manager fields, so tests can
// shorten them).
const (
	holdRetryMin = time.Second
	holdRetryMax = 30 * time.Second
)

// holdReason names vesta free's hold to the Executor.
const holdReason = "vesta free"

// takeHold asks the Executor for the hold. lost is nil when the Executor cannot tell that the hold ended on its own.
func (m *Manager) takeHold(ctx context.Context) (release func() error, lost <-chan struct{}, err error) {
	if w, ok := m.ex.(executor.HoldWatcher); ok {
		return w.HoldWithLoss(ctx, holdReason)
	}
	release, err = m.ex.Hold(ctx, holdReason)
	return release, nil, err
}

// lease is the Executor hold keepHold's goroutine has now. rel is nil while it has none. m.mu guards it.
type lease struct{ rel func() error }

// keepHold keeps the cards held until the returned release func is called. rel and lost are an Executor hold already
// taken, or both nil to take it first. A failed attempt is retried with backoff, and a hold that ends without a release
// (Berth restarted) is taken again, so vesta free means the cards stay free until vesta free --release. The returned func
// stops the keeping and gives the current hold back; it is safe to call more than once. base ends the keeping without
// releasing the hold: it is the process's lifetime, which ends the hold's connection with it.
func (m *Manager) keepHold(base context.Context, rel func() error, lost <-chan struct{}) (release func() error) {
	hctx, cancel := context.WithCancel(base)
	l := &lease{rel: rel}
	release = func() error {
		cancel()
		m.mu.Lock()
		r := l.rel
		l.rel = nil
		m.mu.Unlock()
		if r == nil {
			return nil
		}
		return r()
	}
	go func() {
		wait := m.retryMin()
		for {
			if rel == nil {
				var err error
				rel, lost, err = m.takeHold(hctx)
				if err != nil {
					if hctx.Err() != nil {
						return
					}
					slog.Error("hold the cards", "err", err, "retry", wait)
					select {
					case <-hctx.Done():
						return
					case <-time.After(wait):
					}
					wait = min(2*wait, m.retryMax())
					rel = nil
					continue
				}
				m.mu.Lock()
				ended := hctx.Err() != nil
				if !ended {
					l.rel = rel
				}
				m.mu.Unlock()
				if ended { // released while the hold was being granted
					_ = rel()
					return
				}
			}
			wait = m.retryMin()
			if lost == nil {
				return
			}
			select {
			case <-hctx.Done():
				return
			case <-lost:
			}
			slog.Warn("the hold on the cards ended without a release; taking it again")
			m.mu.Lock()
			l.rel = nil
			m.mu.Unlock()
			_ = rel()
			rel, lost = nil, nil
		}
	}()
	return release
}

// holdBase is the context keepHold's goroutine lives under: PersistHold's, so it ends with serve, or Background.
func (m *Manager) holdBase() context.Context {
	if m.base != nil {
		return m.base
	}
	return context.Background()
}

func (m *Manager) retryMin() time.Duration {
	if m.holdRetry[0] > 0 {
		return m.holdRetry[0]
	}
	return holdRetryMin
}

func (m *Manager) retryMax() time.Duration {
	if m.holdRetry[1] > 0 {
		return m.holdRetry[1]
	}
	return holdRetryMax
}
