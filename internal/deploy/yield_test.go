package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/telemetry"
)

// fakeYielder holds the units that are active; Stop stops one and says whether it was active.
type fakeYielder struct {
	mu     sync.Mutex
	active map[string]bool
	fail   map[string]error
	calls  []string
}

func (f *fakeYielder) Active(_ context.Context, unit string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active[unit], f.fail[unit]
}

func (f *fakeYielder) Stop(_ context.Context, unit string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, unit)
	if err := f.fail[unit]; err != nil {
		return false, err
	}
	was := f.active[unit]
	delete(f.active, unit)
	return was, nil
}

func (f *fakeYielder) isActive(unit string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.active[unit]
}

// yieldManager is a Manager whose host lists units, over a card that is contested while "idol.service" is active.
func yieldManager(t *testing.T, units []string, y *fakeYielder) *Manager {
	t.Helper()
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	m.host.Yield = units
	m.yielder = y
	m.timing.sampleWait = 10 * time.Millisecond
	m.fit = func(_ config.Host, _ *cookbook.Catalog, _ *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		if y.isActive("idol.service") {
			return fit.Verdict{Recipe: r, Card: "card contested: other processes hold 9.7 GiB; coder-3d needs 28.6 GiB free"}, nil
		}
		return fit.Verdict{Recipe: r}, nil
	}
	return m
}

// A start whose card is contested stops the units host.json lets yield that are active, judges the card again and
// goes ahead; a unit that is not active is left alone and not reported.
func TestContestedCardYieldsListedUnitsThenStarts(t *testing.T) {
	y := &fakeYielder{active: map[string]bool{"idol.service": true}}
	m := yieldManager(t, []string{"idle.service", "idol.service"}, y)

	if _, err := m.Ensure(context.Background(), "coder-3d", "client:hermes"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if y.isActive("idol.service") {
		t.Fatal("idol.service still active")
	}
	got := m.Yielded()
	if len(got) != 1 || got[0].Unit != "idol.service" || got[0].For != coderName || got[0].At.IsZero() {
		t.Fatalf("Yielded = %+v, want idol.service for %s", got, coderName)
	}
}

// A start whose card is free, or a Host that lists no unit, stops nothing: the units are only for a contested card.
func TestYieldIsOnlyForAContestedCard(t *testing.T) {
	t.Run("card free", func(t *testing.T) {
		y := &fakeYielder{active: map[string]bool{"other.service": true}}
		m := yieldManager(t, []string{"other.service"}, y)
		if _, err := m.Ensure(context.Background(), "coder-3d", "cli"); err != nil {
			t.Fatal(err)
		}
		if len(y.calls) != 0 || len(m.Yielded()) != 0 {
			t.Fatalf("calls = %v, yielded = %v, want none", y.calls, m.Yielded())
		}
	})
	t.Run("no units listed", func(t *testing.T) {
		y := &fakeYielder{active: map[string]bool{"idol.service": true}}
		m := yieldManager(t, nil, y)
		_, err := m.Ensure(context.Background(), "coder-3d", "cli")
		if !errors.Is(err, ErrNoRoom) || len(y.calls) != 0 {
			t.Fatalf("Ensure = %v, calls = %v, want a refusal and no stop", err, y.calls)
		}
		if strings.Contains(err.Error(), "stopped") {
			t.Fatalf("err = %q, must not claim a stop", err)
		}
	})
}

// A contested card that the units did not free is still refused, and the refusal says what was stopped. A unit that
// cannot be stopped does not end the start: the others are tried and the card judged as it is.
func TestYieldThatIsNotEnoughRefusesNamingTheStoppedUnits(t *testing.T) {
	y := &fakeYielder{
		active: map[string]bool{"idol.service": true, "demo.service": true},
		fail:   map[string]error{"broken.service": errors.New("no such unit")},
	}
	m := yieldManager(t, []string{"broken.service", "demo.service"}, y)

	_, err := m.Ensure(context.Background(), "coder-3d", "cli")
	if !errors.Is(err, ErrNoRoom) {
		t.Fatalf("Ensure = %v, want ErrNoRoom: idol.service is not listed, so it still holds the card", err)
	}
	if !strings.Contains(err.Error(), "(stopped demo.service, which was not enough)") {
		t.Fatalf("err = %q, want it to name demo.service", err)
	}
	if !slices.Equal(y.calls, []string{"broken.service", "demo.service"}) {
		t.Fatalf("calls = %v, want every listed unit tried", y.calls)
	}
}

// An engine that ran out of memory is refused until the card has room; a listed unit that held the card is stopped
// before that refusal, and the start goes ahead when the card has room without it.
func TestYieldClearsAnOOMRefusal(t *testing.T) {
	ex := newFakeExec()
	eng := newEngine(t, "x", 0)
	m, _ := newTestManager(t, ex, eng.URL)
	y := &fakeYielder{active: map[string]bool{"idol.service": true}}
	m.host.Yield = []string{"idol.service"}
	m.yielder = y
	m.timing.sampleWait = 10 * time.Millisecond
	m.otherHolds = func() (uint64, bool) {
		if y.isActive("idol.service") {
			return 20 << 30, true
		}
		return 1 << 30, true
	}
	oomAtFirstDecode(t, m, ex)
	// The mark holds what others held when the engine failed; idol.service was among them.
	m.mu.Lock()
	m.oom[coderName] = oomMark{at: time.Now(), other: 20 << 30, otherKnown: true}
	m.mu.Unlock()
	starts := ex.startCount()

	if _, err := m.Ensure(context.Background(), "coder-3d", "client:a"); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if ex.startCount() != starts+1 || y.isActive("idol.service") {
		t.Fatalf("starts = %d (want %d), idol active = %v", ex.startCount(), starts+1, y.isActive("idol.service"))
	}
}

// While a Deployment is active, a sample taken just after a unit stopped can still show the card as it was before: the
// card is judged on a sample whose reading is readingLag newer than the stop, not on the first one after it.
func TestYieldJudgesTheCardOnASampleAfterTheReadingLag(t *testing.T) {
	y := &fakeYielder{active: map[string]bool{"idol.service": true}}
	m := yieldManager(t, []string{"idol.service"}, y)
	m.timing.sampleWait = 2 * time.Second
	m.timing.readingLag = 150 * time.Millisecond
	host := m.host.Name

	// The sampler: a sample right at the stop (its reading is stale), another one lag later.
	var stopAt atomic.Int64 // unix nanoseconds
	go func() {
		for y.isActive("idol.service") {
			time.Sleep(time.Millisecond)
		}
		stopAt.Store(time.Now().UnixNano())
		_ = m.st.AddSample(telemetry.Sample{At: time.Now(), Host: host})
		time.Sleep(m.timing.readingLag + 20*time.Millisecond)
		_ = m.st.AddSample(telemetry.Sample{At: time.Now(), Host: host})
	}()
	// A verdict from the stale sample still shows idol.service's memory: only a sample a lag after the stop clears it.
	m.fit = func(_ config.Host, _ *cookbook.Catalog, st *telemetry.Store, r cookbook.Recipe) (fit.Verdict, error) {
		if at := stopAt.Load(); at != 0 {
			if _, ok, _ := st.LatestSample(host, time.Unix(0, at).Add(m.timing.readingLag)); ok {
				return fit.Verdict{Recipe: r}, nil
			}
		}
		return fit.Verdict{Recipe: r, Card: "card contested: other processes hold 9.7 GiB"}, nil
	}

	if _, err := m.Ensure(context.Background(), "coder-3d", "client:hermes"); err != nil {
		t.Fatalf("Ensure: %v: the card was judged on the sample taken at the stop", err)
	}
}
