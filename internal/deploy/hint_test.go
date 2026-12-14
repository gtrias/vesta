package deploy

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/fit"
)

func TestHintOfNamesTheStepEachErrorTakes(t *testing.T) {
	oom := oomRefusedError{key: "big", mark: oomMark{at: time.Date(2026, 12, 8, 10, 30, 5, 0, time.UTC), other: 20 << 30, otherKnown: true}}
	for _, tc := range []struct {
		name string
		err  error
		want Hint
	}{
		{"no room", noRoomError{key: "big", why: "needs 55 GiB RAM; gpu-a has 31.3 GiB"},
			Hint{Kind: HintNoRoom, Model: "big", Reason: "needs 55 GiB RAM; gpu-a has 31.3 GiB", Force: true, Next: "pick a smaller recipe (vesta models --here), or vesta up{host} --force big to try anyway"}},
		{"card contested", cardContestedError{key: "big", why: "needs 30 GiB; the card has 12 GiB free"},
			Hint{Kind: HintCardContested, Model: "big", Reason: "needs 30 GiB; the card has 12 GiB free", Force: true, Next: "stop what else holds the card or wait for it, or vesta up{host} --force big to try anyway"}},
		{"no gpu sample", noGPUSampleError{key: "big"},
			Hint{Kind: HintNoGPUSample, Model: "big", Reason: "no readable GPU sample: run vesta doctor", Force: true, Next: "or vesta up{host} --force big to try anyway"}},
		{"oom refused", oom,
			Hint{Kind: HintOOM, Model: "big", Reason: "its engine ran out of GPU memory at 10:30:05 (other processes held 20.0 GiB then)", Next: "not started again until the card has room (vesta down{host} big, or vesta up{host} --force big)", Force: true}},
		{"not installed", notInstalledError{key: "big", host: "vicuna", name: "big.q4", err: fit.ErrNotInstalled},
			Hint{Kind: HintNotInstalled, Model: "big", Host: "vicuna", Recipe: "big.q4", Reason: "not installed on vicuna", Next: "run vesta install{host} big.q4"}},
		{"gpu lost", gpuLostError{key: "big", ids: []string{"gpu-a", "gpu-b"}},
			Hint{Kind: HintGPULost, Model: "big", Reason: "gpu-a, gpu-b fell off the bus"}},
		{"gpu unusable", gpuUnusableError{key: "big", why: "NVML does not start: reboot, or reload the nvidia module"},
			Hint{Kind: HintGPUUnusable, Model: "big", Reason: "NVML does not start: reboot, or reload the nvidia module"}},
		{"held, wrapped", fmt.Errorf("start big: %w", ErrHeld),
			Hint{Kind: HintHeld, Reason: "the cards are held by Free the GPU", Next: "run \"vesta free{host} --release\" first"}},
		{"engine out of memory", notReadyError{Status{Name: "big", State: Failed, Cause: "oom", Detail: "CUDA error: out of memory", Log: "/logs/big.log"}},
			Hint{Kind: HintOOM, Model: "big", Reason: "oom: CUDA error: out of memory (engine log: /logs/big.log)", Next: "something else holds the card's memory: stop it, then vesta up{host} --force big", Force: true}},
		{"engine exited", notReadyError{Status{Name: "big", State: Failed, Cause: "exit:3", Detail: "bad flag"}},
			Hint{Kind: HintRetry, Model: "big", Reason: "exit:3: bad flag", Next: "the engine exited with code 3: read the engine log, then vesta up{host} big to try again"}},
		{"stop refused", notReadyError{Status{Name: "big", State: Failed, Cause: "stop"}},
			Hint{Kind: HintStuck, Model: "big", Reason: "the engine would not stop", Next: "the engine would not stop: vesta down{host} big tries again"}},
	} {
		got, ok := HintOf(fmt.Errorf("wrapped: %w", tc.err))
		if !ok || got != tc.want {
			t.Errorf("%s: HintOf = %+v, %v; want %+v", tc.name, got, ok, tc.want)
		}
	}
}

func TestHintOfIsAbsentWhereNoStepIsKnown(t *testing.T) {
	for _, err := range []error{
		errors.New("boom"),
		notReadyError{Status{Name: "big", State: Failed, Cause: "orphan"}},
	} {
		if h, ok := HintOf(err); ok {
			t.Errorf("HintOf(%v) = %+v, want none", err, h)
		}
	}
}

// The reason is the text before the CLI's next step, so the UI and the CLI say the same thing.
func TestHintReasonIsInsideTheErrorText(t *testing.T) {
	for _, err := range []error{
		noRoomError{key: "big", why: "needs 55 GiB RAM; gpu-a has 31.3 GiB"},
		cardContestedError{key: "big", why: "needs 30 GiB; the card has 12 GiB free"},
		oomRefusedError{key: "big", mark: oomMark{at: time.Now()}},
		notReadyError{Status{Name: "big", State: Failed, Cause: "oom", Detail: "CUDA error: out of memory", Log: "/logs/big.log"}},
	} {
		h, ok := HintOf(err)
		if !ok || !strings.Contains(err.Error(), h.Reason) {
			t.Errorf("%v: reason %q is not part of the text (%v)", err, h.Reason, ok)
		}
	}
}
