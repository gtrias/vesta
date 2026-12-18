package deploy

import (
	"fmt"
	"strings"

	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/units"
)

// gpuLostError is a start refused because a card of this Host fell off the bus; it wraps ErrGPULost.
type gpuLostError struct {
	key string
	ids []string
}

func (e gpuLostError) Error() string {
	return "start " + e.key + ": gpu-lost: " + strings.Join(e.ids, ", ") + " fell off the bus; the Host needs a reboot"
}
func (e gpuLostError) Unwrap() error { return ErrGPULost }

// gpuUnusableError is a start refused because no card of this Host can be used; it wraps ErrGPUUnusable. why is the
// sentence the Sampler built from nvidia-smi's message, with the fix.
type gpuUnusableError struct{ key, why string }

func (e gpuUnusableError) Error() string { return "start " + e.key + ": gpu-unusable: " + e.why }
func (e gpuUnusableError) Unwrap() error { return ErrGPUUnusable }

// imageRefusedError is a start of a Registry recipe refused because its image is not in images.allow; it wraps
// ErrImageRefused.
type imageRefusedError struct{ key, image string }

func (e imageRefusedError) Error() string {
	return "start " + e.key + ": " + e.reason() + "; " + e.hint().NextFor("")
}
func (e imageRefusedError) Unwrap() error { return ErrImageRefused }

// reason is what is refused, without the next step.
func (e imageRefusedError) reason() string {
	return "the Registry recipe runs image " + e.image + ", which images.allow in host.json does not list"
}

// noRoomError is a start refused for want of host RAM or disk; it wraps ErrNoRoom.
type noRoomError struct{ key, why string }

func (e noRoomError) Error() string {
	return "start " + e.key + ": " + e.why + "; " + e.hint().NextFor("")
}
func (e noRoomError) Unwrap() error { return ErrNoRoom }

// cardContestedError is a start refused because the card's free memory cannot host the recipe; it wraps ErrNoRoom,
// like a missing room: a Pool moves on to another member from both.
type cardContestedError struct{ key, why string }

func (e cardContestedError) Error() string {
	return "start " + e.key + ": " + e.why + "; " + e.hint().NextFor("")
}
func (e cardContestedError) Unwrap() error { return ErrNoRoom }

// unmeasuredError is a start refused because it would share the card with a Group's live members and a member has no
// peak measured on this Host: Berth would be told to hold it to a size nobody knows. It wraps ErrNoRoom, so a Pool moves
// on to another member.
type unmeasuredError struct {
	key, group, member string
}

func (e unmeasuredError) Error() string {
	return "start " + e.key + ": " + e.reason() + "; " + e.hint().NextFor("")
}
func (e unmeasuredError) Unwrap() error { return ErrNoRoom }

// reason is what is refused, without the next step.
func (e unmeasuredError) reason() string {
	return "group " + e.group + " shares the card, and " + e.member + " has no peak card memory measured on this Host, so it cannot be held to a size beside the others"
}

// groupShortError is a start refused because the memory its Group holds it to (measured peak plus the Group's headroom)
// is more than the card has free beyond the other processes. Nothing is stopped: Berth would refuse the same overcommit,
// or wait for a card that never has that much. It wraps ErrNoRoom, so a Pool moves on to another member.
type groupShortError struct {
	key, group                    string
	needMiB, freeMiB, headroomMiB uint64
}

func (e groupShortError) Error() string {
	return "start " + e.key + ": " + e.reason() + "; " + e.hint().NextFor("")
}
func (e groupShortError) Unwrap() error { return ErrNoRoom }

// reason is what is refused, without the next step.
func (e groupShortError) reason() string {
	return fmt.Sprintf("group %s holds %s to %d MiB (its measured peak plus a headroom of %d MiB), but only %d MiB of the card is free beyond the other processes",
		e.group, e.key, e.needMiB, e.headroomMiB, e.freeMiB)
}

// noGPUSampleError is a start refused because the card's memory cannot be read, so whether the recipe fits is not
// known; it wraps ErrNoRoom, like a contested card.
type noGPUSampleError struct{ key string }

func (e noGPUSampleError) Error() string {
	return "start " + e.key + ": " + fit.NoGPUSample + "; " + e.hint().NextFor("")
}
func (e noGPUSampleError) Unwrap() error { return ErrNoRoom }

// notInstalledError is a start refused because its launch is not installed; it wraps fit.ErrNotInstalled.
type notInstalledError struct {
	key, host, name string
	err             error
}

func (e notInstalledError) Error() string {
	msg := "start " + e.key + ": not installed on " + e.host + ": " + e.hint().NextFor("")
	if d := e.err.Error(); d != fit.ErrNotInstalled.Error() {
		msg += " (" + d + ")"
	}
	return msg
}
func (e notInstalledError) Unwrap() error { return e.err }

// oomRefusedError is a start refused because the engine ran out of GPU memory last time and the card has no more room
// now; it wraps ErrNoRoom.
type oomRefusedError struct {
	key  string
	mark oomMark
}

func (e oomRefusedError) Error() string {
	return "start " + e.key + ": oom: " + e.reason() + "; " + e.hint().NextFor("")
}

// reason is what the engine's last failure and the card say, without the next step.
func (e oomRefusedError) reason() string {
	held := "no sample says what other processes hold on the card"
	if e.mark.otherKnown {
		held = "other processes held " + units.Bytes(e.mark.other) + " then"
	}
	return fmt.Sprintf("its engine ran out of GPU memory at %s (%s)", e.mark.at.Format("15:04:05"), held)
}
func (e oomRefusedError) Unwrap() error { return ErrNoRoom }

// notReadyError is what a wait for a Deployment returns when it ended in a state other than Ready: the cause, the
// line of the engine's log or error that says why, where that log is, and the next step for that cause.
type notReadyError struct{ st Status }

func (e notReadyError) Error() string {
	s := e.st
	msg := fmt.Sprintf("%s is %s: %s", s.Name, s.State, s.Cause)
	if s.Detail != "" {
		msg += ": " + s.Detail
	}
	if s.Log != "" {
		msg += " (engine log: " + s.Log + ")"
	}
	if next := nextStep(s); next != "" {
		msg += "; " + next
	}
	return msg
}

// nextStep is the one thing to do after s ended without being Ready, by its cause; "" when no step is known.
func nextStep(s Status) string { return nextFor(causeStep(s).text, "") }

// NewCardContested is the refusal of a start of key because other processes hold the card memory the recipe needs; why
// says how much each side holds.
func NewCardContested(key, why string) error { return cardContestedError{key: key, why: why} }
