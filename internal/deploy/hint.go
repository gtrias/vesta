package deploy

import (
	"errors"
	"strings"

	"github.com/vestahq/vesta/internal/fit"
)

// The kinds of Hint: what stopped a start, so a client can offer the step that fits it. The web UI renders a button or
// a sentence; the CLI's own texts name the vesta command for the same step.
const (
	HintNoRoom        = "no-room"        // the Host lacks RAM or disk; a forced start tries anyway
	HintCardContested = "card-contested" // the card's free memory is short; a forced start tries anyway
	HintNoGPUSample   = "no-gpu-sample"  // the card's memory cannot be read (no GPU, or its driver does not answer); vesta doctor says why, a forced start tries anyway
	HintUnmeasured    = "unmeasured"     // a Group member has no measured peak on this Host, so it cannot share the card; running it alone once measures it
	HintOOM           = "oom"            // the engine ran out of GPU memory; a forced start tries anyway
	HintImage         = "image"          // a Registry recipe's image is not in images.allow; allowing the image starts it
	HintHeld          = "held"           // vesta free holds the cards; releasing them is the way out
	HintKept          = "kept"           // the card is kept for a unit; releasing the Keep is the way out
	HintNotInstalled  = "not-installed"  // the launch's weights or engine are not on this Host
	HintGPULost       = "gpu-lost"       // a card fell off the bus; the Host needs a reboot
	HintGPUUnusable   = "gpu-unusable"   // no card can be used (the driver does not work); the Host needs a reboot or a module reload
	HintTimeout       = "timeout"        // the engine did not report a loaded model in time
	HintStuck         = "stuck"          // the engine would not stop; stopping again retries
	HintRetry         = "retry"          // the Deployment ended (claim, switch, exit, stop); starting again retries
)

// Hint is the structured form of the next step an error from a start carries in its text. The control API sends it as
// "hint" next to "error", whose text it does not change.
type Hint struct {
	Kind string `json:"kind"`
	// Model is the Deployment's name, the one `vesta up` takes.
	Model string `json:"model,omitempty"`
	// Host names the Host the failure is about, when it is a Host's property (not installed).
	Host string `json:"host,omitempty"`
	// Recipe is the name `vesta install` takes, for not-installed.
	Recipe string `json:"recipe,omitempty"`
	// Unit is the unit whose Keep refused the start, for kept.
	Unit string `json:"unit,omitempty"`
	// Reason is the error's text without the "start <name>: " prefix and without the CLI next step.
	Reason string `json:"reason"`
	// Next is the next step as the CLI says it, "something else holds the card's memory: stop it, then vesta up
	// --force big", with HostArg after each vesta command that takes --host. It is part of the error's text, so a
	// client rewrites it for a peer with NextFor instead of searching the text for commands.
	Next string `json:"next,omitempty"`
	// AllowImage is true when a start that allows the image (vesta up --allow-image) gets past what the Hint reports.
	AllowImage bool `json:"allow_image,omitempty"`
	// Force is true when a start with force (vesta up --force) gets past what the Hint reports.
	Force bool `json:"force"`
}

// HostArg marks, in a Hint's Next, where a command takes " --host NAME" when it runs on a peer.
const HostArg = "{host}"

// vesta writes the command line `vesta name args...` with HostArg after name, for a text that names a step to run.
func vesta(name string, args ...string) string {
	return strings.Join(append([]string{"vesta " + name + HostArg}, args...), " ")
}

// nextFor is next with its HostArg set to " --host host", or to nothing when host is "".
func nextFor(next, host string) string {
	if host != "" {
		host = " --host " + host
	}
	return strings.ReplaceAll(next, HostArg, host)
}

// NextFor is Next for the Host the command runs against: "" for this Host, else the peer's name, so each vesta command
// in it carries --host.
func (h Hint) NextFor(host string) string { return nextFor(h.Next, host) }

// heldNext is the step out of ErrHeld.
var heldNext = `run "` + vesta("free", "--release") + `" first`

// forces reports whether a start with force gets past a Hint of kind.
func forces(kind string) bool {
	return kind == HintNoRoom || kind == HintCardContested || kind == HintNoGPUSample || kind == HintOOM || kind == HintUnmeasured
}

// hinter is implemented by the errors of a start that carry a Hint.
type hinter interface{ hint() Hint }

// HintOf returns the Hint of err, and false when err carries none.
func HintOf(err error) (Hint, bool) {
	var h hinter
	if errors.As(err, &h) {
		hint := h.hint()
		hint.Force = forces(hint.Kind)
		hint.AllowImage = hint.Kind == HintImage
		return hint, hint.Kind != ""
	}
	if errors.Is(err, ErrHeld) {
		return Hint{Kind: HintHeld, Reason: "the cards are held by Free the GPU", Next: heldNext}, true
	}
	return Hint{}, false
}

func (e imageRefusedError) hint() Hint {
	repo, _, _ := strings.Cut(e.image, "@")
	return Hint{Kind: HintImage, Model: e.key, Reason: e.reason(),
		Next: "add its repository to images.allow in host.json (" + repo + "), or " + vesta("up", "--allow-image", e.key) + " to start it once"}
}

func (e gpuLostError) hint() Hint {
	return Hint{Kind: HintGPULost, Model: e.key, Reason: strings.Join(e.ids, ", ") + " fell off the bus"}
}

func (e gpuUnusableError) hint() Hint {
	return Hint{Kind: HintGPUUnusable, Model: e.key, Reason: e.why}
}

func (e noRoomError) hint() Hint {
	return Hint{Kind: HintNoRoom, Model: e.key, Reason: e.why,
		Next: "pick a smaller recipe (vesta models --here), or " + vesta("up", "--force", e.key) + " to try anyway"}
}

func (e cardContestedError) hint() Hint {
	return Hint{Kind: HintCardContested, Model: e.key, Reason: e.why,
		Next: "stop what else holds the card or wait for it, or " + vesta("up", "--force", e.key) + " to try anyway"}
}

func (e groupShortError) hint() Hint {
	return Hint{Kind: HintCardContested, Model: e.key, Reason: e.reason(),
		Next: "lower the group's headroom_mib or stop what else holds the card, or " + vesta("up", "--force", e.key) + " to start it alone on the whole card"}
}

func (e unmeasuredError) hint() Hint {
	return Hint{Kind: HintUnmeasured, Model: e.key, Reason: e.reason(),
		Next: "measure " + e.member + " by running it alone once: " + vesta("down") + ", " + vesta("up", e.member) + " and send it a request " +
			"(or " + vesta("up", "--force", e.member) + ", which stops the group's members), then start the group's members again"}
}

func (e noGPUSampleError) hint() Hint {
	return Hint{Kind: HintNoGPUSample, Model: e.key, Reason: fit.NoGPUSample,
		Next: "or " + vesta("up", "--force", e.key) + " to try anyway"}
}

func (e notInstalledError) hint() Hint {
	reason := "not installed on " + e.host
	if d := e.err.Error(); d != fit.ErrNotInstalled.Error() {
		reason += " (" + d + ")"
	}
	return Hint{Kind: HintNotInstalled, Model: e.key, Host: e.host, Recipe: e.name, Reason: reason,
		Next: "run " + vesta("install", e.name)}
}

func (e oomRefusedError) hint() Hint {
	return Hint{Kind: HintOOM, Model: e.key, Reason: e.reason(),
		Next: "not started again until the card has room (" + vesta("down", e.key) + ", or " + vesta("up", "--force", e.key) + ")"}
}

func (e notReadyError) hint() Hint {
	s := e.st
	h := Hint{Model: s.Name, Reason: string(s.Cause)}
	if s.Detail != "" {
		h.Reason += ": " + s.Detail
	}
	if s.Log != "" {
		h.Reason += " (engine log: " + s.Log + ")"
	}
	st := causeStep(s)
	h.Next = st.text
	if st.kind != "" {
		h.Kind = st.kind
		if st.reason != "" {
			h.Reason = st.reason
		}
	}
	return h
}
